//go:build darwin || linux

package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"golang.org/x/sys/unix"
)

var ErrUnauthorized = errors.New("unauthorized workspace")

// Reject special mode bits and writes by anyone other than the owner.
const unsafeModeBits = 0o7022

// CopyFixture creates a private tree even when the caller uses a shared umask.
func CopyFixture(tree string, src fs.FS) error {
	return fs.WalkDir(src, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dst := filepath.Join(tree, path)
		if entry.IsDir() {
			return os.Mkdir(dst, 0700)
		}
		if !entry.Type().IsRegular() {
			return ErrUnauthorized
		}
		data, err := fs.ReadFile(src, path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0600)
	})
}

// Grant binds the writer to an exclusively held tree and its journal.
type Grant struct {
	run, tree, state *os.File
	mu               sync.RWMutex
	lock             *os.File
	scope            string
	sources          map[string]bool
	projects         []string
	fixture          bool
	worktree         *Worktree
}

// Bind borrows the three directory handles until Close. The run handle's
// name is its absolute path, used to verify that the inherited binding is live.
func Bind(run, tree, state *os.File) (*Grant, error) {
	return bind(run, tree, state, &Grant{
		fixture: true, scope: "Fixture.slnx",
		sources:  map[string]bool{"Library/Measurements.cs": true, "Consumer/Other.cs": true, "Consumer/Usage.cs": true},
		projects: []string{"Fixture.slnx", "Library/Library.csproj", "Consumer/Consumer.csproj"},
	})
}

// BindSolution limits a private run to the sources admitted at startup.
func BindSolution(run, tree, state *os.File, solution string, projects, sources []string) (*Grant, error) {
	g, err := solutionGrant(solution, projects, sources)
	if err != nil {
		return nil, err
	}
	return bind(run, tree, state, g)
}

func validSource(scope, path string) bool {
	return language.ForEntry(scope).Source(path)
}

func solutionGrant(solution string, projects, sources []string) (*Grant, error) {
	if !fs.ValidPath(solution) || (len(projects) == 0 && !language.ForEntry(solution).AllowsEntryOnly()) || len(sources) == 0 {
		return nil, ErrUnauthorized
	}
	g := &Grant{scope: solution, projects: append([]string{solution}, projects...), sources: make(map[string]bool)}
	for _, path := range sources {
		if !validSource(solution, path) {
			return nil, ErrUnauthorized
		}
		g.sources[path] = true
	}
	return g, nil
}

// BindWriter borrows the worktree lock for the lifetime of this standalone session.
func (w *Worktree) BindWriter(ctx context.Context) (*Writer, error) {
	if err := w.Check(ctx, ""); err != nil {
		return nil, err
	}
	return w.bindWriter()
}

// BindRecovery keeps ordinary operations blocked until the incident is cleared.
func (w *Worktree) BindRecovery(ctx context.Context) (*Writer, error) {
	if err := w.checkIdentity(ctx, ""); err != nil {
		return nil, err
	}
	j, err := w.read()
	if err != nil || j.Pending == nil || *j.Selection != w.scope {
		return nil, application.ErrRecoveryRequired
	}
	writer, err := w.bindWriter()
	if err != nil {
		return nil, err
	}
	writer.blocked = true
	return writer, nil
}

func (w *Worktree) bindWriter() (*Writer, error) {
	if !worktreeWrites || w.scope.Root.Device != w.owner.State.Device {
		return nil, application.ErrUnsupported
	}
	if err := w.lockParents(); err != nil {
		return nil, err
	}
	return NewWriter(&Grant{scope: w.scope.Entry, tree: w.session.root, state: w.state, worktree: w}), nil
}

// AuthorizeRename admits only sources from a fresh evaluation. Resuming
// an Undo record alone never grants permission to compute a new rename.
func (w *Writer) AuthorizeRename(projects, sources []string) error {
	if w.worktree == nil {
		return ErrUnauthorized
	}
	g, err := solutionGrant(w.scope, projects, sources)
	if err != nil {
		return err
	}
	g.tree, g.state, g.worktree = w.tree, w.state, w.worktree
	if err := g.validateInputs(); err != nil {
		return err
	}
	w.projects, w.sources = g.projects, g.sources
	return nil
}

func bind(run, tree, state *os.File, grant *Grant) (*Grant, error) {
	if run == nil || tree == nil || state == nil {
		return nil, ErrUnauthorized
	}
	name := run.Name()
	if suffix, ok := strings.CutPrefix(filepath.Base(name), "omform-"); !ok || suffix == "" ||
		!filepath.IsAbs(name) || name != filepath.Clean(name) {
		return nil, ErrUnauthorized
	}

	// An independent open lets flock distinguish processes sharing an inherited handle.
	lock, err := openDirectory(run, ".")
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("%w: cannot acquire the service lock", ErrUnauthorized)
	}
	grant.run, grant.tree, grant.state, grant.lock = run, tree, state, lock
	if err := grant.validateInputs(); err != nil {
		_ = grant.Close()
		return nil, err
	}
	return grant, nil
}

func (grant *Grant) validateInputs() error {
	snapshot, err := grant.Capture()
	if err != nil {
		return err
	}
	for path := range grant.sources {
		if snapshot[path].Mode&unix.S_IFMT != unix.S_IFREG {
			return ErrUnauthorized
		}
	}
	for _, path := range grant.projects {
		if grant.sources[path] || snapshot[path].Mode&unix.S_IFMT != unix.S_IFREG {
			return ErrUnauthorized
		}
	}
	return nil
}

// Close releases the service lock.
func (g *Grant) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lock == nil {
		return nil
	}
	err := g.lock.Close()
	g.lock = nil
	return err
}

// Check verifies the current binding without selecting a source.
func (g *Grant) Check() error {
	_, err := g.Capture()
	return err
}

// ReadSource reads the admitted source through its verified directory handle.
func (g *Grant) ReadSource(file string) ([]byte, error) {
	if file == "" {
		return nil, ErrUnauthorized
	}
	snapshot, err := g.capture(file)
	if err != nil {
		return nil, err
	}
	return snapshot[file].Data, nil
}

// Capture reads the entire private tree and verifies that its entries stayed bound.
func (g *Grant) Capture() (application.Snapshot, error) {
	return g.capture("")
}

func (g *Grant) capture(file string) (application.Snapshot, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.lock == nil && g.worktree == nil {
		return nil, ErrUnauthorized
	}
	binding, err := g.checkBinding()
	if err != nil {
		return nil, err
	}
	if file != "" && !g.sources[file] {
		switch file {
		case "Fixture.slnx", "LibraryOnly.slnx", "Library/Library.csproj", "Consumer/Consumer.csproj", "Consumer/Spare.cs":
			return nil, application.ErrUnsupported
		default:
			return nil, ErrUnauthorized
		}
	}
	snapshot, err := g.inspectTree(binding)
	if err != nil {
		return nil, err
	}
	if _, err := g.checkBinding(); err != nil {
		return nil, err
	}
	return snapshot, nil
}

type grantDirectories struct {
	run, tree, state unix.Stat_t
}

func (g *Grant) checkBinding() (grantDirectories, error) {
	var binding grantDirectories
	if w := g.worktree; w != nil {
		if err := w.checkIdentity(context.Background(), ""); err != nil {
			return binding, err
		}
		state, err := w.checkState()
		if err != nil {
			return binding, err
		}
		if !noACL(int(w.base.Fd())) || !noACL(int(w.state.Fd())) || !noACL(int(g.tree.Fd())) {
			return binding, ErrUnauthorized
		}
		var root unix.Stat_t
		if unix.Fstat(int(g.tree.Fd()), &root) != nil || root.Dev != state.Dev || root.Uid != state.Uid ||
			root.Mode&0700 != 0700 || root.Mode&unsafeModeBits != 0 || sameFile(root, state) {
			return binding, ErrUnauthorized
		}
		return grantDirectories{tree: root, state: state}, nil
	}
	run, err := privateDirectory(g.run)
	if err != nil {
		return binding, err
	}
	if err := verifyRunPath(g.run.Name(), run); err != nil {
		return binding, err
	}
	binding.run = run
	for _, child := range []struct {
		name   string
		handle *os.File
		stat   *unix.Stat_t
	}{{"tree", g.tree, &binding.tree}, {"state", g.state, &binding.state}} {
		actual, err := privateDirectory(child.handle)
		if err != nil {
			return binding, err
		}
		var entry unix.Stat_t
		if unix.Fstatat(int(g.run.Fd()), child.name, &entry, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			!sameMetadata(entry, actual) || actual.Dev != run.Dev || sameFile(actual, run) {
			return binding, fmt.Errorf("%w: grant directory moved or replaced", ErrUnauthorized)
		}
		*child.stat = actual
	}
	if sameFile(binding.tree, binding.state) {
		return binding, fmt.Errorf("%w: grant directories share an identity", ErrUnauthorized)
	}
	return binding, nil
}

func privateDirectory(file *os.File) (unix.Stat_t, error) {
	var stat unix.Stat_t
	if unix.Fstat(int(file.Fd()), &stat) != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR ||
		stat.Uid != uint32(os.Geteuid()) || stat.Mode&07777 != 0700 || stat.Ino == 0 || stat.Dev == 0 {
		return stat, fmt.Errorf("%w: expected an owner-only grant directory", ErrUnauthorized)
	}
	return stat, nil
}

func verifyRunPath(path string, expected unix.Stat_t) error {
	dir, err := os.Open("/")
	if err != nil {
		return ErrUnauthorized
	}
	defer func() { _ = dir.Close() }()
	for _, part := range strings.Split(path[1:], "/") {
		if err := rejectCheckout(dir); err != nil {
			return err
		}
		next, err := openDirectory(dir, part)
		if err != nil {
			return err
		}
		_ = dir.Close()
		dir = next
	}
	var actual unix.Stat_t
	if unix.Fstat(int(dir.Fd()), &actual) != nil || !sameMetadata(actual, expected) {
		return fmt.Errorf("%w: run directory moved or replaced", ErrUnauthorized)
	}
	return rejectCheckout(dir)
}

func openDirectory(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot open grant directory", ErrUnauthorized)
	}
	return os.NewFile(uintptr(fd), name), nil
}

func sameFile(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino
}

func sameMetadata(a, b unix.Stat_t) bool {
	// Observing the fixture can update access time.
	a.Atim, b.Atim = unix.Timespec{}, unix.Timespec{}
	return a == b
}

func rejectCheckout(dir *os.File) error {
	var stat unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), ".git", &stat, unix.AT_SYMLINK_NOFOLLOW); !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("%w: cannot establish checkout boundary", ErrUnauthorized)
	}
	return nil
}

type treeMember struct {
	parent *os.File
	name   string
	stat   unix.Stat_t
}

var fixtureLayout = map[string][]string{
	"":         {"Consumer", "Fixture.slnx", "Library", "LibraryOnly.slnx"},
	"Consumer": {"Consumer.csproj", "Other.cs", "Spare.cs", "Usage.cs"},
	"Library":  {"Library.csproj", "Measurements.cs"},
}

func (g *Grant) inspectTree(binding grantDirectories) (application.Snapshot, error) {
	root, err := openDirectory(g.tree, ".")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	snapshot := make(application.Snapshot, 10)
	members := make([]treeMember, 0, 10)
	seen := map[uint64]bool{binding.run.Ino: true, binding.tree.Ino: true, binding.state.Ino: true}
	record := func(parent *os.File, name, path string, stat unix.Stat_t, data []byte) error {
		if seen[stat.Ino] {
			return fmt.Errorf("%w: fixture entries share an identity", ErrUnauthorized)
		}
		seen[stat.Ino] = true
		entry := application.Entry{Dev: uint64(stat.Dev), Ino: stat.Ino, Mode: uint32(stat.Mode), Data: data}
		if stat.Mode&unix.S_IFMT == unix.S_IFREG {
			entry.Hash = sha256.Sum256(data)
		}
		snapshot[path] = entry
		members = append(members, treeMember{parent, name, stat})
		return nil
	}
	type directory struct {
		path   string
		handle *os.File
	}
	queue := []directory{{"", root}}
	for len(queue) > 0 {
		parent, dir := queue[0].path, queue[0].handle
		queue = queue[1:]
		if parent != "" || g.worktree == nil {
			if err := rejectCheckout(dir); err != nil {
				return nil, err
			}
		}
		names, err := dir.Readdirnames(-1)
		if err != nil {
			return nil, ErrUnauthorized
		}
		slices.Sort(names)
		if g.fixture && !slices.Equal(names, fixtureLayout[parent]) {
			return nil, application.ErrUnsupported
		}
		for _, name := range names {
			if g.worktree != nil && parent == "" && name == ".git" {
				continue
			}
			path := filepath.Join(parent, name)
			var stat unix.Stat_t
			if unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW) != nil {
				return nil, ErrUnauthorized
			}
			if g.worktree != nil && stat.Mode&unix.S_IFMT == unix.S_IFLNK {
				return nil, fmt.Errorf("%w: symbolic links are unsupported. Use a disposable checkout with regular files. For npm dependencies use --no-bin-links", ErrUnauthorized)
			}
			isDir := stat.Mode&unix.S_IFMT == unix.S_IFDIR
			if g.worktree != nil && isDir && language.ForEntry(g.scope).SkipDir(name) {
				continue
			}
			if g.fixture && isDir != (path == "Library" || path == "Consumer") {
				return nil, ErrUnauthorized
			}
			if isDir {
				child, err := openDirectory(dir, name)
				if err != nil {
					return nil, err
				}
				defer child.Close()
				var actual unix.Stat_t
				if g.worktree != nil && !noACL(int(child.Fd())) {
					return nil, ErrUnauthorized
				}
				if unix.Fstat(int(child.Fd()), &actual) != nil || !sameMetadata(stat, actual) ||
					stat.Uid != binding.tree.Uid || stat.Dev != binding.tree.Dev || stat.Ino == 0 ||
					stat.Mode&0700 != 0700 || stat.Mode&unsafeModeBits != 0 {
					return nil, fmt.Errorf("%w: unsafe project directory", ErrUnauthorized)
				}
				if err := record(dir, name, path, stat, nil); err != nil {
					return nil, err
				}
				queue = append(queue, directory{path, child})
				continue
			}
			stat, err := regularFile(dir, name, binding.tree)
			if err != nil {
				return nil, err
			}
			data, err := readFixtureFile(dir, name, stat)
			if err != nil {
				return nil, err
			}
			if err := record(dir, name, path, stat, data); err != nil {
				return nil, err
			}
		}
	}
	for _, member := range members {
		var current unix.Stat_t
		if unix.Fstatat(int(member.parent.Fd()), member.name, &current, unix.AT_SYMLINK_NOFOLLOW) != nil ||
			!sameMetadata(current, member.stat) {
			return nil, fmt.Errorf("%w: fixture entry changed during capture", ErrUnauthorized)
		}
	}
	var current unix.Stat_t
	if unix.Fstat(int(root.Fd()), &current) != nil || !sameMetadata(current, binding.tree) {
		return nil, fmt.Errorf("%w: fixture tree changed during capture", ErrUnauthorized)
	}
	return snapshot, nil
}

func regularFile(dir *os.File, name string, run unix.Stat_t) (unix.Stat_t, error) {
	var stat unix.Stat_t
	if unix.Fstatat(int(dir.Fd()), name, &stat, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Mode&unsafeModeBits != 0 || stat.Nlink != 1 ||
		stat.Uid != run.Uid || stat.Dev != run.Dev || stat.Ino == 0 || stat.Size < 0 {
		return stat, fmt.Errorf("%w: unsafe fixture file", ErrUnauthorized)
	}
	return stat, nil
}

func readFixtureFile(dir *os.File, name string, expected unix.Stat_t) ([]byte, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot open fixture file", ErrUnauthorized)
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var actual unix.Stat_t
	if unix.Fstat(fd, &actual) != nil || !sameMetadata(actual, expected) {
		return nil, fmt.Errorf("%w: fixture file changed", ErrUnauthorized)
	}
	data, err := io.ReadAll(io.LimitReader(file, expected.Size))
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read fixture file", ErrUnauthorized)
	}
	if int64(len(data)) != expected.Size || unix.Fstat(fd, &actual) != nil || !sameMetadata(actual, expected) {
		return nil, fmt.Errorf("%w: fixture file changed", ErrUnauthorized)
	}
	return data, nil
}
