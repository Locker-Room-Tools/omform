package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"github.com/Locker-Room-Tools/sifilis/internal/operationwire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var version = "dev"

type Operations interface {
	Rename(context.Context, application.Rename) application.Outcome
	Undo(context.Context, string) application.Outcome
}

func New(ops Operations) *mcp.Server {
	return NewFor(ops, language.CSharp)
}

func NewFor(ops Operations, kind language.Kind) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "omform", Version: version},
		&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{}})
	if kind.SupportsChangeSignature() {
		addSignature(s, ops, kind)
	}
	rename := fields{"file", "symbol", "new_name"}
	description := "Rename one C# method or top-level class. Use a workspace-relative declaration file. For a class use 'type Widget' without type parameters. The file path stays unchanged. For a method use its current source signature, e.g. Orders.Process(int) or Outer<T>.Inner.Map<U>(T, ref U). Include nested types, generic parameters, type spelling, nullable marks and parameter modifiers including this on extension receivers. Omit the owner namespace, return type, parameter names, constraints and defaults."
	if kind == language.Go {
		description = "Rename a Go method, package function or defined type across packages in the default build and, when declared, the integration build. Give its relative declaration file and current signature, e.g. type Store (omit type parameters), Find(int), Map[T](T) or *Cache[T].Put(T, T). Keep the receiver pointer. Omit parameter names and results. Preserve visibility."
	} else if kind == language.TypeScript {
		description = "Rename a TypeScript class method or a named top-level export in its workspace-relative declaration file. For an interface or type alias use 'type Widget' without generic parameters. Use type-only imports and re-exports. For a method or function use Formatter.format(string, number) or find<T>(T) with exact parameter types. Omit outer parameter names, optional markers, defaults and return type. For a const arrow or named function expression use the const name and initializer signature. Top-level exports require one project on 6.0.3 or 7.1.2."
	}
	s.AddTool(&mcp.Tool{Name: "rename_symbol", InputSchema: rename.schema(), Description: description}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a, err := rename.parse(req.Params.Arguments)
		if err != nil {
			return invalid(err)
		}
		return result(ops.Rename(ctx, application.Rename{
			File: a["file"], Symbol: a["symbol"], NewName: a["new_name"],
		}))
	})
	undo := fields{"operation_id"}
	s.AddTool(&mcp.Tool{
		Name: "undo", InputSchema: undo.schema(),
		Description: "Restore the latest successful refactoring by operation ID.",
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		a, err := undo.parse(req.Params.Arguments)
		if err != nil {
			return invalid(err)
		}
		return result(ops.Undo(ctx, a["operation_id"]))
	})
	return s
}

// AddRecovery is reserved for explicitly writable worktree sessions.
func AddRecovery(s *mcp.Server, recoverIncident func(context.Context, string) application.Outcome) {
	input := fields{"recovery_id"}
	s.AddTool(&mcp.Tool{
		Name: "recover", InputSchema: input.schema(),
		Description: "Restore confirmed changes from one interrupted operation by recovery ID.",
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		args, err := input.parse(req.Params.Arguments)
		if err != nil {
			return invalid(err)
		}
		return result(recoverIncident(ctx, args["recovery_id"]))
	})
}

func invalid(err error) (*mcp.CallToolResult, error) {
	return reply(operationwire.Invalid(err), nil)
}

func result(o application.Outcome) (*mcp.CallToolResult, error) {
	return reply(operationwire.Outcome(o))
}

func reply(payload operationwire.Receipt, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return &mcp.CallToolResult{
		IsError: payload.Failed(),
		Content: []mcp.Content{&mcp.TextContent{Text: string(data)}},
	}, nil
}
