//go:build integration && darwin && arm64 && cgo

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCLICSharp(t *testing.T) {
	checkCLICSharp(t, buildWithWorker(t))
}

func TestCSharpLoadRefusal(t *testing.T) {
	bin := buildWithWorker(t)
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	const scope = "Example.slnx"
	writeCLIFile(t, filepath.Join(root, scope), []byte(`<Solution><Project Path="Example.csproj"/></Solution>`), 0600)
	writeCLIFile(t, filepath.Join(root, "Example.csproj"), []byte(`<Project Sdk="Microsoft.NET.Sdk"><Import Project="private-name.props"/></Project>`), 0600)
	before := snapshot(t, root)
	got := runCLIReceipt(t, bin, root, scope, "incomplete_project", "rename", "--file", "Example.cs", "--symbol", "Example.Run()", "--new-name", "Start")
	if got.Blocker != "missing_msbuild_import" || !strings.Contains(got.Message, "MSB4019") {
		t.Fatal(got)
	}
	cmd := exec.CommandContext(t.Context(), bin, "serve", "--root", root, "--allow-writes", "--trust-solution", scope)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil || len(out) != 0 || !strings.Contains(stderr.String(), got.Message) || !strings.Contains(stderr.String(), got.Blocker) || strings.Contains(stderr.String(), root) || strings.Contains(stderr.String(), "private-name") {
		t.Fatal(err, string(out), stderr.String())
	}
	checkCLITree(t, root, before)
}

func checkClassRename(t *testing.T, bin string) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	const scope = "Example.slnx"
	const decl = "Library/Widget.cs"
	const caller = "Consumer/Use.cs"
	const source = `namespace Lib {
/// <summary>See <see cref="Widget"/>.</summary>
public class Widget {
 static Widget() {}
 public Widget() {}
 public Widget(int value) : this() {}
 ~Widget() {}
}
public class Taken {}
}
namespace A { class Twin {} }
namespace B { class Twin {} }
`
	const usage = `using Lib;
class Use {
 Widget item = new();
 System.Collections.Generic.List<Widget> items = new() { new Widget(1) };
 string Name => nameof(Widget);
}
`
	const other = `namespace Other { class Widget { public Widget() {} } class Use { Widget item = new Widget(); } }
`
	for path, data := range map[string]string{
		scope:                      `<Solution><Project Path="Library/Library.csproj"/><Project Path="Consumer/Consumer.csproj"/></Solution>`,
		"Library/Library.csproj":   `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup></Project>`,
		"Consumer/Consumer.csproj": `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup><ItemGroup><ProjectReference Include="../Library/Library.csproj"/></ItemGroup></Project>`,
		decl:                       source,
		caller:                     usage + other,
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, path)), 0700); err != nil {
			t.Fatal(err)
		}
		writeCLIFile(t, filepath.Join(root, path), []byte(data), 0600)
	}
	original := snapshot(t, root)
	expected := maps.Clone(original)
	expected[decl] = sha256.Sum256([]byte(strings.ReplaceAll(source, "Widget", "Component")))
	expected[caller] = sha256.Sum256([]byte(strings.ReplaceAll(usage, "Widget", "Component") + other))
	var result cliIntegrationReceipt
	ctx := t.Context()
	t.Run("MCP", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", scope, "--allow-writes")
		c := connect(t, &mcp.CommandTransport{Command: cmd})
		call(t, c, "rename_symbol", `{"file":"Library/Widget.cs","symbol":"type Twin","new_name":"Unique"}`, "ambiguous_target")
		call(t, c, "rename_symbol", `{"file":"Library/Widget.cs","symbol":"type Widget","new_name":"Taken"}`, "rename_conflict")
		call(t, c, "rename_symbol", `{"file":"Library/Widget.cs","symbol":"type Widget()","new_name":"Component"}`, "symbol_not_found")
		checkCLITree(t, root, original)
		text := call(t, c, "rename_symbol", `{"file":"Library/Widget.cs","symbol":"type Widget","new_name":"Component"}`, "")
		if json.Unmarshal([]byte(text), &result) != nil || result.ID == "" || result.Edits != 10 || result.Files != 2 {
			t.Fatal(text)
		}
		checkCLITree(t, root, expected)
	})
	if result.ID == "" {
		return
	}
	runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", result.ID)
	checkCLITree(t, root, original)
	result = runCLIReceipt(t, bin, root, scope, "", "rename", "--file", decl, "--symbol", "type Widget", "--new-name", "Component")
	checkCLITree(t, root, expected)
	runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", result.ID)
	checkCLITree(t, root, original)
}

func checkCLICSharp(t *testing.T, bin string) {
	t.Run("class", func(t *testing.T) { checkClassRename(t, bin) })
	const (
		fixture = "../../research/probes/roslyn/fixture"
		scope   = "Fixture.slnx"
		decl    = "Library/Measurements.cs"
		caller  = "Consumer/Usage.cs"
		other   = "Consumer/Other.cs"
	)
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(t.TempDir(), "sample checkout")
	if err := workspace.CopyFixture(root, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, root)
	rename := runCLIReceipt(t, bin, root, scope, "", "rename",
		"--file", decl, "--symbol", "Measurements.Measure(int, int)", "--new-name", "Compute")
	if rename.Scope != scope || rename.Files != 2 || rename.Edits != 2 {
		t.Fatal(rename)
	}
	renamed := maps.Clone(before)
	for _, path := range []string{decl, caller} {
		data, err := os.ReadFile(filepath.Join(fixture, path))
		if err != nil {
			t.Fatal(err)
		}
		renamed[path] = sha256.Sum256(bytes.Replace(data, []byte("Measure("), []byte("Compute("), 1))
	}
	checkCLITree(t, root, renamed)

	signature := runCLIReceipt(t, bin, root, scope, "", "change-signature",
		"--file", decl, "--symbol", "Measurements.Compute(int, int)", "--changes",
		`[{"rename":"minuend","to":"left"},{"move":"left","position":1}]`)
	if signature.ID == rename.ID || signature.Scope != scope || signature.Files != 2 {
		t.Fatal(signature)
	}
	changed := maps.Clone(renamed)
	for path, replacements := range map[string][]string{
		decl:   {"Measure(int minuend, int subtrahend) => minuend", "Compute(int subtrahend, int left) => left"},
		caller: {"Measurements.Measure(9, 4)", "Measurements.Compute(left: 9, subtrahend: 4)"},
	} {
		data, err := os.ReadFile(filepath.Join(fixture, path))
		if err != nil {
			t.Fatal(err)
		}
		changed[path] = sha256.Sum256([]byte(strings.Replace(string(data), replacements[0], replacements[1], 1)))
	}
	checkCLITree(t, root, changed)

	t.Run("prepared", func(t *testing.T) {
		tree := filepath.Join(t.TempDir(), "tree")
		if err := workspace.CopyFixture(tree, os.DirFS(fixture)); err != nil {
			t.Fatal(err)
		}
		var first, second cliIntegrationReceipt
		ctx := t.Context()
		t.Run("session", func(t *testing.T) {
			cmd := exec.CommandContext(ctx, bin, "serve", "--root", tree, "--trust-solution", scope, "--allow-writes", "--restore-from", t.TempDir())
			c := connect(t, &mcp.CommandTransport{Command: cmd})
			text := call(t, c, "rename_symbol", `{"file":"Library/Measurements.cs","symbol":"Measurements.Measure(int, int)","new_name":"Compute"}`, "")
			if json.Unmarshal([]byte(text), &first) != nil || first.ID == "" {
				t.Fatal(text)
			}
			checkCLITree(t, tree, renamed)
			text = call(t, c, "change_signature", `{"file":"Library/Measurements.cs","symbol":"Measurements.Compute(int, int)","changes":[{"rename":"minuend","to":"left"},{"move":"left","position":1}]}`, "")
			if json.Unmarshal([]byte(text), &second) != nil || second.ID == "" || second.ID == first.ID {
				t.Fatal(text)
			}
			checkCLITree(t, tree, changed)
		})
		if second.ID != "" {
			runCLIReceipt(t, bin, tree, scope, "", "undo", "--operation-id", second.ID)
			checkCLITree(t, tree, renamed)
		}
	})

	t.Run("stale", func(t *testing.T) {
		dir := t.TempDir()
		dotnet, err := exec.LookPath("dotnet")
		if err != nil {
			t.Fatal(err)
		}
		for link, target := range map[string]string{"runtime": filepath.Dir(dotnet), "tree": root} {
			if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(filepath.Join(fixture, other))
		if err != nil {
			t.Fatal(err)
		}
		external := append(bytes.Clone(data), []byte("// saved during computation\n")...)
		writeCLIFile(t, filepath.Join(dir, "incoming"), external, 0600)
		// Update the live tree after the host copies it for the worker.
		const inject = `#!/bin/sh
set -eu
dir=${0%/*}
/bin/cat "$dir/incoming" > "$dir/tree/Consumer/Other.cs"
exec "$dir/runtime/dotnet" "$@"
`
		writeCLIFile(t, filepath.Join(dir, "dotnet"), []byte(inject), 0700)
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		runCLIReceipt(t, bin, root, scope, "stale", "rename",
			"--file", decl, "--symbol", "Measurements.Compute(int, int)", "--new-name", "Evaluate")
		stale := maps.Clone(changed)
		stale[other] = sha256.Sum256(external)
		checkCLITree(t, root, stale)
		writeCLIFile(t, filepath.Join(root, other), data, 0600)
	})
	runCLIReceipt(t, bin, root, scope, "not_latest_operation", "undo", "--operation-id", rename.ID)
	checkCLITree(t, root, changed)
	if undo := runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", signature.ID); undo.ID != signature.ID || undo.Files != 2 {
		t.Fatal(undo)
	}
	checkCLITree(t, root, renamed)
}

func TestCLITypeScript(t *testing.T) {
	bin := buildHost(t)
	worker, err := filepath.Abs("../../engines/typescript")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(worker, filepath.Join(filepath.Dir(bin), "typescript")); err != nil {
		t.Fatal(err)
	}
	checkCLITypeScript(t, bin)
}

func checkSingleTypeScript(t *testing.T, bin string) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	const entry = "tsconfig.json"
	const base = "settings/base.json"
	const config = `{"extends":"./settings/base.json"}`
	const src = "class Box { read(n: number) { return n } } new Box().read(1)"
	for _, dir := range []string{"settings", "src", "node_modules/typescript"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) { writeCLIFile(t, filepath.Join(root, path), []byte(body), 0600) }
	write(entry, config)
	write(base, `{"compilerOptions":{"strict":true},"include":["../src/**/*.ts"]}`)
	write("src/box.ts", src)
	write("ignored.ts", "const invalid: number = 'excluded'")
	write("node_modules/typescript/package.json", `{"version":"3.9.7"}`)
	args := []string{"rename", "--file", "src/box.ts", "--symbol", "Box.read(number)", "--new-name", "take"}
	t.Run("dependency link", func(t *testing.T) {
		link := filepath.Join(root, "node_modules", "private-link")
		if err := os.Symlink("typescript/package.json", link); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(link)
		got := runCLIReceipt(t, bin, root, entry, "workspace_unavailable", args...)
		if !strings.Contains(got.Message, "--no-bin-links") || strings.Contains(got.Message, "private-link") {
			t.Fatal(got)
		}
		cmd := exec.CommandContext(t.Context(), bin, "serve", "--root", root, "--allow-writes", "--trust-solution", entry)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if out, err := cmd.Output(); err == nil || len(out) != 0 || !strings.Contains(stderr.String(), got.Message) {
			t.Fatal(err, stderr.String())
		}
	})
	before := snapshot(t, root)
	res := runCLIReceipt(t, bin, root, entry, "", args...)
	after := maps.Clone(before)
	after["src/box.ts"] = sha256.Sum256([]byte(strings.ReplaceAll(src, "read(", "take(")))
	checkCLITree(t, root, after)
	runCLIReceipt(t, bin, root, entry, "", "undo", "--operation-id", res.ID)
	checkCLITree(t, root, before)
	for _, bad := range []string{
		`{"extends":"./missing.json"}`,
		`{"extends":"../outside.json"}`,
		`{"extends":"/workspace/settings/base.json"}`,
		`{"extends":"./settings/base.json","references":[{"path":"missing"}]}`,
	} {
		write(entry, bad)
		before := snapshot(t, root)
		got := runCLIReceipt(t, bin, root, entry, "incomplete_project", args...)
		if got.Blocker == "" || got.Message == "" || strings.Contains(got.Message, root) {
			t.Fatal(got)
		}
		checkCLITree(t, root, before)
	}
	// A standalone config may be the only journal input.
	if err := os.RemoveAll(filepath.Join(root, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, base)); err != nil {
		t.Fatal(err)
	}
	write(entry, `{"include":["src/**/*.ts"]}`)
	before = snapshot(t, root)
	res = runCLIReceipt(t, bin, root, entry, "", args...)
	runCLIReceipt(t, bin, root, entry, "", "undo", "--operation-id", res.ID)
	checkCLITree(t, root, before)
}

func checkCLITypeScript(t *testing.T, bin string) {
	t.Run("single", func(t *testing.T) { checkSingleTypeScript(t, bin) })
	const (
		scope  = "tsconfig.json"
		decl   = "lib/formatter.ts"
		caller = "app/use.ts"
		source = "export class Formatter { format(value: number) { return String(value) } }"
		use    = `import { Formatter } from "../lib/formatter"; new Formatter().format(7);`
		config = `"compilerOptions":{"strict":true,"composite":true,"outDir":"dist","target":"ES2022"}`
	)
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	for _, dir := range []string{"lib", "app"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for file, data := range map[string]string{
		scope:               `{"files":[],"references":[{"path":"lib"},{"path":"app"}]}`,
		"lib/tsconfig.json": "{" + config + "}",
		"app/tsconfig.json": "{" + config + `,"references":[{"path":"../lib"}]}`,
		decl:                source,
		caller:              use,
	} {
		writeCLIFile(t, filepath.Join(root, file), []byte(data), 0600)
	}
	before := snapshot(t, root)
	args := []string{"rename", "--file", decl, "--symbol", "Formatter.format(number)", "--new-name", "render"}
	ctx := t.Context()
	t.Run("busy", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", scope, "--allow-writes")
		cmd.Stderr = os.Stderr
		connect(t, &mcp.CommandTransport{Command: cmd})
		runCLIReceipt(t, bin, root, scope, "busy", args...)
		checkCLITree(t, root, before)
	})
	rename := runCLIReceipt(t, bin, root, scope, "", args...)
	if rename.Scope != scope || rename.Files != 2 || rename.Edits != 2 {
		t.Fatal(rename)
	}
	after := maps.Clone(before)
	after[decl] = sha256.Sum256([]byte(strings.Replace(source, "format(", "render(", 1)))
	after[caller] = sha256.Sum256([]byte(strings.Replace(use, ".format(", ".render(", 1)))
	checkCLITree(t, root, after)
	if undo := runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", rename.ID); undo.ID != rename.ID || undo.Files != 2 {
		t.Fatal(undo)
	}
	checkCLITree(t, root, before)
}

type cliIntegrationReceipt struct {
	Status, Reason, Scope, Blocker, Message string
	ID                                      string `json:"operation_id"`
	Files, Edits                            int
}

func runCLIReceipt(t *testing.T, bin, root, scope, reason string, args ...string) cliIntegrationReceipt {
	t.Helper()
	flags := []string{args[0], "--root", root, "--trust-solution", scope, "--allow-writes"}
	cmd := exec.CommandContext(t.Context(), bin, append(flags, args[1:]...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	var got cliIntegrationReceipt
	if json.Unmarshal(stdout, &got) != nil || bytes.Count(stdout, []byte("\n")) != 1 {
		t.Fatalf("%s emitted an invalid receipt %q (exit %v, stderr %q)", args[0], stdout, err, stderr.String())
	}
	if reason == "" {
		if err != nil || got.Status != "success" || got.Reason != "" || got.ID == "" || stderr.Len() != 0 {
			t.Fatalf("%s failed: %s (exit %v, stderr %q)", args[0], stdout, err, stderr.String())
		}
	} else {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || got.Status != "failed" || got.Reason != reason || got.ID != "" || !strings.Contains(stderr.String(), reason) {
			t.Fatalf("%s expected %s: %s (exit %v, stderr %q)", args[0], reason, stdout, err, stderr.String())
		}
	}
	return got
}

func writeCLIFile(t *testing.T, path string, contents []byte, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, contents, mode); err != nil {
		t.Fatal(err)
	}
}

func checkCLITree(t *testing.T, root string, expected map[string][32]byte) {
	t.Helper()
	if actual := snapshot(t, root); !maps.Equal(expected, actual) {
		t.Fatalf("unexpected worktree contents: got %x, want %x", actual, expected)
	}
}
