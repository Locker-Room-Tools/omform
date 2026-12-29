package mcpserver

import (
	"encoding/json"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestInterruptedResult(t *testing.T) {
	for _, o := range []application.Outcome{
		{Status: "partial", Reason: "destination_changed", Files: 2, Written: []string{"Consumer/Usage.cs"}},
		{Status: "unknown", Reason: "finalization_failed"},
	} {
		r, err := result(o)
		if err != nil || !r.IsError || len(r.Content) != 1 {
			t.Fatal(r, err)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(r.Content[0].(*mcp.TextContent).Text), &body); err != nil {
			t.Fatal(err)
		}
		if body["status"] != o.Status || body["reason"] != o.Reason || body["recovery_required"] != true || body["operation_id"] != nil {
			t.Fatal(body)
		}
		if o.Status == "partial" && (body["written"] != float64(1) || body["remaining"] != float64(1) || body["paths"].([]any)[0] != o.Written[0]) {
			t.Fatal(body)
		}
		if o.Status == "unknown" && body["written"] != nil {
			t.Fatal(body)
		}
	}
}

func TestGroupRefusal(t *testing.T) {
	r, err := result(application.Outcome{Reason: "incompatible_file_group"})
	if err != nil || !r.IsError {
		t.Fatal(err)
	}
	var body struct{ Reason, Message string }
	if json.Unmarshal([]byte(r.Content[0].(*mcp.TextContent).Text), &body) != nil || body.Reason != "incompatible_file_group" || len(body.Message) == 0 || len(body.Message) > 160 {
		t.Fatal(body)
	}
}
