package workspace

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"golang.org/x/sys/unix"
)

// Writer is owned by one standalone host. The host serializes both tools.
type Writer struct {
	*Grant
	persist func(journal) error
	blocked bool
}

func NewWriter(g *Grant) *Writer {
	return &Writer{Grant: g, persist: g.save}
}

// Keep the pending record until the final journal rename is known durable.
const committing = "committing"

func (w *Writer) Ready() error {
	_, err := w.history()
	return err
}

func (w *Writer) history() (journal, error) {
	if w.blocked {
		return journal{}, errRecovery
	}
	var st unix.Stat_t
	if !errors.Is(unix.Fstatat(int(w.state.Fd()), committing, &st, unix.AT_SYMLINK_NOFOLLOW), unix.ENOENT) {
		return journal{}, errRecovery
	}
	j, err := w.load()
	if err != nil {
		return journal{}, errRecovery
	}
	if j.Pending != nil {
		if w.worktree != nil {
			return journal{}, errRecovery
		}
		// Only a durable preparation with no intent proves nothing was replaced.
		if j.Pending.Intent || j.Pending.Completed != 0 {
			return journal{}, errRecovery
		}
		w.discard(j.Pending)
		j.Pending = nil
		if err := w.persist(j); err != nil {
			return journal{}, errRecovery
		}
	}
	if !supportedFilesystem(w.state) || !supportedFilesystem(w.tree) {
		return journal{}, application.ErrUnsupported
	}
	return j, nil
}

// Latest lets the owning harness reconcile a lost reply on the same live grant.
func (w *Writer) Latest() (application.Outcome, error) {
	j, err := w.history()
	if err != nil {
		return application.Outcome{}, err
	}
	if j.Undone != nil {
		return application.Outcome{OperationID: j.Undone.ID, Files: j.Undone.Files}, nil
	}
	if j.Latest == nil {
		return application.Outcome{}, nil
	}
	return j.Latest.outcome(), nil
}

func (op *operation) outcome() application.Outcome {
	out := application.Outcome{OperationID: op.ID, Files: len(op.Files)}
	if op.Kind == "rename" {
		out.Scope, out.Edits = op.Scope, op.Edits
	} else {
		out.OperationID = op.TargetID
	}
	return out
}

func (op *operation) stage(i int) string {
	return fmt.Sprintf("stage-%s-%d", op.ID, i)
}

func (w *Writer) discard(op *operation) {
	for i := range op.Files {
		_ = unix.Unlinkat(int(w.state.Fd()), op.stage(i), 0)
	}
}

func (w *Writer) matches(expected application.Snapshot) bool {
	actual, err := w.Capture()
	return err == nil && maps.EqualFunc(actual, expected, func(a, b application.Entry) bool {
		return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Hash == b.Hash && bytes.Equal(a.Data, b.Data)
	})
}

func (w *Writer) stagedFileMatches(name string, expected application.Entry) bool {
	state, err := privateDirectory(w.state)
	if err != nil {
		return false
	}
	st, err := regularFile(w.state, name, state)
	if err != nil || uint64(st.Dev) != expected.Dev || st.Ino != expected.Ino || uint32(st.Mode) != expected.Mode {
		return false
	}
	data, err := readFixtureFile(w.state, name, st)
	return err == nil && sha256.Sum256(data) == expected.Hash
}

func projectHashes(s application.Snapshot, paths []string) [][32]byte {
	hashes := make([][32]byte, len(paths))
	for i, path := range paths {
		hashes[i] = s[path].Hash
	}
	return hashes
}

// Both files must have the same owner, group and mode. The snapshot and
// staging checks already require the current user as owner.
func (w *Writer) replacementRefusal(path, stage string, src application.Entry) string {
	f, err := openInput(w.tree, path)
	if err != nil {
		return "unsupported"
	}
	defer f.Close()
	next, err := openInput(w.state, stage)
	if err != nil {
		return "unsupported"
	}
	defer next.Close()
	var a, b unix.Stat_t
	fd, staged := int(f.Fd()), int(next.Fd())
	if unix.Fstat(fd, &a) != nil || unix.Fstat(staged, &b) != nil ||
		uint64(a.Dev) != src.Dev || a.Ino != src.Ino || uint32(a.Mode) != src.Mode ||
		a.Uid != b.Uid || a.Mode != b.Mode || !plainFile(fd, a) || !plainFile(staged, b) {
		return "unsupported"
	}
	if a.Gid != b.Gid {
		return "incompatible_file_group"
	}
	// The full scan may have read this destination much earlier.
	data, err := io.ReadAll(io.LimitReader(f, int64(len(src.Data))+1))
	if err != nil || !bytes.Equal(data, src.Data) {
		return "unsupported"
	}
	return ""
}

func (w *Writer) Commit(ctx context.Context, before application.Snapshot, changes []application.Change) application.Outcome {
	j, err := w.history()
	if err != nil {
		return application.Unavailable(err)
	}
	op := &operation{ID: rand.Text(), Kind: "rename", Scope: w.scope, Projects: projectHashes(before, w.projects)}
	if w.worktree != nil {
		op.InputPaths = w.projects
	}
	return w.write(ctx, before, changes, j, op)
}

func (w *Writer) Restore(ctx context.Context, before application.Snapshot, id string) application.Outcome {
	j, err := w.history()
	if err != nil {
		return application.Unavailable(err)
	}
	last := j.Latest
	if last == nil || last.ID != id {
		return application.Outcome{Reason: "not_latest_operation"}
	}
	paths := last.InputPaths
	if len(paths) == 0 {
		paths = w.projects
	}
	if !slices.Equal(projectHashes(before, paths), last.Projects) {
		return application.Outcome{Reason: "undo_conflict"}
	}
	var changes []application.Change
	var conflicts []string
	for _, f := range last.Files {
		src, ok := before[f.Path]
		if !ok || src.Mode&0600 != 0600 {
			return application.Outcome{Reason: "unauthorized"}
		}
		if src.Hash != f.After || src.Mode != f.Mode {
			conflicts = append(conflicts, f.Path)
		}
		changes = append(changes, application.Change{Path: f.Path, Data: f.Original, Edits: 1})
	}
	if len(conflicts) != 0 {
		return application.Outcome{Reason: "undo_conflict", Conflicts: conflicts}
	}
	op := &operation{ID: rand.Text(), TargetID: id, Kind: "undo", Scope: last.Scope, Projects: last.Projects, InputPaths: last.InputPaths}
	return w.write(ctx, before, changes, j, op)
}

func (w *Writer) write(ctx context.Context, before application.Snapshot, changes []application.Change, j journal, op *operation) application.Outcome {
	for i, c := range changes {
		src, ok := before[c.Path]
		// Undo only restores the exact destinations validated in Restore.
		if !ok || op.Kind == "rename" && !w.sources[c.Path] || c.Edits < 1 || len(c.Data) == 0 || bytes.Equal(src.Data, c.Data) ||
			i > 0 && changes[i-1].Path >= c.Path {
			return application.Outcome{Reason: "engine_failed"}
		}
		if src.Mode&0600 != 0600 {
			return application.Outcome{Reason: "unauthorized"}
		}
		op.Files = append(op.Files, image{c.Path, src.Data, src.Hash, sha256.Sum256(c.Data), src.Mode})
		op.Edits += c.Edits
	}
	if len(op.Files) == 0 {
		return application.Outcome{Reason: "engine_failed"}
	}
	if w.worktree != nil && len(op.InputPaths) > 0 {
		evidence, err := w.evidence(before, op)
		if err != nil {
			return application.Outcome{Reason: op.conflict()}
		}
		op.Recovery = evidence
	}
	j.Pending = op
	if w.worktree != nil && preparePayload(w.state, j) != nil {
		return application.Outcome{Reason: "write_failed"}
	}
	if err := w.persist(j); err != nil {
		return application.Outcome{Reason: "write_failed"}
	}
	// Validate the full record once before relying on its digest.
	if w.worktree != nil {
		prepared, err := w.load()
		if err != nil || !reflect.DeepEqual(prepared, j) {
			w.blocked = true
			return application.Outcome{Reason: "recovery_required"}
		}
	}
	return w.apply(ctx, before, changes, j, false)
}

func (op *operation) conflict() string {
	if op.Kind == "undo" && len(op.InputPaths) > 0 {
		return "undo_conflict"
	}
	return "stale"
}

// The interrupted operation stays in the journal throughout recovery.
// Only confirmed progress advances, never a speculative replacement.
func (w *Writer) apply(ctx context.Context, before application.Snapshot, changes []application.Change, j journal, recovering bool) application.Outcome {
	op := j.Pending
	completed, intent := &op.Completed, &op.Intent
	stage := op
	if recovering {
		completed, intent = &op.Recovery.Restored, &op.Recovery.Intent
		stage = &operation{ID: op.Recovery.ID, Files: op.Files[:op.Completed]}
		// A crash can leave private staging files for the unfinished suffix.
		w.discard(stage)
		defer w.discard(stage)
	}
	start := *completed
	unknown := func() application.Outcome {
		w.blocked = true
		return application.Outcome{Status: "unknown", Reason: "finalization_failed"}
	}
	abort := func(reason string) application.Outcome {
		if *completed > start || recovering {
			w.blocked = true
			if *intent {
				*intent = false
				if err := w.persist(j); err != nil {
					return unknown()
				}
			}
			if *completed == start {
				return application.Outcome{Reason: reason}
			}
			result := application.Outcome{Status: "partial", Reason: reason, Files: len(changes) - start}
			for _, f := range op.Files[start:*completed] {
				result.Written = append(result.Written, f.Path)
			}
			return result
		}
		w.discard(op)
		j.Pending = nil
		if err := w.persist(j); err != nil {
			w.blocked = true
		}
		return application.Outcome{Reason: reason}
	}
	conflict := func() string {
		if *completed > start {
			return "destination_changed"
		}
		if recovering {
			return "recovery_conflict"
		}
		return op.conflict()
	}
	expected := maps.Clone(before)
	staged := make([]application.Entry, len(changes))
	for i := start; i < len(changes); i++ {
		c := changes[i]
		st, err := storeFile(w.state, stage.stage(i), c.Data, before[c.Path].Mode)
		if err != nil {
			return abort("write_failed")
		}
		if w.worktree != nil {
			if reason := w.replacementRefusal(c.Path, stage.stage(i), before[c.Path]); reason != "" {
				if !w.matches(before) {
					return abort(conflict())
				}
				return abort(reason)
			}
		}
		staged[i] = application.Entry{Dev: uint64(st.Dev), Ino: st.Ino, Mode: uint32(st.Mode), Hash: sha256.Sum256(c.Data), Data: c.Data}
	}
	if w.state.Sync() != nil {
		return abort("write_failed")
	}
	// Scope the parent descriptor to one replacement, including error paths.
	replace := func(i int) application.Outcome {
		c := changes[i]
		if w.worktree != nil && !w.sameJournal(j) {
			return unknown()
		}
		*intent = true
		if err := w.persist(j); err != nil {
			return abort("write_failed")
		}
		dirName := filepath.Dir(c.Path)
		dir, name, err := openParent(w.tree, c.Path)
		if err != nil {
			return abort(conflict())
		}
		defer dir.Close()
		if !w.sameJournal(j) {
			w.blocked = true
			if i == start {
				return application.Outcome{Reason: "recovery_required"}
			}
			return unknown()
		}
		if !w.stagedFileMatches(stage.stage(i), staged[i]) || dir.Sync() != nil {
			return abort("write_failed")
		}
		if !recovering && w.worktree != nil && op.Kind == "rename" && w.worktree.session.verifyGit(context.Background()) != nil {
			return abort(conflict())
		}
		if (dirName != "." && !matchesDir(dir, expected[dirName])) || !w.matches(expected) || recovering && !w.verifiedFiles(op, expected) {
			return abort(conflict())
		}
		if w.worktree != nil && w.replacementRefusal(c.Path, stage.stage(i), before[c.Path]) != "" {
			return abort(conflict())
		}
		// Cancellation wins only before the first replacement of this request.
		if i == start && ctx.Err() != nil {
			return abort(application.Cancelled(ctx).Reason)
		}
		if err := unix.Renameat(int(w.state.Fd()), stage.stage(i), int(dir.Fd()), name); err != nil {
			if err == unix.EIO {
				return unknown()
			}
			return abort("write_failed")
		}
		expected[c.Path] = staged[i]
		if dir.Sync() != nil || w.state.Sync() != nil || !w.matches(expected) {
			return unknown()
		}
		if op.Recovery != nil {
			stamp, err := w.stamp(c.Path, staged[i])
			if err != nil {
				return unknown()
			}
			op.Recovery.Files[i] = stamp
		}
		*intent = false
		*completed++
		if err := w.persist(j); err != nil {
			return unknown()
		}
		return application.Outcome{}
	}
	for i := start; i < len(changes); i++ {
		if failure := replace(i); failure.Reason != "" {
			return failure
		}
	}
	if !w.matches(expected) || recovering && !w.verifiedFiles(op, expected) || !w.sameJournal(j) ||
		writeRecord(w.state, committing, j) != nil || w.state.Sync() != nil {
		return unknown()
	}
	j.Pending = nil
	switch {
	case recovering:
		// Both prior history fields remain unchanged.
	case op.Kind == "undo":
		j.Latest, j.Undone = nil, &receipt{ID: op.TargetID, Files: len(op.Files)}
	default:
		op.Recovery = nil
		j.Latest, j.Undone = op, nil
	}
	if err := w.persist(j); err != nil {
		return unknown()
	}
	if recovering {
		published, err := readRecord(w.state, journalName)
		if err != nil || !reflect.DeepEqual(published, j) || !w.matches(expected) || !w.verifiedFiles(op, expected) {
			return unknown()
		}
	}
	if unix.Unlinkat(int(w.state.Fd()), committing, 0) != nil {
		return unknown()
	}
	// A resurrected marker after power loss conservatively blocks reuse.
	w.blocked = w.state.Sync() != nil
	if recovering {
		if w.blocked || !w.sameJournal(j) {
			return unknown()
		}
		w.discard(op)
		return application.Outcome{RecoveryID: op.Recovery.ID, Files: op.Completed}
	}
	return op.outcome()
}

func matchesDir(dir *os.File, expected application.Entry) bool {
	var st unix.Stat_t
	return unix.Fstat(int(dir.Fd()), &st) == nil && uint64(st.Dev) == expected.Dev && uint64(st.Ino) == expected.Ino
}
