//go:build integration && darwin && arm64 && cgo

package main

import (
	"crypto/sha256"
	"encoding/json"
	"go/format"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestGoWorktree(t *testing.T) { checkGoWorktree(t, buildHost(t)) }

func checkGoWorktree(t *testing.T, bin string) {
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GOCACHE", t.TempDir())
	t.Run("signature", func(t *testing.T) { checkGoSignature(t, bin) })
	t.Run("builds", func(t *testing.T) { checkGoBuilds(t, bin) })
	root := t.TempDir()
	const scope = "go.mod"
	const decl = "store.go"
	const caller = "client/use.go"
	const raw = `package store
type Store[T any] struct{}
// Get reads one item.
func (*Store[T]) Get(a T) T { return a }
func (*Store[T]) Close() {}
type Other struct{}
func (Other) Get() {}
func Find(i int) int { return i }
func (Other) Find() {}
`
	formatted, err := format.Source([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	source := string(formatted)
	const use = `package client
import "example.test/store"
func Use(s *store.Store[int]) int {
 store.Other{}.Get()
 store.Other{}.Find()
 lookup := store.Find
 _ = lookup(store.Find(1))
 f:=s.Get
 return f(s.Get(1))
}
`
	if err := os.Mkdir(filepath.Join(root, "client"), 0700); err != nil {
		t.Fatal(err)
	}
	for f, data := range map[string]string{scope: "module example.test/store\ngo 1.26\n", decl: source, caller: use} {
		writeCLIFile(t, filepath.Join(root, f), []byte(data), 0600)
	}
	original := snapshot(t, root)
	args := []string{"rename", "--file", decl, "--symbol", "*Store[T].Get(T)", "--new-name", "Lookup"}
	t.Run("missing tools", func(t *testing.T) {
		t.Setenv("PATH", "/usr/bin:/bin")
		got := runCLIReceipt(t, bin, root, scope, "engine_failed", args...)
		if got.Blocker != "missing_go_tools" {
			t.Fatal(got)
		}
	})
	t.Run("stale", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("REAL_GOPLS", gopls)
		t.Setenv("EXTERNAL_EDIT", filepath.Join(root, "manual.txt"))
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		writeCLIFile(t, filepath.Join(dir, "gopls"), []byte("#!/bin/sh\necho manual > \"$EXTERNAL_EDIT\"\nexec \"$REAL_GOPLS\" \"$@\"\n"), 0700)
		runCLIReceipt(t, bin, root, scope, "stale", args...)
		data, err := os.ReadFile(os.Getenv("EXTERNAL_EDIT"))
		if err != nil || string(data) != "manual\n" {
			t.Fatal(string(data), err)
		}
		if err := os.Remove(os.Getenv("EXTERNAL_EDIT")); err != nil {
			t.Fatal(err)
		}
	})
	checkCLITree(t, root, original)
	t.Run("package type", func(t *testing.T) {
		rename := []string{"rename", "--file", decl, "--symbol", "type Store", "--new-name", "Other"}
		runCLIReceipt(t, bin, root, scope, "rename_conflict", rename...)
		checkCLITree(t, root, original)
		rename[len(rename)-1] = "Bucket"
		result := runCLIReceipt(t, bin, root, scope, "", rename...)
		want := maps.Clone(original)
		want[decl] = sha256.Sum256([]byte(strings.ReplaceAll(source, "Store", "Bucket")))
		want[caller] = sha256.Sum256([]byte(strings.ReplaceAll(use, "store.Store", "store.Bucket")))
		checkCLITree(t, root, want)
		runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", result.ID)
		checkCLITree(t, root, original)
	})
	var receipt cliIntegrationReceipt
	ctx := t.Context()
	t.Run("package function", func(t *testing.T) {
		var result cliIntegrationReceipt
		t.Run("MCP", func(t *testing.T) {
			cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", scope, "--allow-writes")
			client := connect(t, &mcp.CommandTransport{Command: cmd})
			call(t, client, "rename_symbol", `{"file":"store.go","symbol":"Find(string)","new_name":"Search"}`, "symbol_not_found")
			call(t, client, "rename_symbol", `{"file":"store.go","symbol":"Find(int)","new_name":"Other"}`, "rename_conflict")
			checkCLITree(t, root, original)
			text := call(t, client, "rename_symbol", `{"file":"store.go","symbol":"Find(int)","new_name":"Search"}`, "")
			if json.Unmarshal([]byte(text), &result) != nil || result.Edits != 3 || result.Files != 2 || result.ID == "" {
				t.Fatal(text)
			}
		})
		if result.ID == "" {
			return
		}
		want := maps.Clone(original)
		updated, err := format.Source([]byte(strings.Replace(source, "func Find(", "func Search(", 1)))
		if err != nil {
			t.Fatal(err)
		}
		want[decl] = sha256.Sum256(updated)
		want[caller] = sha256.Sum256([]byte(strings.ReplaceAll(use, "store.Find", "store.Search")))
		checkCLITree(t, root, want)
		runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", result.ID)
		checkCLITree(t, root, original)
	})
	t.Run("MCP", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", scope, "--allow-writes")
		client := connect(t, &mcp.CommandTransport{Command: cmd})
		call(t, client, "rename_symbol", `{"file":"store.go","symbol":"*Store[T].Get(int)","new_name":"Lookup"}`, "symbol_not_found")
		call(t, client, "rename_symbol", `{"file":"store.go","symbol":"*Store[T].Get(T)","new_name":"Close"}`, "rename_conflict")
		checkCLITree(t, root, original)
		text := call(t, client, "rename_symbol", `{"file":"store.go","symbol":"*Store[T].Get(T)","new_name":"Lookup"}`, "")
		if json.Unmarshal([]byte(text), &receipt) != nil || receipt.Files != 2 || receipt.Edits != 4 || receipt.ID == "" {
			t.Fatal(text)
		}
	})
	if t.Failed() || receipt.ID == "" {
		return
	}
	expected := maps.Clone(original)
	renamed := strings.Replace(source, "Get", "Lookup", 2)
	clean, err := format.Source([]byte(renamed))
	if err != nil || string(clean) == renamed {
		t.Fatal("fixture must require realignment", err)
	}
	expected[decl] = sha256.Sum256(clean)
	expected[caller] = sha256.Sum256([]byte(strings.ReplaceAll(use, "s.Get", "s.Lookup")))
	checkCLITree(t, root, expected)
	t.Setenv("PATH", "/usr/bin:/bin")
	undo := []string{"undo", "--operation-id", receipt.ID}
	path := filepath.Join(root, caller)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeCLIFile(t, path, append(data, '\n'), 0600)
	manual := snapshot(t, root)
	runCLIReceipt(t, bin, root, scope, "undo_conflict", undo...)
	checkCLITree(t, root, manual)
	writeCLIFile(t, path, data, 0600)
	runCLIReceipt(t, bin, root, scope, "", undo...)
	checkCLITree(t, root, original)
}

func checkGoBuilds(t *testing.T, bin string) {
	root := t.TempDir()
	const scope = "go.mod"
	files := map[string]string{
		scope:            "module example.test/store\ngo 1.26\n",
		"store.go":       "package store\n\ntype Store struct{}\nfunc (Store) Get() {}\ntype Other struct{}\nfunc (Other) Get() {}\nfunc shared(s Selected) { s.Get() }\n",
		"normal.go":      "//go:build !integration\n\npackage store\n\ntype Selected = Store\n\nfunc normal(s Store) { s.Get() }\n",
		"tagged.go":      "//go:build integration\n\npackage store\n\ntype Selected = Store\n",
		"tagged_test.go": "//go:build integration\n\npackage store\n\nfunc testOnly(s Store) { s.Get() }\n",
	}
	for path, data := range files {
		writeCLIFile(t, filepath.Join(root, path), []byte(data), 0600)
	}
	args := []string{"rename", "--file", "store.go", "--symbol", "Store.Get()", "--new-name", "Fetch"}
	for _, tc := range []struct{ replacement, reason string }{{"Other", "rename_conflict"}, {"Missing", "incomplete_project"}} {
		writeCLIFile(t, filepath.Join(root, "tagged.go"), []byte(strings.Replace(files["tagged.go"], "= Store", "= "+tc.replacement, 1)), 0600)
		unchanged := snapshot(t, root)
		runCLIReceipt(t, bin, root, scope, tc.reason, args...)
		checkCLITree(t, root, unchanged)
	}
	writeCLIFile(t, filepath.Join(root, "tagged.go"), []byte(files["tagged.go"]), 0600)
	original := snapshot(t, root)
	t.Run("second engine failure", func(t *testing.T) {
		real, err := exec.LookPath("gopls")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		t.Setenv("REAL_GOPLS", real)
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		writeCLIFile(t, filepath.Join(dir, "gopls"), []byte(`#!/bin/sh
case "$GOFLAGS" in *-tags=integration*) exit 1 ;; esac
exec "$REAL_GOPLS" "$@"
`), 0700)
		runCLIReceipt(t, bin, root, scope, "engine_failed", args...)
		checkCLITree(t, root, original)
	})
	var result cliIntegrationReceipt
	ctx := t.Context()
	t.Run("MCP", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", scope, "--allow-writes")
		client := connect(t, &mcp.CommandTransport{Command: cmd})
		text := call(t, client, "rename_symbol", `{"file":"store.go","symbol":"Store.Get()","new_name":"Fetch"}`, "")
		if json.Unmarshal([]byte(text), &result) != nil || result.Edits != 4 || result.Files != 3 || result.ID == "" {
			t.Fatal(text)
		}
	})
	if result.ID == "" {
		return
	}
	expected := maps.Clone(original)
	for path, data := range files {
		data = strings.Replace(data, "(Store) Get()", "(Store) Fetch()", 1)
		expected[path] = sha256.Sum256([]byte(strings.ReplaceAll(data, "s.Get()", "s.Fetch()")))
	}
	checkCLITree(t, root, expected)
	runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", result.ID)
	checkCLITree(t, root, original)
}

func checkGoSignature(t *testing.T, bin string) {
	root := t.TempDir()
	const scope = "go.mod"
	const decl = "package store\nfunc Get(id int) {}\n"
	const caller = "package store\nfunc use() { Get(1) }\n"
	for path, data := range map[string]string{scope: "module example.test/store\ngo 1.26\n", "store.go": decl, "use.go": caller} {
		writeCLIFile(t, filepath.Join(root, path), []byte(data), 0600)
	}
	original := snapshot(t, root)
	args := []string{"change-signature", "--file", "store.go", "--symbol", "Get(int)", "--changes"}
	for changes, reason := range map[string]string{
		`[{"add":"ok","type":"bool","argument":"1"}]`:   "signature_conflict",
		`[{"add":"ok","type":"bool","argument":""}]`:    "invalid_arguments",
		`[{"add":"ok","type":"bool","default":"true"}]`: "unsupported",
		`[{"add":"ok","type":"bool","position":0}]`:     "unsupported",
		`[{"rename":"id","to":"key"}]`:                  "unsupported",
		`[{"add":"ok","type":"bool"},{"remove":"id"}]`:  "unsupported",
	} {
		runCLIReceipt(t, bin, root, scope, reason, append(args, changes)...)
		checkCLITree(t, root, original)
	}
	got := runCLIReceipt(t, bin, root, scope, "", append(args, `[{"add":"ok","type":"bool","argument":"false","position":1}]`)...)
	want := maps.Clone(original)
	want["store.go"] = sha256.Sum256([]byte("package store\nfunc Get(id int, ok bool) {}\n"))
	want["use.go"] = sha256.Sum256([]byte("package store\nfunc use() { Get(1, false) }\n"))
	checkCLITree(t, root, want)
	runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", got.ID)
	checkCLITree(t, root, original)
	ctx := t.Context()
	var result struct {
		cliIntegrationReceipt
		Diagnostics struct{ Errors int }
	}
	t.Run("MCP", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "serve", "--root", root, "--trust-solution", scope, "--allow-writes")
		client := connect(t, &mcp.CommandTransport{Command: cmd})
		list, err := client.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range list.Tools {
			if tool.Name == "change_signature" {
				raw, err := json.Marshal(tool.InputSchema)
				if err != nil || !strings.Contains(string(raw), `"maxItems":1`) || strings.Contains(string(raw), `"default"`) {
					t.Fatal(string(raw), err)
				}
			}
		}
		text := call(t, client, "change_signature", `{"file":"store.go","symbol":"Get(int)","changes":[{"add":"ok","type":"bool"}]}`, "")
		if json.Unmarshal([]byte(text), &result) != nil || result.ID == "" || result.Diagnostics.Errors != 1 || !strings.Contains(text, "missing_argument") {
			t.Fatal(text)
		}
	})
	if result.ID == "" {
		return
	}
	want["use.go"] = original["use.go"]
	checkCLITree(t, root, want)
	runCLIReceipt(t, bin, root, scope, "", "undo", "--operation-id", result.ID)
	checkCLITree(t, root, original)
}
