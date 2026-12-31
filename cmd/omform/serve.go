package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/golang"
	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"github.com/Locker-Room-Tools/sifilis/internal/mcpserver"
	"github.com/Locker-Room-Tools/sifilis/internal/roslyn"
	"github.com/Locker-Room-Tools/sifilis/internal/typescript"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func serve(command string, args []string) error {
	var root, solution, feed string
	var allowWrites, build bool
	for len(args) > 0 {
		if args[0] == "--allow-writes" {
			if command != "serve" || allowWrites {
				return errors.New("expected at most one --allow-writes on serve")
			}
			allowWrites = true
			args = args[1:]
			continue
		}
		if len(args) < 2 {
			return errors.New("missing argument value")
		}
		switch args[0] {
		case "--root":
			if root != "" || args[1] == "" {
				return errors.New("expected exactly one nonempty --root")
			}
			root = args[1]
		case "--restore-from", "--build-from":
			build = args[0] == "--build-from"
			if command != "serve" || feed != "" || args[1] == "" {
				return errors.New("expected at most one nonempty --restore-from or --build-from on serve")
			}
			feed = args[1]
		case "--trust-solution":
			if solution != "" || args[1] == "" {
				return errors.New("expected exactly one nonempty --trust-solution")
			}
			solution = args[1]
		default:
			return errors.New("unexpected argument, expected --root and --trust-solution")
		}
		args = args[2:]
	}
	if root == "" || solution == "" {
		return fmt.Errorf("usage: omform %s --root /path --trust-solution path/to/App.slnx (serve also accepts tsconfig.json or go.mod)", command)
	}
	kind := language.ForEntry(solution)
	if kind != language.Unknown && !kind.SupportsDisposableCopy() && command == "disposable" {
		return errors.New("Use serve on an existing worktree for TypeScript or Go")
	}
	ctx := context.Background()
	if command == "disposable" {
		session, err := workspace.OpenWorktreeSession(root, solution)
		if err != nil {
			return err
		}
		defer session.Close()
		engine, err := localEngine()
		if err != nil {
			return err
		}
		return serveDisposable(ctx, session, engine)
	}
	return withWorktree(ctx, root, solution, feed, build, allowWrites, func(ops worktreeOperations) error {
		server := mcpserver.NewFor(ops, kind)
		if allowWrites {
			mcpserver.AddRecovery(server, ops.recoverIncident)
		}
		if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil {
			return errors.New("MCP session failed")
		}
		return nil
	})
}

type worktreeOperations struct {
	mcpserver.Operations
	recoverIncident func(context.Context, string) application.Outcome
}

func withWorktree(ctx context.Context, root, solution, feed string, build, allowWrites bool, run func(worktreeOperations) error) error {
	if feed != "" && language.ForEntry(solution) != language.CSharp {
		return errors.New("--restore-from or --build-from requires a C# solution")
	}
	session, err := workspace.OpenWorktreeSession(root, solution)
	if err != nil {
		return err
	}
	defer session.Close()
	kind := language.ForEntry(solution)
	var engine roslyn.Engine
	if kind == language.CSharp {
		engine, err = localEngine()
		if err != nil {
			return err
		}
	}
	worktree, err := session.Acquire(ctx)
	if err != nil {
		return err
	}
	defer worktree.Close()
	// An interrupted edit can leave the solution unable to compile.
	err = worktree.Check(ctx, "")
	if err != nil && !errors.Is(err, application.ErrRecoveryRequired) {
		return err
	}
	if feed != "" && err == nil {
		cleanup, err := engine.Prepare(ctx, session, feed, build)
		if err != nil {
			return err
		}
		defer cleanup()
	}
	var ops mcpserver.Operations = application.ReadOnlySession{Binding: worktree}
	recoverIncident := func(context.Context, string) application.Outcome {
		return application.Outcome{Reason: "recovery_conflict"}
	}
	if allowWrites {
		var writer *workspace.Writer
		if err == nil {
			writer, err = worktree.BindWriter(ctx)
		} else {
			writer, err = worktree.BindRecovery(ctx)
		}
		if err != nil && !errors.Is(err, application.ErrRecoveryRequired) {
			return fmt.Errorf("cannot enable worktree writes: %w", err)
		}
		if writer != nil && kind == language.Go {
			host := &application.Host{Workspace: writer, Engine: golang.Engine{Authorize: writer.AuthorizeRename}}
			ops, recoverIncident = host, host.Recover
		} else if writer != nil && kind == language.TypeScript {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			adapter := &typescript.Engine{Worker: filepath.Join(filepath.Dir(exe), "typescript", "worker.cjs"), Authorize: writer.AuthorizeRename}
			before, err := writer.Capture()
			if err != nil {
				return err
			}
			adapter.Bind(before)
			host := &application.Host{Workspace: writer, Engine: adapter}
			ops, recoverIncident = host, host.Recover
		} else if writer != nil && kind == language.CSharp {
			adapter := &roslyn.SolutionEngine{Engine: engine, Session: session, BindInputs: writer.AuthorizeRename}
			if !worktree.Resumed() {
				if err := adapter.LoadScope(ctx); err != nil {
					return fmt.Errorf("cannot load trusted solution: %w", err)
				}
			}
			host := &application.Host{Workspace: writer, Engine: adapter}
			ops, recoverIncident = host, host.Recover
		}
	} else if err == nil && kind == language.CSharp {
		if _, err := engine.Load(ctx, session); err != nil {
			return fmt.Errorf("cannot load trusted solution: %w", err)
		}
	}
	return run(worktreeOperations{ops, recoverIncident})
}

// Only the fresh run receives a writer. The selected checkout supplies input bytes.
func serveDisposable(ctx context.Context, source *workspace.Session, engine roslyn.Engine) error {
	run, err := roslyn.DisposableCopy(ctx, source)
	if err != nil {
		return err
	}
	retire := true
	defer func() {
		if retire {
			_ = os.RemoveAll(run)
		}
	}()
	tree, state := filepath.Join(run, "tree"), filepath.Join(run, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		return err
	}
	var handles []*os.File
	for _, path := range []string{run, tree, state} {
		dir, err := os.Open(path)
		if err != nil {
			return err
		}
		defer dir.Close()
		handles = append(handles, dir)
	}
	if err := workspace.Initialize(handles[0], handles[1], handles[2]); err != nil {
		return err
	}
	session, err := workspace.OpenSession(ctx, tree, source.Solution())
	if err != nil {
		return err
	}
	defer session.Close()
	scope, err := engine.Load(ctx, session)
	if err != nil {
		return fmt.Errorf("cannot load disposable solution: %w", err)
	}
	configuration, sources := scope.CopyInputs()
	grant, err := workspace.BindSolution(handles[0], handles[1], handles[2], scope.Solution, configuration, sources)
	if err != nil {
		return err
	}
	defer grant.Close()
	fmt.Fprintln(os.Stderr, "Disposable tree:", tree)
	retire = false
	if err := serveGranted(grant, &roslyn.SolutionEngine{Engine: engine, Session: session}); err != nil {
		return fmt.Errorf("retained disposable run at %s: %w", run, err)
	}
	retire = true
	return nil
}
