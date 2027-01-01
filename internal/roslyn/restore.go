package roslyn

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
)

type preparedTree struct {
	tree          *os.Root
	session       *workspace.Session
	run           string
	before, files map[string]string
	loaded, build bool
	pending       []string
	expired       bool
}

func dotnet(ctx context.Context, run string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "dotnet", args...)
	cmd.Dir = filepath.Join(run, "tree")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + run, "DOTNET_NOLOGO=1", "DOTNET_CLI_TELEMETRY_OPTOUT=1"}
	return cmd
}

// Prepare restores once in the same private tree that Roslyn will evaluate.
func (e *Engine) Prepare(ctx context.Context, s *workspace.Session, feed string, build bool) (func(), error) {
	if info, err := os.Stat(feed); !filepath.IsAbs(feed) || strings.ContainsAny(feed, ";\r\n") || err != nil || !info.IsDir() {
		return nil, errors.New("C# preparation requires an absolute local package directory")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	run, before, err := buildCopy(ctx, s)
	if err != nil {
		return nil, err
	}
	tree, err := os.OpenRoot(filepath.Join(run, "tree"))
	if err != nil {
		_ = os.RemoveAll(run)
		return nil, err
	}
	cleanup := func() { _ = tree.Close(); _ = os.RemoveAll(run) }
	cmd := dotnet(ctx, run, "restore", filepath.Join(run, "tree", s.Solution()),
		"--source", feed, "--packages", filepath.Join(run, "tree", "obj", "packages"),
		"--no-http-cache", "--disable-build-servers", "-p:NuGetAudit=false", "-p:RestoreAdditionalProjectSources=")
	cmd.Env = append(cmd.Env, "TMPDIR="+run+"/")
	if err := cmd.Run(); err != nil {
		cleanup()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, projectBlocker("restore_failed")
	}
	if build {
		compile := dotnet(ctx, run, "build", s.Solution(), "--no-restore", "--disable-build-servers", "-m:4")
		compile.Env = cmd.Env
		if err := compile.Run(); err != nil {
			cleanup()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, projectBlocker("build_failed")
		}
	}
	staged, err := workspace.OpenSession(ctx, cmd.Dir, s.Solution())
	if err != nil {
		cleanup()
		return nil, err
	}
	files, err := captureTree(ctx, staged, "", true)
	staged.Close()
	if err != nil || !unchanged(before, files) {
		cleanup()
		return nil, errStale
	}
	e.prepared = &preparedTree{tree: tree, session: s, run: run, before: before, files: files, build: build}
	return cleanup, nil
}

func unchanged(before, after map[string]string) bool {
	for path, hash := range before {
		if after[path] != hash {
			return false
		}
	}
	return true
}
