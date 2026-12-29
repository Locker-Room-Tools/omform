//go:build integration

package main

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDisposableSolution(t *testing.T) {
	const solution = "solutions/Store.slnx"
	const target = "domain/Orders.cs"
	const caller = "web/Endpoints/Post.cs"
	const local = "web/Local.cs"
	const settings = `<Project><PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup></Project>`
	const args = `{"file":"domain/Orders.cs","symbol":"Orders.Process(int)","new_name":"ProcessOrder"}`
	const service = `public static class Orders
{
    public static int Process(int id) => id;
    public static int Process(string name) => name.Length;
}
`
	const post = `class Post {
    public string Label => "Orders.Process(42)";
    public int Run() => Orders.Process(42) + Orders.Process("abc"); // Orders.Process(42)
}
`
	dir := t.TempDir()
	root, tmp := filepath.Join(dir, "source checkout"), filepath.Join(dir, "runs")
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		solution:                `<Solution><Project Path="../domain/Model.csproj"/><Project Path="../web/App.csproj"/></Solution>`,
		"Directory.Build.props": settings,
		"domain/Model.csproj":   `<Project Sdk="Microsoft.NET.Sdk"/>`,
		"web/App.csproj":        `<Project Sdk="Microsoft.NET.Sdk"><ItemGroup><ProjectReference Include="../domain/Model.csproj"/><Compile Remove="Excluded.cs"/></ItemGroup></Project>`,
		"web/Excluded.cs":       "#error excluded",
		target:                  service,
		caller:                  post,
		local:                   "// existing local edit\n",
	} {
		write(filepath.Join(root, path), data)
	}
	initial := snapshot(t, root)
	if out, err := exec.CommandContext(t.Context(), "git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	original := snapshot(t, root)
	if err := os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	// Inject the external edit at worker launch, strictly after both captures.
	script := `#!/bin/sh
set -eu
dir=$(dirname "$0")
if test -f "$dir/incoming"; then
    mv "$dir/incoming" "$dir/session/web/Local.cs"
fi
PATH=${PATH#*:} exec dotnet "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "dotnet"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), buildWithWorker(t), "disposable", "--root", root, "--trust-solution", solution)
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "PATH="+dir+":"+os.Getenv("PATH"))
	cmd.Stderr = os.Stderr
	t.Run("session", func(t *testing.T) {
		client := connect(t, &mcp.CommandTransport{Command: cmd})
		entries, err := os.ReadDir(tmp)
		if err != nil || len(entries) != 1 {
			t.Fatalf("disposable runs: %v %v", entries, err)
		}
		tree := filepath.Join(tmp, entries[0].Name(), "tree")
		if err := os.Symlink(tree, filepath.Join(dir, "session")); err != nil {
			t.Fatal(err)
		}
		check := func(want map[string][32]byte) {
			t.Helper()
			if !maps.Equal(want, snapshot(t, tree)) {
				t.Fatal("unexpected disposable contents")
			}
			if !maps.Equal(original, snapshot(t, root)) {
				t.Fatal("source checkout changed")
			}
		}
		check(initial)
		t.Log(call(t, client, "rename_symbol", strings.Replace(args, "new_name", "newName", 1), "invalid_arguments"))
		check(initial)
		raw := call(t, client, "rename_symbol", args, "")
		t.Log(raw)
		var result struct {
			Status, Scope string
			ID            string `json:"operation_id"`
			Files, Edits  int
		}
		if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Status != "success" || result.ID == "" || result.Scope != solution || result.Files != 2 || result.Edits != 2 {
			t.Fatal(raw)
		}
		expected := maps.Clone(initial)
		expected[target] = sha256.Sum256([]byte(`public static class Orders
{
    public static int ProcessOrder(int id) => id;
    public static int Process(string name) => name.Length;
}
`))
		expected[caller] = sha256.Sum256([]byte(`class Post {
    public string Label => "Orders.Process(42)";
    public int Run() => Orders.ProcessOrder(42) + Orders.Process("abc"); // Orders.Process(42)
}
`))
		check(expected)
		buildResult(t, tree, solution, expected)
		check(expected)
		undoArgs := `{"operation_id":"` + result.ID + `"}`
		changed := maps.Clone(expected)
		changed["Directory.Build.props"] = sha256.Sum256([]byte(settings + "\n"))
		write(filepath.Join(tree, "Directory.Build.props"), settings+"\n")
		call(t, client, "undo", undoArgs, "undo_conflict")
		check(changed)
		write(filepath.Join(tree, "Directory.Build.props"), settings)
		call(t, client, "undo", undoArgs, "")
		check(initial)

		duplicate := strings.Replace(service, "Process(string name) => name.Length", "Process(int value) => value", 1)
		write(filepath.Join(tree, target), duplicate)
		ambiguous := maps.Clone(initial)
		ambiguous[target] = sha256.Sum256([]byte(duplicate))
		t.Log(call(t, client, "rename_symbol", args, "ambiguous_target"))
		check(ambiguous)
		write(filepath.Join(tree, target), service)

		const extra = "class Local { int Run() => Orders.Process(1); }"
		write(filepath.Join(dir, "incoming"), extra)
		stale := maps.Clone(initial)
		stale[local] = sha256.Sum256([]byte(extra))
		t.Log(call(t, client, "rename_symbol", args, "stale"))
		check(stale)
	})
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 || !maps.Equal(original, snapshot(t, root)) {
		t.Fatalf("unexpected state after shutdown: %v %v", entries, err)
	}
}
