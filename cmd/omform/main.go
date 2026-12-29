package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/mcpserver"
	"github.com/Locker-Room-Tools/sifilis/internal/operationwire"
	"github.com/Locker-Room-Tools/sifilis/internal/roslyn"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "rename", "change-signature", "undo", "recover":
			return runCLI(args[0], args[1:])
		case "--help", "-h", "help":
			return showCLIHelp(args[1:])
		}
	}
	if len(args) > 0 && (args[0] == "serve" || args[0] == "disposable") {
		err := serve(args[0], args[1:])
		if code := roslyn.LoadReason(err); code != "" {
			return refusalError(operationwire.Refusal(code))
		}
		return err
	}
	if len(args) == 1 && args[0] == "fixture" {
		return launchFixture()
	}
	if len(args) != 0 || os.Getenv("OMFORM_RUN") == "" {
		return errors.New("expected an Omform command, see omform --help")
	}

	// The parent supplies open directories. A path alone never grants access.
	dir := os.NewFile(3, os.Getenv("OMFORM_RUN"))
	tree := os.NewFile(4, "tree")
	state := os.NewFile(5, "state")
	if dir == nil || tree == nil || state == nil {
		return errors.New("missing fixture handles")
	}
	defer dir.Close()
	defer tree.Close()
	defer state.Close()
	grant, err := workspace.Bind(dir, tree, state)
	if err != nil {
		return errors.New("invalid or busy fixture grant")
	}
	defer grant.Close()
	engine, err := localEngine()
	if err != nil {
		return err
	}
	return serveGranted(grant, engine)
}

func serveGranted(grant *workspace.Grant, engine application.Engine) error {
	writer := workspace.NewWriter(grant)
	server := mcpserver.New(&application.Host{
		Workspace: writer,
		Engine:    engine,
	})
	if err := server.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		return errors.New("MCP session failed")
	}
	// A clean exit lets the launcher remove the run by name.
	if err := grant.Check(); err != nil {
		return errors.New("copy binding changed before cleanup")
	}
	if err := writer.Ready(); err != nil && !errors.Is(err, application.ErrUnsupported) {
		return errors.New("copy recovery required")
	}
	return nil
}

func localEngine() (roslyn.Engine, error) {
	exe, err := os.Executable()
	if err != nil {
		return roslyn.Engine{}, err
	}
	return roslyn.Engine{DLL: filepath.Join(filepath.Dir(exe), "roslyn", "Worker.dll")}, nil
}

// launchFixture is the trusted test harness. Only the child serves MCP.
func launchFixture() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	base, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(root, base); err != nil || filepath.IsLocal(rel) {
		return errors.New("fixture needs a temporary directory outside the repository")
	}
	run, err := os.MkdirTemp(base, "omform-")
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
	if err := workspace.CopyFixture(tree, os.DirFS("research/probes/roslyn/fixture")); err != nil {
		return err
	}

	child := exec.Command(exe)
	child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
	child.Env = append(os.Environ(), "OMFORM_RUN="+run)
	for _, path := range []string{run, tree, state} {
		dir, err := os.Open(path)
		if err != nil {
			return err
		}
		defer dir.Close()
		child.ExtraFiles = append(child.ExtraFiles, dir)
	}
	if err := workspace.Initialize(child.ExtraFiles[0], child.ExtraFiles[1], child.ExtraFiles[2]); err != nil {
		return err
	}
	if err := child.Run(); err != nil {
		retire = false
		return fmt.Errorf("host failed, retained private fixture at %s: %w", run, err)
	}
	return nil
}
