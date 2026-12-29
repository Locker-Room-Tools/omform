package workspace

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestUndoConsumesOnlyLatest(t *testing.T) {
	w, h, _ := newWriter(t)
	first := h.Rename(t.Context(), target)
	if first.OperationID == "" {
		t.Fatal(first)
	}
	s, err := w.Capture()
	must(t, err)
	afterFirst := treeBytes(t, w)
	// Disjoint destinations still share a single history.
	const other = "Consumer/Other.cs"
	second := w.Commit(t.Context(), s, []application.Change{{Path: other, Data: []byte("second"), Edits: 1}})
	if second.OperationID == "" || second.OperationID == first.OperationID {
		t.Fatal(second)
	}
	afterSecond := treeBytes(t, w)
	if out := h.Undo(t.Context(), first.OperationID); out.Reason != "not_latest_operation" || !maps.Equal(treeBytes(t, w), afterSecond) {
		t.Fatal(out)
	}
	if out := h.Undo(t.Context(), second.OperationID); out.OperationID != second.OperationID || out.Files != 1 || !maps.Equal(treeBytes(t, w), afterFirst) {
		t.Fatal(out)
	}
	for _, id := range []string{first.OperationID, second.OperationID} {
		if out := h.Undo(t.Context(), id); out.Reason != "not_latest_operation" || !maps.Equal(treeBytes(t, w), afterFirst) {
			t.Fatal(out)
		}
	}
	// A later success replaces the Undo receipt.
	s, err = w.Capture()
	must(t, err)
	third := w.Commit(t.Context(), s, []application.Change{{Path: other, Data: []byte("third"), Edits: 1}})
	latest, err := w.Latest()
	must(t, err)
	if third.OperationID == "" || latest.OperationID != third.OperationID {
		t.Fatal(third, latest)
	}
}

func TestUndoPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, path, reason string
		paths              []string
	}{
		{"second file", sourcePath, "undo_conflict", []string{sourcePath}},
		{"solution", "Fixture.slnx", "undo_conflict", nil},
		{"project", "Consumer/Consumer.csproj", "undo_conflict", nil},
		{"read only", sourcePath, "unauthorized", nil},
		{"different mode", caller, "undo_conflict", []string{caller}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, h, _ := newWriter(t)
			before := treeBytes(t, w)
			id := h.Rename(t.Context(), target).OperationID
			path := filepath.Join(w.tree.Name(), tc.path)
			data, err := os.ReadFile(path)
			must(t, err)
			switch tc.name {
			case "read only":
				must(t, os.Chmod(path, 0400))
			case "different mode":
				must(t, os.Chmod(path, 0640))
			default:
				must(t, os.WriteFile(path, []byte("external edit"), 0600))
			}
			current, err := w.Capture()
			must(t, err)
			out := h.Undo(t.Context(), id)
			if out.Reason != tc.reason || out.OperationID != "" || !reflect.DeepEqual(out.Conflicts, tc.paths) || !w.matches(current) {
				t.Fatalf("unexpected refusal or writes: %+v", out)
			}
			must(t, os.Chmod(path, 0600))
			must(t, os.WriteFile(path, data, 0600))
			if got := h.Undo(t.Context(), id); got.OperationID != id || !maps.Equal(before, treeBytes(t, w)) {
				t.Fatal(got)
			}
		})
	}
}

func TestUndoAfterRestart(t *testing.T) {
	w, h, _ := newWriter(t)
	path := filepath.Join(w.tree.Name(), caller)
	must(t, os.WriteFile(path, []byte("// original\r\n"+treeBytes(t, w)[caller]), 0600))
	must(t, os.Chmod(path, 0640))
	before := treeBytes(t, w)
	id := h.Rename(t.Context(), target).OperationID
	if id == "" {
		t.Fatal("no rename")
	}
	_, fresh, _ := newWriter(t)
	if got := fresh.Undo(t.Context(), id); got.Reason != "not_latest_operation" {
		t.Fatal(got)
	}
	restart := func() {
		must(t, w.Close())
		w = NewWriter(bindFixture(t, w.run, w.tree, w.state))
		h = &application.Host{Workspace: w}
	}
	restart()
	const unrelated = "Consumer/Other.cs"
	before[unrelated] += "// later change\n"
	must(t, os.WriteFile(filepath.Join(w.tree.Name(), unrelated), []byte(before[unrelated]), 0600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w.persist = func(j journal) error {
		if j.Pending != nil && j.Pending.Completed == 1 {
			cancel()
		}
		return w.save(j)
	}
	want := application.Outcome{OperationID: id, Files: 2}
	if got := h.Undo(ctx, id); !reflect.DeepEqual(got, want) || ctx.Err() == nil || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal(got)
	}
	st, err := os.Stat(path)
	must(t, err)
	if st.Mode().Perm() != 0640 {
		t.Fatal("changed permissions")
	}
	restart()
	got, err := w.Latest()
	must(t, err)
	j, err := w.load()
	must(t, err)
	if !reflect.DeepEqual(got, want) || j.Latest != nil || j.Pending != nil || j.Undone == nil {
		t.Fatal("lost Undo reply or retained history")
	}
	if got := h.Undo(t.Context(), id); got.Reason != "not_latest_operation" || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal(got)
	}
}
