//go:build darwin || linux

package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"golang.org/x/sys/unix"
)

var ErrWorktreeBusy = errors.New("cannot acquire exclusive worktree lock")

// Device and inode locate a slot. Creation time guards against inode reuse.
type objectID struct {
	Device, Inode  uint64
	Seconds, Nanos int64
}

func identify(file *os.File) (objectID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return objectID{}, err
	}
	sec, ns, err := birthTime(file)
	if err != nil || sec <= 0 || st.Dev == 0 || st.Ino == 0 {
		return objectID{}, ErrUnauthorized
	}
	return objectID{uint64(st.Dev), st.Ino, sec, ns}, nil
}

type worktreeBinding struct {
	Checkout, Marker, State objectID
}

type selection struct {
	Root, Solution   objectID
	Directory, Entry string
}

// Worktree holds exclusive admission on the physical checkout, even for a
// narrower session grant. It borrows the session until Close.
type Worktree struct {
	session           *Session
	lock, base, state *os.File
	parents           []*os.File
	key               string
	owner             worktreeBinding
	scope             selection
	blocked           bool
	resumed           bool
}

// Resumed reports whether startup found a self-contained Undo record or receipt.
func (w *Worktree) Resumed() bool { return w.resumed }

func (w *Worktree) Close() error {
	var err error
	for _, f := range append(w.parents, w.state, w.base, w.lock) {
		if f != nil {
			err = errors.Join(err, f.Close())
		}
	}
	return err
}

func (s *Session) Acquire(ctx context.Context) (*Worktree, error) {
	if err := s.checkBinding(""); err != nil {
		return nil, err
	}
	top := s.worktree
	if top == nil {
		top = s.root
	}
	lock, err := openDirectory(top, ".")
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, ErrWorktreeBusy
	}
	w := &Worktree{session: s, lock: lock}
	if err := w.attach(ctx); err != nil {
		if errors.Is(err, errRecovery) {
			w.blocked = true
			return w, nil
		}
		w.Close()
		return nil, err
	}
	return w, nil
}

// A shared lock on each ancestor conflicts with an exclusive worktree
// lock in either acquisition order. Sibling worktrees can still run together.
func (w *Worktree) lockParents() error {
	top := w.session.Root()
	if w.session.worktree != nil {
		top = w.session.worktree.Name()
	}
	path, err := filepath.EvalSymlinks(top)
	if err != nil || !stillBound(w.lock, path) || len(w.parents) != 0 {
		return ErrUnauthorized
	}
	for path != filepath.Dir(path) {
		path = filepath.Dir(path)
		parent, err := os.Open(path)
		if err != nil {
			return err
		}
		w.parents = append(w.parents, parent)
		if err := unix.Flock(int(parent.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
			return errors.New("cannot lock overlapping worktrees")
		}
	}
	return nil
}

func (w *Worktree) marker() (objectID, error) {
	if w.session.worktree == nil {
		return objectID{}, nil
	}
	fd, err := unix.Openat(int(w.lock.Fd()), ".git", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return objectID{}, err
	}
	f := os.NewFile(uintptr(fd), ".git")
	defer f.Close()
	return identify(f)
}

func (w *Worktree) attach(ctx context.Context) error {
	s := w.session
	if !supportedFilesystem(w.lock) || !supportedFilesystem(s.root) {
		return application.ErrUnsupported
	}
	var err error
	if w.owner.Checkout, err = identify(w.lock); err != nil {
		return err
	}
	if w.owner.Marker, err = w.marker(); err != nil {
		return err
	}
	if w.scope.Root, err = identify(s.root); err != nil {
		return err
	}
	if w.scope.Solution, err = identify(s.solution); err != nil {
		return err
	}
	w.scope.Entry = s.Solution()
	if s.worktree != nil {
		root, err := filepath.EvalSymlinks(s.Root())
		if err != nil {
			return err
		}
		w.scope.Directory, err = filepath.Rel(s.worktree.Name(), root)
		if err != nil || !filepath.IsLocal(w.scope.Directory) {
			return ErrUnauthorized
		}
	}
	w.key = fmt.Sprintf("%x-%x", w.owner.Checkout.Device, w.owner.Checkout.Inode)
	w.base, err = stateBase(w.lock)
	if err != nil {
		return err
	}
	// A registration and its private directory must be present together.
	// An interrupted enrollment remains blocked, even if the journal is absent.
	registered, err := existsAt(w.base, w.key+".owner")
	if err != nil {
		return errRecovery
	}
	present, err := existsAt(w.base, w.key)
	if err != nil || registered != present {
		return errRecovery
	}
	if !present {
		if err := s.Check(ctx, ""); err != nil {
			return err
		}
		if err := unix.Mkdirat(int(w.base.Fd()), w.key, 0700); err != nil {
			return err
		}
	}
	w.state, err = openDirectory(w.base, w.key)
	if err != nil {
		return errRecovery
	}
	if _, err := privateDirectory(w.state); err != nil {
		return errRecovery
	}
	if w.owner.State, err = identify(w.state); err != nil {
		return errRecovery
	}
	if !present {
		if err := writeRecord(w.base, w.key+".owner", journal{Worktree: &w.owner}); err != nil {
			return err
		}
		if err := w.base.Sync(); err != nil {
			return err
		}
		if err := writeRecord(w.state, journalName, journal{Worktree: &w.owner, Selection: &w.scope}); err != nil {
			return err
		}
		return w.state.Sync()
	}
	j, err := w.read()
	if err != nil {
		return errRecovery
	}
	if j.Pending != nil {
		if *j.Selection != w.scope {
			return errRecovery
		}
		w.resumed = true
		return nil
	}
	if *j.Selection != w.scope {
		// Different explicit selections may reuse an empty slot. A replaced
		// object at the same selection must never silently resume it.
		if j.Latest != nil || j.Selection.Directory == w.scope.Directory && j.Selection.Entry == w.scope.Entry {
			return errRecovery
		}
		if err := s.Check(ctx, ""); err != nil {
			return err
		}
		j.Selection = &w.scope
		j.Undone = nil
		return saveJournal(w.state, j)
	}
	w.resumed = j.Undone != nil || j.Latest != nil && len(j.Latest.InputPaths) > 0
	return nil
}

func existsAt(dir *os.File, name string) (bool, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	return err == nil, err
}

func (w *Worktree) checkState() (unix.Stat_t, error) {
	if _, err := privateDirectory(w.base); err != nil {
		return unix.Stat_t{}, errRecovery
	}
	st, err := privateDirectory(w.state)
	if err != nil || verifyRunPath(filepath.Join(w.base.Name(), w.key), st) != nil {
		return unix.Stat_t{}, errRecovery
	}
	return st, nil
}

func (w *Worktree) checkJournal() error {
	if _, err := w.checkState(); err != nil {
		return err
	}
	owner, err := readRecord(w.base, w.key+".owner")
	if err != nil || owner.Worktree == nil || *owner.Worktree != w.owner || owner.Selection != nil || !emptyHistory(owner) {
		return errRecovery
	}
	if found, err := existsAt(w.state, committing); err != nil || found {
		return errRecovery
	}
	return nil
}

func (w *Worktree) read() (journal, error) {
	if err := w.checkJournal(); err != nil {
		return journal{}, err
	}
	j, err := readRecord(w.state, journalName)
	if err != nil || j.Worktree == nil || *j.Worktree != w.owner || j.Selection == nil || j.Binding != (binding{}) {
		return journal{}, errRecovery
	}
	if j.Undone != nil && (j.Latest != nil || j.Undone.ID == "" || j.Undone.Files < 1) {
		return journal{}, errRecovery
	}
	if j.Selection.Root == (objectID{}) || j.Selection.Solution == (objectID{}) || !filepath.IsLocal(j.Selection.Entry) {
		return journal{}, errRecovery
	}
	return j, nil
}

func emptyHistory(j journal) bool {
	return j.Binding == (binding{}) && j.Latest == nil && j.Pending == nil && j.Undone == nil
}

func (w *Worktree) checkIdentity(ctx context.Context, source string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := w.session.checkBinding(source); err != nil {
		return err
	}
	if w.blocked {
		return application.ErrRecoveryRequired
	}
	for _, parent := range w.parents {
		if !stillBound(parent, parent.Name()) {
			return ErrUnauthorized
		}
	}
	if id, err := identify(w.lock); err != nil || id != w.owner.Checkout {
		return ErrUnauthorized
	}
	if marker, err := w.marker(); err != nil || marker != w.owner.Marker {
		return ErrUnauthorized
	}
	return nil
}

func (w *Worktree) Check(ctx context.Context, source string) error {
	if err := w.checkIdentity(ctx, source); err != nil {
		return err
	}
	j, err := w.read()
	if err != nil || j.Pending != nil || *j.Selection != w.scope {
		return application.ErrRecoveryRequired
	}
	return nil
}

// Create only beneath the user's existing home and outside any checkout.
func stateBase(top *os.File) (*os.File, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil, ErrUnauthorized
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	for dir := home; ; dir = filepath.Dir(dir) {
		if stillBound(top, dir) {
			return nil, ErrUnauthorized
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrUnauthorized
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	parent, err := os.Open(home)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	var st unix.Stat_t
	if unix.Fstat(int(parent.Fd()), &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 {
		return nil, ErrUnauthorized
	}
	// Keep the M10 worktree lock and history namespace across upgrades.
	const name = ".sifilis"
	if err := unix.Mkdirat(int(parent.Fd()), name, 0700); err == nil {
		if err := parent.Sync(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, unix.EEXIST) {
		return nil, err
	}
	fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	base := os.NewFile(uintptr(fd), filepath.Join(home, name))
	if _, err := privateDirectory(base); err != nil || !supportedFilesystem(base) || rejectCheckout(base) != nil || stillBound(top, base.Name()) {
		base.Close()
		return nil, ErrUnauthorized
	}
	return base, nil
}
