package roslyn

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"slices"
	"unicode/utf8"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"golang.org/x/sys/unix"
)

type renameReply struct {
	Solution
	Candidate Candidate `json:"candidate,omitzero"`
}

// SolutionEngine binds the private worker to the same snapshot used by the writer.
type SolutionEngine struct {
	Engine
	Session    *workspace.Session
	Scope      *Solution
	BindInputs func(projects, sources []string) error
}

// A resumed session needs the engine only when it receives a new Rename.
func (e *SolutionEngine) LoadScope(ctx context.Context) error {
	scope, err := e.Load(ctx, e.Session)
	if err != nil {
		return err
	}
	if e.BindInputs != nil {
		if err := e.BindInputs(scope.CopyInputs()); err != nil {
			return err
		}
	}
	e.Scope = &scope
	return nil
}

// RenameSolution returns checked postimages only. The worker never sees the live root.
func (e Engine) RenameSolution(ctx context.Context, s *workspace.Session, r application.Rename) ([]application.Change, []application.Diagnostic, string) {
	return (&SolutionEngine{Engine: e, Session: s}).Rename(ctx, nil, r)
}

func (e *SolutionEngine) Rename(ctx context.Context, snapshot application.Snapshot, r application.Rename) ([]application.Change, []application.Diagnostic, string) {
	if r.NewName == "" && len(r.Changes) == 0 {
		return nil, nil, "invalid_name"
	}
	if p := e.prepared; p != nil && snapshot != nil {
		if p.expired || !matchesSnapshot(snapshot, p.before) || len(p.pending) > 0 && !e.advance(ctx, snapshot) {
			p.expired = true
			return nil, nil, "prepared_snapshot_changed"
		}
	}
	if e.Scope == nil && e.BindInputs != nil {
		if err := e.LoadScope(ctx); err != nil {
			if errors.Is(err, workspace.ErrUnauthorized) {
				return nil, nil, "unauthorized"
			}
			return candidateChanges(Candidate{}, nil, err)
		}
	}
	var reply renameReply
	inputs := make(map[string][]byte)
	err := e.withSnapshot(ctx, e.Session, r.File, func(cmd *exec.Cmd, staged *workspace.Session, before map[string]string) error {
		if snapshot != nil && !matchesSnapshot(snapshot, before) {
			return errStale
		}
		src, err := sourceBytes(staged, r.File, before[r.File])
		if err != nil {
			return err
		}
		inputs[r.File] = src
		params := renameParams(r, before[r.File])
		if err := exchange(cmd, staged.Solution(), "renameSolution", params, &reply); err != nil {
			return errWorker
		}
		if err := reply.validateRename(staged, before, inputs, r); err != nil {
			return err
		}
		if e.Scope != nil && !e.Scope.sameScope(reply.Solution) {
			return errStale
		}
		return nil
	})
	if errors.Is(err, workspace.ErrUnauthorized) {
		return nil, nil, "unauthorized"
	}
	return candidateChanges(reply.Candidate, inputs, err)
}

// Source edits are expected between requests. A changed project graph or
// build configuration needs a new trusted session.
func (s Solution) sameScope(next Solution) bool {
	if s.SDK != next.SDK || s.Solution != next.Solution || s.Configuration != next.Configuration || !reflect.DeepEqual(s.Projects, next.Projects) {
		return false
	}
	config, _ := s.CopyInputs()
	current, _ := next.CopyInputs()
	if !slices.Equal(config, current) {
		return false
	}
	for _, path := range append(config, s.Solution) {
		if s.Inputs[path] != next.Inputs[path] {
			return false
		}
	}
	return true
}

func matchesSnapshot(snapshot application.Snapshot, captured map[string]string) bool {
	count := 0
	for path, entry := range snapshot {
		if entry.Mode&unix.S_IFMT == unix.S_IFREG {
			count++
			if captured[path] != hex.EncodeToString(entry.Hash[:]) {
				return false
			}
		}
	}
	return count == len(captured)
}

func (reply renameReply) validateRename(staged *workspace.Session, before map[string]string, inputs map[string][]byte,
	r application.Rename) error {
	if err := reply.Solution.validate(staged, before); err != nil {
		return err
	}
	c := reply.Candidate
	if len(c.Scope)+len(c.Inputs) != 0 {
		return errWorker
	}

	// A linked declaration can itself be the reason for an ambiguous refusal.
	if c.Status != "ok" && len(c.Diagnostics) == 0 {
		return c.validateRefusal()
	}
	owners := make(map[string]string)
	for _, p := range reply.Projects {
		for _, path := range p.Sources {
			if owners[path] != "" && owners[path] != p.Project {
				return errIncompleteProject
			}
			owners[path] = p.Project
		}
	}
	if err := c.validateDiagnostics(r, func(path string) bool { return owners[path] != "" }); err != nil {
		return err
	}
	if c.Status != "ok" {
		return c.validateRefusal()
	}
	if owners[r.File] == "" || owners[r.File] != c.Target.Project {
		return errIncompleteProject
	}
	for _, f := range c.Files {
		if owners[f.Path] == "" {
			return errIncompleteProject
		}
		if f.Path != r.File {
			data, err := sourceBytes(staged, f.Path, before[f.Path])
			if err != nil {
				return err
			}
			inputs[f.Path] = data
		}
	}
	return c.validateEdits(inputs, r)
}

func sourceBytes(s *workspace.Session, path, hash string) ([]byte, error) {
	if hash == "" {
		return nil, errIncompleteProject
	}
	f, err := s.OpenInput(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil || digest(data) != hash {
		return nil, errStale
	}
	if !utf8.Valid(data) {
		return nil, errIncompleteProject
	}
	return data, nil
}
