package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"github.com/Locker-Room-Tools/sifilis/internal/operationwire"
	"github.com/Locker-Room-Tools/sifilis/internal/roslyn"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
)

var cliFlags = map[string][]string{
	"rename":           {"--file", "--symbol", "--new-name"},
	"change-signature": {"--file", "--symbol", "--changes"},
	"undo":             {"--operation-id"},
	"recover":          {"--recovery-id"},
}

const cliBinding = "--root /absolute/worktree --trust-solution Fixture.slnx --allow-writes"

func showCLIHelp(args []string) error {
	if len(args) == 1 {
		switch args[0] {
		case "rename":
			fmt.Println("For a top-level C# class or exported TypeScript interface or type alias use --symbol 'type Widget' and the declaration file. Omit type parameters. The file path stays unchanged.")
			fmt.Println("Quote the current method signature with its owner and parameter types. Omit parameter names. Keep the * for Go pointer receivers.")
			fmt.Println("For TypeScript interfaces and aliases use type-only imports and re-exports. For a function exported by name use 'find<T>(T)' in one project on 6.0.3 or 7.1.2. For an exported const initialized by an arrow or named function expression, use the const name and initializer parameter types.")
			fmt.Println("Go also accepts package functions like 'Find(int)' or 'Map[T](T)' and defined types like 'type Store' (omit type parameters).")
			fmt.Println("omform rename --root /absolute/worktree --allow-writes --trust-solution go.mod --file store.go --symbol '*Store.Get(string)' --new-name Lookup")
			fmt.Println("omform rename --root /absolute/worktree --allow-writes --trust-solution tsconfig.json --file lib/formatter.ts --symbol 'Formatter.format(string, number)' --new-name render")
			fmt.Printf("omform rename %s --file Library/Measurements.cs --symbol 'Measurements.Measure(int, int)' --new-name Compute\n", cliBinding)
		case "change-signature":
			fmt.Println(`Go: append one required parameter. Use one expression valid at every direct call. Omit argument to leave callers unchanged with missing_argument errors. Optional position must equal the current parameter count.`)
			fmt.Println(`omform change-signature --root /absolute/worktree --allow-writes --trust-solution go.mod --file store.go --symbol '*Store.Get(string)' --changes '[{"add":"enabled","type":"bool","argument":"false"}]'`)
			fmt.Println("Change one C# method signature. Supply a JSON array of edits in order, referring to current parameter names.")
			fmt.Printf("omform change-signature %s --file Library/Measurements.cs --symbol 'Measurements.Compute(int, int)' --changes '[{\"rename\":\"minuend\",\"to\":\"left\"},{\"move\":\"left\",\"position\":1}]'\n", cliBinding)
			fmt.Println("For a C# extension method keep this on the receiver type. Omit parameter names from --symbol.")
			fmt.Println(`omform change-signature --root /absolute/worktree --trust-solution Case.slnx --allow-writes --restore-from /absolute/feed --file src/Markdig/Helpers/Newline.cs --symbol 'NewLineExtensions.AsString(this Newline)' --changes '[{"rename":"newline","to":"newLine"}]'`)
			fmt.Println("Edits support rename/to, move/position (zero-based), remove, add/type (optional position, default, argument), return_type and modifiers/set.")
		case "undo":
			fmt.Println("Restore the latest successful refactoring using its receipt's operation_id.")
			fmt.Printf("omform undo %s --operation-id \"$id\"\n", cliBinding)
		case "recover":
			fmt.Println("Restore confirmed changes from an interrupted operation using its receipt's recovery_id.")
			fmt.Printf("omform recover %s --recovery-id \"$id\"\n", cliBinding)
		default:
			return errors.New("unknown command; see omform --help")
		}
		if args[0] == "rename" || args[0] == "change-signature" {
			fmt.Println("C# only: --restore-from ABS authorizes one private restore from a trusted local NuGet directory. Use --build-from ABS instead to also run a private Debug build.")
		}
		fmt.Println("Specify an absolute worktree root and a workspace-relative trusted solution. Keep the same HOME for Undo and Recover.")
		return nil
	}
	if len(args) != 0 {
		return errors.New("usage: omform help [command]")
	}
	fmt.Print(`Usage: omform <command> [options]

  rename             Rename a method, C# class, Go function or type, or TypeScript function, interface or type alias.
  change-signature   Edit a C# method or append one Go parameter.
  undo               Restore the latest successful refactoring by operation ID.
  recover            Recover confirmed changes by recovery ID.
  serve              Start the MCP server with a trusted worktree.
  disposable         Start MCP on a disposable C# worktree copy.
  fixture            Start MCP on the bundled fixture.

Use omform <command> --help for refactoring command examples. Each operation
requires --root ABS, --trust-solution REL and --allow-writes. For TypeScript
use --trust-solution tsconfig.json. For Go use --trust-solution go.mod (default build plus integration when declared). Quote the current overload signature, including
the owner for methods and the source parameter types. Each operation prints one JSON receipt
to stdout. Failures report diagnostics to stderr and exit nonzero.
C# rename, change-signature and serve accept --restore-from ABS to authorize
one private restore from a trusted local NuGet directory. Use --build-from ABS instead to also run a private Debug build.

Run edits in order in one shell command. Stream each receipt directly:

  omform rename --root "$root" --trust-solution Fixture.slnx --allow-writes \
    --file Library/Measurements.cs --symbol 'Measurements.Measure(int, int)' \
    --new-name Compute &&
  omform change-signature --root "$root" --trust-solution Fixture.slnx --allow-writes \
    --file Library/Measurements.cs --symbol 'Measurements.Compute(int, int)' \
    --changes '[{"rename":"minuend","to":"left"}]'

Use the updated selector at each step. On failure the chain stops and
earlier edits remain. Keep the last successful operation_id for undo.
Close any MCP server holding this worktree before running the chain.
MSBuild may execute trusted project code.
`)
	return nil
}

func parseCLI(command string, args []string) (map[string]string, error) {
	required := append([]string{"--root", "--trust-solution", "--allow-writes"}, cliFlags[command]...)
	values := make(map[string]string, len(required))
	for len(args) != 0 {
		key := args[0]
		args = args[1:]
		if !slices.Contains(required, key) && !((key == "--restore-from" || key == "--build-from") && (command == "rename" || command == "change-signature")) {
			return nil, fmt.Errorf("unexpected argument %.64q; see omform %s --help", key, command)
		}
		if _, seen := values[key]; seen {
			return nil, fmt.Errorf("expected %s exactly once", key)
		}
		if key == "--allow-writes" {
			values[key] = "true"
			continue
		}
		if len(args) > 0 && strings.HasPrefix(args[0], "--") {
			return nil, fmt.Errorf("missing value for %s before %.64q", key, args[0])
		}
		if len(args) == 0 || args[0] == "" || !utf8.ValidString(args[0]) {
			return nil, fmt.Errorf("%s requires a nonempty Unicode value", key)
		}
		values[key] = args[0]
		args = args[1:]
	}
	for _, key := range required {
		if values[key] == "" {
			return nil, fmt.Errorf("missing required argument %s", key)
		}
	}
	if values["--restore-from"] != "" && values["--build-from"] != "" {
		return nil, errors.New("choose only one of --restore-from and --build-from")
	}
	for _, key := range []string{"--restore-from", "--build-from"} {
		if feed := values[key]; feed != "" && (!filepath.IsAbs(feed) || language.ForEntry(values["--trust-solution"]) != language.CSharp) {
			return nil, fmt.Errorf("%s requires a C# solution and an absolute package directory", key)
		}
	}
	return values, nil
}

func runCLI(command string, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		return showCLIHelp([]string{command})
	}
	flags, err := parseCLI(command, args)
	if err != nil {
		return printReceipt(operationwire.Invalid(err))
	}
	kind := language.ForEntry(flags["--trust-solution"])
	r := application.Rename{File: flags["--file"], Symbol: flags["--symbol"], NewName: flags["--new-name"]}
	if command == "change-signature" {
		raw, err := json.Marshal(map[string]any{"file": r.File, "symbol": r.Symbol, "changes": json.RawMessage(flags["--changes"])})
		if err != nil {
			return printReceipt(operationwire.Invalid(errors.New("--changes requires valid JSON")))
		}
		var failed operationwire.Receipt
		r, failed = operationwire.ParseSignature(raw)
		if failed != nil {
			return printReceipt(failed)
		}
		if kind != language.Unknown && !kind.SupportsChangeSignature() {
			return printReceipt(operationwire.Receipt{"status": "failed", "reason": "unsupported", "message": "Change Signature requires a C# solution or Go module."})
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	receipt, err := cliOperation(ctx, command, flags, r)
	if err != nil {
		if code := roslyn.LoadReason(err); code != "" {
			return printReceipt(operationwire.Refusal(code))
		}
		reason := "workspace_unavailable"
		if errors.Is(err, workspace.ErrWorktreeBusy) {
			reason = "busy"
		}
		receipt = operationwire.Receipt{"status": "failed", "reason": reason, "message": err.Error()}
	}
	return printReceipt(receipt)
}

func cliOperation(ctx context.Context, command string, flags map[string]string, r application.Rename) (operationwire.Receipt, error) {
	var receipt operationwire.Receipt
	err := withWorktree(ctx, flags["--root"], flags["--trust-solution"], cmp.Or(flags["--restore-from"], flags["--build-from"]), flags["--build-from"] != "", true, func(ops worktreeOperations) error {
		var err error
		var out application.Outcome
		switch command {
		case "rename", "change-signature":
			out = ops.Rename(ctx, r)
		case "undo":
			out = ops.Undo(ctx, flags["--operation-id"])
		case "recover":
			out = ops.recoverIncident(ctx, flags["--recovery-id"])
		}
		if command == "change-signature" {
			receipt, err = operationwire.SignatureOutcome(out, r)
		} else {
			receipt, err = operationwire.Outcome(out)
		}
		return err
	})
	return receipt, err
}

func printReceipt(receipt operationwire.Receipt) error {
	if err := json.NewEncoder(os.Stdout).Encode(receipt); err != nil {
		return fmt.Errorf("cannot write operation receipt: %w", err)
	}
	if diagnostics, ok := receipt["diagnostics"].(map[string]any); ok {
		fmt.Fprintf(os.Stderr, "%v compiler diagnostics in operation receipt\n", diagnostics["errors"])
	}
	if receipt.Failed() {
		return refusalError(receipt)
	}
	return nil
}

func refusalError(receipt operationwire.Receipt) error {
	if blocker, ok := receipt["blocker"]; ok {
		return fmt.Errorf("%s [%s]: %s", receipt["reason"], blocker, receipt["message"])
	}
	if message, ok := receipt["message"].(string); ok {
		return fmt.Errorf("%s: %s", receipt["reason"], message)
	}
	return fmt.Errorf("%s", receipt["reason"])
}
