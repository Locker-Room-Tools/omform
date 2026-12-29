//go:build integration && darwin && arm64 && cgo

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestServeWorktreeRename(t *testing.T) {
	checkWorktreeRename(t, buildWithWorker(t))
}

func checkWorktreeRename(t *testing.T, bin string) {
	const fixture = "../../research/probes/roslyn/fixture"
	root := filepath.Join(t.TempDir(), "existing checkout")
	t.Setenv("HOME", t.TempDir())
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(workspace.CopyFixture(root, os.DirFS(fixture)))
	must(exec.CommandContext(t.Context(), "git", "init", "-q", root).Run())
	for _, dir := range []string{"Consumer/bin", "Library/obj"} {
		must(os.Mkdir(filepath.Join(root, dir), 0755))
		must(os.WriteFile(filepath.Join(root, dir, "ignored.cs"), []byte("#error build output"), 0600))
	}
	const caller = "Consumer/Usage.cs"
	path := filepath.Join(root, caller)
	data, err := os.ReadFile(path)
	must(err)
	must(os.WriteFile(path, append(data, []byte("// local work\n")...), 0640))
	must(os.Chmod(path, 0640))
	before := snapshot(t, root)
	expected := maps.Clone(before)
	for _, p := range []string{caller, "Library/Measurements.cs"} {
		data, err := os.ReadFile(filepath.Join(root, p))
		must(err)
		expected[p] = sha256.Sum256(bytes.Replace(data, []byte("Measure("), []byte("Compute("), 1))
	}
	ctx := t.Context()
	start := func(t *testing.T) *mcp.ClientSession {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", "Fixture.slnx", "--allow-writes")
		cmd.Stderr = os.Stderr
		return connect(t, &mcp.CommandTransport{Command: cmd})
	}
	var result struct {
		ID           string `json:"operation_id"`
		Files, Edits int
	}
	t.Run("apply", func(t *testing.T) {
		client := start(t)
		extra := filepath.Join(root, "Consumer", "Added.cs")
		if err := os.WriteFile(extra, []byte("class Added {}"), 0600); err != nil {
			t.Fatal(err)
		}
		drifted := snapshot(t, root)
		call(t, client, "rename_symbol", rename, "stale")
		if !maps.Equal(drifted, snapshot(t, root)) {
			t.Fatal("changed files after membership drift")
		}
		if err := os.Remove(extra); err != nil {
			t.Fatal(err)
		}
		raw := call(t, client, "rename_symbol", rename, "")
		if json.Unmarshal([]byte(raw), &result) != nil || result.ID == "" || result.Files != 2 || result.Edits != 2 || !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal(raw)
		}
		t.Log(raw)
	})
	if t.Failed() {
		return
	}
	st, err := os.Stat(path)
	must(err)
	if st.Mode().Perm() != 0640 {
		t.Fatal(st.Mode())
	}
	args := `{"operation_id":"` + result.ID + `"}`
	const other = "Consumer/Other.cs"
	otherBytes, err := os.ReadFile(filepath.Join(root, other))
	must(err)
	later := append(otherBytes, []byte("// later edit outside both destinations\n")...)
	must(os.WriteFile(filepath.Join(root, other), later, 0600))
	before[other] = sha256.Sum256(later)
	expected[other] = sha256.Sum256(later)

	const second = "Library/Measurements.cs"
	target := filepath.Join(root, second)
	post, err := os.ReadFile(target)
	must(err)
	must(os.WriteFile(target, append(bytes.Clone(post), '\n'), 0600))
	formatted := snapshot(t, root)
	noTools := t.TempDir()
	t.Run("formatter conflict without Git or worker", func(t *testing.T) {
		t.Setenv("PATH", noTools)
		client := start(t)
		raw := call(t, client, "undo", args, "undo_conflict")
		if raw != `{"paths":["Library/Measurements.cs"],"reason":"undo_conflict","status":"failed"}` || !maps.Equal(formatted, snapshot(t, root)) {
			t.Fatal(raw)
		}
	})
	must(os.WriteFile(target, post, 0600))
	t.Run("restore without Git or worker", func(t *testing.T) {
		t.Setenv("PATH", noTools)
		client := start(t)
		call(t, client, "undo", undo, "not_latest_operation")
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("wrong ID changed the tree")
		}
		raw := call(t, client, "undo", args, "")
		if raw != `{"files":2,"operation_id":"`+result.ID+`","status":"success"}` || !maps.Equal(before, snapshot(t, root)) {
			t.Fatal(raw)
		}
		t.Log(raw)
	})
	st, err = os.Stat(path)
	must(err)
	if st.Mode().Perm() != 0640 {
		t.Fatal(st.Mode())
	}
	t.Run("consumed after restart", func(t *testing.T) {
		t.Setenv("PATH", noTools)
		call(t, start(t), "undo", args, "not_latest_operation")
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("consumed ID changed the tree")
		}
	})
	t.Run("fresh evaluation on next rename", func(t *testing.T) {
		client := start(t)
		raw := call(t, client, "rename_symbol", rename, "")
		var next struct {
			ID string `json:"operation_id"`
		}
		if json.Unmarshal([]byte(raw), &next) != nil || next.ID == "" || next.ID == result.ID || !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal(raw)
		}
		call(t, client, "undo", args, "not_latest_operation")
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("old ID changed the next result")
		}
	})
}
