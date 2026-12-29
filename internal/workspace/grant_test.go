//go:build darwin || linux

package workspace

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"golang.org/x/sys/unix"
)

const sourcePath = "Library/Measurements.cs"

func TestGrantCapturesWholeFixture(t *testing.T) {
	run, tree, state := fixtureHandles(t, t.TempDir())
	grant := bindFixture(t, run, tree, state)
	snapshot, err := grant.Capture()
	must(t, err)
	files := []string{
		"Fixture.slnx", "LibraryOnly.slnx", "Consumer/Consumer.csproj", "Consumer/Other.cs",
		"Consumer/Spare.cs", "Consumer/Usage.cs", "Library/Library.csproj", sourcePath,
	}
	dirs := []string{"Library", "Consumer"}
	if len(snapshot) != len(files)+len(dirs) {
		t.Fatalf("Capture returned %d entries, want %d", len(snapshot), len(files)+len(dirs))
	}
	for _, name := range append(files, dirs...) {
		path := filepath.Join(tree.Name(), name)
		var stat unix.Stat_t
		must(t, unix.Lstat(path, &stat))
		entry, found := snapshot[name]
		if !found || entry.Dev != uint64(stat.Dev) || entry.Ino != stat.Ino || entry.Mode != uint32(stat.Mode) {
			t.Fatalf("Capture did not record the identity and mode of %s", name)
		}
		if stat.Mode&unix.S_IFMT == unix.S_IFDIR {
			if entry.Data != nil || entry.Hash != ([32]byte{}) {
				t.Fatalf("Capture recorded file content for directory %s", name)
			}
			continue
		}
		data, err := os.ReadFile(path)
		must(t, err)
		if !bytes.Equal(entry.Data, data) || entry.Hash != sha256.Sum256(data) {
			t.Fatalf("Capture did not record the exact content and digest of %s", name)
		}
	}

	const excluded = "Consumer/Spare.cs"
	changed := []byte("// Updated excluded source\r\n")
	must(t, os.WriteFile(filepath.Join(tree.Name(), excluded), changed, 0600))
	next, err := grant.Capture()
	must(t, err)
	if !bytes.Equal(next[excluded].Data, changed) || next[excluded].Hash != sha256.Sum256(changed) ||
		bytes.Equal(snapshot[excluded].Data, next[excluded].Data) {
		t.Fatal("Capture did not read fresh excluded-source bytes independently")
	}
}

func TestFixtureReadRejectsIdentityChangedAfterInspection(t *testing.T) {
	run, tree, _ := fixtureHandles(t, t.TempDir())
	stat, err := privateDirectory(run)
	must(t, err)
	expected, err := regularFile(tree, "LibraryOnly.slnx", stat)
	must(t, err)
	name := filepath.Join(tree.Name(), "LibraryOnly.slnx")
	data, err := os.ReadFile(name)
	must(t, err)
	must(t, os.Rename(name, filepath.Join(run.Name(), "old.slnx")))
	must(t, os.WriteFile(name, data, 0600))
	if _, err := readFixtureFile(tree, "LibraryOnly.slnx", expected); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("readFixtureFile after replacement = %v, want unauthorized", err)
	}
}

func TestSupportedFilesystemOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires a local APFS directory")
	}
	dir, err := os.Open(t.TempDir())
	must(t, err)
	if !supportedFilesystem(dir) {
		_ = dir.Close()
		t.Fatal("expected the temporary directory to be on writable local APFS")
	}
	must(t, dir.Close())
	if supportedFilesystem(dir) {
		t.Fatal("closed directory has no verifiable filesystem")
	}
}

func TestGrantChecksAndReadsSources(t *testing.T) {
	run, tree, state := fixtureHandles(t, t.TempDir())
	grant := bindFixture(t, run, tree, state)
	for _, path := range []string{"Consumer/Other.cs", "Consumer/Usage.cs"} {
		if _, err := grant.ReadSource(path); err != nil {
			t.Errorf("ReadSource(%q): %v", path, err)
		}
	}
	got, err := grant.ReadSource(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(tree.Name(), sourcePath))
	if err != nil || string(got) != string(want) {
		t.Fatal("ReadSource did not read the granted file")
	}
	for _, path := range []string{"/" + sourcePath, "./" + sourcePath, "Library/../" + sourcePath, "Library//Measurements.cs", `Library\Measurements.cs`, "library/Measurements.cs", "Library/unknown.cs"} {
		if _, err := grant.ReadSource(path); !errors.Is(err, ErrUnauthorized) {
			t.Errorf("ReadSource(%q) = %v, want unauthorized", path, err)
		}
	}
	for _, path := range []string{"Consumer/Spare.cs", "LibraryOnly.slnx", "Library/Library.csproj"} {
		if _, err := grant.ReadSource(path); !errors.Is(err, application.ErrUnsupported) {
			t.Errorf("ReadSource(%q) = %v, want unsupported", path, err)
		}
	}
}

func TestGrantRequiresExclusiveLock(t *testing.T) {
	run, tree, state := fixtureHandles(t, t.TempDir())
	first := bindFixture(t, run, tree, state)
	if second, err := Bind(run, tree, state); !errors.Is(err, ErrUnauthorized) {
		if second != nil {
			_ = second.Close()
		}
		t.Fatalf("second Bind = %v, want unauthorized", err)
	}
	must(t, first.Close())
	if err := first.Check(); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Check after Close = %v, want unauthorized", err)
	}
	bindFixture(t, run, tree, state)
}

func TestGrantRejectsUnrelatedOrCheckoutHandles(t *testing.T) {
	parent := t.TempDir()
	run, tree, state := fixtureHandles(t, parent)
	original, err := os.Open("../../research/probes/roslyn/fixture")
	must(t, err)
	defer original.Close()
	if _, err := Bind(run, original, state); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Bind with original tree = %v, want unauthorized", err)
	}
	_, _, unrelatedState := fixtureHandles(t, parent)
	if _, err := Bind(run, tree, unrelatedState); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Bind with unrelated state = %v, want unauthorized", err)
	}
	must(t, os.WriteFile(filepath.Join(parent, ".git"), []byte("gitdir: elsewhere"), 0644))
	if _, err := Bind(run, tree, state); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Bind within checkout = %v, want unauthorized", err)
	}
}

func TestGrantRejectsChangedBinding(t *testing.T) {
	for _, dir := range []string{"run", "tree", "state"} {
		t.Run(dir, func(t *testing.T) {
			run, tree, state := fixtureHandles(t, t.TempDir())
			grant := bindFixture(t, run, tree, state)
			name := map[string]string{"run": run.Name(), "tree": tree.Name(), "state": state.Name()}[dir]
			must(t, os.Rename(name, name+".old"))
			must(t, os.Mkdir(name, 0700))
			if err := grant.Check(); !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("Check after replacing %s = %v, want unauthorized", dir, err)
			}
		})
	}
}

func TestGrantRejectsUnsafeFixture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, string)
		want   error
	}{
		{"symlink", func(t *testing.T, tree string) {
			path := filepath.Join(tree, "Consumer", "Spare.cs")
			must(t, os.Remove(path))
			must(t, os.Symlink("Other.cs", path))
		}, ErrUnauthorized},
		{"hardlink", func(t *testing.T, tree string) {
			must(t, os.Link(filepath.Join(tree, sourcePath), filepath.Join(t.TempDir(), "linked.cs")))
		}, ErrUnauthorized},
		{"fifo", func(t *testing.T, tree string) {
			path := filepath.Join(tree, sourcePath)
			must(t, os.Remove(path))
			must(t, unix.Mkfifo(path, 0644))
		}, ErrUnauthorized},
		{"nested checkout", func(t *testing.T, tree string) {
			must(t, os.Mkdir(filepath.Join(tree, "Consumer", ".git"), 0700))
		}, ErrUnauthorized},
		{"extra source", func(t *testing.T, tree string) {
			must(t, os.WriteFile(filepath.Join(tree, "Consumer", "New.cs"), nil, 0644))
		}, application.ErrUnsupported},
		{"missing excluded solution", func(t *testing.T, tree string) {
			must(t, os.Remove(filepath.Join(tree, "LibraryOnly.slnx")))
		}, application.ErrUnsupported},
		{"misnamed project directory", func(t *testing.T, tree string) {
			must(t, os.Rename(filepath.Join(tree, "Consumer"), filepath.Join(tree, "Consumer.old")))
			must(t, os.Rename(filepath.Join(tree, "Consumer.old"), filepath.Join(tree, "consumer")))
		}, application.ErrUnsupported},
		{"shared writes", func(t *testing.T, tree string) {
			must(t, os.Chmod(filepath.Join(tree, "Consumer", "Spare.cs"), 0620))
		}, ErrUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run, tree, state := fixtureHandles(t, t.TempDir())
			grant := bindFixture(t, run, tree, state)
			tc.change(t, tree.Name())
			if snapshot, err := grant.Capture(); snapshot != nil || !errors.Is(err, tc.want) {
				t.Fatalf("Capture after %s = %v, want %v and no snapshot", tc.name, err, tc.want)
			}
		})
	}
}

func fixtureHandles(t *testing.T, parent string) (*os.File, *os.File, *os.File) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(parent)
	must(t, err)
	run, err := os.MkdirTemp(parent, "omform-")
	must(t, err)
	tree, state := filepath.Join(run, "tree"), filepath.Join(run, "state")
	must(t, os.Mkdir(state, 0700))
	must(t, CopyFixture(tree, os.DirFS("../../research/probes/roslyn/fixture")))
	open := func(path string) *os.File {
		file, err := os.Open(path)
		must(t, err)
		t.Cleanup(func() { _ = file.Close() })
		return file
	}
	return open(run), open(tree), open(state)
}

func bindFixture(t *testing.T, run, tree, state *os.File) *Grant {
	t.Helper()
	grant, err := Bind(run, tree, state)
	must(t, err)
	t.Cleanup(func() { must(t, grant.Close()) })
	return grant
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
