//go:build integration

package typescript

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestReferencedRename(t *testing.T) {
	worker, err := filepath.Abs("../../engines/typescript/worker.cjs")
	if err != nil {
		t.Fatal(err)
	}
	const lib = "core/box.ts"
	const app = "use/main.ts"
	const options = `"compilerOptions":{"strict":true,"composite":true,"outDir":"dist","target":"ES2022"}`
	s := application.Snapshot{}
	for path, body := range map[string]string{
		"tsconfig.json":      `{"files":[],"references":[{"path":"core"},{"path":"use"}]}`,
		"core/tsconfig.json": "{" + options + "}",
		"use/tsconfig.json":  `{` + options + `,"references":[{"path":"../core"}]}`,
		lib:                  "export class Box<T> { map<U>(fn: (value: T) => U, x: T) {return fn(x)} }",
		app:                  `import {Box} from "../core/box"; new Box<number>().map(n=>n+1, 2);`,
	} {
		s[path] = application.Entry{Data: []byte(body)}
	}
	var authorized bool
	engine := Engine{Worker: worker, Authorize: func(configs, sources []string) error {
		authorized = len(configs) == 2 && len(sources) == 2
		return nil
	}}
	engine.Bind(s)
	r := application.Rename{File: lib, Symbol: "Box<T>.map<U>((value:T)=>U,T)", NewName: "apply"}
	changes, _, reason := engine.Rename(t.Context(), s, r)
	if reason != "" || !authorized || len(changes) != 2 || string(changes[0].Data) != "export class Box<T> { apply<U>(fn: (value: T) => U, x: T) {return fn(x)} }" || string(changes[1].Data) != `import {Box} from "../core/box"; new Box<number>().apply(n=>n+1, 2);` {
		t.Fatal(reason, changes)
	}

	authorized = false
	s[app] = application.Entry{Data: append(s[app].Data, []byte("const box: any=new Box<number>(); box.map((n:number)=>n, 2);")...)}
	changes, _, reason = engine.Rename(t.Context(), s, r)
	if reason != "unsupported" || authorized || len(changes) != 0 {
		t.Fatal(reason, changes)
	}
}

func TestNativeRename(t *testing.T) {
	worker, err := filepath.Abs("../../engines/typescript/worker.cjs")
	if err != nil {
		t.Fatal(err)
	}
	const caller = `import {Box} from "./box"; const a=new Box<number>(); a.map(n=>n,1); a.map(n=>n,2);`
	const lib = "export class Box<T> { map<U>(fn: (value: T) => U, x: T) {return fn(x)} }"
	for _, tc := range []struct{ name, extra, newName, reason string }{
		{"generic", "", "apply", ""},
		{"collision", "", "other", "rename_conflict"},
		{"dynamic", "const b:any=a; b.map();", "apply", "unsupported"},
		{"index", "const b:any=a; b['map']();", "apply", "unsupported"},
		{"excluded", `import "./outside";`, "apply", "incomplete_project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := application.Snapshot{}
			for path, body := range map[string]string{
				"node_modules/typescript/package.json": `{"version":"7.1.2"}`,
				"tsconfig.json":                        `{"files":["box.ts","use.ts"]}`,
				"box.ts":                               strings.Replace(lib, "{ map", "{ other(){} map", 1),
				"use.ts":                               caller + tc.extra,
				"outside.ts":                           `import {Box} from "./box";new Box<number>().map(n=>n,2);`,
			} {
				s[path] = application.Entry{Data: []byte(body)}
			}
			authorized := false
			engine := Engine{Worker: worker, Authorize: func(configs, sources []string) error { authorized = true; return nil }}
			engine.Bind(s)
			r := application.Rename{File: "box.ts", Symbol: "Box<T>.map<U>((value:T)=>U,T)", NewName: tc.newName}
			changes, _, reason := engine.Rename(t.Context(), s, r)
			if reason != tc.reason || authorized != (reason == "") || reason != "" && len(changes) != 0 {
				t.Fatal(reason, authorized, changes)
			}
			if reason == "" && (len(changes) != 2 || string(changes[1].Data) != strings.ReplaceAll(caller, ".map(", ".apply(")) {
				t.Fatal(changes)
			}
		})
	}
}

func TestNativeCancellation(t *testing.T) {
	dir := t.TempDir()
	worker := filepath.Join(dir, "worker.cjs")
	// An orphan holding stdout open would delay Output until the child exits.
	const script = `require("node:child_process").spawn(process.execPath, ["-e",
 'require("node:fs").writeFileSync("ready",process.env.OMFORM_TS_STAGE);setTimeout(()=>{},10000)'
 ], {stdio:"inherit"});`
	if err := os.WriteFile(worker, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	s := application.Snapshot{"node_modules/typescript/package.json": {Data: []byte(`{"version":"7.1.2"}`)}, "box.ts": {Data: []byte("class Box {}")}}
	e := Engine{Worker: worker}
	e.Bind(s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan string, 1)
	go func() {
		_, _, reason := e.Rename(ctx, s, application.Rename{File: "box.ts"})
		done <- reason
	}()
	deadline := time.After(5 * time.Second)
	var stage []byte
	for len(stage) == 0 {
		select {
		case <-deadline:
			t.Fatal("worker did not start")
		case reason := <-done:
			t.Fatal("early exit", reason)
		case <-time.After(10 * time.Millisecond):
			stage, _ = os.ReadFile(filepath.Join(dir, "ready"))
		}
	}
	cancel()
	select {
	case reason := <-done:
		if reason != "cancelled" {
			t.Fatal(reason)
		}
		if _, err := os.Stat(string(stage)); !os.IsNotExist(err) {
			t.Fatal("stage not removed", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("worker child survived cancellation")
	}
}

func TestExportedConstRename(t *testing.T) {
	worker, err := filepath.Abs("../../engines/typescript/worker.cjs")
	if err != nil {
		t.Fatal(err)
	}
	const arrow = "export const read = <T>(x:T) => x;"
	const named = "export const read = function read<T>(x:T):T { return x ? x : read(x); };"
	const caller = `import {read, read as alias} from "./lib"; read(1); alias(2); function f(read:()=>number){return read()}`
	for _, version := range []string{"6.0.3", "7.1.2"} {
		for _, tc := range []struct{ name, lib, extra, reason string }{
			{"arrow", arrow, "", ""},
			{"inner recursion", named, "", ""},
			{"untyped", "export const read: <T>(x:T)=>T = x => x;", "", "symbol_not_found"},
			{"unexported", "const read = <T>(x:T)=>x; export {read};", "", "unsupported"},
			{"mutable", strings.Replace(arrow, "const", "let", 1), "", "unsupported"},
			{"multiple", strings.Replace(arrow, "const", "const spare=1,", 1), "", "unsupported"},
			{"anonymous", strings.Replace(named, "function read", "function", 1), "", "unsupported"},
			{"shorthand", arrow, " export const map={read};", "unsupported"},
			{"capture", named, " function g(take:(x:number)=>number){return read(1)}", "rename_conflict"},
			{"re-export", arrow, ` export {read} from "./lib";`, "unsupported"},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				s := application.Snapshot{}
				for path, body := range map[string]string{
					"node_modules/typescript/package.json": `{"version":"` + version + `"}`,
					"tsconfig.json":                        `{"compilerOptions":{"strict":true}}`,
					"lib.ts":                               tc.lib,
					"use.ts":                               caller + tc.extra,
				} {
					s[path] = application.Entry{Data: []byte(body)}
				}
				authorized := false
				engine := Engine{Worker: worker, Authorize: func(configs, sources []string) error { authorized = true; return nil }}
				engine.Bind(s)
				changes, _, reason := engine.Rename(t.Context(), s, application.Rename{File: "lib.ts", Symbol: "read<T>(T)", NewName: "take"})
				if reason != tc.reason || authorized != (reason == "") || reason != "" && len(changes) != 0 {
					t.Fatal(reason, authorized, changes)
				}
				if reason != "" {
					return
				}
				wantLib := strings.Replace(tc.lib, "const read", "const take", 1)
				const wantUse = `import {take, take as alias} from "./lib"; take(1); alias(2); function f(read:()=>number){return read()}`
				if len(changes) != 2 || string(changes[0].Data) != wantLib || string(changes[1].Data) != wantUse {
					t.Fatal(changes)
				}
			})
		}
	}
}

func TestExportedTypeRename(t *testing.T) {
	worker, err := filepath.Abs("../../engines/typescript/worker.cjs")
	if err != nil {
		t.Fatal(err)
	}
	const iface = "export interface Page<T=string> { items: T[] }"
	const alias = "export type Page<T=string> = { items: T[] };"
	const use = `import type {Page, Page as Local} from "./index"; export type Pair = [Page<number>, Local<string>];`
	const barrel = `export type {Page} from "./lib";`
	for _, version := range []string{"6.0.3", "7.1.2"} {
		for _, tc := range []struct{ name, lib, consumer, reason string }{
			{"interface", iface, use, ""},
			{"alias", alias, use, ""},
			{"merge", iface + iface, use, "ambiguous_target"},
			{"namespace merge", iface + " export namespace Page { export type X = string; }", use, "ambiguous_target"},
			{"value", alias + "export const Page=1;", use, "ambiguous_target"},
			{"target value", alias + "export const Result=1;", use, "rename_conflict"},
			{"target type", alias + "export type Result=string;", use, "rename_conflict"},
			{"capture", iface, use + " export type Wrap<Result> = Page;", "rename_conflict"},
			{"namespace", iface, `import type * as lib from "./lib"; export type P=lib.Page;`, "unsupported"},
			{"ordinary import", alias, `import {Page} from "./lib"; export type P=Page;`, "unsupported"},
			{"class", "export class Page<T> {}", use, "symbol_not_found"},
		} {
			t.Run(version+"/"+tc.name, func(t *testing.T) {
				s := application.Snapshot{}
				for path, body := range map[string]string{
					"node_modules/typescript/package.json": `{"version":"` + version + `"}`,
					"tsconfig.json":                        `{"compilerOptions":{"strict":true}}`,
					"lib.ts":                               tc.lib,
					"index.ts":                             barrel,
					"use.ts":                               tc.consumer,
					"other.ts":                             `export const Page="Page"; export const unrelated=Page;`,
				} {
					s[path] = application.Entry{Data: []byte(body)}
				}
				authorized := false
				engine := Engine{Worker: worker, Authorize: func(configs, sources []string) error { authorized = true; return nil }}
				engine.Bind(s)
				changes, _, reason := engine.Rename(t.Context(), s, application.Rename{File: "lib.ts", Symbol: "type Page", NewName: "Result"})
				if reason != tc.reason || authorized != (reason == "") || reason != "" && len(changes) != 0 {
					t.Fatal(reason, authorized, changes)
				}
				if reason != "" {
					return
				}
				want := map[string]string{"index.ts": barrel, "lib.ts": tc.lib, "use.ts": use}
				for _, change := range changes {
					if string(change.Data) != strings.ReplaceAll(want[change.Path], "Page", "Result") {
						t.Fatal(change.Path, string(change.Data))
					}
					delete(want, change.Path)
				}
				if len(want) != 0 {
					t.Fatal(want)
				}
			})
		}
	}
}
