package roslyn

import (
	"context"
	"crypto/sha256"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"golang.org/x/sys/unix"
)

func TestRestoreDependencies(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`<PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup>`, true},
		{`<Import Project="Local.targets"/>`, true},
		{`<Import Project="Unknown.targets"/>`, false},
		{`<PropertyGroup><VersionPrefix>$([System.IO.File]::ReadAllText('A.cs'))</VersionPrefix></PropertyGroup>`, false},
		{`<ItemGroup><PackageReference Include="A" Condition="&#36;([System.IO.File]::ReadAllText('A.cs')) != ''"/></ItemGroup>`, false},
		{`<Target Name="ReadSource" BeforeTargets="Restore"><ReadLinesFromFile File="A.cs"/></Target>`, false},
	} {
		if staticRestore("A.csproj", []byte(`<Project Sdk="Microsoft.NET.Sdk">`+tc.body+"</Project>"), []string{"Local.targets"}) != tc.ok {
			t.Fatal(tc.body)
		}
	}
}

func TestPreparedContinuationRefusals(t *testing.T) {
	for _, mode := range []string{"build", "undo", "external", "private", "cancelled", "failed sync", "custom restore", "solution restore", "rebound"} {
		t.Run(mode, func(t *testing.T) {
			const scope = "Example.slnx"
			root := t.TempDir()
			private := filepath.Join(root, "tree")
			if err := os.Mkdir(private, 0700); err != nil {
				t.Fatal(err)
			}
			files := map[string]string{scope: `<Solution><Project Path="A.csproj"/></Solution>`, "A.csproj": `<Project Sdk="Microsoft.NET.Sdk"/>`, "A.cs": "class A {}"}
			if mode == "solution restore" {
				files["Directory.Solution.targets"] = `<Project><Target Name="BeforeRestore"/></Project>`
			}
			if mode == "custom restore" {
				files["A.csproj"] = `<Project><Target Name="BeforeRestore"/></Project>`
			}
			if mode == "failed sync" {
				files[".omform-postimage"] = "unrelated"
			}
			before := map[string]string{}
			live := application.Snapshot{}
			for path, text := range files {
				data := []byte(text)
				if err := os.WriteFile(filepath.Join(private, path), data, 0600); err != nil {
					t.Fatal(err)
				}
				before[path] = digest(data)
				live[path] = application.Entry{Mode: unix.S_IFREG, Data: data, Hash: sha256.Sum256(data)}
			}
			s, err := workspace.OpenSession(t.Context(), private, scope)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			tree, err := os.OpenRoot(private)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Close()
			p := &preparedTree{tree: tree, run: root, session: s, build: mode == "build", before: maps.Clone(before), files: maps.Clone(before)}
			e := SolutionEngine{Engine: Engine{prepared: p}, Session: s, Scope: &Solution{Solution: scope, Inputs: before, Projects: []EvaluatedProject{{Project: "A.csproj", Sources: []string{"A.cs"}}}}}
			data := []byte("class B {}")
			e.AfterWrite([]application.Change{{Path: "A.cs", Data: data}})
			live["A.cs"] = application.Entry{Mode: unix.S_IFREG, Data: data, Hash: sha256.Sum256(data)}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch mode {
			case "undo":
				e.AfterWrite(nil)
			case "external":
				delete(live, "A.cs")
			case "private":
				if err := os.WriteFile(filepath.Join(private, "unexpected"), data, 0600); err != nil {
					t.Fatal(err)
				}
			case "rebound":
				moved := private + "-moved"
				if err := os.Rename(private, moved); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(moved, private); err != nil {
					t.Fatal(err)
				}
			case "cancelled":
				cancel()
			}
			_, _, reason := e.Rename(ctx, live, application.Rename{File: "A.cs", NewName: "C"})
			if reason != "prepared_snapshot_changed" || !p.expired {
				t.Fatal(reason)
			}
			for path, text := range files {
				if got, err := os.ReadFile(filepath.Join(private, path)); err != nil || string(got) != text {
					t.Fatal(path, err)
				}
			}
		})
	}
}
