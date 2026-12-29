//go:build integration && darwin && arm64 && cgo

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

	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSignatureWorktree(t *testing.T) {
	bin := buildWithWorker(t)
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "store")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(workspace.CopyFixture(root, os.DirFS("../../research/probes/roslyn/fixture")))
	const lib = "Library/Measurements.cs"
	const app = "Consumer/Usage.cs"
	const source = `public static class Orders {
    public static int Send(in int id, int retries = 2) => id - retries;
    public static int Send(string retries) => retries.Length;
    public static int Send(long delay) => 77;
    public static int Read(int n) => n;
    public static int Pick(int retries) => retries;
    public static int Pick(long attempts) => 42;
    public static int Combine(int a, int unused, int b, int scale = 2) => (10 * a + b) * scale;
    public static int Drop(int a, int unused) => a;
    public static int Drop(long a) => 42;
}
`
	const caller = `class Usage {
    static string trace = "";
    static int Next(int n) { trace += n; return n; }
    static int Main() {
        int first = Orders.Combine(Next(1), 0, Next(2), Next(3));
        int second = Orders.Combine(b: Next(4), unused: 5, a: Next(6));
        if (first != 36 || second != 128 || trace != "12346" || Orders.Drop(1) != 42) return 1;
        int retries = 4;
        if (Orders.Read(retries) != 4) return 1;
        return Orders.Send(retries: retries, id: 9) == 5 && Orders.Send(9, 3) == 6 &&
            Orders.Send(9) == 7 && Orders.Send(retries: "abc") == 3 &&
            Orders.Pick(attempts: 1) == 42 ? 0 : 1;
    }
}
`
	project := filepath.Join(root, "Consumer/Consumer.csproj")
	data, err := os.ReadFile(project)
	must(err)
	must(os.WriteFile(project, []byte(strings.Replace(string(data), "<PropertyGroup>", "<PropertyGroup><OutputType>Exe</OutputType>", 1)), 0600))
	must(os.WriteFile(filepath.Join(root, lib), []byte(source), 0600))
	must(os.WriteFile(filepath.Join(root, app), []byte(caller), 0600))
	before := snapshot(t, root)
	expected := maps.Clone(before)
	expected[lib] = sha256.Sum256([]byte(strings.Replace(source, "retries = 2) => id - retries", "attempts = 2) => id - attempts", 1)))
	expected[app] = sha256.Sum256([]byte(strings.Replace(caller, "retries: retries", "attempts: retries", 1)))
	verify := func() {
		t.Helper()
		dir := t.TempDir()
		must(os.CopyFS(dir, os.DirFS(root)))
		cmd := exec.CommandContext(t.Context(), "dotnet", "run", "--project", "Consumer", "-c", "Release")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("behavior: %v %s", err, out)
		}
	}
	verify()
	ctx := t.Context()
	start := func(t *testing.T) *mcp.ClientSession {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", "Fixture.slnx", "--allow-writes")
		cmd.Stderr = os.Stderr
		return connect(t, &mcp.CommandTransport{Command: cmd})
	}
	const args = `{"file":"Library/Measurements.cs","symbol":"Orders.Send(in int, int)","changes":[{"rename":"retries","to":"attempts"}]}`
	var receipt struct {
		ID           string `json:"operation_id"`
		Files, Edits int
	}
	t.Run("apply", func(t *testing.T) {
		c := start(t)
		for _, tc := range []struct{ from, to, reason string }{
			{"attempts", "id", "signature_conflict"},
			{"attempts", "not valid", "invalid_name"},
			{"retries", "unknown", "symbol_not_found"},
			{"Send(in int, int)", "Pick(int)", "signature_conflict"},
			{`"to":"attempts"}`, `"to":"attempts"},{"remove":"id"}`, "signature_conflict"},
		} {
			t.Log(call(t, c, "change_signature", strings.Replace(args, tc.from, tc.to, 1), tc.reason))
			if !maps.Equal(before, snapshot(t, root)) {
				t.Fatal("refusal changed tree")
			}
		}
		got := call(t, c, "change_signature", args, "")
		t.Log(got)
		must(json.Unmarshal([]byte(got), &receipt))
		if receipt.ID == "" || receipt.Files != 2 || receipt.Edits != 3 || !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("wrong edits", got)
		}
		call(t, c, "change_signature", args, "symbol_not_found")
	})
	if t.Failed() {
		return
	}
	verify()
	t.Run("restart", func(t *testing.T) {
		c := start(t)
		call(t, c, "undo", `{"operation_id":"`+receipt.ID+`"}`, "")
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("undo mismatch")
		}
	})

	if t.Failed() {
		return
	}
	const ordered = `{"file":"Library/Measurements.cs","symbol":"Orders.Combine(int, int, int, int)","changes":[{"rename":"b","to":"right"},{"move":"right","position":0},{"remove":"unused"}]}`
	t.Run("ordered", func(t *testing.T) {
		c := start(t)
		for _, tc := range []struct{ args, reason string }{
			{strings.Replace(ordered, `"position":0`, `"position":4`, 1), "signature_conflict"},
			{strings.Replace(ordered, `"move":"right"`, `"move":"b"`, 1), "symbol_not_found"},
			{strings.Replace(ordered, `"remove":"unused"`, `"remove":"a"`, 1), "signature_conflict"},
			{`{"file":"Library/Measurements.cs","symbol":"Orders.Drop(int, int)","changes":[{"remove":"unused"}]}`, "signature_conflict"},
		} {
			call(t, c, "change_signature", tc.args, tc.reason)
			if !maps.Equal(before, snapshot(t, root)) {
				t.Fatal("failed edit changed tree")
			}
		}
		got := call(t, c, "change_signature", ordered, "")
		t.Log(got)
		receipt.ID = ""
		if err := json.Unmarshal([]byte(got), &receipt); err != nil || receipt.ID == "" || receipt.Files != 2 {
			t.Fatal(got)
		}
		libWant := strings.Replace(source, "int a, int unused, int b, int scale = 2) => (10 * a + b)", "int right, int a, int scale = 2) => (10 * a + right)", 1)
		appWant := strings.NewReplacer("Next(1), 0, Next(2), Next(3)", "a: Next(1), right: Next(2), scale: Next(3)", "b: Next(4), unused: 5, a:", "right: Next(4), a:").Replace(caller)
		expected[lib] = sha256.Sum256([]byte(libWant))
		expected[app] = sha256.Sum256([]byte(appWant))
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("unexpected ordered edits")
		}
	})
	if t.Failed() {
		return
	}
	verify()
	t.Run("undo ordered", func(t *testing.T) {
		c := start(t)
		call(t, c, "undo", `{"operation_id":"`+receipt.ID+`"}`, "")
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("ordered Undo mismatch")
		}
	})
	const typed = `{"file":"Library/Measurements.cs","symbol":"Orders.Read(int)","changes":[{"return_type":"long"},{"modifiers":"n","set":["ref"]}]}`
	t.Run("return and ref", func(t *testing.T) {
		c := start(t)
		got := call(t, c, "change_signature", typed, "")
		receipt.ID = ""
		if err := json.Unmarshal([]byte(got), &receipt); err != nil || receipt.ID == "" || receipt.Files != 2 || receipt.Edits != 3 {
			t.Fatal(got)
		}
		expected[lib] = sha256.Sum256([]byte(strings.Replace(source, "int Read(int n)", "long Read(ref int n)", 1)))
		expected[app] = sha256.Sum256([]byte(strings.Replace(caller, "Read(retries)", "Read(ref retries)", 1)))
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("unexpected typed edits")
		}
	})
	if t.Failed() {
		return
	}
	verify()
	t.Run("unsupported preserves Undo", func(t *testing.T) {
		c := start(t)
		bad := strings.NewReplacer("Read(int)", "Read(ref int)", `"long"`, `"string"`, `["ref"]`, `["ref","out"]`).Replace(typed)
		call(t, c, "change_signature", bad, "unsupported")
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("partial signature")
		}
		call(t, c, "undo", `{"operation_id":"`+receipt.ID+`"}`, "")
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("typed Undo mismatch")
		}
	})
}

func TestAddParameterWorktree(t *testing.T) {
	bin := buildWithWorker(t)
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "store")
	if err := workspace.CopyFixture(root, os.DirFS("../../research/probes/roslyn/fixture")); err != nil {
		t.Fatal(err)
	}
	const lib = "Library/Measurements.cs"
	const app = "Consumer/Usage.cs"
	const source = "public static class Api { public static int Read(int id) => id; }"
	const caller = `class Usage {
    int A(int timeout) => Api.Read(1);
    int B() => Api.Read(2);
    int Existing() => missing;
}`
	for path, text := range map[string]string{lib: source, app: caller} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before := snapshot(t, root)
	ctx := t.Context()
	start := func(t *testing.T) *mcp.ClientSession {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", "Fixture.slnx", "--allow-writes")
		cmd.Stderr = os.Stderr
		return connect(t, &mcp.CommandTransport{Command: cmd})
	}
	const args = `{"file":"Library/Measurements.cs","symbol":"Api.Read(int)","changes":[{"add":"timeout","type":"int","position":0}]}`
	var receipt struct {
		ID          string `json:"operation_id"`
		Diagnostics struct {
			Errors int
			Paths  []string
			Groups [][]json.RawMessage
		}
	}
	t.Run("apply", func(t *testing.T) {
		c := start(t)
		bad := strings.Replace(args, `"position":0`, `"default":"30","argument":"timeout"`, 1)
		failure := call(t, c, "change_signature", bad, "signature_conflict")
		t.Log(failure)
		if !strings.Contains(failure, "CS0103") || !strings.Contains(failure, app) || !strings.Contains(failure, `[[0,3,20]]`) || !strings.Contains(failure, `"errors":1`) || !maps.Equal(before, snapshot(t, root)) {
			t.Fatal(failure)
		}
		got := call(t, c, "change_signature", args, "")
		t.Log(got)
		if err := json.Unmarshal([]byte(got), &receipt); err != nil {
			t.Fatal(err)
		}
		d := receipt.Diagnostics
		if receipt.ID == "" || d.Errors != 2 || len(d.Paths) != 1 || d.Paths[0] != app || len(d.Groups) != 1 || len(d.Groups[0]) != 3 || string(d.Groups[0][0]) != `"CS7036"` || string(d.Groups[0][2]) != `[[0,2,31],[0,3,20]]` {
			t.Fatal(got)
		}
		expected := maps.Clone(before)
		expected[lib] = sha256.Sum256([]byte(strings.Replace(source, "Read(int id)", "Read(int timeout, int id)", 1)))
		expected[app] = sha256.Sum256([]byte(strings.ReplaceAll(caller, "Api.Read(", "Api.Read(id: ")))
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("unexpected argument or placeholder")
		}
	})
	if t.Failed() {
		return
	}
	t.Run("restart", func(t *testing.T) {
		call(t, start(t), "undo", `{"operation_id":"`+receipt.ID+`"}`, "")
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("Undo mismatch")
		}
	})
	t.Run("conversion diagnostics", func(t *testing.T) {
		c := start(t)
		got := call(t, c, "change_signature", `{"file":"Library/Measurements.cs","symbol":"Api.Read(int)","changes":[{"return_type":"string"}]}`, "")
		receipt.ID = ""
		if err := json.Unmarshal([]byte(got), &receipt); err != nil || receipt.ID == "" || receipt.Diagnostics.Errors != 3 || !strings.Contains(got, "CS0029") || strings.Contains(got, "CS0103") {
			t.Fatal(got)
		}
		expected := maps.Clone(before)
		expected[lib] = sha256.Sum256([]byte(strings.Replace(source, "int Read", "string Read", 1)))
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("unexpected conversion edits")
		}
		call(t, c, "undo", `{"operation_id":"`+receipt.ID+`"}`, "")
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("conversion Undo mismatch")
		}
	})
}
