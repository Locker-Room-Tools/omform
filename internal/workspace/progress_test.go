//go:build darwin && arm64 && cgo

package workspace

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func payloadPath(w *Writer) string {
	return filepath.Join(w.worktree.base.Name(), w.worktree.key, payloadName)
}

func TestProgressPublication(t *testing.T) {
	root := writableTree(t)
	original := treeBytesAt(t, root)
	var id string
	t.Run("orphan before undo intent", func(t *testing.T) {
		w, h := openWriter(t, root)
		var payload os.FileInfo
		writes := 0
		w.persist = func(j journal) error {
			if err := w.save(j); err != nil {
				return err
			}
			if j.Pending != nil {
				writes++
				info, err := os.Stat(payloadPath(w))
				must(t, err)
				if payload == nil {
					payload = info
				}
				if !os.SameFile(payload, info) || payload.ModTime() != info.ModTime() {
					t.Fatal("payload rewritten")
				}
				data, err := readChecked(w.state, journalName)
				must(t, err)
				if !bytes.HasPrefix(data, []byte(progressPrefix)) || bytes.Contains(data, []byte("Original")) {
					t.Fatal("expected progress only")
				}
			}
			return nil
		}
		id = h.Rename(t.Context(), target).OperationID
		if id == "" || writes != 5 {
			t.Fatal(id, writes)
		}
		if _, err := os.Stat(payloadPath(w)); !os.IsNotExist(err) {
			t.Fatal("payload retained", err)
		}
		before := treeBytes(t, w)
		w.persist = func(j journal) error { return errors.New("stop before first progress record") }
		if out := h.Undo(t.Context(), id); out.Reason != "write_failed" || !maps.Equal(before, treeBytes(t, w)) {
			t.Fatal(out)
		}
		_, err := os.Stat(payloadPath(w))
		must(t, err)
	})
	w, h := openWriter(t, root)
	if out := h.Undo(t.Context(), id); out.OperationID != id || !maps.Equal(original, treeBytes(t, w)) {
		t.Fatal(out)
	}
}

func TestPayloadChangedBeforeReplacement(t *testing.T) {
	w, h := openWriter(t, writableTree(t))
	before := treeBytes(t, w)
	w.persist = func(j journal) error {
		must(t, w.save(j))
		if j.Pending != nil && j.Pending.Intent {
			must(t, os.WriteFile(payloadPath(w), []byte("{}"), 0600))
		}
		return nil
	}
	if out := h.Rename(t.Context(), target); out.Reason != "recovery_required" || !maps.Equal(before, treeBytes(t, w)) {
		t.Fatal(out)
	}
}

func TestLegacyPendingRecovery(t *testing.T) {
	root := writableTree(t)
	original := treeBytesAt(t, root)
	var id string
	t.Run("legacy", func(t *testing.T) {
		w, h := openWriter(t, root)
		interruptNext(w)
		id = h.Rename(t.Context(), target).RecoveryID
		j, err := w.load()
		must(t, err)
		j.Pending.payload = [32]byte{}
		must(t, w.save(j))
		must(t, os.Remove(payloadPath(w)))
	})
	w, h := resumeIncident(t, root)
	if out := h.Recover(t.Context(), id); id == "" || out.RecoveryID != id || !maps.Equal(original, treeBytes(t, w)) {
		t.Fatal(out)
	}
}
