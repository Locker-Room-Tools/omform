package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

var target = application.Rename{File: sourcePath, Symbol: "Measurements.Measure(int, int)", NewName: "Compute"}

const caller = "Consumer/Usage.cs"

type fakeEngine struct {
	calls  int
	during func()
}

func (e *fakeEngine) Rename(_ context.Context, s application.Snapshot, _ application.Rename) ([]application.Change, []application.Diagnostic, string) {
	e.calls++
	if e.during != nil {
		e.during()
	}
	var changes []application.Change
	for _, p := range []string{caller, sourcePath} {
		changes = append(changes, application.Change{Path: p, Edits: 1, Data: bytes.Replace(s[p].Data, []byte("Measure("), []byte("Compute("), 1)})
	}
	return changes, nil, ""
}

func newWriter(t *testing.T) (*Writer, *application.Host, *fakeEngine) {
	t.Helper()
	run, tree, state := fixtureHandles(t, t.TempDir())
	must(t, Initialize(run, tree, state))
	w := NewWriter(bindFixture(t, run, tree, state))
	must(t, w.Ready())
	e := new(fakeEngine)
	return w, &application.Host{Workspace: w, Engine: e}, e
}

func treeBytes(t *testing.T, w *Writer) map[string]string {
	t.Helper()
	return treeBytesAt(t, w.tree.Name())
}

func treeBytesAt(t *testing.T, path string) map[string]string {
	t.Helper()
	data := map[string]string{}
	root := os.DirFS(path)
	must(t, fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(root, path)
		data[path] = string(b)
		return err
	}))
	return data
}

func TestRefuseTreeDrift(t *testing.T) {
	for _, tc := range []struct{ name, path, old, new string }{
		{"untouched caller", "Consumer/Other.cs", "=> 0;", "=> Measurements.Measure(8, 2);"},
		{"new glob match", "Consumer/New.cs", "", "class New {}"},
		{"membership", "Consumer/Consumer.csproj", `<Compile Remove="Spare.cs" />`, ""},
		{"solution", "Fixture.slnx", `<Project Path="Consumer/Consumer.csproj" />`, ""},
		{"shift", caller, "Measurements.Measure", " Measurements.Measure"},
		{"excluded", "Consumer/Spare.cs", "Measure", "Compute"},
		{"unselected", "LibraryOnly.slnx", "Solution", "Changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, h, e := newWriter(t)
			before := treeBytes(t, w)
			var intervening map[string]string
			e.during = func() {
				replacement := bytes.Replace([]byte(before[tc.path]), []byte(tc.old), []byte(tc.new), 1)
				must(t, os.WriteFile(filepath.Join(w.tree.Name(), tc.path), replacement, 0600))
				intervening = treeBytes(t, w)
			}
			got := h.Rename(t.Context(), target)
			if got.Reason != "stale" || got.OperationID != "" || e.calls != 1 ||
				maps.Equal(before, intervening) || !maps.Equal(treeBytes(t, w), intervening) {
				t.Fatalf("drift: %+v calls %d", got, e.calls)
			}
			j, err := w.load()
			if err != nil || j.Pending != nil || j.Latest != nil {
				t.Fatalf("unexpected history: %v", err)
			}
		})
	}
}

func TestWriteOrderAndHistory(t *testing.T) {
	w, h, e := newWriter(t)
	must(t, os.Chmod(filepath.Join(w.tree.Name(), caller), 0640))
	before := treeBytes(t, w)
	var steps []int
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w.persist = func(j journal) error {
		if j.Pending != nil {
			p := j.Pending
			steps = append(steps, p.Completed)
			if p.Intent && p.Completed == 0 {
				for i := range p.Files {
					_, err := os.Stat(filepath.Join(w.state.Name(), p.stage(i)))
					must(t, err)
				}
			}
			if p.Completed == 1 {
				cancel()
			}
		}
		return w.save(j)
	}
	got := h.Rename(ctx, target)
	if got.OperationID == "" || got.Files != 2 || got.Edits != 2 || e.calls != 1 || !reflect.DeepEqual(steps, []int{0, 0, 1, 1, 2}) {
		t.Fatalf("outcome %+v, steps %v", got, steps)
	}
	after := treeBytes(t, w)
	j, err := w.load()
	must(t, err)
	if j.Latest == nil || j.Latest.ID != got.OperationID || j.Pending != nil || j.Latest.Completed != 2 || j.Latest.Intent {
		t.Fatal("missing commit")
	}
	for _, f := range j.Latest.Files {
		if before[f.Path] != string(f.Original) || sha256.Sum256(f.Original) != f.Before || sha256.Sum256([]byte(after[f.Path])) != f.After {
			t.Fatal(f.Path)
		}
	}
	st, err := os.Stat(filepath.Join(w.tree.Name(), caller))
	must(t, err)
	if st.Mode().Perm() != 0640 {
		t.Fatal("changed permissions")
	}
	must(t, w.Close())
	restarted := NewWriter(bindFixture(t, w.run, w.tree, w.state))
	recovered, err := restarted.Latest()
	if err != nil || !reflect.DeepEqual(recovered, got) || !maps.Equal(treeBytes(t, restarted), after) {
		t.Fatal("lost reply could not be reconciled without replay")
	}
}

func TestPrewriteFailureRetainsLatest(t *testing.T) {
	t.Run("rename", func(t *testing.T) { testPrewriteFailure(t, false) })
	t.Run("undo", func(t *testing.T) { testPrewriteFailure(t, true) })
}

func testPrewriteFailure(t *testing.T, undo bool) {
	for _, mode := range []string{"cancel", "stage failure"} {
		t.Run(mode, func(t *testing.T) {
			w, h, _ := newWriter(t)
			first := h.Rename(t.Context(), target)
			if first.OperationID == "" {
				t.Fatal(first)
			}
			before := treeBytes(t, w)
			s, err := w.Capture()
			must(t, err)
			changes := []application.Change{{Path: caller, Data: []byte("a"), Edits: 1}, {Path: sourcePath, Data: []byte("b"), Edits: 1}}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			want := "cancelled"
			w.persist = func(j journal) error {
				if err := w.save(j); err != nil {
					return err
				}
				if j.Pending != nil {
					if mode == "cancel" && j.Pending.Intent {
						cancel()
					}
					if mode == "stage failure" {
						want = "write_failed"
						must(t, os.Mkdir(filepath.Join(w.state.Name(), j.Pending.stage(1)), 0700))
					}
				}
				return nil
			}
			var out application.Outcome
			if undo {
				out = h.Undo(ctx, first.OperationID)
			} else {
				out = w.Commit(ctx, s, changes)
			}
			j, err := w.load()
			must(t, err)
			if out.Reason != want || out.OperationID != "" || j.Latest == nil || j.Latest.ID != first.OperationID || j.Pending != nil || !maps.Equal(before, treeBytes(t, w)) {
				t.Fatal(out)
			}
			w.persist = w.save
			if got := h.Undo(t.Context(), first.OperationID); got.OperationID != first.OperationID {
				t.Fatal(got)
			}
		})
	}
}

func TestInterruptedWriteBlocksBothTools(t *testing.T) {
	t.Run("rename", func(t *testing.T) { testInterruptedWrite(t, false) })
	t.Run("undo", func(t *testing.T) { testInterruptedWrite(t, true) })
}

func testInterruptedWrite(t *testing.T, undo bool) {
	for _, mode := range []string{"second destination", "after replacement", "final drift", "commit", "commit sync"} {
		t.Run(mode, func(t *testing.T) {
			w, h, e := newWriter(t)
			var id string
			if undo {
				id = h.Rename(t.Context(), target).OperationID
				if id == "" {
					t.Fatal("no rename")
				}
			}
			w.persist = func(j journal) error {
				p := j.Pending
				if mode == "commit sync" && p == nil {
					must(t, w.save(j))
					return errors.New("injected failure after journal rename")
				}
				if mode == "commit" && p == nil || mode == "after replacement" && p != nil && !p.Intent && p.Completed == 1 {
					return errors.New("injected journal failure")
				}
				if mode == "second destination" && p != nil && p.Completed == 1 && !p.Intent {
					must(t, os.WriteFile(filepath.Join(w.tree.Name(), sourcePath), []byte("external edit"), 0600))
				}
				if mode == "final drift" && p != nil && p.Completed == 2 {
					must(t, os.WriteFile(filepath.Join(w.tree.Name(), caller), []byte("external edit"), 0600))
				}
				return w.save(j)
			}
			var out application.Outcome
			if undo {
				out = h.Undo(t.Context(), id)
			} else {
				out = h.Rename(t.Context(), target)
			}
			if mode == "second destination" {
				if out.Status != "partial" || len(out.Written) != 1 || out.Written[0] != caller || treeBytes(t, w)[sourcePath] != "external edit" {
					t.Fatal(out)
				}
			} else if out.Status != "unknown" {
				t.Fatal(out)
			}
			if out.OperationID != "" {
				t.Fatal("uncommitted ID")
			}
			after := treeBytes(t, w)
			for range 2 {
				if h.Rename(t.Context(), target).Reason != "recovery_required" || h.Undo(t.Context(), "x").Reason != "recovery_required" {
					t.Fatal("recovery bypassed")
				}
				must(t, w.Close())
				w = NewWriter(bindFixture(t, w.run, w.tree, w.state))
				h.Workspace = w
			}
			if e.calls != 1 || !maps.Equal(after, treeBytes(t, w)) {
				t.Fatal("blocked call caused side effects")
			}
		})
	}
}

func TestPreparedRestartAndBadJournal(t *testing.T) {
	for _, tc := range []string{"prepared", "corrupt", "missing", "wrong binding"} {
		t.Run(tc, func(t *testing.T) {
			w, h, e := newWriter(t)
			before := treeBytes(t, w)
			path := filepath.Join(w.state.Name(), journalName)
			switch tc {
			case "prepared":
				j, err := w.load()
				must(t, err)
				data := []byte(before[caller])
				snapshot, err := w.Capture()
				must(t, err)
				j.Pending = &operation{ID: "test", Kind: "rename", Scope: "Fixture.slnx", Edits: 1, Projects: projectHashes(snapshot, w.projects),
					Files: []image{{Path: caller, Original: data, Before: sha256.Sum256(data), After: sha256.Sum256([]byte("next")), Mode: 0600}}}
				must(t, w.save(j))
				must(t, w.Close())
				w = NewWriter(bindFixture(t, w.run, w.tree, w.state))
				must(t, w.Ready())
				j, err = w.load()
				must(t, err)
				if j.Pending != nil || j.Latest != nil || !maps.Equal(before, treeBytes(t, w)) {
					t.Fatal("preparation was replayed")
				}
				return
			case "corrupt":
				must(t, os.WriteFile(path, []byte("bad record"), 0600))
			case "missing":
				must(t, os.Remove(path))
			case "wrong binding":
				other, _, _ := newWriter(t)
				data, err := os.ReadFile(filepath.Join(other.state.Name(), journalName))
				must(t, err)
				must(t, os.WriteFile(path, data, 0600))
			}
			if h.Rename(t.Context(), target).Reason != "recovery_required" || h.Undo(t.Context(), "x").Reason != "recovery_required" ||
				e.calls != 0 || !maps.Equal(before, treeBytes(t, w)) {
				t.Fatal("invalid journal admitted work")
			}
		})
	}
}

func TestBusyAndCancelledComputation(t *testing.T) {
	w, h, e := newWriter(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	before := treeBytes(t, w)
	e.during = func() {
		if h.Rename(ctx, target).Reason != "busy" || h.Undo(ctx, "x").Reason != "busy" {
			t.Fatal("concurrent admission")
		}
		cancel()
	}
	if h.Rename(ctx, target).Reason != "cancelled" || e.calls != 1 || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal("late candidate accepted")
	}
}

func TestSolutionWriterChecksDestinations(t *testing.T) {
	run, tree, state := fixtureHandles(t, t.TempDir())
	const root = "Root.cs"
	const nested = "Consumer/Features/Service.cs"
	must(t, os.Mkdir(filepath.Join(tree.Name(), "Consumer/Features"), 0700))
	for _, path := range []string{root, nested} {
		must(t, os.WriteFile(filepath.Join(tree.Name(), path), []byte("// original"), 0600))
	}
	must(t, Initialize(run, tree, state))
	g, err := BindSolution(run, tree, state, "Fixture.slnx", []string{"Consumer/Consumer.csproj", "Library/Library.csproj"}, []string{root, nested})
	must(t, err)
	defer g.Close()
	w := NewWriter(g)
	before, err := w.Capture()
	must(t, err)
	change := func(path string) application.Change {
		return application.Change{Path: path, Data: []byte("// changed"), Edits: 1}
	}
	for _, path := range []string{"Consumer/Spare.cs", "Library/Library.csproj", "../escape.cs"} {
		if got := w.Commit(t.Context(), before, []application.Change{change(path)}); got.Reason != "engine_failed" || !w.matches(before) {
			t.Fatalf("ungranted %s: %+v", path, got)
		}
	}
	got := w.Commit(t.Context(), before, []application.Change{change(nested), change(root)})
	if got.OperationID == "" || got.Files != 2 {
		t.Fatal(got)
	}
	after, err := w.Capture()
	must(t, err)
	for _, path := range []string{root, nested} {
		if string(after[path].Data) != "// changed" {
			t.Fatalf("missed %s", path)
		}
	}
	// Replacing a parent after capture must never redirect a staged rename.
	dir := filepath.Join(tree.Name(), "Consumer/Features")
	outside := filepath.Join(run.Name(), "outside")
	must(t, os.Rename(dir, outside))
	must(t, os.Symlink(outside, dir))
	got = w.Restore(t.Context(), after, got.OperationID)
	if got.Reason != "stale" || got.OperationID != "" {
		t.Fatal(got)
	}
	for _, path := range []string{filepath.Join(outside, "Service.cs"), filepath.Join(tree.Name(), root)} {
		data, err := os.ReadFile(path)
		must(t, err)
		if string(data) != "// changed" {
			t.Fatalf("unexpected write to %s", path)
		}
	}
}
