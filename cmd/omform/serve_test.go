package main

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestServeRequiresBinding(t *testing.T) {
	bin := buildHost(t)
	t.Setenv("HOME", t.TempDir())
	parent := t.TempDir()
	root := filepath.Join(parent, "my app")
	const project = "src/Orders.slnx"
	create := func() {
		if err := os.MkdirAll(filepath.Join(root, "src"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{project, "Second.sln", "src/Order.cs"} {
			if err := os.WriteFile(filepath.Join(root, path), []byte(path), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	create()
	// Any attempt to start dotnet would leave evidence outside the selected root.
	if err := os.WriteFile(filepath.Join(parent, "dotnet"), []byte("#!/bin/sh\ntouch \"$CANARY\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CANARY", filepath.Join(parent, "engine-started"))
	t.Setenv("PATH", parent+":"+os.Getenv("PATH"))
	before := snapshot(t, parent)
	for _, args := range [][]string{
		{"--allow-writes", "--root", root, "--trust-solution", project, "--allow-writes"},
		{}, {"--root", root}, {"--trust-solution", project},
		{"--root", root, "--solution", project},
		{"--root", root, "--trust-solution", project, "--trust-solution", "Second.sln"},
		{"--root", root, "--root", root, "--trust-solution", project},
		{"--root", root, "--trust-solution", "../Other.sln"},
		{"--root", root, "--trust-solution", "Missing.sln"},
		{"--root", root, "--trust-solution", project, "Second.sln"},
	} {
		for _, command := range []string{"serve", "disposable"} {
			cmd := exec.CommandContext(t.Context(), bin, append([]string{command}, args...)...)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if out, err := cmd.Output(); err == nil || len(out) != 0 || stderr.Len() == 0 || !maps.Equal(before, snapshot(t, parent)) {
				t.Fatalf("expected clean refusal for %v, got %v %s", args, err, out)
			}
		}
	}
}
