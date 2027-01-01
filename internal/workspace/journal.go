package workspace

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"github.com/go-json-experiment/json/jsontext"
	"golang.org/x/sys/unix"
)

const journalName = "journal"

var errRecovery = errors.New("unresolved or invalid copy journal")

// Publish history and the pending transaction together in one atomic rename.
type journal struct {
	Binding         binding
	Selection       *selection       `json:"Selection,omitempty"`
	Worktree        *worktreeBinding `json:"Worktree,omitempty"`
	Latest, Pending *operation
	Undone          *receipt
}

// Keep the reply for reconciliation without retaining a Redo image.
type receipt struct {
	ID    string
	Files int
}

type binding struct {
	Run                       string
	Device, Root, Tree, State uint64
}

type operation struct {
	payload          [32]byte
	ID, Kind, Scope  string
	TargetID         string
	Projects         [][32]byte
	InputPaths       []string `json:"InputPaths,omitempty"`
	Files            []image
	Edits, Completed int
	Intent           bool
	Recovery         *recovery `json:"Recovery,omitempty"`
}

type image struct {
	Path          string
	Original      []byte
	Before, After [32]byte
	Mode          uint32
}

func identity(run, tree, state *os.File) (binding, error) {
	var ids [3]uint64
	var dev uint64
	for i, dir := range []*os.File{run, tree, state} {
		st, err := privateDirectory(dir)
		if err != nil || i > 0 && uint64(st.Dev) != dev {
			return binding{}, ErrUnauthorized
		}
		dev, ids[i] = uint64(st.Dev), uint64(st.Ino)
	}
	return binding{filepath.Base(run.Name()), dev, ids[0], ids[1], ids[2]}, nil
}

// Initialize is called only by the harness that just created the run.
// A returning child must never interpret missing history as an empty record.
func Initialize(run, tree, state *os.File) error {
	id, err := identity(run, tree, state)
	if err != nil {
		return err
	}
	if err := writeRecord(state, journalName, journal{Binding: id}); err != nil {
		return err
	}
	if err := state.Sync(); err != nil {
		return err
	}
	return run.Sync()
}

func writeRecord(dir *os.File, name string, j journal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeChecked(dir, name, data)
}

func writeChecked(dir *os.File, name string, data []byte) error {
	sum := sha256.Sum256(data)
	_, err := storeFile(dir, name, append(sum[:], data...), 0600)
	return err
}

func (g *Grant) load() (journal, error) {
	if w := g.worktree; w != nil {
		j, err := w.read()
		if err != nil || *j.Selection != w.scope || !j.valid(g) {
			return journal{}, errRecovery
		}
		return j, nil
	}
	var j journal
	id, err := identity(g.run, g.tree, g.state)
	if err != nil {
		return j, err
	}
	j, err = readRecord(g.state, journalName)
	if err != nil || j.Worktree != nil || j.Selection != nil || j.Binding != id || !j.valid(g) {
		return journal{}, errRecovery
	}
	return j, nil
}

func readRecord(dir *os.File, name string) (journal, error) {
	var j journal
	data, err := readChecked(dir, name)
	if err != nil {
		return j, err
	}
	if name == journalName && bytes.HasPrefix(data, []byte(progressPrefix)) {
		return resumeProgress(dir, data)
	}
	if !decodeJournal(data, &j) {
		return journal{}, errRecovery
	}
	return j, nil
}

func decodeJournal(data []byte, j *journal) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return jsontext.Value(data).IsValid() && decoder.Decode(j) == nil
}

func readChecked(dir *os.File, name string) ([]byte, error) {
	data, err := readPrivate(dir, name)
	if err != nil || len(data) <= sha256.Size {
		return nil, errRecovery
	}
	sum := sha256.Sum256(data[sha256.Size:])
	if !bytes.Equal(sum[:], data[:sha256.Size]) {
		return nil, errRecovery
	}
	return data[sha256.Size:], nil
}

func readPrivate(dir *os.File, name string) ([]byte, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errRecovery
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode != unix.S_IFREG|0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) {
		return nil, errRecovery
	}
	return io.ReadAll(f)
}

func (j journal) valid(g *Grant) bool {
	if j.Undone != nil && (j.Latest != nil || j.Undone.ID == "" || j.Undone.Files < 1 || g.worktree == nil && j.Undone.Files > len(g.sources)) {
		return false
	}
	if !j.Latest.valid(g, true) || !j.Pending.valid(g, false) {
		return false
	}
	if p := j.Pending; p != nil && p.Kind == "undo" {
		last := j.Latest
		if last == nil || p.TargetID != last.ID || p.ID == last.ID || !slices.Equal(p.Projects, last.Projects) ||
			!slices.Equal(p.InputPaths, last.InputPaths) || len(p.Files) != len(last.Files) {
			return false
		}
		for i, f := range p.Files {
			original := last.Files[i]
			if f.Path != original.Path || f.Before != original.After || f.After != original.Before || f.Mode != original.Mode {
				return false
			}
		}
	}
	return true
}

func (op *operation) valid(g *Grant, committed bool) bool {
	if op == nil {
		return true
	}
	if op.Kind == "undo" {
		if committed || op.TargetID == "" {
			return false
		}
	} else if op.Kind != "rename" || op.TargetID != "" {
		return false
	}
	// Older records have only positional hashes and require an evaluated grant.
	named := len(op.InputPaths) != 0
	if named {
		if g.worktree == nil || (len(op.InputPaths) == 1 && !language.ForEntry(g.scope).AllowsEntryOnly()) || op.InputPaths[0] != g.scope || len(op.InputPaths) != len(op.Projects) {
			return false
		}
		for _, path := range op.InputPaths {
			if !fs.ValidPath(path) || path == "." {
				return false
			}
		}
	} else if len(op.Projects) != len(g.projects) {
		return false
	}
	if op.ID == "" || filepath.Base(op.ID) != op.ID || op.Scope != g.scope ||
		len(op.Files) == 0 || op.Edits < len(op.Files) || op.Completed < 0 || op.Completed > len(op.Files) ||
		committed && (op.Intent || op.Completed != len(op.Files)) {
		return false
	}
	for i, f := range op.Files {
		if named {
			if !validSource(g.scope, f.Path) || slices.Contains(op.InputPaths, f.Path) {
				return false
			}
		} else if !g.sources[f.Path] {
			return false
		}
		if i > 0 && op.Files[i-1].Path >= f.Path ||
			f.Before != sha256.Sum256(f.Original) || f.Before == f.After {
			return false
		}
	}
	return true
}

func (g *Grant) save(j journal) error {
	return saveJournal(g.state, j)
}

func saveJournal(state *os.File, j journal) error {
	temp := "record-" + rand.Text()
	if op := j.Pending; op != nil && op.payload != ([32]byte{}) {
		data, err := op.progressBytes()
		if err != nil {
			return err
		}
		if err = writeChecked(state, temp, data); err != nil {
			return err
		}
	} else if err := writeRecord(state, temp, j); err != nil {
		return err
	}
	fd := int(state.Fd())
	if err := unix.Renameat(fd, temp, fd, journalName); err != nil {
		_ = unix.Unlinkat(fd, temp, 0)
		return err
	}
	if err := state.Sync(); err != nil {
		return err
	}
	// Only a durable, self-contained successor releases the old payload.
	if j.Pending == nil {
		_ = unix.Unlinkat(fd, payloadName, 0)
	}
	return nil
}

// Return the identity that must arrive at the destination after replacement.
func storeFile(dir *os.File, name string, data []byte, mode uint32) (unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return st, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	ok := false
	defer func() {
		if !ok {
			_ = unix.Unlinkat(int(dir.Fd()), name, 0)
		}
	}()
	if err := f.Chmod(os.FileMode(mode & 0777)); err != nil {
		return st, err
	}
	if _, err := f.Write(data); err != nil {
		return st, err
	}
	if err := f.Sync(); err != nil {
		return st, err
	}
	if err := unix.Fstat(fd, &st); err != nil {
		return st, err
	}
	got, err := io.ReadAll(io.NewSectionReader(f, 0, st.Size))
	if err != nil || !bytes.Equal(got, data) {
		return st, errors.New("staged bytes differ")
	}
	ok = true
	return st, nil
}
