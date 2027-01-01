package roslyn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
)

type projectBlocker string

func (b projectBlocker) Error() string { return string(b) }
func (b projectBlocker) Unwrap() error { return errIncompleteProject }

// LoadReason is shared by startup and lazy loading after a restart.
func LoadReason(err error) string {
	var blocker projectBlocker
	if errors.As(err, &blocker) {
		return string(blocker)
	}
	if errors.Is(err, errIncompleteProject) {
		return "incomplete_project"
	}
	return ""
}

type Solution struct {
	Blocker       string             `json:"blocker,omitempty"`
	Status        string             `json:"status"`
	Solution      string             `json:"solution,omitempty"`
	Configuration string             `json:"configuration,omitempty"`
	SDK           string             `json:"sdk,omitempty"`
	Projects      []EvaluatedProject `json:"projects,omitempty"`
	Inputs        map[string]string  `json:"inputs,omitempty"`
}

type EvaluatedProject struct {
	Project    string   `json:"project"`
	References []string `json:"references"`
	Sources    []string `json:"sources"`
	Framework  string   `json:"framework"`
	Symbols    []string `json:"symbols"`
}

// CopyInputs separates editable files from local inputs that must still match for Undo.
func (s Solution) CopyInputs() (configuration, sources []string) {
	editable := make(map[string]bool)
	for _, project := range s.Projects {
		for _, path := range project.Sources {
			editable[path] = true
		}
	}
	for path := range s.Inputs {
		if path != s.Solution && !strings.Contains("/"+path, "/obj/") && !editable[path] {
			configuration = append(configuration, path)
		}
	}
	slices.Sort(configuration)
	return configuration, slices.Sorted(maps.Keys(editable))
}

// Load evaluates a clean copy. Never run a design-time build in the selected tree.
func (e Engine) Load(ctx context.Context, s *workspace.Session) (Solution, error) {
	var result Solution
	err := e.withSnapshot(ctx, s, "", func(cmd *exec.Cmd, staged *workspace.Session, before map[string]string) error {
		if err := exchange(cmd, staged.Solution(), "load", map[string]any{}, &result); err != nil {
			return errWorker
		}
		return result.validate(staged, before)
	})
	if err != nil {
		return Solution{}, err
	}
	return result, nil
}

func (e Engine) withSnapshot(ctx context.Context, s *workspace.Session, source string,
	compute func(*exec.Cmd, *workspace.Session, map[string]string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !filepath.IsAbs(e.DLL) {
		return errWorker
	}
	if err := s.Check(ctx, source); err != nil {
		return err
	}
	var run string
	var before map[string]string
	var err error
	if p := e.prepared; p != nil {
		run, before = p.run, p.before
		if p.session != s {
			return errStale
		}
	} else {
		run, before, err = buildCopy(ctx, s)
		if err != nil {
			return err
		}
		defer os.RemoveAll(run)
	}
	cmd := dotnet(ctx, run, e.DLL)
	tree := cmd.Dir
	staged, err := workspace.OpenSession(ctx, tree, s.Solution())
	if err != nil {
		return errIncompleteProject
	}
	defer staged.Close()
	if p := e.prepared; p != nil {
		if p.build {
			cmd.Env = append(cmd.Env, "OMFORM_PRIVATE_BUILD=1")
		}
		current, err := captureTree(ctx, staged, "", true)
		if err != nil || !maps.Equal(current, p.files) {
			return errStale
		}
	}
	err = compute(cmd, staged, before)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	for _, session := range []*workspace.Session{staged, s} {
		after, err := capture(ctx, session, "")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || !maps.Equal(before, after) {
			return errStale
		}
	}
	if p := e.prepared; p != nil {
		after, err := captureTree(ctx, staged, "", true)
		if err != nil || (p.loaded && len(after) != len(p.files)) || !unchanged(p.files, after) {
			return errStale
		}
		// The first design-time build adds generated sources and caches under obj.
		p.files, p.loaded = after, true
	}
	return s.Check(ctx, source)
}

// DisposableCopy creates an independent clean tree. The launcher owns its lifetime.
func DisposableCopy(ctx context.Context, s *workspace.Session) (string, error) {
	if err := s.Check(ctx, ""); err != nil {
		return "", err
	}
	run, before, err := privateCopy(ctx, s)
	if err != nil {
		return "", err
	}
	after, err := capture(ctx, s, "")
	if err != nil || !maps.Equal(before, after) || s.Check(ctx, "") != nil {
		_ = os.RemoveAll(run)
		return "", errStale
	}
	return run, nil
}

func buildCopy(ctx context.Context, s *workspace.Session) (string, map[string]string, error) {
	run, before, err := privateCopy(ctx, s)
	if err != nil {
		return "", nil, err
	}
	// Keep restore and the build host on the worker's SDK generation.
	if err := os.WriteFile(filepath.Join(run, "global.json"), []byte(`{"sdk":{"version":"10.0.100","rollForward":"latestFeature"}}`), 0600); err != nil {
		_ = os.RemoveAll(run)
		return "", nil, err
	}
	return run, before, nil
}

func privateCopy(ctx context.Context, s *workspace.Session) (string, map[string]string, error) {
	root, err := filepath.EvalSymlinks(s.Root())
	if err != nil {
		return "", nil, err
	}
	// Moving a subtree must not silently drop inherited build settings.
	for dir := filepath.Dir(root); ; dir = filepath.Dir(dir) {
		for _, name := range []string{"Directory.Build.props", "Directory.Build.targets", "Directory.Packages.props", "global.json"} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
				return "", nil, errIncompleteProject
			}
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	base, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", nil, err
	}
	if rel, err := filepath.Rel(root, base); err != nil || filepath.IsLocal(rel) {
		return "", nil, errIncompleteProject
	}
	run, err := os.MkdirTemp(base, "omform-")
	if err != nil {
		return "", nil, err
	}
	before, err := capture(ctx, s, filepath.Join(run, "tree"))
	if err == nil && before[s.Solution()] == "" {
		err = errIncompleteProject
	}
	if err != nil {
		_ = os.RemoveAll(run)
		return "", nil, err
	}
	return run, before, nil
}

// Rewalk the full clean tree so that new glob matches also invalidate a load.
func capture(ctx context.Context, s *workspace.Session, dest string) (map[string]string, error) {
	return captureTree(ctx, s, dest, false)
}

func captureTree(ctx context.Context, s *workspace.Session, dest string, includeBuild bool) (map[string]string, error) {
	files := make(map[string]string)
	err := fs.WalkDir(os.DirFS(s.Root()), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.EqualFold(d.Name(), ".git") {
			if name != ".git" {
				return workspace.ErrUnauthorized
			}
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if !includeBuild && language.CSharp.SkipDir(d.Name()) {
				return fs.SkipDir
			}
			if dest != "" {
				return os.Mkdir(filepath.Join(dest, name), 0700)
			}
			return nil
		}
		var out io.Writer = io.Discard
		var file *os.File
		if dest != "" {
			file, err = os.OpenFile(filepath.Join(dest, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			out = file
		}
		files[name], err = hashInput(s, name, out)
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return err
	})
	return files, err
}

func hashInput(s *workspace.Session, name string, out io.Writer) (string, error) {
	src, err := s.OpenInput(name)
	if err != nil {
		return "", err
	}
	defer src.Close()
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(hash, out), src)
	return hex.EncodeToString(hash.Sum(nil)), err
}

func (r Solution) validate(staged *workspace.Session, before map[string]string) error {
	if r.Status == "incomplete_project" {
		switch r.Blocker {
		case "":
			return errIncompleteProject
		case "missing_restore_assets", "stale_restore_assets", "visual_studio_import", "missing_msbuild_import", "multiple_project_contexts":
			return projectBlocker(r.Blocker)
		default:
			return errWorker
		}
	}
	if r.Status != "ok" || r.Blocker != "" {
		return errWorker
	}
	if r.Solution != staged.Solution() || r.Configuration != "Debug" || r.SDK == "" ||
		len(r.Projects) == 0 || r.Inputs[r.Solution] == "" {
		return errIncompleteProject
	}
	for name, hash := range r.Inputs {
		expected, ok := before[name]
		if !ok {
			if !strings.Contains("/"+name, "/obj/") {
				return errIncompleteProject
			}
			var err error
			expected, err = hashInput(staged, name, io.Discard)
			if err != nil {
				return errIncompleteProject
			}
		}
		if expected != hash {
			return errStale
		}
	}
	seen := make(map[string]map[string]bool)
	for _, p := range r.Projects {
		if seen[p.Project][p.Framework] || before[p.Project] == "" || r.Inputs[p.Project] == "" || p.Framework == "" {
			return errIncompleteProject
		}
		if seen[p.Project] == nil {
			seen[p.Project] = make(map[string]bool)
		}
		seen[p.Project][p.Framework] = true
		sources := make(map[string]bool, len(p.Sources))
		for _, path := range p.Sources {
			if sources[path] || before[path] == "" || r.Inputs[path] == "" {
				return errIncompleteProject
			}
			sources[path] = true
		}
	}
	for _, p := range r.Projects {
		for _, ref := range p.References {
			if seen[ref] == nil {
				return errIncompleteProject
			}
		}
	}
	return nil
}
