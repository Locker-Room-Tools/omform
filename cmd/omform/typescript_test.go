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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTypeScriptWorktree(t *testing.T) {
	bin := buildHost(t)
	worker, err := filepath.Abs("../../engines/typescript")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(worker, filepath.Join(filepath.Dir(bin), "typescript")); err != nil {
		t.Fatal(err)
	}
	checkTypeScriptWorktree(t, bin)
}

func checkTypeScriptWorktree(t *testing.T, bin string) {
	for _, version := range []string{"6.0.3", "7.1.2"} {
		t.Run("function-"+version, func(t *testing.T) { checkTypeScriptFunction(t, bin, version) })
	}
	t.Run("native", func(t *testing.T) { checkNativeTypeScript(t, bin) })
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	const decl = "lib/formatter.ts"
	const app = "app/bin/main.ts"
	const js = "app/obj/legacy.js"
	const config = "app/tsconfig.json"
	const method = "format(prefix: string, value: number)"
	const library = "export class Formatter { " + method + " {return prefix + value} }"
	const caller = `import { Formatter } from "../../lib/formatter";
class Other { format() {return "format"} }
const other = new Other().format();
const label = "🎸"; new Formatter().format(label, 7);
const {format: alias} = new Formatter();
if (alias("$", 8) !== "$8" || other !== "format") throw Error();
`
	const legacy = `import {Formatter} from "../../lib/formatter"; new Formatter().format("$", 9);`
	const options = `"compilerOptions":{"strict":true,"composite":true,"allowJs":true,"checkJs":true,"outDir":"dist","target":"ES2022","module":"commonjs"}`
	const consumer = `{` + options + `,"references":[{"path":"../lib"}],"include":["bin/*.ts","obj/*.js"]}`
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range map[string]string{
		"tsconfig.json":     `{"files":[],"references":[{"path":"lib"},{"path":"app"}]}`,
		"lib/tsconfig.json": "{" + options + "}", config: consumer, decl: library, app: caller, js: legacy,
	} {
		write(name, data)
	}
	ctx := t.Context()
	start := func(t *testing.T) *mcp.ClientSession {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", "tsconfig.json", "--allow-writes")
		cmd.Stderr = os.Stderr
		return connect(t, &mcp.CommandTransport{Command: cmd})
	}
	const args = `{"file":"lib/formatter.ts","symbol":"Formatter.format(string, number)","new_name":"render"}`
	before := snapshot(t, root)
	var receipt struct {
		ID           string `json:"operation_id"`
		Scope        string
		Files, Edits int
	}
	t.Run("closed callers", func(t *testing.T) {
		c := start(t)
		list, err := c.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range list.Tools {
			if tool.Name == "change_signature" {
				t.Fatal("unavailable operation advertised")
			}
		}
		refusal := call(t, c, "rename_symbol", strings.Replace(args, "number", "boolean", 1), "symbol_not_found")
		if !strings.Contains(refusal, "Owner.method(types)") {
			t.Fatal(refusal)
		}
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("changed on refusal")
		}
		got := call(t, c, "rename_symbol", args, "")
		if err := json.Unmarshal([]byte(got), &receipt); err != nil || receipt.ID == "" || receipt.Scope != "tsconfig.json" || receipt.Edits != 4 || receipt.Files != 3 {
			t.Fatal(got)
		}
		expected := maps.Clone(before)
		for name, text := range map[string]string{
			decl: strings.Replace(library, "format(", "render(", 1),
			app:  strings.NewReplacer(".format(label", ".render(label", "{format: alias", "{render: alias").Replace(caller),
			js:   strings.Replace(legacy, ".format(", ".render(", 1),
		} {
			expected[name] = sha256.Sum256([]byte(text))
		}
		if !maps.Equal(expected, snapshot(t, root)) {
			t.Fatal("unexpected postimage")
		}
	})
	if t.Failed() {
		return
	}
	t.Run("restart undo", func(t *testing.T) {
		call(t, start(t), "undo", `{"operation_id":"`+receipt.ID+`"}`, "")
		if !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("undo mismatch")
		}
	})
	for _, reason := range []string{"stale", "incomplete_project", "ambiguous_target"} {
		t.Run(reason, func(t *testing.T) {
			write(config, consumer)
			switch reason {
			case "incomplete_project":
				write(config, strings.Replace(consumer, `,"obj/*.js"`, "", 1))
			case "ambiguous_target":
				write(decl, strings.Replace(library, method, method+": string; "+method, 1))
			}
			c := start(t)
			if reason == "stale" {
				write(config, consumer+" ")
			}
			want := snapshot(t, root)
			call(t, c, "rename_symbol", args, reason)
			if !maps.Equal(want, snapshot(t, root)) {
				t.Fatal("failure changed tree")
			}
		})
	}
}

func checkNativeTypeScript(t *testing.T, bin string) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	const config = "tsconfig.json"
	const decl = "box.ts"
	const app = "consumer.ts"
	const library = "export class Box<T> { read(x: T) {return x} }"
	const caller = `import {Box as Alias} from "./box"; const s="🎸"; new Alias<string>().read(s);`
	for file, text := range map[string]string{
		config:                                 `{"extends":"./base","files":["box.ts","consumer.ts"]}`,
		"base.json":                            `{"compilerOptions":{"strict":true}}`,
		"node_modules/typescript/package.json": `{"version":"7.1.2"}`,
		"node_modules/typescript/lib/version.cjs": "throw Error()",
		decl: library, app: caller,
	} {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		writeCLIFile(t, path, []byte(text), 0600)
	}
	before := snapshot(t, root)
	after := maps.Clone(before)
	for file, text := range map[string]string{decl: library, app: caller} {
		after[file] = sha256.Sum256([]byte(strings.Replace(text, "read(", "retrieve(", 1)))
	}
	args := []string{"rename", "--file", decl, "--symbol", "Box<T>.read(T)", "--new-name", "retrieve"}
	result := runCLIReceipt(t, bin, root, config, "", args...)
	checkCLITree(t, root, after)
	const request = `{"file":"box.ts","symbol":"Box<T>.read(T)","new_name":"retrieve"}`
	ctx := t.Context()
	t.Run("restart", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", config, "--allow-writes")
		c := connect(t, &mcp.CommandTransport{Command: cmd})
		call(t, c, "undo", `{"operation_id":"`+result.ID+`"}`, "")
		checkCLITree(t, root, before)
		got := call(t, c, "rename_symbol", request, "")
		if json.Unmarshal([]byte(got), &result) != nil || result.Edits != 2 || result.Files != 2 {
			t.Fatal(got)
		}
		checkCLITree(t, root, after)
	})
	runCLIReceipt(t, bin, root, config, "", "undo", "--operation-id", result.ID)
	checkCLITree(t, root, before)
	t.Run("stale config", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", config, "--allow-writes")
		c := connect(t, &mcp.CommandTransport{Command: cmd})
		writeCLIFile(t, filepath.Join(root, "base.json"), []byte("{}"), 0600)
		want := snapshot(t, root)
		call(t, c, "rename_symbol", request, "stale")
		checkCLITree(t, root, want)
	})
	writeCLIFile(t, filepath.Join(root, "node_modules/typescript/package.json"), []byte(`{"version":"7.1.1"}`), 0600)
	before = snapshot(t, root)
	if got := runCLIReceipt(t, bin, root, config, "incomplete_project", args...); got.Blocker != "typescript_version" {
		t.Fatal(got)
	}
	checkCLITree(t, root, before)
}

func checkTypeScriptFunction(t *testing.T, bin, version string) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	const config = "tsconfig.json"
	const decl = "lib.ts"
	const library = "export function read<T>(x:T){return x}"
	const caller = `import {read} from "./index"; import {read as local} from "./lib"; read("🎸"); local(2);`
	const barrel = `export {read, read as stable} from "./lib";`
	const manifest = "node_modules/typescript/package.json"
	write := func(file, text string) {
		path := filepath.Join(root, file)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		writeCLIFile(t, path, []byte(text), 0600)
	}
	write(config, `{"compilerOptions":{"strict":true}}`)
	write(manifest, `{"version":"`+version+`"}`)
	write(decl, library)
	write("index.ts", barrel)
	write("app.ts", caller)
	write("other.ts", `import {stable} from "./index"; function read(){return "read"} stable(read());`)
	before := snapshot(t, root)
	after := maps.Clone(before)
	for file, text := range map[string]string{decl: library, "app.ts": caller, "index.ts": barrel} {
		after[file] = sha256.Sum256([]byte(strings.ReplaceAll(text, "read", "retrieve")))
	}
	args := []string{"rename", "--file", decl, "--symbol", "read<T>(T)", "--new-name", "retrieve"}
	result := runCLIReceipt(t, bin, root, config, "", args...)
	checkCLITree(t, root, after)
	ctx := t.Context()
	t.Run("restart", func(t *testing.T) {
		c := connect(t, &mcp.CommandTransport{Command: exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", config, "--allow-writes")})
		call(t, c, "undo", `{"operation_id":"`+result.ID+`"}`, "")
		checkCLITree(t, root, before)
		got := call(t, c, "rename_symbol", `{"file":"lib.ts","symbol":"read<T>(T)","new_name":"retrieve"}`, "")
		if json.Unmarshal([]byte(got), &result) != nil || result.Edits != 6 || result.Files != 3 {
			t.Fatal(got)
		}
		checkCLITree(t, root, after)
	})
	runCLIReceipt(t, bin, root, config, "", "undo", "--operation-id", result.ID)
	checkCLITree(t, root, before)
	for _, tc := range []struct{ name, file, text, reason string }{
		{"capture", "app.ts", caller + ` function f(retrieve: (n:number)=>number){return read(2)}`, "rename_conflict"},
		{"alias collision", "app.ts", caller + ` import {read as retrieve} from "./lib"; retrieve(2);`, "rename_conflict"},
		{"shorthand", "app.ts", caller + " export const o={read};", "unsupported"},
		{"destructuring", "app.ts", `import * as ns from "./lib"; const {read}=ns; read(1);`, "unsupported"},
		{"overload", decl, "export function read<T>(x:T):T; " + library, "ambiguous_target"},
		{"collision", decl, library + "; export const retrieve=0;", "rename_conflict"},
		{"default", decl, strings.Replace(library, "export", "export default", 1) + "; export {read};", "unsupported"},
		{"old compiler", manifest, `{"version":"3.9.7"}`, "unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, tc.file)
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer write(tc.file, string(original))
			write(tc.file, tc.text)
			want := snapshot(t, root)
			runCLIReceipt(t, bin, root, config, tc.reason, args...)
			checkCLITree(t, root, want)
		})
	}
}
