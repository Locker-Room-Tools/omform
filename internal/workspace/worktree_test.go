//go:build darwin || linux

package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func testCheckout(t *testing.T, root string) {
	t.Helper()
	must(t, os.Mkdir(root, 0700))
	for _, name := range []string{"App.slnx", "Other.slnx", "File.cs"} {
		must(t, os.WriteFile(filepath.Join(root, name), []byte(name), 0600))
	}
}

func attachTestTree(t *testing.T, root, entry string) *Worktree {
	t.Helper()
	s, err := OpenSession(t.Context(), root, entry)
	must(t, err)
	t.Cleanup(func() { must(t, s.Close()) })
	w, err := s.Acquire(t.Context())
	must(t, err)
	t.Cleanup(func() { must(t, w.Close()) })
	return w
}

func TestWorktreeRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	parent := t.TempDir()
	root, alias := filepath.Join(parent, "work"), filepath.Join(parent, "alias")
	testCheckout(t, root)
	must(t, os.Symlink(root, alias))
	var owner worktreeBinding
	var scope selection
	t.Run("initial", func(t *testing.T) {
		w := attachTestTree(t, root, "App.slnx")
		must(t, w.Check(t.Context(), "File.cs"))
		owner, scope = w.owner, w.scope
	})
	t.Run("alias", func(t *testing.T) {
		w := attachTestTree(t, alias, "App.slnx")
		must(t, w.Check(t.Context(), "File.cs"))
		if w.owner != owner || w.scope != scope {
			t.Fatal("alias changed the binding")
		}
		must(t, os.Rename(root, root+".old"))
		testCheckout(t, root)
		if !errors.Is(w.Check(t.Context(), ""), ErrUnauthorized) {
			t.Fatal("accepted a replacement under a live handle")
		}
	})
	t.Run("replacement", func(t *testing.T) {
		w := attachTestTree(t, root, "App.slnx")
		must(t, w.Check(t.Context(), ""))
		if w.owner.Checkout == owner.Checkout || w.owner.State == owner.State {
			t.Fatal("replacement inherited history")
		}
	})
	t.Run("original moved", func(t *testing.T) {
		w := attachTestTree(t, root+".old", "App.slnx")
		must(t, w.Check(t.Context(), ""))
		if w.owner != owner || w.scope != scope {
			t.Fatal("moving the checkout split the journal")
		}
	})
}

func TestWorktreeHistoryBlocksBothTools(t *testing.T) {
	for _, name := range []string{"missing journal", "corrupt", "pending", "finalizing", "missing registration", "lost directory", "replaced state", "linked state", "journal link", "journal permissions", "different birth", "replaced solution"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			parent := t.TempDir()
			root, alias := filepath.Join(parent, "work"), filepath.Join(parent, "alias")
			testCheckout(t, root)
			must(t, os.Symlink(root, alias))
			t.Run("interrupt", func(t *testing.T) {
				w := attachTestTree(t, root, "App.slnx")
				must(t, w.Check(t.Context(), ""))
				state := filepath.Join(w.base.Name(), w.key)
				record := filepath.Join(state, journalName)
				j, err := w.read()
				must(t, err)
				switch name {
				case "missing journal":
					must(t, os.Remove(record))
				case "corrupt":
					must(t, os.WriteFile(record, []byte("truncated"), 0600))
				case "pending":
					j.Pending = &operation{ID: "test", Kind: "rename", Scope: "App.slnx", Intent: true}
					must(t, saveJournal(w.state, j))
				case "finalizing":
					must(t, writeRecord(w.state, committing, j))
				case "missing registration":
					must(t, os.Remove(state+".owner"))
				case "lost directory":
					must(t, os.Rename(state, state+".old"))
				case "replaced state":
					must(t, os.Rename(state, state+".old"))
					must(t, os.Mkdir(state, 0700))
					must(t, os.Rename(filepath.Join(state+".old", journalName), record))
				case "linked state":
					must(t, os.Rename(state, state+".old"))
					must(t, os.Symlink(state+".old", state))
				case "journal link":
					must(t, os.Rename(record, record+".old"))
					must(t, os.Symlink(record+".old", record))
				case "journal permissions":
					must(t, os.Chmod(record, 0644))
				case "different birth":
					j.Worktree.Checkout.Nanos++
					must(t, saveJournal(w.state, j))
				case "replaced solution":
					path := filepath.Join(root, "App.slnx")
					must(t, os.Rename(path, path+".old"))
					must(t, os.WriteFile(path, []byte("App.slnx"), 0600))
				}
				if w.Check(t.Context(), "") == nil {
					t.Fatal("live host ignored identity or journal loss")
				}
			})
			w := attachTestTree(t, alias, "App.slnx")
			ops := application.ReadOnlySession{Binding: w}
			if got := ops.Rename(t.Context(), application.Rename{File: "File.cs"}); got.Reason != "recovery_required" {
				t.Fatal(got)
			}
			if got := ops.Undo(t.Context(), "id"); got.Reason != "recovery_required" {
				t.Fatal(got)
			}
			other := filepath.Join(parent, "other")
			testCheckout(t, other)
			must(t, attachTestTree(t, other, "App.slnx").Check(t.Context(), "File.cs"))
		})
	}
}

func TestWorktreeStateLocation(t *testing.T) {
	for _, name := range []string{"inside checkout", "same as checkout", "symlink", "shared permissions"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			root := filepath.Join(t.TempDir(), "tree")
			testCheckout(t, root)
			switch name {
			case "inside checkout":
				home = root
			case "same as checkout":
				root = filepath.Join(home, ".sifilis")
				testCheckout(t, root)
			case "symlink":
				must(t, os.Symlink(t.TempDir(), filepath.Join(home, ".sifilis")))
			case "shared permissions":
				must(t, os.Mkdir(filepath.Join(home, ".sifilis"), 0700))
				must(t, os.Chmod(filepath.Join(home, ".sifilis"), 0755))
			}
			t.Setenv("HOME", home)
			s, err := OpenSession(t.Context(), root, "App.slnx")
			must(t, err)
			defer s.Close()
			if w, err := s.Acquire(t.Context()); err == nil {
				w.Close()
				t.Fatal("accepted unsafe state")
			}
			if _, err := os.Lstat(filepath.Join(root, ".sifilis")); !os.IsNotExist(err) {
				t.Fatal("wrote inside checkout")
			}
		})
	}
}

func TestUnverifiedWorktreeWrites(t *testing.T) {
	if worktreeWrites {
		t.Skip("covered by the native writer tests")
	}
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "tree")
	testCheckout(t, root)
	w := attachTestTree(t, root, "App.slnx")
	if _, err := w.BindWriter(t.Context()); !errors.Is(err, application.ErrUnsupported) {
		t.Fatal(err)
	}
}
