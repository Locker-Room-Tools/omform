package golang

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/format"
	"go/types"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"golang.org/x/tools/go/packages"
)

type Engine struct {
	Authorize func([]string, []string) error
}

// Package test variants may contribute the same physical identifier twice.
type sites map[string][]int

func references(root string, pkgs []*packages.Package, m target, docs bool) sites {
	found := sites{}
	for _, p := range pkgs {
		collect := func(id *ast.Ident, obj types.Object, doc *ast.CommentGroup) {
			if obj == nil || obj.Pkg() == nil || obj.Name() != m.name || obj.Pkg().Path() != m.pkg {
				return
			}
			if m.owner == "" {
				if obj.Parent() != obj.Pkg().Scope() {
					return
				}
			} else {
				fn, ok := obj.(*types.Func)
				if !ok {
					return
				}
				recv := fn.Origin().Signature().Recv()
				if recv == nil || types.TypeString(recv.Type(), nil) != m.owner {
					return
				}
			}
			pos := p.Fset.PositionFor(id.Pos(), false)
			path, err := filepath.Rel(root, pos.Filename)
			if err == nil && filepath.IsLocal(path) {
				found[path] = append(found[path], pos.Offset)
				// gopls also renames the leading declaration name in its Go doc comment.
				if docs && doc != nil && strings.HasPrefix(doc.List[0].Text, "// "+m.name+" ") {
					found[path] = append(found[path], p.Fset.PositionFor(doc.Pos(), false).Offset+len("// "))
				}
			}
		}
		for _, file := range p.Syntax {
			for _, decl := range file.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					collect(d.Name, p.TypesInfo.Defs[d.Name], d.Doc)
				case *ast.GenDecl:
					for _, spec := range d.Specs {
						if t, ok := spec.(*ast.TypeSpec); ok {
							doc := t.Doc
							if !d.Lparen.IsValid() {
								doc = d.Doc
							}
							collect(t.Name, p.TypesInfo.Defs[t.Name], doc)
						}
					}
				}
			}
		}
		for id, obj := range p.TypesInfo.Uses {
			collect(id, obj, nil)
		}
	}
	for path, offsets := range found {
		slices.Sort(offsets)
		found[path] = slices.Compact(offsets)
	}
	return found
}

func (e Engine) Rename(ctx context.Context, before application.Snapshot, r application.Rename) ([]application.Change, []application.Diagnostic, string) {
	if r.Parameter != "" || !strings.HasSuffix(r.File, ".go") {
		return nil, nil, "unsupported"
	}
	tools := []string{"go"}
	if len(r.Changes) == 0 {
		tools = append(tools, "gopls")
	} else if len(r.Changes) != 1 || r.Changes[0].Add == "" || r.Changes[0].Default != "" {
		return nil, nil, "unsupported"
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			return nil, nil, "missing_go_tools"
		}
	}
	dir, err := os.MkdirTemp("", "omform-go-")
	if err != nil {
		return nil, nil, "engine_failed"
	}
	defer os.RemoveAll(dir)
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, nil, "engine_failed"
	}
	root := filepath.Join(base, "default")
	if why := stage(root, before); why != "" {
		return nil, nil, why
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	target, builds, why := inspect(ctx, root, before, r)
	if why != "" {
		return nil, nil, why
	}
	if len(r.Changes) != 0 {
		return e.addParameter(ctx, root, before, r, target, builds)
	}
	// Each gopls invocation must see the original snapshot, including shared files.
	merged := make(map[string]application.Change)
	for _, b := range builds {
		if b.integration {
			root = filepath.Join(base, "integration")
			if why := stage(root, before); why != "" {
				return nil, nil, why
			}
		}
		edits, why := b.rename(ctx, root, before, r, target)
		if why != "" {
			return nil, nil, why
		}
		for _, c := range edits {
			if old, ok := merged[c.Path]; ok && !bytes.Equal(old.Data, c.Data) {
				return nil, nil, "rename_conflict"
			}
			merged[c.Path] = c
		}
	}
	for path, c := range merged {
		// Format only verified edits in previously clean files. Journal the final bytes.
		original := before[c.Path].Data
		if clean, err := format.Source(original); err == nil && bytes.Equal(original, clean) {
			formatted, err := format.Source(c.Data)
			if err != nil {
				return nil, nil, "engine_failed"
			}
			c.Data = formatted
		}
		merged[path] = c
	}
	return e.authorize(before, merged)
}

func (e Engine) authorize(before application.Snapshot, merged map[string]application.Change) ([]application.Change, []application.Diagnostic, string) {
	paths := slices.Sorted(maps.Keys(merged))
	changes := make([]application.Change, 0, len(paths))
	for _, path := range paths {
		c := merged[path]
		changes = append(changes, c)
	}
	var inputs []string
	if _, ok := before["go.sum"]; ok {
		inputs = []string{"go.sum"}
	}
	if err := e.Authorize(inputs, paths); err != nil {
		return nil, nil, "unauthorized"
	}
	return changes, nil, ""
}

func (b build) rename(ctx context.Context, root string, before application.Snapshot, r application.Rename, target target) ([]application.Change, string) {
	want := b.want
	pos := fmt.Sprintf("%s:#%d", filepath.Join(root, r.File), target.offset)
	cmd := exec.CommandContext(ctx, "gopls", "rename", "-w", pos, r.NewName)
	cmd.Dir, cmd.Env = root, environment(b.integration)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if bytes.Contains(out, []byte("conflict")) {
			return nil, "rename_conflict"
		}
		return nil, "engine_failed"
	}
	changes, why := verify(root, before, want, target.name, r.NewName)
	if why != "" {
		return nil, why
	}
	after, why := load(ctx, root, b.integration)
	if why != "" {
		return nil, "rename_conflict"
	}
	target.name = r.NewName
	if !maps.EqualFunc(want, references(root, after, target, true), slices.Equal[[]int]) {
		return nil, "rename_conflict"
	}
	return changes, ""
}

// Compare exact bytes, then translate the verified offsets for the second type check.
func verify(root string, before application.Snapshot, want sites, old, name string) ([]application.Change, string) {
	// Do not type-check a tree augmented with unreviewed sources or metadata.
	if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !d.Type().IsRegular() || before[rel].Data == nil {
			return fs.ErrInvalid
		}
		return nil
	}); err != nil {
		return nil, "rename_conflict"
	}
	var changes []application.Change
	for _, path := range slices.Sorted(maps.Keys(before)) {
		data := before[path].Data
		if data == nil {
			continue
		}
		got, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			return nil, "engine_failed"
		}
		offsets := want[path]
		if len(offsets) == 0 {
			if !bytes.Equal(data, got) {
				return nil, "rename_conflict"
			}
			continue
		}
		var expected bytes.Buffer
		prev := 0
		for i, offset := range offsets {
			if offset < prev || offset+len(old) > len(data) || string(data[offset:offset+len(old)]) != old {
				return nil, "engine_failed"
			}
			expected.Write(data[prev:offset])
			offsets[i] = expected.Len()
			expected.WriteString(name)
			prev = offset + len(old)
		}
		expected.Write(data[prev:])
		if !bytes.Equal(expected.Bytes(), got) {
			return nil, "rename_conflict"
		}
		changes = append(changes, application.Change{Path: path, Data: got, Edits: len(offsets)})
	}
	return changes, ""
}
