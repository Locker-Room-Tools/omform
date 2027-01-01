//go:build darwin || linux

package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"golang.org/x/sys/unix"
)

// Only root grants file access. Outside Git it also identifies the workspace.
type Session struct {
	root, worktree, solution *os.File
}

// OpenSession takes a solution explicitly trusted by the launcher.
func OpenSession(ctx context.Context, root, solution string) (*Session, error) {
	s, err := OpenWorktreeSession(root, solution)
	if err != nil {
		return nil, err
	}
	if err := s.verifyGit(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// OpenWorktreeSession binds physical objects only. Acquire verifies Git before
// enrollment and can resume a registered worktree without invoking Git.
func OpenWorktreeSession(root, solution string) (*Session, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, errors.New("expected a clean absolute workspace root")
	}
	if language.ForEntry(solution) == language.Unknown {
		return nil, errors.New("expected a relative .sln or .slnx path or root tsconfig.json or go.mod")
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("cannot open workspace root")
	}
	dir := os.NewFile(uintptr(fd), root)
	s := &Session{root: dir}
	s.solution, err = openInput(dir, solution)
	if err != nil {
		dir.Close()
		return nil, errors.New("cannot bind the selected solution inside the workspace root")
	}
	top, err := worktreeRoot(root)
	if err == nil && top != "" {
		s.worktree, err = os.Open(top)
	}
	if err != nil || !stillBound(dir, root) {
		s.Close()
		return nil, errors.New("cannot establish worktree identity")
	}
	return s, nil
}

func (s *Session) Close() error {
	var err error
	if s.worktree != nil {
		err = s.worktree.Close()
	}
	return errors.Join(err, s.solution.Close(), s.root.Close())
}

func stillBound(handle *os.File, name string) bool {
	if handle == nil {
		return name == ""
	}
	original, err := handle.Stat()
	if err != nil {
		return false
	}
	current, err := os.Stat(name)
	return err == nil && os.SameFile(original, current)
}

func (s *Session) Root() string     { return s.root.Name() }
func (s *Session) Solution() string { return s.solution.Name() }

func (s *Session) OpenInput(path string) (*os.File, error) {
	return openInput(s.root, path)
}

// Check revalidates the live selection before dispatch. Undo has no source path.
func (s *Session) Check(ctx context.Context, source string) error {
	if err := s.checkBinding(source); err != nil {
		return err
	}
	return s.verifyGit(ctx)
}

func (s *Session) verifyGit(ctx context.Context) error {
	if s.worktree == nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
	cmd.Dir = s.Root()
	cmd.Env = []string{"GIT_OPTIONAL_LOCKS=0"}
	out, err := cmd.Output()
	if err != nil || strings.TrimSuffix(string(out), "\n") != s.worktree.Name() {
		return ErrUnauthorized
	}
	return nil
}

func (s *Session) checkBinding(source string) error {
	if !stillBound(s.root, s.root.Name()) {
		return ErrUnauthorized
	}
	top, err := worktreeRoot(s.root.Name())
	if err != nil || !stillBound(s.worktree, top) {
		return ErrUnauthorized
	}
	current, err := openInput(s.root, s.solution.Name())
	if err != nil {
		return err
	}
	defer current.Close()
	original, err := s.solution.Stat()
	if err != nil {
		return ErrUnauthorized
	}
	selected, err := current.Stat()
	if err != nil || !os.SameFile(original, selected) {
		return ErrUnauthorized
	}
	if source != "" {
		f, err := openInput(s.root, source)
		if err != nil {
			return err
		}
		return f.Close()
	}
	return nil
}

// Walk beneath the grant without following links or crossing nested checkouts.
func openParent(root *os.File, path string) (*os.File, string, error) {
	if !fs.ValidPath(path) || path == "." || strings.ContainsAny(path, "\\\x00") {
		return nil, "", ErrUnauthorized
	}
	parts := strings.Split(path, "/")
	dir, err := openDirectory(root, ".")
	if err != nil {
		return nil, "", err
	}
	for i, part := range parts {
		if strings.EqualFold(part, ".git") {
			dir.Close()
			return nil, "", ErrUnauthorized
		}
		if i == len(parts)-1 {
			break
		}
		next, err := openDirectory(dir, part)
		dir.Close()
		if err != nil {
			return nil, "", err
		}
		dir = next
		if err := rejectCheckout(dir); err != nil {
			dir.Close()
			return nil, "", err
		}
	}
	return dir, parts[len(parts)-1], nil
}

func openInput(root *os.File, path string) (*os.File, error) {
	dir, name, err := openParent(root, path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var before, after unix.Stat_t
	fd := int(dir.Fd())
	if unix.Fstatat(fd, name, &before, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		before.Mode&unix.S_IFMT != unix.S_IFREG || before.Nlink != 1 {
		return nil, ErrUnauthorized
	}
	input, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, ErrUnauthorized
	}
	if unix.Fstat(input, &after) != nil || !sameFile(before, after) || after.Nlink != 1 {
		unix.Close(input)
		return nil, ErrUnauthorized
	}
	return os.NewFile(uintptr(input), path), nil
}

// Only an explicit directory with no enclosing Git marker stands alone.
// A broken checkout must not silently become an independent workspace.
func worktreeRoot(root string) (string, error) {
	physical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	for dir := physical; ; dir = filepath.Dir(dir) {
		if strings.EqualFold(filepath.Base(dir), ".git") {
			return "", ErrUnauthorized
		}
		marker, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			if !marker.IsDir() && !marker.Mode().IsRegular() {
				return "", ErrUnauthorized
			}
			return dir, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if filepath.Dir(dir) == dir {
			return "", nil
		}
	}
}
