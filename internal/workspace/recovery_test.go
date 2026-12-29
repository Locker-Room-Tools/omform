//go:build darwin && arm64 && cgo

package workspace

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

// Fail the next intent before replacing the second file. No external edits.
func interruptNext(w *Writer) {
	w.persist = func(j journal) error {
		if p := j.Pending; p != nil && p.Intent && p.Completed == 1 {
			w.persist = w.save
			return errors.New("injected intent failure")
		}
		return w.save(j)
	}
}

func resumeIncident(t *testing.T, root string) (*Writer, *application.Host) {
	t.Helper()
	tree := attachTestTree(t, root, "Fixture.slnx")
	w, err := tree.BindRecovery(t.Context())
	must(t, err)
	return w, &application.Host{Workspace: w, Engine: &fakeEngine{}}
}

func TestRecoverWorktree(t *testing.T) {
	for _, kind := range []string{"rename", "undo"} {
		t.Run(kind, func(t *testing.T) {
			root := writableTree(t)
			original := treeBytesAt(t, root)
			var before map[string]string
			var id, renameID string
			var untouched os.FileInfo
			t.Run("interrupt", func(t *testing.T) {
				w, h := openWriter(t, root)
				if kind == "undo" {
					renameID = h.Rename(t.Context(), target).OperationID
				}
				before = treeBytes(t, w)
				interruptNext(w)
				var out application.Outcome
				if kind == "undo" {
					out = h.Undo(t.Context(), renameID)
				} else {
					out = h.Rename(t.Context(), target)
				}
				id = out.RecoveryID
				if out.Status != "partial" || out.OperationID != "" || id == "" || len(out.Written) != 1 || out.Written[0] != caller {
					t.Fatal(out)
				}
				var err error
				untouched, err = os.Stat(filepath.Join(root, sourcePath))
				must(t, err)
			})
			w, h := resumeIncident(t, root)
			if got := h.Undo(t.Context(), "x"); got.Reason != "recovery_required" || got.RecoveryID != id {
				t.Fatal(got)
			}
			pending := treeBytes(t, w)
			if got := h.Recover(t.Context(), "foreign"); got.Reason != "invalid_recovery_id" || !maps.Equal(treeBytes(t, w), pending) {
				t.Fatal(got)
			}
			out := h.Recover(t.Context(), id)
			if out.Reason != "" || out.RecoveryID != id || out.OperationID != "" || out.Files != 1 || !maps.Equal(treeBytes(t, w), before) {
				t.Fatal(out)
			}
			current, err := os.Stat(filepath.Join(root, sourcePath))
			must(t, err)
			if !os.SameFile(untouched, current) {
				t.Fatal("rewrote unconfirmed destination")
			}
			if got := h.Recover(t.Context(), id); got.Reason != "invalid_recovery_id" {
				t.Fatal(got)
			}
			must(t, w.Ready())
			if kind == "undo" {
				if got := h.Undo(t.Context(), renameID); got.OperationID != renameID || !maps.Equal(original, treeBytes(t, w)) {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestRecoveryRefusals(t *testing.T) {
	for _, name := range []string{"edit", "untouched", "same bytes", "parent", "permission", "project", "intent", "recovery intent", "corrupt", "missing payload", "damaged payload", "legacy", "publication"} {
		t.Run(name, func(t *testing.T) {
			root := writableTree(t)
			w, h := openWriter(t, root)
			interruptNext(w)
			id := h.Rename(t.Context(), target).RecoveryID
			if id == "" {
				t.Fatal("missing incident")
			}
			path := filepath.Join(root, caller)
			j, err := w.load()
			must(t, err)
			switch name {
			case "edit":
				must(t, os.WriteFile(path, []byte("external save"), 0600))
			case "untouched":
				must(t, os.WriteFile(filepath.Join(root, sourcePath), []byte("external save"), 0600))
			case "same bytes":
				b, err := os.ReadFile(path)
				must(t, err)
				must(t, os.WriteFile(root+".new", b, 0640))
				must(t, os.Rename(root+".new", path))
			case "parent":
				dir := filepath.Dir(path)
				must(t, os.Rename(dir, dir+".old"))
				must(t, os.Mkdir(dir, 0700))
				must(t, os.Rename(filepath.Join(dir+".old", "Usage.cs"), path))
			case "permission":
				must(t, os.Chmod(path, 0400))
			case "project":
				must(t, os.WriteFile(filepath.Join(root, "Library/Library.csproj"), []byte("changed"), 0600))
			case "intent":
				j.Pending.Intent = true
				must(t, w.save(j))
			case "recovery intent":
				j.Pending.Recovery.Intent = true
				must(t, w.save(j))
			case "legacy":
				j.Pending.Recovery = nil
				must(t, w.save(j))
			case "missing payload":
				must(t, os.Remove(payloadPath(w)))
			case "damaged payload":
				must(t, os.WriteFile(payloadPath(w), []byte("{}"), 0600))
			case "corrupt":
				must(t, os.WriteFile(filepath.Join(w.worktree.base.Name(), w.worktree.key, journalName), []byte("bad record"), 0600))
			case "publication":
				w.persist = func(j journal) error {
					must(t, w.save(j))
					if j.Pending == nil {
						return errors.New("failed before clearing marker")
					}
					return nil
				}
				if got := h.Recover(t.Context(), id); got.Status != "unknown" || got.RecoveryID != "" {
					t.Fatal(got)
				}
			}
			before := treeBytes(t, w)
			if got := h.Recover(t.Context(), id); got.Reason == "" || got.RecoveryID != "" {
				t.Fatal(got)
			}
			for _, got := range []application.Outcome{h.Undo(t.Context(), "x"), h.Rename(t.Context(), target)} {
				if got.Reason != "recovery_required" || got.RecoveryID != "" {
					t.Fatal(got)
				}
			}
			if !maps.Equal(before, treeBytes(t, w)) {
				t.Fatal("changed files during refusal")
			}
		})
	}
}

func TestRecoveryCrash(t *testing.T) {
	if root := os.Getenv("OMFORM_TEST_RECOVERY_TREE"); root != "" {
		w, h := resumeIncident(t, root)
		w.persist = func(j journal) error {
			must(t, w.save(j))
			if p := j.Pending; p != nil && p.Recovery.Restored == 1 {
				os.Exit(86)
			}
			return nil
		}
		t.Fatal(h.Recover(t.Context(), w.RecoveryID(t.Context())))
	}
	root := writableTree(t)
	before := treeBytesAt(t, root)
	var id string
	t.Run("interrupt after both replacements", func(t *testing.T) {
		w, h := openWriter(t, root)
		w.persist = func(j journal) error {
			must(t, w.save(j))
			if p := j.Pending; p != nil && p.Completed == 2 {
				return errors.New("lost acknowledgement")
			}
			return nil
		}
		if out := h.Rename(t.Context(), target); out.Status != "unknown" {
			t.Fatal(out)
		}
		id = w.RecoveryID(t.Context())
		if id == "" {
			t.Fatal("missing durable progress")
		}
	})
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRecoveryCrash$")
	cmd.Env = append(os.Environ(), "OMFORM_TEST_RECOVERY_TREE="+root)
	if out, err := cmd.CombinedOutput(); err == nil || cmd.ProcessState.ExitCode() != 86 {
		t.Fatalf("expected abrupt exit: %v %s", err, out)
	}
	afterCrash := treeBytesAt(t, root)
	first, err := os.Stat(filepath.Join(root, caller))
	must(t, err)
	if afterCrash[caller] != before[caller] || afterCrash[sourcePath] == before[sourcePath] {
		t.Fatal("wrong interrupted recovery bytes")
	}
	w, h := resumeIncident(t, root)
	if got := h.Rename(t.Context(), target); got.Reason != "recovery_required" || got.RecoveryID != id || !maps.Equal(afterCrash, treeBytes(t, w)) {
		t.Fatal(got)
	}
	if got := h.Recover(t.Context(), id); got.RecoveryID != id || got.Files != 2 || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal(got)
	}
	final, err := os.Stat(filepath.Join(root, caller))
	must(t, err)
	if !os.SameFile(first, final) {
		t.Fatal("already restored file was replaced twice")
	}
}
