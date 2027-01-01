//go:build integration && darwin && arm64 && cgo

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInstalledPackage(t *testing.T) {
	dir := os.Getenv("OMFORM_TEST_INSTALL")
	if dir == "" {
		t.Skip("run bash tests/package.sh with a local archive")
	}
	bin := filepath.Join(dir, "omform")
	t.Run("Go", func(t *testing.T) { checkGoWorktree(t, bin) })
	t.Run("Recovery", func(t *testing.T) { checkServeRecovery(t, bin) })
	t.Run("CSharp", func(t *testing.T) { checkWorktreeRename(t, bin) })
	t.Run("TypeScript", func(t *testing.T) { checkTypeScriptWorktree(t, bin) })
	t.Run("CLICSharp", func(t *testing.T) { checkCLICSharp(t, bin) })
	t.Run("CLITypeScript", func(t *testing.T) { checkCLITypeScript(t, bin) })
}
