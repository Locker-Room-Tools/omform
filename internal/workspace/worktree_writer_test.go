//go:build darwin && arm64 && cgo

package workspace

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"golang.org/x/sys/unix"
)

func writableTree(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "tree")
	must(t, CopyFixture(root, os.DirFS("../../research/probes/roslyn/fixture")))
	must(t, os.Chmod(root, 0755))
	must(t, os.Chmod(filepath.Join(root, caller), 0640))
	return root
}

func openWriter(t *testing.T, root string) (*Writer, *application.Host) {
	t.Helper()
	tree := attachTestTree(t, root, "Fixture.slnx")
	writer, err := tree.BindWriter(t.Context())
	must(t, err)
	must(t, writer.AuthorizeRename([]string{"Library/Library.csproj", "Consumer/Consumer.csproj"}, []string{caller, sourcePath, "Consumer/Other.cs"}))
	return writer, &application.Host{Workspace: writer, Engine: &fakeEngine{}}
}

func TestWorktreeWriter(t *testing.T) {
	root := writableTree(t)
	var id string
	t.Run("rename", func(t *testing.T) {
		w, h := openWriter(t, root)
		before := treeBytes(t, w)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w.persist = func(j journal) error {
			if j.Pending != nil && j.Pending.Completed == 1 {
				cancel()
			}
			return w.save(j)
		}
		got := h.Rename(ctx, target)
		if got.OperationID == "" || got.Files != 2 || got.Edits != 2 {
			t.Fatal(got)
		}
		id = got.OperationID
		for _, p := range []string{caller, sourcePath} {
			before[p] = strings.Replace(before[p], "Measure(", "Compute(", 1)
		}
		if !maps.Equal(treeBytes(t, w), before) {
			t.Fatal("unexpected result bytes")
		}
		st, err := os.Stat(filepath.Join(root, caller))
		must(t, err)
		if st.Mode().Perm() != 0640 {
			t.Fatal(st.Mode())
		}
	})
	t.Run("restart", func(t *testing.T) {
		tree := attachTestTree(t, root, "Fixture.slnx")
		w, err := tree.BindWriter(t.Context())
		must(t, err)
		h := &application.Host{Workspace: w}
		got, err := w.Latest()
		must(t, err)
		if got.OperationID != id || h.Undo(t.Context(), id).OperationID != id {
			t.Fatal(got)
		}
	})
}

func TestWorktreeRefusesUnsafeFiles(t *testing.T) {
	for _, name := range []string{"mode", "acl", "xattr", "cancel", "membership", "caller", "directory", "replacement"} {
		t.Run(name, func(t *testing.T) {
			root := writableTree(t)
			path := filepath.Join(root, sourcePath)
			want := "stale"
			switch name {
			case "mode":
				must(t, os.Chmod(path, 0400))
				want = "unauthorized"
			case "acl":
				must(t, exec.CommandContext(t.Context(), "/bin/chmod", "+a", "everyone deny write", path).Run())
				want = "unsupported"
			case "xattr":
				must(t, unix.Setxattr(path, "test.sifilis", []byte("tag"), 0))
				want = "unsupported"
			case "cancel":
				want = "cancelled"
			}
			w, h := openWriter(t, root)
			expected := treeBytes(t, w)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			w.persist = func(j journal) error {
				if p := j.Pending; p != nil && p.Intent && p.Completed == 0 {
					switch name {
					case "cancel":
						cancel()
					case "membership":
						must(t, os.WriteFile(filepath.Join(root, "Library/Added.cs"), []byte("class Added {}"), 0600))
					case "caller":
						must(t, os.WriteFile(filepath.Join(root, caller), []byte("// editor"), 0600))
					case "directory":
						must(t, os.Chmod(filepath.Join(root, "Library"), 0500))
						t.Cleanup(func() { must(t, os.Chmod(filepath.Join(root, "Library"), 0700)) })
					case "replacement":
						must(t, os.WriteFile(root+".new", []byte(expected[sourcePath]), 0600))
						must(t, os.Rename(root+".new", path))
					}
					expected = treeBytes(t, w)
				}
				return w.save(j)
			}
			got := h.Rename(ctx, target)
			if got.Reason != want || got.OperationID != "" || !maps.Equal(expected, treeBytes(t, w)) {
				t.Fatal(got)
			}
			j, err := w.load()
			must(t, err)
			if j.Pending != nil || j.Latest != nil {
				t.Fatal("unexpected history")
			}
		})
	}
}

func TestWorktreeUnfinished(t *testing.T) {
	if root := os.Getenv("OMFORM_TEST_RESTART"); root != "" {
		tree := attachTestTree(t, root, "Fixture.slnx")
		record, completed := journalName, 1
		if os.Getenv("OMFORM_TEST_OUTCOME") == "unknown" {
			record, completed = committing, 2
		}
		j, err := readRecord(tree.state, record)
		must(t, err)
		if j.Pending == nil || j.Pending.Intent || j.Pending.Completed != completed || len(j.Pending.Files) != 2 {
			t.Fatal("missing durable progress")
		}
		undo := os.Getenv("OMFORM_TEST_OUTCOME") == "undo"
		if undo && (j.Latest == nil || j.Pending.Kind != "undo" || j.Pending.TargetID != j.Latest.ID || j.Pending.ID == j.Latest.ID || len(j.Latest.Files) != 2) {
			t.Fatal("lost original rename or pending undo")
		}
		for i, f := range j.Pending.Files {
			original, err := os.ReadFile(filepath.Join("../../research/probes/roslyn/fixture", f.Path))
			must(t, err)
			if undo {
				last := j.Latest.Files[i]
				if string(last.Original) != string(original) || last.Path != f.Path || last.After != f.Before || last.Before != f.After {
					t.Fatal("incorrect undo evidence")
				}
				original = []byte(strings.Replace(string(original), "Measure(", "Compute(", 1))
			}
			if string(f.Original) != string(original) {
				t.Fatal("lost original bytes")
			}
		}
		ops := application.ReadOnlySession{Binding: tree}
		if ops.Rename(t.Context(), target).Reason != "recovery_required" || ops.Undo(t.Context(), "x").Reason != "recovery_required" {
			t.Fatal("restart admitted a blocked operation")
		}
		if _, err := tree.BindWriter(t.Context()); !errors.Is(err, application.ErrRecoveryRequired) {
			t.Fatal(err)
		}
		return
	}
	for _, scenario := range []string{"partial", "unknown", "undo"} {
		t.Run(scenario, func(t *testing.T) {
			status := scenario
			if scenario == "undo" {
				status = "partial"
			}
			root := writableTree(t)
			var after map[string]string
			t.Run("interrupt", func(t *testing.T) {
				w, h := openWriter(t, root)
				var id string
				if scenario == "undo" {
					id = h.Rename(t.Context(), target).OperationID
					if id == "" {
						t.Fatal("missing initial rename")
					}
				}
				w.persist = func(j journal) error {
					if status == "partial" && j.Pending != nil && j.Pending.Completed == 1 && !j.Pending.Intent {
						must(t, os.WriteFile(filepath.Join(root, sourcePath), []byte("// external save"), 0600))
					}
					if status == "unknown" && j.Pending == nil {
						must(t, w.save(j))
						return errors.New("interrupted publication")
					}
					return w.save(j)
				}
				var got application.Outcome
				if scenario == "undo" {
					got = h.Undo(t.Context(), id)
				} else {
					got = h.Rename(t.Context(), target)
				}
				if got.Status != status || got.OperationID != "" {
					t.Fatal(got)
				}
				after = treeBytes(t, w)
				if status == "partial" && (len(got.Written) != 1 || got.Written[0] != caller || after[sourcePath] != "// external save") {
					t.Fatal(got)
				}
				if scenario == "undo" && !strings.Contains(after[caller], "Measurements.Measure(") {
					t.Fatal("first file not restored")
				}
				if h.Rename(t.Context(), target).Reason != "recovery_required" || h.Undo(t.Context(), "x").Reason != "recovery_required" {
					t.Fatal("not blocked")
				}
			})
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorktreeUnfinished$")
			cmd.Env = append(os.Environ(), "OMFORM_TEST_RESTART="+root, "OMFORM_TEST_OUTCOME="+scenario)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("restart: %v %s", err, out)
			}
			if !maps.Equal(after, treeBytesAt(t, root)) {
				t.Fatal("restart changed files")
			}
		})
	}
}

// Commit checks cancellation once, between its last check and the first renameat.
type saveAtTransition struct {
	context.Context
	save func()
}

func (c saveAtTransition) Err() error {
	c.save()
	return c.Context.Err()
}

func TestWorktreeLastGap(t *testing.T) {
	root := writableTree(t)
	w, _ := openWriter(t, root)
	before, err := w.Capture()
	must(t, err)
	changes, _, _ := new(fakeEngine).Rename(t.Context(), before, target)
	saves := 0
	ctx := saveAtTransition{t.Context(), func() {
		saves++
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `printf 'external save' > "$1"`, "editor", filepath.Join(root, caller))
		must(t, cmd.Run())
		if treeBytes(t, w)[caller] != "external save" {
			t.Fatal("independent save not observed")
		}
	}}
	got := w.Commit(ctx, before, changes)
	if saves != 1 || got.OperationID == "" || treeBytes(t, w)[caller] != string(changes[0].Data) {
		t.Fatalf("saves %d, outcome %+v", saves, got)
	}
	t.Log("APFS: the independent save after the last check was overwritten without detection")
}

func TestWorktreeOverlap(t *testing.T) {
	for _, order := range []string{"parent first", "child first"} {
		t.Run(order, func(t *testing.T) {
			parent := writableTree(t)
			child := filepath.Join(parent, "child")
			must(t, CopyFixture(child, os.DirFS("../../research/probes/roslyn/fixture")))
			first, second := parent, child
			if order == "child first" {
				first, second = child, parent
			}
			openWriter(t, first)
			s, err := OpenSession(t.Context(), second, "Fixture.slnx")
			must(t, err)
			defer s.Close()
			other, err := s.Acquire(t.Context())
			if order == "child first" {
				if err == nil {
					other.Close()
					t.Fatal("exclusive ancestor admitted")
				}
				return
			}
			must(t, err)
			defer other.Close()
			if _, err := other.BindWriter(t.Context()); err == nil {
				t.Fatal("overlapping child admitted")
			}
		})
	}
}

func TestWorktreeUndoLatest(t *testing.T) {
	root := writableTree(t)
	foreign := filepath.Join(t.TempDir(), "foreign")
	must(t, CopyFixture(foreign, os.DirFS("../../research/probes/roslyn/fixture")))
	var first, second, other string
	var afterFirst map[string]string
	t.Run("rename", func(t *testing.T) {
		w, h := openWriter(t, root)
		_, otherHost := openWriter(t, foreign)
		other = otherHost.Rename(t.Context(), target).OperationID
		first = h.Rename(t.Context(), target).OperationID
		afterFirst = treeBytes(t, w)
		before, err := w.Capture()
		must(t, err)
		second = w.Commit(t.Context(), before, []application.Change{{Path: "Consumer/Other.cs", Data: []byte("// disjoint change\n"), Edits: 1}}).OperationID
		if first == "" || second == "" || other == "" || first == second || second == other {
			t.Fatal("expected independent operations")
		}
	})
	t.Run("resume", func(t *testing.T) {
		tree := attachTestTree(t, root, "Fixture.slnx")
		w, err := tree.BindWriter(t.Context())
		must(t, err)
		h := &application.Host{Workspace: w}
		current := treeBytes(t, w)
		for _, id := range []string{first, other} {
			if got := h.Undo(t.Context(), id); got.Reason != "not_latest_operation" || !maps.Equal(current, treeBytes(t, w)) {
				t.Fatal(got)
			}
		}
		path := filepath.Join(root, "Library/Library.csproj")
		must(t, os.WriteFile(path, []byte("changed project"), 0600))
		changed := treeBytes(t, w)
		if got := h.Undo(t.Context(), second); got.Reason != "undo_conflict" || !maps.Equal(changed, treeBytes(t, w)) {
			t.Fatal(got)
		}
		must(t, os.WriteFile(path, []byte(current["Library/Library.csproj"]), 0600))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w.persist = func(j journal) error {
			if j.Pending != nil && j.Pending.Intent {
				cancel()
			}
			return w.save(j)
		}
		if got := h.Undo(ctx, second); got.Reason != "cancelled" || !maps.Equal(current, treeBytes(t, w)) {
			t.Fatal(got)
		}
	})
	t.Run("eligibility retained", func(t *testing.T) {
		tree := attachTestTree(t, root, "Fixture.slnx")
		w, err := tree.BindWriter(t.Context())
		must(t, err)
		h := &application.Host{Workspace: w}
		if got := h.Undo(t.Context(), second); got.OperationID != second || got.Files != 1 || !maps.Equal(afterFirst, treeBytes(t, w)) {
			t.Fatal(got)
		}
		for _, id := range []string{first, second} {
			if got := h.Undo(t.Context(), id); got.Reason != "not_latest_operation" || !maps.Equal(afterFirst, treeBytes(t, w)) {
				t.Fatal(got)
			}
		}
		j, err := w.load()
		must(t, err)
		if j.Latest != nil || j.Pending != nil || j.Undone == nil || j.Undone.ID != second {
			t.Fatal("undo retained history or lost the receipt")
		}
	})
}

func TestWorktreeUndoPreflight(t *testing.T) {
	root := writableTree(t)
	w, h := openWriter(t, root)
	id := h.Rename(t.Context(), target).OperationID
	if id == "" {
		t.Fatal("missing initial rename")
	}
	path := filepath.Join(root, sourcePath)
	before := treeBytes(t, w)
	must(t, os.Chmod(path, 0400))
	if got := h.Undo(t.Context(), id); got.Reason != "unauthorized" || len(got.Conflicts) != 0 || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal(got)
	}
	must(t, os.Chmod(path, 0600))
	w.persist = func(j journal) error {
		if p := j.Pending; p != nil && p.Intent && p.Completed == 0 {
			before[sourcePath] += "\n"
			must(t, os.WriteFile(path, []byte(before[sourcePath]), 0600))
		}
		return w.save(j)
	}
	if got := h.Undo(t.Context(), id); got.Reason != "undo_conflict" || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal(got)
	}
	j, err := w.load()
	must(t, err)
	if j.Latest == nil || j.Latest.ID != id || j.Pending != nil {
		t.Fatal("preflight consumed history")
	}
}

func TestWorktreePositionalHistory(t *testing.T) {
	root := writableTree(t)
	var id string
	before := treeBytesAt(t, root)
	t.Run("old record", func(t *testing.T) {
		w, h := openWriter(t, root)
		id = h.Rename(t.Context(), target).OperationID
		j, err := w.load()
		must(t, err)
		if j.Latest == nil {
			t.Fatal("no rename")
		}
		j.Latest.InputPaths = nil
		must(t, w.save(j))
	})
	tree := attachTestTree(t, root, "Fixture.slnx")
	if tree.Resumed() {
		t.Fatal("positional hashes need a fresh project evaluation")
	}
	w, err := tree.BindWriter(t.Context())
	must(t, err)
	if err := w.Ready(); err == nil {
		t.Fatal("accepted hashes without the input paths")
	}
	must(t, w.AuthorizeRename([]string{"Library/Library.csproj", "Consumer/Consumer.csproj"}, []string{caller, sourcePath, "Consumer/Other.cs"}))
	h := &application.Host{Workspace: w}
	if got := h.Undo(t.Context(), id); got.OperationID != id || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal(got)
	}
}

func TestGroupRefusalPreservesUndo(t *testing.T) {
	root := writableTree(t)
	w, h := openWriter(t, root)
	id := h.Rename(t.Context(), target).OperationID
	if id == "" {
		t.Fatal("compatible control failed")
	}
	path := filepath.Join(root, caller)
	var original, changed, after unix.Stat_t
	must(t, unix.Stat(path, &original))
	groups, err := os.Getgroups()
	must(t, err)
	for _, gid := range groups {
		if gid != int(original.Gid) && os.Chown(path, -1, gid) == nil {
			break
		}
	}
	must(t, unix.Stat(path, &changed))
	if changed.Gid == original.Gid {
		t.Skip("no alternate group available")
	}
	before := treeBytes(t, w)
	got := h.Undo(t.Context(), id)
	must(t, unix.Stat(path, &after))
	if got.Reason != "incompatible_file_group" || !maps.Equal(before, treeBytes(t, w)) || after.Uid != changed.Uid || after.Gid != changed.Gid || after.Mode != changed.Mode {
		t.Fatal(got)
	}
	must(t, os.Chown(path, -1, int(original.Gid)))
	if got := h.Undo(t.Context(), id); got.OperationID != id {
		t.Fatal(got)
	}
}

func TestParentClosedBeforeNextReplacement(t *testing.T) {
	root := writableTree(t)
	w, h := openWriter(t, root)
	var parent unix.Stat_t
	must(t, unix.Stat(filepath.Join(root, filepath.Dir(caller)), &parent))
	checked := false
	w.persist = func(j journal) error {
		if j.Pending != nil && j.Pending.Intent && j.Pending.Completed == 1 {
			checked = true
			d, err := os.Open("/dev/fd")
			must(t, err)
			defer d.Close()
			fds, err := d.Readdirnames(-1)
			must(t, err)
			for _, entry := range fds {
				fd, err := strconv.Atoi(entry)
				must(t, err)
				var st unix.Stat_t
				if unix.Fstat(fd, &st) == nil && st.Dev == parent.Dev && st.Ino == parent.Ino {
					t.Fatal("first destination parent still open at second intent")
				}
			}
		}
		return w.save(j)
	}
	if got := h.Rename(t.Context(), target); got.OperationID == "" || !checked {
		t.Fatal(got)
	}
}
