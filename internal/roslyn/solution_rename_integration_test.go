//go:build integration

package roslyn

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
)

func TestRenameSolution(t *testing.T) {
	const entry = "app/Store.slnx"
	const target = "domain/Orders.cs"
	const caller = "app/Endpoints/Post.cs"
	const settings = "config/Shared.props"
	const prefix = "    public static int /* 📦 */ "
	const service = "#if STORE\r\npublic static class Orders {\r\n" + prefix + "Process(int id) => id;\r\n" +
		"    public static int Process(string name) => name.Length; // Process(int)\r\n}\r\n#endif\r\n"
	const post = `class Post {
    string label = "Orders.Process(42)";
    int Run() => Orders.Process(42) + Orders.Process("unchanged"); // Orders.Process(42)
}`
	files := map[string]string{
		entry:                  `<Solution><Project Path="Web.csproj"/><Project Path="../domain/Domain.csproj"/></Solution>`,
		"app/Web.csproj":       `<Project Sdk="Microsoft.NET.Sdk"><Import Project="../config/Shared.props"/><ItemGroup><ProjectReference Include="../domain/Domain.csproj"/></ItemGroup></Project>`,
		"domain/Domain.csproj": `<Project Sdk="Microsoft.NET.Sdk"><Import Project="../config/Shared.props"/></Project>`,
		settings:               `<Project><PropertyGroup><TargetFramework>net10.0</TargetFramework><DefineConstants>STORE</DefineConstants></PropertyGroup></Project>`,
		target:                 service,
		caller:                 post,
		"app/Extra.cs":         "class Extra {}",
	}
	engine := Engine{DLL: worker(t)}
	request := application.Rename{File: target, Symbol: "Orders.Process(int)", NewName: "ProcessOrder"}
	for _, test := range []struct{ name, reason string }{
		{"multi class", ""}, {"mixed class", "rename_conflict"}, {"split class", "unsupported"},
		{"multi target", ""}, {"mixed bindings", "rename_conflict"}, {"multi signature", "unsupported"},
		{"exact edits", ""}, {"mixed BOM", ""}, {"BOM caller", ""}, {"BOM signature", ""}, {"invalid encoding", "incomplete_project"}, {"ambiguous", "ambiguous_target"}, {"identifier", "invalid_name"}, {"linked target", "ambiguous_target"},
		{"wrong signature", "symbol_not_found"}, {"missing import", "missing_msbuild_import"},
		{"binding conflict", "rename_conflict"}, {"import drift", "stale"}, {"new caller", "stale"}, {"glob match", "stale"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "store")
			inputs := maps.Clone(files)
			r := request
			var inject, data string
			switch test.name {
			case "split class":
				r.Symbol = "type Orders"
				inputs[target] = strings.Replace(service, "static class Orders", "static partial class Orders", 1)
				inputs["domain/Other.cs"] = "public static partial class Orders {}"
			case "multi target", "mixed bindings", "multi signature", "multi class", "mixed class":
				inputs[settings] = strings.Replace(inputs[settings], "<TargetFramework>net10.0</TargetFramework>", "<TargetFrameworks>netstandard2.1;net10.0</TargetFrameworks>", 1)
				if test.name == "multi class" || test.name == "mixed class" {
					r.Symbol, r.NewName = "type Orders", "Purchases"
					if test.name == "mixed class" {
						inputs[target] = "#if NETSTANDARD2_1\n" + service + "\n#else\n" + service + "\n#endif\n"
					}
				}
				if test.name == "mixed bindings" {
					inputs[caller] = `#if NETSTANDARD2_1
using Selected = Orders;
#else
using Selected = Other;
#endif
class Other { public static int Process(int x) => x; public static int ProcessOrder(int x) => x; }
class Post { int Run() => Selected.Process(42); }`
				}
				if test.name == "multi signature" {
					r.NewName = ""
					r.Changes = []application.SignatureEdit{{Add: "limit", Type: "int", Argument: "60"}}
				}
			case "mixed BOM":
				inputs[target] = "\uFEFF" + service
				inputs["app/Extra.cs"] = "\uFEFF" + inputs["app/Extra.cs"]
			case "BOM caller":
				inputs[caller] = "\uFEFF" + post
			case "BOM signature":
				inputs[target], inputs[caller] = "\uFEFF"+service, "\uFEFF"+post
				r.NewName = ""
				r.Changes = []application.SignatureEdit{{Add: "limit", Type: "int", Argument: "60"}}
			case "invalid encoding":
				inputs[caller] = "\uFEFF// \xff\n" + post
			case "ambiguous":
				inputs[target] = strings.Replace(service, "Process(string name) => name.Length", "Process(int other) => other", 1)
			case "linked target":
				inputs["app/Web.csproj"] = strings.Replace(inputs["app/Web.csproj"], "</ItemGroup>", `<Compile Include="../domain/Orders.cs"/></ItemGroup>`, 1)
			case "identifier":
				r.NewName = "not valid"
			case "wrong signature":
				r.Symbol = "Orders.Process(long)"
			case "missing import":
				delete(inputs, settings)
			case "binding conflict":
				// This already compiles and would silently bind to the new int overload.
				inputs[target] = strings.Replace(service, "public static class Orders {", "public static class Orders { public static int ProcessOrder(long x) => 0;", 1)
				inputs["app/Extra.cs"] = "class Extra { int F() => Orders.ProcessOrder(1); }"
			case "import drift":
				inject, data = settings, inputs[settings]+"\n"
			case "new caller":
				inject, data = "app/Extra.cs", "class Extra { int F() => Orders.Process(1); }"
			case "glob match":
				inject, data = "app/Added.cs", "class Added { int F() => Orders.Process(2); }"
			}
			for name, contents := range inputs {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			s, err := workspace.OpenSession(t.Context(), root, entry)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if inject != "" {
				// The worker starts after capture. Interpose once at that exact boundary.
				dir := filepath.Dir(root)
				if err := os.WriteFile(filepath.Join(dir, "edit"), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
				script := `#!/bin/sh
set -eu
dir=$(dirname "$0")
cp "$dir/edit" "$dir/store/` + inject + `"
PATH=${PATH#*:} exec dotnet "$@"
`
				if err := os.WriteFile(filepath.Join(dir, "dotnet"), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
				inputs[inject] = data
			}
			got, _, reason := engine.RenameSolution(t.Context(), s, r)
			if reason != test.reason || reason != "" && len(got) != 0 {
				t.Fatalf("got %d changes, %q, want %q", len(got), reason, test.reason)
			}
			if reason == "" {
				want := map[string]string{
					target: strings.Replace(inputs[target], "Process(int id)", "ProcessOrder(int id)", 1),
					caller: strings.Replace(inputs[caller], "=> Orders.Process(42)", "=> Orders.ProcessOrder(42)", 1),
				}
				if test.name == "multi class" {
					want[target] = strings.Replace(service, "class Orders", "class Purchases", 1)
					want[caller] = strings.Replace(post, " Orders.Process(", " Purchases.Process(", 2)
				}
				if test.name == "BOM signature" {
					want[target] = strings.Replace(inputs[target], "Process(int id)", "Process(int id, int limit)", 1)
					want[caller] = strings.Replace(inputs[caller], "=> Orders.Process(42)", "=> Orders.Process(42, limit: 60)", 1)
				}
				for _, c := range got {
					expectedEdits := 1
					if test.name == "multi class" && c.Path == caller {
						expectedEdits = 2
					}
					if c.Edits != expectedEdits || string(c.Data) != want[c.Path] {
						t.Fatalf("unexpected edit to %s: %s", c.Path, c.Data)
					}
					delete(want, c.Path)
				}
				if len(want) != 0 {
					t.Fatalf("missing edits: %v", want)
				}
			}
			after, err := capture(t.Context(), s, "")
			if err != nil || len(after) != len(inputs) {
				t.Fatalf("tree: %v %v", after, err)
			}
			for path, content := range inputs {
				if after[path] != digest([]byte(content)) {
					t.Fatalf("changed live input %s", path)
				}
			}
		})
	}
}
