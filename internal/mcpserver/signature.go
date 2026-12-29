package mcpserver

import (
	"context"

	"github.com/Locker-Room-Tools/sifilis/internal/operationwire"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func addSignature(s *mcp.Server, ops Operations) {
	move := fields{"move", "position"}.schema()
	move["properties"].(map[string]any)["position"] = map[string]any{"type": "integer", "minimum": 0}
	add := fields{"add", "type", "default", "argument"}.schema()
	add["required"] = fields{"add", "type"}
	add["properties"].(map[string]any)["position"] = move["properties"].(map[string]any)["position"]
	mods := fields{"modifiers", "set"}.schema()
	mods["properties"].(map[string]any)["set"] = map[string]any{"type": "array", "uniqueItems": true, "items": map[string]any{"type": "string", "minLength": 1}}
	input := fields{"file", "symbol", "changes"}.schema()
	input["properties"].(map[string]any)["changes"] = map[string]any{
		"type": "array", "minItems": 1, "items": map[string]any{"oneOf": []any{fields{"return_type"}.schema(), mods, add, fields{"rename", "to"}.schema(), move, fields{"remove"}.schema()}},
	}
	s.AddTool(&mcp.Tool{
		Name: "change_signature", InputSchema: input,
		Description: `Change a C# signature. Use the same selector as rename_symbol. Apply edits in order by current name, e.g. [{"rename":"id","to":"key"},{"move":"key","position":0},{"remove":"unused"}]. Add with {"add":"ct","type":"CancellationToken","argument":"ct"}. Optional position is zero-based. default sets a declaration default, argument supplies a caller expression. Omitting both leaves missing arguments and reports errors. Use {"return_type":"long"} or {"modifiers":"x","set":["ref"]} ([] clears). Check diagnostics for conversion errors. One Undo.`,
	}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		r, failure := operationwire.ParseSignature(req.Params.Arguments)
		if failure != nil {
			return reply(failure, nil)
		}
		return reply(operationwire.SignatureOutcome(ops.Rename(ctx, r), r))
	})
}
