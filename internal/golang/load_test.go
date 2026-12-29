package golang

import (
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	before := application.Snapshot{"go.mod": {Data: []byte("module example.test/m\ngo 1.26\n")}, "a.go": {Data: []byte(`package m
type Store[T any] struct{}
func (*Store[T]) Get(a,b T, rest ...string) int {return 1}
`)}}
	if why := stage(root, before); why != "" {
		t.Fatal(why)
	}
	pkgs, why := load(t.Context(), root)
	if why != "" {
		t.Fatal(why)
	}
	before["alt/use.go"] = application.Entry{Data: []byte("//go:build custom\npackage alt\nfunc call(){ s. /* note */ Get() }")}
	if !excludedSelector(root, pkgs, before, "Get") {
		t.Fatal("missing excluded reference")
	}
	before["alt/use.go"] = application.Entry{Data: []byte("package alt // s.Get()")}
	if excludedSelector(root, pkgs, before, "Get") {
		t.Fatal("matched a comment")
	}
	for _, tc := range []struct{ symbol, name, want string }{
		{"*Store[T].Get(T, T, ...string)", "Read", ""},
		{"Store[T].Get(T, T, ...string)", "Read", "symbol_not_found"},
		{"*Store.Get(T, T, ...string)", "Read", "symbol_not_found"},
		{"*Store[T].Get(T, T, ...string)", "read", "invalid_name"},
		{"*Store[T].Get(T, T, ...string)", "Get", "invalid_name"},
	} {
		_, got := resolve(pkgs, root, application.Rename{File: "a.go", Symbol: tc.symbol, NewName: tc.name})
		if got != tc.want {
			t.Errorf("%+v got %s", tc, got)
		}
	}
	for _, path := range []string{"go.work", "nested/go.mod", "vendor"} {
		before[path] = application.Entry{}
		if got := stage(t.TempDir(), before); got != "unsupported_go_layout" {
			t.Fatal(path, got)
		}
		delete(before, path)
	}
	before["go.mod"] = application.Entry{Data: []byte("module example.test/m\nreplace example.test/lib => ../lib\n")}
	if got := stage(t.TempDir(), before); got != "unsupported_go_layout" {
		t.Fatal(got)
	}
}
