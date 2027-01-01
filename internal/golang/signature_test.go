package golang

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestAddParameter(t *testing.T) {
	const source = `package store
type Store struct{}
// Get reads a key.
func (Store) Get(x int) int { return x }
type Other struct{}
func (Other) Get(x int) int { return x }
`
	const caller = `package app
import "example.test/store"
func Use(s store.Store, flag bool) int { return s.Get(s.Get(1)) + store.Other{}.Get(2) }
`
	const test = "//go:build integration\n\npackage store\nfunc testOnly(s Store) { s.Get(3) }\n"
	files := application.Snapshot{
		"go.mod":        {Data: []byte("module example.test/store\ngo 1.26\n")},
		"store.go":      {Data: []byte(source)},
		"app/use.go":    {Data: []byte(caller)},
		"extra_test.go": {Data: []byte(test)},
	}
	for _, tc := range []struct{ name, arg, extra, reason string }{
		{"explicit", "true", "", ""},
		{"tagged caller has no flag", "flag", "", "rename_conflict"},
		{"bad type", "1", "", "rename_conflict"},
		{"multiple expressions", "true, false", "", "rename_conflict"},
		{"function value", "true", "var keep = Store{}.Get", "unsupported"},
		{"satisfies interface", "true", "var _ interface{Get(int) int} = Store{}", "rename_conflict"},
		{"capture", "true", "var enabled bool", "rename_conflict"},
		{"excluded caller", "true", "", "excluded_go_reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := maps.Clone(files)
			before["store.go"] = application.Entry{Data: []byte(source + tc.extra)}
			if tc.name == "capture" {
				before["store.go"] = application.Entry{Data: []byte(strings.Replace(source, "return x", "if enabled {return x};return 0", 1) + tc.extra)}
			}
			if tc.name == "excluded caller" {
				before["other.go"] = application.Entry{Data: []byte("//go:build custom\npackage store\nfunc use(s Store){s.Get(1)}")}
			}
			var authorized []string
			e := Engine{Authorize: func(_ []string, paths []string) error { authorized = paths; return nil }}
			r := application.Rename{File: "store.go", Symbol: "Store.Get(int)", Changes: []application.SignatureEdit{{Add: "enabled", Type: "bool", Argument: tc.arg}}}
			got, _, why := e.Rename(t.Context(), before, r)
			if why != tc.reason {
				t.Fatalf("got %q, want %q", why, tc.reason)
			}
			if why != "" {
				if len(got) != 0 || authorized != nil {
					t.Fatal("authorized failed change")
				}
				return
			}
			if !slices.Equal(authorized, []string{"app/use.go", "extra_test.go", "store.go"}) || len(got) != 3 {
				t.Fatal(authorized)
			}
			if string(got[0].Data) != `package app
import "example.test/store"
func Use(s store.Store, flag bool) int { return s.Get(s.Get(1, true), true) + store.Other{}.Get(2) }
` || got[0].Edits != 2 || string(got[1].Data) != "//go:build integration\n\npackage store\nfunc testOnly(s Store) { s.Get(3, true) }\n" || string(got[2].Data) != strings.Replace(source, "Get(x int)", "Get(x int, enabled bool)", 1) {
				t.Fatalf("changes: %v", got)
			}
		})
	}
}

func TestOmitArgument(t *testing.T) {
	before := application.Snapshot{
		"go.mod":      {Data: []byte("module example.test/test\ngo 1.26\n")},
		"api.go":      {Data: []byte("package api\nfunc Get() int {return 1}\nvar X = Get() + Get()\n")},
		"api_test.go": {Data: []byte("//go:build integration\n\npackage api\nvar Y = Get()\n")},
		"app/main.go": {Data: []byte("package app\nimport api \"example.test/test\"\nvar Z = api.Get()\n")},
	}
	var authorized []string
	e := Engine{Authorize: func(_ []string, paths []string) error { authorized = paths; return nil }}
	r := application.Rename{File: "api.go", Symbol: "Get()", Changes: []application.SignatureEdit{{Add: "enabled", Type: "bool"}}}
	got, ds, why := e.Rename(t.Context(), before, r)
	if why != "" || len(ds) != 4 || len(got) != 1 || got[0].Edits != 1 || !slices.Equal(authorized, []string{"api.go"}) {
		t.Fatalf("outcome %v %v %q %v", got, ds, why, authorized)
	}
	if string(got[0].Data) != "package api\nfunc Get(enabled bool) int {return 1}\nvar X = Get() + Get()\n" || ds[0].Line != 3 || ds[0].Column != 9 || ds[1].Column != 17 {
		t.Fatal(ds, string(got[0].Data))
	}
	authorized = nil
	r.Changes[0].Type = "Missing"
	if got, ds, why = e.Rename(t.Context(), before, r); why != "rename_conflict" || len(got)+len(ds)+len(authorized) != 0 {
		t.Fatal(got, ds, why)
	}
}
