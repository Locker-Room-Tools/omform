//go:build integration

package roslyn

import (
	"archive/zip"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
)

func TestLoadSolution(t *testing.T) {
	const entry = "solutions/Delivery.slnx"
	const api = "src/api/Api.csproj"
	const lib = "modules/Orders.csproj"
	const settings = "build/Orders.props"
	const caller = "src/api/features/Post.cs"
	const method = "modules/Service.cs"
	const excluded = "modules/Ignore.cs"
	root := filepath.Join(t.TempDir(), "order processing")
	files := map[string]string{
		entry:        `<Solution><Project Path="../src/api/Api.csproj"/><Project Path="../modules/Orders.csproj"/></Solution>`,
		"Other.slnx": "not the selected solution",
		api:          `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup><ItemGroup><ProjectReference Include="../../modules/Orders.csproj"/></ItemGroup></Project>`,
		lib:          `<Project Sdk="Microsoft.NET.Sdk"><Import Project="../build/Orders.props"/></Project>`,
		settings:     `<Project><PropertyGroup><TargetFramework>net10.0</TargetFramework><DefineConstants>$(DefineConstants);ORDERS</DefineConstants></PropertyGroup><ItemGroup><Compile Remove="Ignore.cs"/></ItemGroup></Project>`,
		caller:       "class Post { int Run() => Service.Process(); }",
		method:       "#if ORDERS\npublic static class Service { public static int Process() => 0; }\n#endif",
		excluded:     "#error excluded",
	}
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
	for name, data := range files {
		write(name, data)
	}
	session, err := workspace.OpenSession(t.Context(), root, entry)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	engine := Engine{DLL: worker(t)}
	load := func(t *testing.T, want error) Solution {
		t.Helper()
		before, err := capture(t.Context(), session, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := engine.Load(t.Context(), session)
		if !errors.Is(err, want) || want != nil && len(got.Projects) != 0 {
			t.Fatalf("load = %+v, %v, want %v", got, err, want)
		}
		after, err := capture(t.Context(), session, "")
		if err != nil || !maps.Equal(before, after) {
			t.Fatalf("changed tree: %v", err)
		}
		for _, path := range []string{"modules/obj", "modules/bin", "src/api/obj", "src/api/bin"} {
			if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
				t.Fatalf("build artifacts in %s", path)
			}
		}
		return got
	}
	t.Run("private build", func(t *testing.T) {
		defer func() { engine.prepared = nil }()
		feed := t.TempDir()
		cleanup, err := engine.Prepare(t.Context(), session, feed, true)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		load(t, nil)
		load(t, nil)
		write(method, "#error failed build")
		defer write(method, files[method])
		if cleanup, err := engine.Prepare(t.Context(), session, feed, true); err == nil {
			cleanup()
			t.Fatal("accepted failed build")
		} else if LoadReason(err) != "build_failed" {
			t.Fatal(err)
		}
	})
	got := load(t, nil)
	if got.Solution != entry || got.Configuration != "Debug" || len(got.Projects) != 2 || got.Inputs[settings] != digest([]byte(files[settings])) || got.Inputs[excluded] != "" {
		t.Fatalf("unexpected scope: %+v", got)
	}
	if got.Inputs["modules/obj/Debug/net10.0/Orders.AssemblyInfo.cs"] == "" {
		t.Fatal("missing design-time assembly metadata")
	}
	for _, p := range got.Projects {
		switch p.Project {
		case api:
			if !slices.Equal(p.References, []string{lib}) || !slices.Equal(p.Sources, []string{caller}) {
				t.Fatalf("API: %+v", p)
			}
		case lib:
			if !slices.Contains(p.Symbols, "ORDERS") || !slices.Equal(p.Sources, []string{method}) || p.Framework != "net10.0" {
				t.Fatalf("library: %+v", p)
			}
		default:
			t.Fatalf("unexpected project: %s", p.Project)
		}
	}
	appendProject := func(fragment string) string {
		return strings.Replace(files[lib], "</Project>", fragment+"</Project>", 1)
	}
	for _, tc := range []struct{ name, path, data string }{
		{"missing reference", api, strings.Replace(files[api], "Orders.csproj", "Missing.csproj", 1)},
		{"missing project", entry, strings.Replace(files[entry], "</Solution>", `<Project Path="../missing.csproj"/></Solution>`, 1)},
		{"broken import", settings, "<Project>"},
		{"unused missing assembly", lib, appendProject(`<ItemGroup><Reference Include="Missing.Assembly"/></ItemGroup>`)},
		{"unrestored package", lib, appendProject(`<ItemGroup><PackageReference Include="Missing.Package" Version="1.0.0"/></ItemGroup>`)},
		{"external source", lib, appendProject(`<ItemGroup><Compile Include="` + filepath.Join(root, caller) + `" /></ItemGroup>`)},
		{"external import", lib, appendProject(`<Import Project="` + filepath.Join(root, settings) + `" />`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.path, tc.data)
			defer write(tc.path, files[tc.path])
			load(t, errIncompleteProject)
		})
	}
	t.Run("design-time source write", func(t *testing.T) {
		write(lib, appendProject(`<Target Name="Change" BeforeTargets="CoreCompile"><WriteLinesToFile File="Service.cs" Lines="// changed" Overwrite="false"/></Target>`))
		defer write(lib, files[lib])
		load(t, errStale)
	})
	t.Run("explicit local restore", func(t *testing.T) {
		feed := t.TempDir()
		pkg, err := os.Create(filepath.Join(feed, "Orders.Test.1.0.0.nupkg"))
		if err != nil {
			t.Fatal(err)
		}
		z := zip.NewWriter(pkg)
		for name, body := range map[string]string{
			"Orders.Test.nuspec":                  `<package><metadata><id>Orders.Test</id><version>1.0.0</version><authors>Test</authors><description>Local test</description></metadata></package>`,
			"lib/net10.0/_._":                     "",
			"buildTransitive/Orders.Test.targets": `<Project><ItemGroup><Compile Include="$(MSBuildThisFileDirectory)Shared.cs" /></ItemGroup></Project>`,
			"buildTransitive/Shared.cs":           `internal class PackageHelper { public int Process() => SharedApi.Read(); }`,
		} {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(w, body); err != nil {
				t.Fatal(err)
			}
		}
		if err := errors.Join(z.Close(), pkg.Close()); err != nil {
			t.Fatal(err)
		}
		const shared = "modules/SharedApi.cs"
		write(shared, "public static class SharedApi { public static int Read() => 5; }")
		defer os.Remove(filepath.Join(root, shared))
		write(lib, appendProject(`<ItemGroup><PackageReference Include="Orders.Test" Version="1.0.0"/></ItemGroup>`))
		defer write(lib, files[lib])
		load(t, errIncompleteProject)
		defer func() { engine.prepared = nil }()
		cleanup, err := engine.Prepare(t.Context(), session, feed, false)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		report := load(t, nil)
		if report.Inputs["obj/packages/orders.test/1.0.0/buildTransitive/Shared.cs"] == "" {
			t.Fatal("missing shared package source")
		}
		changes, _, reason := engine.RenameSolution(t.Context(), session, application.Rename{File: method, Symbol: "Service.Process()", NewName: "Handle"})
		if reason != "" || len(changes) != 2 {
			t.Fatal(reason, changes)
		}
		for _, c := range changes {
			if (c.Path != method && c.Path != caller) || string(c.Data) != strings.ReplaceAll(files[c.Path], "Process()", "Handle()") {
				t.Fatal(c.Path, string(c.Data))
			}
		}
		changes, _, reason = engine.RenameSolution(t.Context(), session, application.Rename{File: shared, Symbol: "SharedApi.Read()", NewName: "Fetch"})
		if reason != "rename_conflict" || len(changes) != 0 {
			t.Fatal(reason, changes)
		}
		p := engine.prepared
		for _, name := range []string{"obj/packages/orders.test/1.0.0/orders.test.nuspec", "modules/obj/project.assets.json"} {
			path := filepath.Join(p.run, "tree", name)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
			load(t, errStale)
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		// Even a matching digest cannot make assets for another project valid.
		const name = "modules/obj/project.assets.json"
		path := filepath.Join(p.run, "tree", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stale := []byte(strings.ReplaceAll(string(data), "Orders.csproj", "Wrong.csproj"))
		if err := os.WriteFile(path, stale, 0600); err != nil {
			t.Fatal(err)
		}
		p.files[name] = digest(stale)
		load(t, errIncompleteProject)
	})
	t.Run("inherited settings outside grant", func(t *testing.T) {
		write("../Directory.Build.props", "<Project/>")
		load(t, errIncompleteProject)
	})
}
