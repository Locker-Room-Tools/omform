// Package golang validates gopls method edits against a typed module snapshot.
package golang

import (
	"context"
	"go/ast"
	"go/scanner"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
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

func environment() []string {
	return append(os.Environ(), "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=off", "GONOPROXY=none", "GOFLAGS=-mod=readonly", "GOPACKAGESDRIVER=off", "GO111MODULE=on")
}

type method struct {
	pkg, owner, name string
	offset           int
}

func signature(d *ast.FuncDecl) string {
	recv := d.Recv.List[0].Type
	var params []string
	for _, p := range d.Type.Params.List {
		for range max(1, len(p.Names)) {
			params = append(params, types.ExprString(p.Type))
		}
	}
	return types.ExprString(recv) + "." + d.Name.Name + "(" + strings.Join(params, ", ") + ")"
}

func load(ctx context.Context, root string) ([]*packages.Package, string) {
	cfg := &packages.Config{Dir: root, Env: environment(), Context: ctx, Mode: packages.LoadSyntax, Tests: true}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil || len(pkgs) == 0 {
		return nil, "incomplete_project"
	}
	for _, p := range pkgs {
		if len(p.Errors) > 0 || p.IllTyped {
			return nil, "incomplete_project"
		}
	}
	return pkgs, ""
}

func resolve(pkgs []*packages.Package, root string, r application.Rename) (method, string) {
	var target method
	for _, p := range pkgs {
		for _, file := range p.Syntax {
			if p.Fset.PositionFor(file.Pos(), false).Filename != filepath.Join(root, r.File) {
				continue
			}
			for _, decl := range file.Decls {
				d, ok := decl.(*ast.FuncDecl)
				if !ok || d.Recv == nil || signature(d) != r.Symbol {
					continue
				}
				if ast.IsGenerated(file) {
					return method{}, "unsupported"
				}
				fn, ok := p.TypesInfo.Defs[d.Name].(*types.Func)
				if !ok {
					return method{}, "incomplete_project"
				}
				m := method{p.PkgPath, types.TypeString(fn.Signature().Recv().Type(), nil), fn.Name(), p.Fset.PositionFor(d.Name.Pos(), false).Offset}
				if target.name != "" && target != m {
					return method{}, "ambiguous_target"
				}
				target = m
			}
		}
	}
	if target.name == "" {
		return method{}, "symbol_not_found"
	}
	if !token.IsIdentifier(r.NewName) || r.NewName == "_" || r.NewName == target.name || ast.IsExported(r.NewName) != ast.IsExported(target.name) {
		return method{}, "invalid_name"
	}
	return target, ""
}

// A build tag can hide an entire package from the package list. A matching selector
// outside the typed set needs another build context to disambiguate it.
func excludedSelector(root string, pkgs []*packages.Package, before application.Snapshot, name string) bool {
	active := map[string]bool{}
	for _, p := range pkgs {
		for _, file := range p.CompiledGoFiles {
			active[file] = true
		}
	}
	for path, entry := range before {
		if !strings.HasSuffix(path, ".go") || active[filepath.Join(root, path)] {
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
			if dot && tok == token.IDENT && text == name {
				return true
			}
			dot = tok == token.PERIOD
		}
	}
	return false
}
