package roslyn

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
)

// AfterWrite records only the expected hashes. The next request must independently
// capture those exact files before any bytes enter the private tree.
func (e *SolutionEngine) AfterWrite(changes []application.Change) {
	p := e.prepared
	if p == nil || p.expired {
		return
	}
	if len(changes) == 0 || p.build || e.Scope == nil || len(p.pending) != 0 {
		p.expired = true
		return
	}
	for _, c := range changes {
		if p.before[c.Path] == "" || filepath.Ext(c.Path) != ".cs" {
			p.expired = true
			return
		}
		p.before[c.Path] = digest(c.Data)
		p.pending = append(p.pending, c.Path)
	}
}

func (e *SolutionEngine) advance(ctx context.Context, snapshot application.Snapshot) bool {
	p := e.prepared
	// Solution restore hooks can run without appearing in a design-time project load.
	for path := range snapshot {
		name := strings.ToLower(filepath.Base(path))
		if name == "directory.solution.props" || name == "directory.solution.targets" || name == "directory.build.rsp" ||
			name == "msbuild.rsp" || strings.HasSuffix(name, ".sln.targets") || strings.HasSuffix(name, ".slnx.targets") {
			return false
		}
	}
	configs, _ := e.Scope.CopyInputs()
	for _, path := range configs {
		// Additional documents and analyzer configuration are still hash checked.
		switch strings.ToLower(filepath.Ext(path)) {
		case ".csproj", ".props", ".targets":
		default:
			continue
		}
		if !staticRestore(path, snapshot[path].Data, configs) {
			return false
		}
	}
	tree := filepath.Join(p.run, "tree")
	bound, err := p.tree.Stat(".")
	if err != nil {
		return false
	}
	if current, err := os.Lstat(tree); err != nil || !os.SameFile(bound, current) {
		return false
	}
	staged, err := workspace.OpenSession(ctx, tree, e.Session.Solution())
	if err != nil {
		return false
	}
	defer staged.Close()
	current, err := captureTree(ctx, staged, "", true)
	if err != nil || !maps.Equal(current, p.files) {
		return false
	}
	for _, path := range p.pending {
		if ctx.Err() != nil || !replaceSource(p.tree, path, snapshot[path].Data) {
			return false
		}
		p.files[path] = p.before[path]
	}
	// withSnapshot checks the complete updated manifest again before starting Roslyn.
	p.pending = nil
	return true
}

// Replace an entry without writing through an existing link or leaving the private root.
func replaceSource(root *os.Root, path string, data []byte) bool {
	const tmp = ".omform-postimage"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false
	}
	_, err = f.Write(data)
	return f.Close() == nil && err == nil && root.Rename(tmp, path) == nil
}

// A custom target or property function can read source text while restoring.
// Only reuse declarative SDK inputs and literal imports inspected in the same scope.
func staticRestore(path string, data []byte, configs []string) bool {
	dec := xml.NewDecoder(bytes.NewReader(data))
	project := false
	for {
		token, err := dec.Token()
		if err == io.EOF {
			return project
		}
		if err != nil {
			return false
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "Project":
				project = true
			case "Import":
				if len(t.Attr) != 1 || t.Attr[0].Name.Local != "Project" {
					return false
				}
				name := t.Attr[0].Value
				if filepath.Base(name) != name || filepath.Ext(name) != ".targets" || !slices.Contains(configs, filepath.Join(filepath.Dir(path), name)) {
					return false
				}
			case "PropertyGroup", "ItemGroup", "PackageReference", "PackageVersion", "ProjectReference", "Compile", "InternalsVisibleTo", "Using", "None", "AdditionalFiles",
				"TargetFramework", "TargetFrameworks", "LangVersion", "Nullable", "ImplicitUsings", "TreatWarningsAsErrors",
				"AnalysisLevel", "EnforceCodeStyleInBuild", "InvariantGlobalization",
				"ManagePackageVersionsCentrally", "CentralPackageTransitivePinningEnabled", "IsPackable", "IsTestProject", "OutputType",
				"PackageId", "Description", "Copyright", "NeutralLanguage", "VersionPrefix", "Authors",
				"PackageTags", "PackageReleaseNotes", "PackageLicenseExpression", "PackageIcon",
				"PackageProjectUrl", "AllowUnsafeBlocks",
				"PublishRepositoryUrl", "IncludeSymbols", "SymbolPackageFormat", "DefineConstants", "NoWarn", "GenerateDocumentationFile":
			default:
				return false
			}
			for _, a := range t.Attr {
				if a.Name.Local == "Sdk" && a.Value != "Microsoft.NET.Sdk" && a.Value != "Microsoft.NET.Sdk.Web" {
					return false
				}
				if !staticValue(a.Value) {
					return false
				}
			}
		case xml.CharData:
			if !staticValue(string(t)) {
				return false
			}
		case xml.Directive:
			return false
		}
	}
}

func staticValue(s string) bool {
	for _, v := range []string{"$(TargetFramework)", "$(Configuration)", "$(NoWarn)", "$(DefineConstants)"} {
		s = strings.ReplaceAll(s, v, "")
	}
	return !strings.ContainsAny(s, "$@%")
}
