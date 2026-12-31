package golang

import (
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	before := application.Snapshot{"go.mod": {Data: []byte("module example.test/m\ngo 1.26\n")}, "a.go": {Data: []byte(`package m
type Store[T any] struct{}
type Alias = Store[int]
func init() {}
func helper() {}
func Map[T, U any](a T,b U) U { return b }
func (*Store[T]) Get(a,b T, rest ...string) int {return 1}
`)}}
	if why := stage(root, before); why != "" {
		t.Fatal(why)
	}
	pkgs, why := load(t.Context(), root, false)
	if why != "" {
		t.Fatal(why)
	}
	before["alt/use.go"] = application.Entry{Data: []byte("//go:build custom\npackage alt\nfunc call(){ s. /* note */ Get() }")}
	if !excludedReference(sites{"a.go": nil}, before, target{name: "Get", owner: "Store"}) {
		t.Fatal("missing excluded reference")
	}
	before["alt/use.go"] = application.Entry{Data: []byte("//go:build custom\npackage m\nvar x Store[int]")}
	if !excludedReference(sites{"a.go": nil}, before, target{name: "Store"}) {
		t.Fatal("missed unqualified type")
	}
	before["alt/use.go"] = application.Entry{Data: []byte("package alt // s.Get()")}
	if excludedReference(sites{"a.go": nil}, before, target{name: "Get", owner: "Store"}) {
		t.Fatal("matched a comment")
	}
	for _, tc := range []struct{ symbol, name, want string }{
		{"helper()", "init", "unsupported"},
		{"init()", "setup", "unsupported"},
		{"Map[T, U](T, U)", "Apply", ""},
		{"Map(T, U)", "Apply", "symbol_not_found"},
		{"type Store", "Bucket", ""},
		{"type Alias", "Bucket", "unsupported"},
		{"Store", "Bucket", "symbol_not_found"},
		{"type Store", "bucket", "invalid_name"},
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

func TestSpecialFunction(t *testing.T) {
	if !specialFunction("main", "run.go", "main") || specialFunction("lib", "run.go", "main") ||
		!specialFunction("lib", "run_test.go", "TestRun") || specialFunction("lib", "run.go", "TestRun") {
		t.Fatal("incorrect entry point detection")
	}
}

func TestBuildCoverage(t *testing.T) {
	for _, tc := range []struct{ name, extra, want string }{
		{"both", "", ""},
		{"conflicting binding", "type Chosen = Other", "rename_conflict"},
		{"uncovered", "//go:build custom\npackage m\nfunc missed(s Store){s.Get()}", "excluded_go_reference"},
		{"broken", "var broken Missing", "incomplete_project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tagged := "type Chosen = Store"
			if tc.name == "conflicting binding" {
				tagged = tc.extra
			}
			before := application.Snapshot{
				"go.mod":    {Data: []byte("module example.test/m\ngo 1.26\n")},
				"a.go":      {Data: []byte("package m\ntype Store struct{};func(Store)Get(){};type Other struct{};func(Other)Get(){};func shared(s Chosen){s.Get()}")},
				"normal.go": {Data: []byte("//go:build !integration\npackage m\ntype Chosen = Store;func normal(s Store){s.Get()}")},
				"tagged.go": {Data: []byte("//go:build integration || other\npackage m\n" + tagged + ";func tagged(s Store){s.Get()}")},
			}
			if tc.name == "uncovered" {
				before["alt.go"] = application.Entry{Data: []byte(tc.extra)}
			}
			if tc.name == "broken" {
				before["broken.go"] = application.Entry{Data: []byte("//go:build integration\npackage m\n" + tc.extra)}
			}
			root := t.TempDir()
			if why := stage(root, before); why != "" {
				t.Fatal(why)
			}
			_, builds, why := inspect(t.Context(), root, before, application.Rename{File: "a.go", Symbol: "Store.Get()", NewName: "Fetch"})
			if why != tc.want {
				t.Fatalf("got %q want %q", why, tc.want)
			}
			if why == "" && (len(builds) != 2 || len(builds[0].want["normal.go"]) != 1 || len(builds[1].want["tagged.go"]) != 1 || len(builds[1].want["normal.go"]) != 0) {
				t.Fatal(builds)
			}
		})
	}
}

func TestIntegrationConstraint(t *testing.T) {
	for header, want := range map[string]bool{
		"//go:build darwin && !integration":                      true,
		"// +build integration,arm64":                            true,
		"//go:build integrationtest":                             false,
		"// An integration test":                                 false,
		"package m\nconst sample = `\n//go:build integration\n`": false,
	} {
		if got := usesIntegration(application.Snapshot{"a.go": {Data: []byte(header)}}); got != want {
			t.Errorf("%q: got %v", header, got)
		}
	}
}
