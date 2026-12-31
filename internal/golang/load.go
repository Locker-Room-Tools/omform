// Package golang validates gopls rename edits against a typed module snapshot.
package golang

import (
	"bytes"
	"context"
	"go/ast"
	"go/build/constraint"
	"go/scanner"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"golang.org/x/mod/modfile"
	"golang.org/x/tools/go/packages"
)

func stage(root string, before application.Snapshot) string {
	mod, err := modfile.Parse("go.mod", before["go.mod"].Data, nil)
	if err != nil || mod.Module == nil {
		return "incomplete_project"
	}
	for _, r := range mod.Replace {
		if r.New.Version == "" {
			return "unsupported_go_layout"
		}
	}
	for path, f := range before {
		if !fs.ValidPath(path) || filepath.Base(path) == "go.work" || strings.HasSuffix(path, "/go.mod") || filepath.Base(path) == "vendor" {
			return "unsupported_go_layout"
		}
		if f.Data == nil {
			continue
		}
		dest := filepath.Join(root, path)
		if os.MkdirAll(filepath.Dir(dest), 0700) != nil || os.WriteFile(dest, f.Data, 0600) != nil {
			return "engine_failed"
		}
	}
	return ""
}

func environment(integration bool) []string {
	flags := "GOFLAGS=-mod=readonly"
	if integration {
		flags += " -tags=integration"
	}
	return append(os.Environ(), "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GONOPROXY=none", flags, "GOPACKAGESDRIVER=off", "GO111MODULE=on")
}

type target struct {
	pkg, owner, name string
	offset           int
}

func signature(d *ast.FuncDecl) string {
	name := d.Name.Name
	if d.Recv != nil {
		name = types.ExprString(d.Recv.List[0].Type) + "." + name
	} else if d.Type.TypeParams != nil {
		var names []string
		for _, group := range d.Type.TypeParams.List {
			for _, id := range group.Names {
				names = append(names, id.Name)
			}
		}
		name += "[" + strings.Join(names, ", ") + "]"
	}
	var params []string
	for _, p := range d.Type.Params.List {
		for range max(1, len(p.Names)) {
			params = append(params, types.ExprString(p.Type))
		}
	}
	return name + "(" + strings.Join(params, ", ") + ")"
}

func readPackages(ctx context.Context, root string, integration bool, mode packages.LoadMode) ([]*packages.Package, string) {
	cfg := &packages.Config{Dir: root, Env: environment(integration), Context: ctx, Mode: mode, Tests: true}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil || len(pkgs) == 0 {
		return nil, "incomplete_project"
	}
	return pkgs, ""
}

func load(ctx context.Context, root string, integration bool) ([]*packages.Package, string) {
	pkgs, why := readPackages(ctx, root, integration, packages.LoadSyntax)
	if why != "" {
		return nil, why
	}
	for _, p := range pkgs {
		if len(p.Errors) > 0 || p.IllTyped {
			return nil, "incomplete_project"
		}
	}
	return pkgs, ""
}

func resolve(pkgs []*packages.Package, root string, r application.Rename) (target, string) {
	var found target
	for _, p := range pkgs {
		for _, file := range p.Syntax {
			if p.Fset.PositionFor(file.Pos(), false).Filename != filepath.Join(root, r.File) {
				continue
			}
			for _, decl := range file.Decls {
				var id *ast.Ident
				var owner string
				switch d := decl.(type) {
				case *ast.FuncDecl:
					if d.Name.Name == "_" || signature(d) != r.Symbol {
						continue
					}
					id = d.Name
					fn, ok := p.TypesInfo.Defs[id].(*types.Func)
					if !ok {
						return target{}, "incomplete_project"
					}
					if recv := fn.Signature().Recv(); recv != nil {
						owner = types.TypeString(recv.Type(), nil)
					} else if d.Body == nil || specialFunction(p.Name, r.File, id.Name) || specialFunction(p.Name, r.File, r.NewName) {
						return target{}, "unsupported"
					}
				case *ast.GenDecl:
					if d.Tok != token.TYPE {
						continue
					}
					for _, spec := range d.Specs {
						t := spec.(*ast.TypeSpec)
						if t.Name.Name != "_" && "type "+t.Name.Name == r.Symbol {
							if t.Assign.IsValid() {
								return target{}, "unsupported"
							}
							id = t.Name
						}
					}
				}
				if id == nil {
					continue
				}
				if ast.IsGenerated(file) {
					return target{}, "unsupported"
				}
				m := target{p.PkgPath, owner, id.Name, p.Fset.PositionFor(id.Pos(), false).Offset}
				if found.name != "" && found != m {
					return target{}, "ambiguous_target"
				}
				found = m
			}
		}
	}
	if found.name == "" {
		return target{}, "symbol_not_found"
	}
	if len(r.Changes) != 0 {
		return found, ""
	}
	if !token.IsIdentifier(r.NewName) || r.NewName == "_" || r.NewName == found.name || ast.IsExported(r.NewName) != ast.IsExported(found.name) {
		return target{}, "invalid_name"
	}
	return found, ""
}

// Entry points have implicit callers that a reference search cannot verify.
func specialFunction(pkg, file, name string) bool {
	if name == "init" || (pkg == "main" && name == "main") {
		return true
	}
	return strings.HasSuffix(file, "_test.go") && (strings.HasPrefix(name, "Test") ||
		strings.HasPrefix(name, "Benchmark") || strings.HasPrefix(name, "Fuzz") || strings.HasPrefix(name, "Example"))
}

// A negated tag can remove callers, so the tagged build never replaces the default.
func usesIntegration(before application.Snapshot) bool {
	for path, entry := range before {
		if !strings.HasSuffix(path, ".go") || !bytes.Contains(entry.Data, []byte("integration")) {
			continue
		}
		var scan scanner.Scanner
		file := token.NewFileSet().AddFile(path, -1, len(entry.Data))
		scan.Init(file, entry.Data, func(token.Position, string) {}, scanner.ScanComments)
		for {
			_, tok, line := scan.Scan()
			if tok != token.COMMENT {
				break
			}
			if expr, err := constraint.Parse(line); err == nil {
				found := false
				expr.Eval(func(tag string) bool {
					if tag == "integration" {
						found = true
					}
					return false
				})
				if found {
					return true
				}
			}
		}
	}
	return false
}

type build struct {
	integration bool
	want        sites
}

func inspect(ctx context.Context, root string, before application.Snapshot, r application.Rename) (target, []build, string) {
	builds := []build{{}}
	if usesIntegration(before) {
		builds = append(builds, build{integration: true})
	}
	var selected target
	active := sites{}
	for i, b := range builds {
		pkgs, why := load(ctx, root, b.integration)
		if why != "" {
			return target{}, nil, why
		}
		m, why := resolve(pkgs, root, r)
		if why != "" {
			return target{}, nil, why
		}
		if i > 0 && m != selected {
			return target{}, nil, "rename_conflict"
		}
		selected = m
		want := references(root, pkgs, m, len(r.Changes) == 0)
		if !slices.Contains(want[r.File], m.offset) {
			return target{}, nil, "incomplete_project"
		}
		builds[i].want = want
		for _, p := range pkgs {
			for _, file := range p.CompiledGoFiles {
				path, err := filepath.Rel(root, file)
				if err != nil {
					return target{}, nil, "incomplete_project"
				}
				// Empty reference sets matter when a shared call binds elsewhere.
				if previous, ok := active[path]; ok && !slices.Equal(previous, want[path]) {
					return target{}, nil, "rename_conflict"
				}
				active[path] = want[path]
			}
		}
	}
	if excludedReference(active, before, selected) {
		return target{}, nil, "excluded_go_reference"
	}
	return selected, builds, ""
}

// A build tag can hide an entire package from the package list.
func excludedReference(active sites, before application.Snapshot, m target) bool {
	for path, entry := range before {
		if _, ok := active[path]; !strings.HasSuffix(path, ".go") || ok {
			continue
		}
		var scan scanner.Scanner
		file := token.NewFileSet().AddFile(path, -1, len(entry.Data))
		scan.Init(file, entry.Data, func(token.Position, string) {}, 0)
		dot := false
		for {
			_, tok, text := scan.Scan()
			if tok == token.EOF {
				break
			}
			if (dot || m.owner == "") && tok == token.IDENT && text == m.name {
				return true
			}
			dot = tok == token.PERIOD
		}
	}
	return false
}
