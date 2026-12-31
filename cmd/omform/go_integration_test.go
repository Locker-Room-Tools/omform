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
