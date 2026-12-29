package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const rename = `{"file":"Library/Measurements.cs","symbol":"Measurements.Measure(int, int)","new_name":"Compute"}`
const undo = `{"operation_id":"op_42"}`

func connect(t *testing.T, transport mcp.Transport) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "dev"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	if info := session.InitializeResult().ServerInfo; info == nil || info.Name != "omform" || info.Version == "" {
		t.Fatalf("unexpected MCP server identity: %+v", info)
	}
	return session
}

func call(t *testing.T, client *mcp.ClientSession, tool, args, reason string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	r, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: json.RawMessage(args)})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Content) != 1 || r.StructuredContent != nil {
		t.Fatalf("unexpected result for %s: %+v", args, r)
	}
	text := r.Content[0].(*mcp.TextContent).Text
	var payload struct{ Status, Reason string }
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatal(err)
	}
	if r.IsError != (reason != "") || payload.Reason != reason || reason != "" && payload.Status != "failed" {
		t.Fatalf("%s: expected %q, got %s", args, reason, text)
	}
	return text
}

const signature = `{"file":"Library/Measurements.cs","symbol":"Measurements.Measure(int, int)","changes":[{"rename":"minuend","to":"left"}]}`

func invalidCalls(t *testing.T, client *mcp.ClientSession) {
	t.Helper()
	for _, edits := range []string{
		`null`, `[]`, `[null]`, `{}`, `[{}]`, `[{"rename":"a"}]`, `[{"rename":"a","to":""}]`,
		`[{"rename":"a","to":false}]`, `[{"rename":"a","to":"b","mode":"private-value"}]`,
		`[{"rename":"a","to":"b","t\u006f":"c"}]`, `[{"rename":"a","to":"\ud800"}]`,
		`[{"rename":"a","to":"b"},{"remove":null}]`,
		`[{"return_type":null}]`, `[{"modifiers":"x","set":["in","in"]}]`, `[{"modifiers":"x"}]`, `[{"add":"x"}]`, `[{"add":"x","type":"int","argument":1}]`, `[{"add":"x","type":"int","default":null}]`, `[{"add":"x","type":"int","position":-1}]`,
		`[{"move":"a","position":-1}]`, `[{"move":"a","position":1.5}]`, `[{"move":"a","position":1.00000000000000001}]`, `[{"move":"a"}]`, `[{"remove":"a","to":"b"}]`,
	} {
		got := call(t, client, "change_signature", strings.Replace(signature, `[{"rename":"minuend","to":"left"}]`, edits, 1), "invalid_arguments")
		if !strings.Contains(got, "changes") || strings.Contains(got, "private-value") {
			t.Fatal(got)
		}
	}
	call(t, client, "change_signature", strings.Replace(signature, `"file"`, `"line":1,"file"`, 1), "invalid_arguments")
	for _, edits := range []string{`{"rename":"a","to":"b"},{"remove_default":"b"}`, `{"set_default":"id","value":"1"}`} {
		call(t, client, "change_signature", strings.Replace(signature, `{"rename":"minuend","to":"left"}`, edits, 1), "unsupported")
	}
	for _, tc := range []struct{ old, bad, field string }{
		{`"symbol"`, `"mode":"private-value","symbol"`, "mode"},
		{`"new_name"`, `"newName"`, "newName"},
		{`"file"`, `"File"`, "File"},
		{`"symbol":"Measurements.Measure(int, int)",`, "", "symbol"},
		{`"symbol"`, `"symbol":"x","symbol"`, "symbol"},
		{`"symbol"`, `"symbol":"x","s\u0079mbol"`, "symbol"},
		{`"Compute"`, "null", "new_name"},
		{`"Compute"`, `""`, "new_name"},
		{`"Compute"`, `{"k":"private-value"}`, "new_name"},
		{`"Measurements.Measure(int, int)"`, `""`, "symbol"},
		{`"Measurements.Measure(int, int)"`, "5", "symbol"},
		{`"Measurements.Measure(int, int)"`, "false", "symbol"},
		{`"symbol":"Measurements.Measure(int, int)"`, `"line":5,"column":23`, "line"},
		{`"symbol"`, `"line":5,"symbol"`, "line"},
		{`"symbol"`, `"column":23,"symbol"`, "column"},
	} {
		got := call(t, client, "rename_symbol", strings.Replace(rename, tc.old, tc.bad, 1), "invalid_arguments")
		if !strings.Contains(got, tc.field) || strings.Contains(got, "private-value") ||
			tc.field == "newName" && !strings.Contains(got, "new_name") {
			t.Errorf("unexpected diagnostic: %s", got)
		}
	}
	for _, args := range []string{
		`{}`, `null`, `[]`, `{"operation_id":""}`, `{"operation_id":null}`, `{"operation_id":1}`,
		`{"operation_id":"\ud800"}`, `{"operation_id":"\udfff"}`,
		`{"operation_id":"x","operation_id":"y"}`, `{"operation_id":"x","force":true}`,
	} {
		call(t, client, "undo", args, "invalid_arguments")
	}
}

func snapshot(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	files := make(map[string][32]byte)
	root := os.DirFS(dir)
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(root, path)
		files[path] = sha256.Sum256(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func buildHost(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "omform")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	return bin
}

func TestStdio(t *testing.T) {
	const original = "../../research/probes/roslyn/fixture"
	before := snapshot(t, original)
	bin := buildHost(t)
	noGrant := exec.CommandContext(t.Context(), bin)
	noGrant.Env = append(os.Environ(), "OMFORM_RUN=")
	if out, err := noGrant.Output(); err == nil || len(out) != 0 {
		t.Fatal("expected refusal before startup without a grant")
	}

	tmp := t.TempDir()
	cmd := exec.CommandContext(t.Context(), bin, "fixture")
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
	cmd.Stderr = os.Stderr
	t.Run("session", func(t *testing.T) {
		client := connect(t, &mcp.CommandTransport{Command: cmd})
		list, err := client.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		schema, err := json.Marshal(list.Tools)
		if err != nil || len(list.Tools) != 3 || list.Tools[0].Name != "change_signature" || list.Tools[1].Name != "rename_symbol" || list.Tools[2].Name != "undo" ||
			strings.Count(string(schema), `"additionalProperties":false`) != 9 || len(schema) > 3584 {
			t.Fatalf("unexpected tool list (%d bytes): %s", len(schema), schema)
		}
		t.Logf("tool list: %d bytes", len(schema))
		runs, err := os.ReadDir(tmp)
		if err != nil || len(runs) != 1 {
			t.Fatalf("want one disposable run: %v %v", runs, err)
		}
		tree := filepath.Join(tmp, runs[0].Name(), "tree")
		if !maps.Equal(before, snapshot(t, tree)) {
			t.Fatal("fixture copy differs from original")
		}
		invalidCalls(t, client)
		// This binary has no adjacent worker deployment.
		call(t, client, "rename_symbol", rename, "engine_failed")
		call(t, client, "undo", undo, "not_latest_operation")
		call(t, client, "undo", `{"operation_id":"�\ufffd\ud83d\ude00"}`, "not_latest_operation")
		call(t, client, "rename_symbol", strings.Replace(rename, "Library/Measurements.cs", "Consumer/Spare.cs", 1), "unsupported")
		for _, file := range []string{"../Library/Measurements.cs", "/etc/passwd", "Library/../Library/Measurements.cs"} {
			call(t, client, "rename_symbol", strings.Replace(rename, "Library/Measurements.cs", file, 1), "unauthorized")
		}
		if !maps.Equal(before, snapshot(t, tree)) {
			t.Fatal("refused requests modified the disposable copy")
		}
	})
	if cmd.ProcessState == nil || !cmd.ProcessState.Success() {
		t.Fatalf("host exit: %v", cmd.ProcessState)
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatalf("fixture cleanup: %v %v", entries, err)
	}
	if !maps.Equal(before, snapshot(t, original)) {
		t.Fatal("host modified the original fixture")
	}
}

type recorder struct{ calls atomic.Int32 }

func (r *recorder) Rename(_ context.Context, req application.Rename) application.Outcome {
	r.calls.Add(1)
	if !reflect.DeepEqual(req, application.Rename{File: "Library/Measurements.cs", Symbol: "Measurements.Measure(int, int)", NewName: "Compute"}) {
		return application.Outcome{Reason: "wrong_request"}
	}
	return application.Outcome{OperationID: "op_42", Scope: "Fixture.slnx", Files: 2, Edits: 2}
}

func (r *recorder) Undo(_ context.Context, id string) application.Outcome {
	r.calls.Add(1)
	return application.Outcome{OperationID: id, Files: 2}
}

func TestDispatch(t *testing.T) {
	ops := new(recorder)
	server, transport := mcp.NewInMemoryTransports()
	session, err := mcpserver.New(ops).Connect(t.Context(), server, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	client := connect(t, transport)
	invalidCalls(t, client)
	if ops.calls.Load() != 0 {
		t.Fatal("invalid arguments reached operations")
	}
	if got := call(t, client, "rename_symbol", rename, ""); got != `{"edits":2,"files":2,"operation_id":"op_42","scope":"Fixture.slnx","status":"success"}` {
		t.Fatal(got)
	}
	if got := call(t, client, "undo", undo, ""); got != `{"files":2,"operation_id":"op_42","status":"success"}` {
		t.Fatal(got)
	}
	if ops.calls.Load() != 2 {
		t.Fatal("expected exactly one dispatch per valid call")
	}
}

func TestRecoverDispatch(t *testing.T) {
	ops := new(recorder)
	server := mcpserver.New(ops)
	mcpserver.AddRecovery(server, func(_ context.Context, id string) application.Outcome {
		ops.calls.Add(1)
		if id != "rec_17" {
			return application.Outcome{Reason: "invalid_recovery_id"}
		}
		return application.Outcome{RecoveryID: id, Files: 1}
	})
	transport, peer := mcp.NewInMemoryTransports()
	session, err := server.Connect(t.Context(), transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	client := connect(t, peer)
	list, err := client.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 4 || list.Tools[1].Name != "recover" {
		t.Fatal(list, err)
	}
	schema, err := json.Marshal(list.Tools[1].InputSchema)
	if err != nil || string(schema) != `{"additionalProperties":false,"properties":{"recovery_id":{"minLength":1,"type":"string"}},"required":["recovery_id"],"type":"object"}` {
		t.Fatal(string(schema), err)
	}
	for _, args := range []string{
		`{}`, `null`, `[]`, `{"recovery_id":""}`, `{"recovery_id":null}`, `{"recovery_id":1}`, `{"recovery_id":true}`, `{"recovery_id":[]}`, `{"recovery_id":"\ud800"}`,
		`{"operation_id":"private-value"}`, `{"recovery_id":"a","recovery_id":"b"}`, `{"recovery_id":"x","recovery_\u0069d":"y"}`, `{"recovery_id":"x","force":true}`,
	} {
		got := call(t, client, "recover", args, "invalid_arguments")
		if strings.Contains(got, "private-value") {
			t.Fatal(got)
		}
	}
	if ops.calls.Load() != 0 {
		t.Fatal("invalid recovery dispatched")
	}
	call(t, client, "recover", `{"recovery_id":"op_42"}`, "invalid_recovery_id")
	if got := call(t, client, "recover", `{"recovery_id":"rec_17"}`, ""); got != `{"files":1,"recovery_id":"rec_17","status":"success"}` {
		t.Fatal(got)
	}
	if ops.calls.Load() != 2 {
		t.Fatal("wrong number of recovery calls")
	}
}
