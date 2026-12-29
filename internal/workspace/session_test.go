package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestSessionWorktrees(t *testing.T) {
	base := t.TempDir()
	repo, linked := filepath.Join(base, "repo"), filepath.Join(base, "other")
	root := filepath.Join(repo, "src")
	must(t, os.MkdirAll(root, 0700))
	for _, path := range []string{"App.slnx", "src/App.slnx", "src/Second.sln", "src/File.cs", "Outside.cs"} {
		must(t, os.WriteFile(filepath.Join(repo, path), []byte(path), 0600))
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"HOME=" + base, "GIT_CONFIG_NOSYSTEM=1", "PATH=" + os.Getenv("PATH")}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "base")
	git("worktree", "add", "-q", "--detach", linked, "HEAD")
	t.Setenv("GIT_DIR", filepath.Join(base, "wrong"))
	t.Setenv("GIT_WORK_TREE", linked)
	open := func(root string) *Session {
		t.Helper()
		s, err := OpenSession(t.Context(), root, "App.slnx")
		must(t, err)
		t.Cleanup(func() { must(t, s.Close()) })
		must(t, s.Check(t.Context(), "File.cs"))
		return s
	}
	first, second := open(root), open(filepath.Join(linked, "src"))
	t.Setenv("HOME", t.TempDir())
	for _, session := range []*Session{first, second} {
		w, err := session.Acquire(t.Context())
		must(t, err)
		t.Cleanup(func() { must(t, w.Close()) })
		must(t, w.Check(t.Context(), "File.cs"))
	}
	wide, err := OpenSession(t.Context(), repo, "App.slnx")
	must(t, err)
	defer wide.Close()
	if w, err := wide.Acquire(t.Context()); err == nil {
		w.Close()
		t.Fatal("nested grants took separate locks on one checkout")
	}
	if !stillBound(first.worktree, repo) || !stillBound(second.worktree, linked) || stillBound(first.worktree, linked) {
		t.Fatal("shared Git history must not merge physical worktrees")
	}
	if first.Check(t.Context(), "../Outside.cs") == nil {
		t.Fatal("checkout root widened the grant")
	}
	must(t, os.Remove(filepath.Join(root, "Second.sln")))
	must(t, first.Check(t.Context(), "File.cs"))
	must(t, os.Rename(filepath.Join(root, "App.slnx"), filepath.Join(root, "original.slnx")))
	must(t, os.WriteFile(filepath.Join(root, "App.slnx"), []byte("src/App.slnx"), 0600))
	if first.Check(t.Context(), "") == nil {
		t.Fatal("accepted a replacement solution with identical bytes")
	}
	must(t, second.Check(t.Context(), "File.cs"))
	must(t, os.WriteFile(filepath.Join(linked, "src", ".git"), []byte("invalid"), 0600))
	if second.Check(t.Context(), "") == nil {
		t.Fatal("broken nested Git boundary fell back to an independent directory")
	}
	for _, tree := range []string{repo, linked} {
		for _, path := range []string{"App.slnx", "src/App.slnx", "src/File.cs", "Outside.cs"} {
			data, err := os.ReadFile(filepath.Join(tree, path))
			must(t, err)
			if string(data) != path {
				t.Fatal("unexpected input changes", path)
			}
		}
	}
}

func TestSessionBoundaries(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "app")
	must(t, os.MkdirAll(filepath.Join(root, "nested"), 0700))
	must(t, os.MkdirAll(filepath.Join(root, "child", ".git"), 0700))
	for _, name := range []string{"App.sln", "app/nested/App.sln", "app/child/App.sln", "app/App.csproj"} {
		must(t, os.WriteFile(filepath.Join(parent, name), []byte(name), 0600))
	}
	must(t, os.Symlink(parent, filepath.Join(root, "alias")))
	must(t, os.Symlink("nested/App.sln", filepath.Join(root, "link.sln")))
	must(t, os.Link(filepath.Join(parent, "App.sln"), filepath.Join(root, "hard.sln")))
	for _, path := range []string{"", "../App.sln", filepath.Join(parent, "App.sln"), "nested/../App.sln",
		"nested//App.sln", "child/App.sln", "alias/App.sln", "link.sln", "hard.sln", "absent.sln", "App.csproj"} {
		if s, err := OpenSession(t.Context(), root, path); err == nil {
			s.Close()
			t.Errorf("accepted %q", path)
		}
	}
	s, err := OpenSession(t.Context(), root, "nested/App.sln")
	must(t, err)
	defer s.Close()
	must(t, s.Check(t.Context(), ""))
	for _, path := range []string{"child/App.sln", "link.sln", "alias/App.sln", "hard.sln", ".git/config", "../App.sln"} {
		if s.Check(t.Context(), path) == nil {
			t.Errorf("allowed %q", path)
		}
	}
	must(t, os.Mkdir(filepath.Join(root, "nested", ".git"), 0700))
	if s.Check(t.Context(), "") == nil {
		t.Fatal("accepted a solution inside a new nested checkout")
	}
}
