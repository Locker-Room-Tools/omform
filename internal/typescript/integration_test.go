//go:build integration

package typescript

import (
	"path/filepath"
	"testing"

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
