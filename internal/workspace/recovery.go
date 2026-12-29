package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"golang.org/x/sys/unix"
)

// Files describes the last durably confirmed state of every destination.
// A replacement in flight makes the entire incident ineligible.
type recovery struct {
	ID       string
	Files    []fileStamp
	Restored int
	Intent   bool
}

type fileStamp struct {
	Parent, File            objectID
	ChangedSec, ChangedNsec int64
	Group                   uint32
	Plain                   bool
}

func (w *Writer) stamp(path string, entry application.Entry) (fileStamp, error) {
	dir, name, err := openParent(w.tree, path)
	if err != nil {
		return fileStamp{}, err
	}
	defer dir.Close()
	parent, err := identify(dir)
	if err != nil {
		return fileStamp{}, err
	}
	file, err := openInput(dir, name)
	if err != nil {
		return fileStamp{}, err
	}
	defer file.Close()
	id, err := identify(file)
	var st unix.Stat_t
	if err != nil || id.Device != entry.Dev || id.Inode != entry.Ino || unix.Fstat(int(file.Fd()), &st) != nil || uint32(st.Mode) != entry.Mode || st.Uid != uint32(os.Geteuid()) {
		return fileStamp{}, ErrUnauthorized
	}
	return fileStamp{parent, id, st.Ctim.Sec, st.Ctim.Nsec, st.Gid, plainFile(int(file.Fd()), st)}, nil
}

func (w *Writer) evidence(before application.Snapshot, op *operation) (*recovery, error) {
	r := &recovery{ID: "rec_" + rand.Text(), Files: make([]fileStamp, len(op.Files))}
	for i, f := range op.Files {
		stamp, err := w.stamp(f.Path, before[f.Path])
		if err != nil {
			return nil, err
		}
		r.Files[i] = stamp
	}
	return r, nil
}

func (w *Writer) sameJournal(j journal) bool {
	// Recheck both files byte-for-byte against the transaction we prepared
	// or validated on restart. Only progress changes between replacements.
	if op := j.Pending; w.worktree != nil && op != nil && op.payload != ([32]byte{}) {
		if w.worktree.checkJournal() != nil {
			return false
		}
		expected, err := op.progressBytes()
		if err != nil {
			return false
		}
		actual, err := readChecked(w.state, journalName)
		if err != nil || !bytes.Equal(actual, expected) {
			return false
		}
		_, err = readPayload(w.state, op.payload)
		return err == nil
	}
	current, err := w.load()
	return err == nil && reflect.DeepEqual(current, j)
}

func (w *Writer) verifiedFiles(op *operation, current application.Snapshot) bool {
	r := op.Recovery
	if len(r.Files) != len(op.Files) || r.Restored < 0 || r.Restored > op.Completed || len(op.InputPaths) == 0 ||
		!slices.Equal(projectHashes(current, op.InputPaths), op.Projects) {
		return false
	}
	for i, f := range op.Files {
		want := f.Before
		if i >= r.Restored && i < op.Completed {
			want = f.After
		}
		entry, ok := current[f.Path]
		if !ok || entry.Mode != f.Mode || entry.Mode&0600 != 0600 || entry.Hash != want {
			return false
		}
		actual, err := w.stamp(f.Path, entry)
		if err != nil || !actual.Plain || actual != r.Files[i] {
			return false
		}
	}
	return true
}

func (w *Writer) incident(ctx context.Context, id string) (journal, application.Snapshot, string) {
	if w.worktree == nil {
		return journal{}, nil, "unsupported"
	}
	if w.worktree.checkIdentity(ctx, "") != nil {
		return journal{}, nil, "unauthorized"
	}
	j, err := w.load()
	if err != nil {
		return journal{}, nil, "recovery_conflict"
	}
	op := j.Pending
	if op == nil || op.Recovery == nil || filepath.Base(op.Recovery.ID) != op.Recovery.ID || !strings.HasPrefix(op.Recovery.ID, "rec_") || id != "" && op.Recovery.ID != id {
		return journal{}, nil, "invalid_recovery_id"
	}
	if op.Intent || op.Recovery.Intent || op.Completed == 0 {
		return journal{}, nil, "recovery_conflict"
	}
	current, err := w.Capture()
	if err != nil || !w.verifiedFiles(op, current) || !w.sameJournal(j) {
		return journal{}, nil, "recovery_conflict"
	}
	return j, current, ""
}

func (w *Writer) RecoveryID(ctx context.Context) string {
	j, _, reason := w.incident(ctx, "")
	if reason != "" {
		return ""
	}
	return j.Pending.Recovery.ID
}

func (w *Writer) Recover(ctx context.Context, id string) application.Outcome {
	if id == "" {
		return application.Outcome{Reason: "invalid_recovery_id"}
	}
	j, before, reason := w.incident(ctx, id)
	if reason != "" {
		return application.Outcome{Reason: reason}
	}
	op := j.Pending
	changes := make([]application.Change, op.Completed)
	for i, f := range op.Files[:op.Completed] {
		changes[i] = application.Change{Path: f.Path, Data: f.Original, Edits: 1}
	}
	return w.apply(ctx, before, changes, j, true)
}
