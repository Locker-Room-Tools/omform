//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestExecuteStdio(t *testing.T) {
	const fixture = "../../research/probes/roslyn/fixture"
	before := snapshot(t, fixture)
	bin := buildWithWorker(t)
	if len(before) != 8 {
		t.Fatalf("expected eight fixture files, got %d", len(before))
	}
	checkSource := func(t *testing.T) {
		t.Helper()
		if !maps.Equal(before, snapshot(t, fixture)) {
			t.Fatal("original checkout changed")
		}
	}
	// Child sessions must close stdin before their processes are cancelled.
	ctx := t.Context()
	start := func(t *testing.T) (*mcp.ClientSession, string) {
		tmp := t.TempDir()
		cmd := exec.CommandContext(ctx, bin, "fixture")
		cmd.Dir = "../.."
		cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
		cmd.Stderr = os.Stderr
		client := connect(t, &mcp.CommandTransport{Command: cmd})
		entries, err := os.ReadDir(tmp)
		if err != nil || len(entries) != 1 {
			t.Fatalf("fixture run: %v %v", entries, err)
		}
		tree := filepath.Join(tmp, entries[0].Name(), "tree")
		if !maps.Equal(before, snapshot(t, tree)) {
			t.Fatal("unexpected initial copy")
		}
		return client, tree
	}
	t.Run("session", func(t *testing.T) {
		client, tree := start(t)
		typo := strings.Replace(rename, "new_name", "newName", 1)
		t.Log(call(t, client, "rename_symbol", typo, "invalid_arguments"))
		if !maps.Equal(before, snapshot(t, tree)) {
			t.Fatal("invalid arguments changed the copy")
		}
		checkSource(t)
		expected := maps.Clone(before)
		for _, name := range []string{"Library/Measurements.cs", "Consumer/Usage.cs"} {
			src, err := os.ReadFile(filepath.Join(tree, name))
			if err != nil {
				t.Fatal(err)
			}
			expected[name] = sha256.Sum256(bytes.Replace(src, []byte("Measure("), []byte("Compute("), 1))
			if expected[name] == before[name] {
				t.Fatalf("missing expected edit in %s", name)
			}
		}
		raw := call(t, client, "rename_symbol", rename, "")
		var result struct {
			Status, Scope string
			ID            string `json:"operation_id"`
			Files, Edits  int
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Status != "success" || result.ID == "" || result.Scope != "Fixture.slnx" || result.Files != 2 || result.Edits != 2 {
			t.Fatalf("unexpected result %s", raw)
		}
		if !maps.Equal(expected, snapshot(t, tree)) {
			t.Fatal("unexpected project bytes after execution")
		}
		t.Log(raw)
		checkSource(t)
		buildResult(t, tree, "Fixture.slnx", expected)
		checkSource(t)
		call(t, client, "rename_symbol", rename, "symbol_not_found")
		current := strings.Replace(rename, "Measure(int, int)", "Compute(int, int)", 1)
		call(t, client, "rename_symbol", strings.Replace(current, `"Compute"`, `"bad name"`, 1), "invalid_name")
		if !maps.Equal(expected, snapshot(t, tree)) {
			t.Fatal("unexpected changes before Undo")
		}
		args := `{"operation_id":"` + result.ID + `"}`
		got := call(t, client, "undo", args, "")
		t.Log(got)
		if got != `{"files":2,"operation_id":"`+result.ID+`","status":"success"}` {
			t.Fatal(got)
		}
		if !maps.Equal(before, snapshot(t, tree)) {
			t.Fatal("Undo did not restore the clean fixture")
		}
		checkSource(t)
		call(t, client, "undo", args, "not_latest_operation")
		if !maps.Equal(before, snapshot(t, tree)) {
			t.Fatal("reused ID changed the copy")
		}
	})
	t.Run("ambiguous", func(t *testing.T) {
		client, tree := start(t)
		path := filepath.Join(tree, "Library/Measurements.cs")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		data = bytes.Replace(data, []byte("\n}"), []byte("\n    public static int Measure(int a, int b) => 0;\n}"), 1)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		current := snapshot(t, tree)
		t.Log(call(t, client, "rename_symbol", rename, "ambiguous_target"))
		call(t, client, "change_signature", signature, "ambiguous_target")
		if !maps.Equal(current, snapshot(t, tree)) {
			t.Fatal("ambiguous target changed the copy")
		}
		checkSource(t)
	})
	t.Run("stale", func(t *testing.T) {
		dir := t.TempDir()
		dotnet, err := exec.LookPath("dotnet")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Dir(dotnet), filepath.Join(dir, "runtime")); err != nil {
			t.Fatal(err)
		}
		// Inject the caller after capture and before the real worker reads its snapshot.
		const script = `#!/bin/sh
set -eu
dir=${0%/*}
/bin/cat "$dir/incoming" > "$dir/tree/Consumer/Other.cs"
exec "$dir/runtime/dotnet" "$@"
`
		if err := os.WriteFile(filepath.Join(dir, "dotnet"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		client, tree := start(t)
		if err := os.Symlink(tree, filepath.Join(dir, "tree")); err != nil {
			t.Fatal(err)
		}
		const other = "Consumer/Other.cs"
		data, err := os.ReadFile(filepath.Join(tree, other))
		if err != nil {
			t.Fatal(err)
		}
		data = bytes.Replace(data, []byte("=> 0;"), []byte("=> Measurements.Measure(8, 2);"), 1)
		if err := os.WriteFile(filepath.Join(dir, "incoming"), data, 0600); err != nil {
			t.Fatal(err)
		}
		expected := maps.Clone(before)
		expected[other] = sha256.Sum256(data)
		t.Log(call(t, client, "rename_symbol", rename, "stale"))
		if expected[other] == before[other] || !maps.Equal(expected, snapshot(t, tree)) {
			t.Fatal("expected only the injected caller to change")
		}
		checkSource(t)
	})
	t.Run("restart", func(t *testing.T) { undoAfterRestart(t, bin, fixture) })
	checkSource(t)
}

// Keep the same grant alive while replacing the stdio process.
func undoAfterRestart(t *testing.T, bin, fixture string) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(base, "omform-restart")
	tree, state := filepath.Join(run, "tree"), filepath.Join(run, "state")
	if err := os.MkdirAll(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.CopyFixture(tree, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	var handles []*os.File
	for _, path := range []string{run, tree, state} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		handles = append(handles, f)
	}
	if err := workspace.Initialize(handles[0], handles[1], handles[2]); err != nil {
		t.Fatal(err)
	}
	// Each subtest closes its MCP session before the harness releases the process.
	ctx := t.Context()
	start := func(t *testing.T) *mcp.ClientSession {
		cmd := exec.CommandContext(ctx, bin)
		cmd.Dir, cmd.ExtraFiles, cmd.Stderr = base, handles, os.Stderr
		cmd.Env = append(os.Environ(), "OMFORM_RUN="+run)
		return connect(t, &mcp.CommandTransport{Command: cmd})
	}
	path := filepath.Join(tree, "Consumer/Usage.cs")
	write := func(data []byte) {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write(append(read(), []byte("// saved before rename\r\n")...))
	original := snapshot(t, tree)
	var result struct {
		ID string `json:"operation_id"`
	}
	t.Run("rename", func(t *testing.T) {
		raw := call(t, start(t), "rename_symbol", rename, "")
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result.ID == "" {
			t.Fatal(raw)
		}
	})
	t.Setenv("PATH", base)
	args := `{"operation_id":"` + result.ID + `"}`
	t.Run("restore without worker or git", func(t *testing.T) {
		client := start(t)
		renamed := read()
		write(append(bytes.Clone(renamed), []byte("// later edit\n")...))
		current := snapshot(t, tree)
		got := call(t, client, "undo", args, "undo_conflict")
		if got != `{"paths":["Consumer/Usage.cs"],"reason":"undo_conflict","status":"failed"}` || !maps.Equal(current, snapshot(t, tree)) {
			t.Fatal(got)
		}
		write(renamed)
		call(t, client, "undo", args, "")
	})
	t.Run("consumed", func(t *testing.T) {
		call(t, start(t), "undo", args, "not_latest_operation")
	})
	if !maps.Equal(original, snapshot(t, tree)) {
		t.Fatal("restored tree differs after restart")
	}
}

func buildWithWorker(t *testing.T) string {
	t.Helper()
	bin := buildHost(t)
	engine, err := filepath.Abs("../../engines/roslyn/bin/Release/net10.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(engine, filepath.Join(filepath.Dir(bin), "roslyn")); err != nil {
		t.Fatal(err)
	}
	return bin
}

func createApp(t *testing.T, root string) {
	t.Helper()
	const project = "src/Orders.slnx"
	if err := os.MkdirAll(filepath.Join(root, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		project:          `<Solution><Project Path="Api.csproj"/></Solution>`,
		"Second.sln":     "not a solution",
		"src/Api.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup></Project>`,
		"src/Order.cs":   "class Order {}",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestServeTrustedSolution(t *testing.T) {
	bin := buildWithWorker(t)
	t.Setenv("HOME", t.TempDir())
	parent := t.TempDir()
	root := filepath.Join(parent, "my app")
	const project = "src/Orders.slnx"
	createApp(t, root)
	before := snapshot(t, parent)
	bad := exec.CommandContext(t.Context(), bin, "serve", "--trust-solution", "Second.sln", "--root", root)
	var stderr bytes.Buffer
	bad.Stderr = &stderr
	if out, err := bad.Output(); err == nil || len(out) != 0 || !strings.HasPrefix(stderr.String(), "incomplete_project: Verify the selected entry") || !maps.Equal(before, snapshot(t, parent)) {
		t.Fatalf("expected clean refusal: %v %s %s", err, out, stderr.String())
	}

	cmd := exec.CommandContext(t.Context(), bin, "serve", "--trust-solution", project, "--root", root)
	cmd.Dir = parent
	cmd.Stderr = os.Stderr
	moved := filepath.Join(parent, "old")
	t.Run("bound", func(t *testing.T) {
		client := connect(t, &mcp.CommandTransport{Command: cmd})
		args := strings.Replace(rename, "Library/Measurements.cs", "src/Order.cs", 1)
		call(t, client, "rename_symbol", args, "unsupported")
		call(t, client, "undo", undo, "unsupported")
		call(t, client, "rename_symbol", strings.Replace(args, "src/Order.cs", "../Outside.cs", 1), "unauthorized")
		call(t, client, "rename_symbol", strings.Replace(args, "{", `{"solution":"Second.sln",`, 1), "invalid_arguments")
		if !maps.Equal(before, snapshot(t, parent)) {
			t.Fatal("session changed inputs")
		}
		if err := os.Rename(root, moved); err != nil {
			t.Fatal(err)
		}
		createApp(t, root)
		after := snapshot(t, parent)
		call(t, client, "rename_symbol", args, "unauthorized")
		call(t, client, "undo", undo, "unauthorized")
		if !maps.Equal(after, snapshot(t, parent)) {
			t.Fatal("replaced root changed during refusal")
		}
	})
	if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatalf("host exit: %v", cmd.ProcessState)
	}
}

func buildResult(t *testing.T, tree, solution string, expected map[string][32]byte) {
	t.Helper()
	// MSBuild creates obj and bin directories outside the checked tree.
	build, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(build, os.DirFS(tree)); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(expected, snapshot(t, build)) {
		t.Fatal("build copy differs from the verified result")
	}
	cmd := exec.CommandContext(t.Context(), "dotnet", "build", filepath.Join(build, solution), "-c", "Release", "--nologo", "-warnaserror")
	output, err := cmd.CombinedOutput()
	t.Log(string(output))
	if err != nil {
		t.Fatal(err)
	}
}

func TestServeWorktreeRestart(t *testing.T) {
	bin := buildWithWorker(t)
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	createApp(t, root)
	if err := exec.CommandContext(t.Context(), "git", "init", "-q", root).Run(); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	host := func(path string) *exec.Cmd {
		return exec.CommandContext(ctx, bin, "serve", "--root", path, "--trust-solution", "src/Orders.slnx")
	}

	// Keep both inputs open. Only the losing host can exit before EOF.
	var inputs [2]io.WriteCloser
	var logs [2]bytes.Buffer
	exited := make(chan int, 2)
	for i, path := range []string{root, alias} {
		cmd := host(path)
		cmd.Stderr = &logs[i]
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		inputs[i] = in
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() {
			if err := cmd.Wait(); err != nil {
				exited <- i
			} else {
				exited <- -1
			}
		}()
	}
	loser := <-exited
	if loser < 0 || !strings.Contains(logs[loser].String(), "cannot acquire exclusive worktree lock") {
		t.Fatalf("expected one lock refusal, got %d", loser)
	}
	if err := inputs[1-loser].Close(); err != nil {
		t.Fatal(err)
	}
	if i := <-exited; i != -1 {
		t.Fatalf("winner failed: %s", logs[i].String())
	}

	state := filepath.Join(home, ".sifilis")
	files, err := filepath.Glob(filepath.Join(state, "*", "journal"))
	if err != nil || len(files) != 1 {
		t.Fatalf("expected a single journal: %v %v", files, err)
	}
	check := func(reason string) {
		t.Run(reason, func(t *testing.T) {
			records := snapshot(t, state)
			client := connect(t, &mcp.CommandTransport{Command: host(alias)})
			args := strings.Replace(rename, "Library/Measurements.cs", "src/Order.cs", 1)
			call(t, client, "rename_symbol", args, reason)
			call(t, client, "undo", undo, reason)
			if !maps.Equal(records, snapshot(t, state)) {
				t.Fatal("restart changed journal evidence")
			}
		})
	}
	check("unsupported")
	if !maps.Equal(before, snapshot(t, root)) {
		t.Fatal("admission changed checkout")
	}
	if err := os.Remove(files[0]); err != nil {
		t.Fatal(err)
	}
	// A broken project must not mask a lost journal.
	if err := os.WriteFile(filepath.Join(root, "src/Api.csproj"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	before = snapshot(t, root)
	check("recovery_required")
	if !maps.Equal(before, snapshot(t, root)) {
		t.Fatal("refusal changed checkout")
	}
}
