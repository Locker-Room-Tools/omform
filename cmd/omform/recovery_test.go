//go:build integration && darwin && arm64 && cgo

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type recoveryReply struct {
	Status, Reason            string
	ID                        string `json:"recovery_id"`
	Operation                 string `json:"operation_id"`
	Written, Remaining, Files int
	Paths                     []string
}

func recoveryCall(ctx context.Context, client *mcp.ClientSession, tool, args string) (recoveryReply, error) {
	var reply recoveryReply
	r, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: json.RawMessage(args)})
	if err != nil {
		return reply, err
	}
	if len(r.Content) != 1 || r.StructuredContent != nil {
		return reply, fmt.Errorf("unexpected MCP framing: %v", r)
	}
	text, ok := r.Content[0].(*mcp.TextContent)
	if !ok || json.Unmarshal([]byte(text.Text), &reply) != nil || r.IsError != (reply.Status != "success") || reply.Operation != "" {
		return reply, fmt.Errorf("unexpected recovery response: %v", r.Content)
	}
	return reply, nil
}

func TestServeRecovery(t *testing.T) {
	checkServeRecovery(t, buildWithWorker(t))
}

func checkServeRecovery(t *testing.T, bin string) {
	const fixture = "../../research/probes/roslyn/fixture"
	const caller = "Consumer/Usage.cs"
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	root := filepath.Join(dir, "checkout")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	original := snapshot(t, fixture)
	must(workspace.CopyFixture(root, os.DirFS(fixture)))
	must(exec.CommandContext(t.Context(), "git", "init", "-q", root).Run())
	before := snapshot(t, root)
	partial := maps.Clone(before)
	source, err := os.ReadFile(filepath.Join(root, caller))
	must(err)
	partial[caller] = sha256.Sum256(bytes.Replace(source, []byte("Measurements.Measure("), []byte("Measurements.Compute("), 1))

	// Fail the second Git boundary check after the caller was replaced.
	// The host and worker are normal builds with no test-only fault switches.
	git, err := exec.LookPath("git")
	must(err)
	must(os.Symlink(filepath.Dir(git), filepath.Join(dir, "real")))
	const stop = `#!/bin/sh
if /usr/bin/grep -q 'Measurements.Compute(' Consumer/Usage.cs; then exit 1; fi
exec "${0%/*}/real/git" "$@"
`
	must(os.WriteFile(filepath.Join(dir, "git"), []byte(stop), 0700))
	probe := exec.CommandContext(t.Context(), filepath.Join(dir, "git"), "rev-parse", "--show-toplevel")
	probe.Dir = root
	probe.Env = []string{"GIT_OPTIONAL_LOCKS=0"}
	if out, err := probe.CombinedOutput(); err != nil {
		t.Fatalf("git shim: %v %s", err, out)
	}
	ctx := t.Context()
	start := func(t *testing.T, writable, interrupt bool) *mcp.ClientSession {
		args := []string{"serve", "--root", root, "--trust-solution", "Fixture.slnx"}
		if writable {
			args = append(args, "--allow-writes")
		}
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Stderr = os.Stderr
		path := t.TempDir()
		if interrupt {
			path = dir + ":" + os.Getenv("PATH")
		}
		cmd.Env = append(os.Environ(), "PATH="+path)
		return connect(t, &mcp.CommandTransport{Command: cmd})
	}
	interrupt := func(t *testing.T) string {
		t.Helper()
		got, err := recoveryCall(t.Context(), start(t, true, true), "rename_symbol", rename)
		if err != nil || got.Status != "partial" || got.ID == "" || got.Written != 1 || got.Remaining != 1 || len(got.Paths) != 1 || got.Paths[0] != caller || !maps.Equal(partial, snapshot(t, root)) {
			t.Fatalf("interrupted rename: %+v %v", got, err)
		}
		return got.ID
	}
	args := func(id string) string { return `{"recovery_id":"` + id + `"}` }
	var first, second string
	t.Run("interrupt", func(t *testing.T) { first = interrupt(t) })
	t.Run("read only", func(t *testing.T) {
		client := start(t, false, false)
		list, err := client.ListTools(t.Context(), nil)
		if err != nil || len(list.Tools) != 3 {
			t.Fatal(list, err)
		}
		if got := call(t, client, "undo", undo, "recovery_required"); strings.Contains(got, "recovery_id") {
			t.Fatal(got)
		}
	})
	t.Run("discover and race", func(t *testing.T) {
		evidence := snapshot(t, filepath.Join(os.Getenv("HOME"), ".sifilis"))
		client := start(t, true, false)
		got, err := recoveryCall(t.Context(), client, "undo", undo)
		if err != nil || got.Status != "failed" || got.Reason != "recovery_required" || got.ID != first || !maps.Equal(partial, snapshot(t, root)) || !maps.Equal(evidence, snapshot(t, filepath.Join(os.Getenv("HOME"), ".sifilis"))) {
			t.Fatal(got, err)
		}
		call(t, client, "recover", args("foreign"), "invalid_recovery_id")
		type result struct {
			reply recoveryReply
			err   error
		}
		responses := make(chan result, 2)
		ready := make(chan struct{})
		for range 2 {
			go func() {
				<-ready
				reply, err := recoveryCall(ctx, client, "recover", args(first))
				responses <- result{reply, err}
			}()
		}
		close(ready)
		successes := 0
		for range 2 {
			res := <-responses
			r := res.reply
			if res.err != nil {
				t.Fatal(res.err)
			}
			if r.Status == "success" && r.ID == first && r.Files == 1 {
				successes++
			} else if r.Status != "failed" || r.ID != "" || r.Reason != "busy" && r.Reason != "invalid_recovery_id" {
				t.Fatal(r)
			}
		}
		if successes != 1 || !maps.Equal(before, snapshot(t, root)) {
			t.Fatal("expected exactly one restoration")
		}
		call(t, client, "recover", args(first), "invalid_recovery_id")
	})
	t.Run("new incident", func(t *testing.T) {
		second = interrupt(t)
		if first == second {
			t.Fatal("reused incident ID")
		}
	})
	t.Run("delayed request", func(t *testing.T) {
		client := start(t, true, false)
		call(t, client, "recover", args(first), "invalid_recovery_id")
		got, err := recoveryCall(t.Context(), client, "rename_symbol", rename)
		if err != nil || got.Reason != "recovery_required" || got.ID != second || !maps.Equal(partial, snapshot(t, root)) {
			t.Fatal(got, err)
		}
	})
	must(os.WriteFile(filepath.Join(root, caller), []byte("// external save\n"), 0600))
	edited := snapshot(t, root)
	t.Run("external change", func(t *testing.T) {
		client := start(t, true, false)
		call(t, client, "recover", args(second), "recovery_conflict")
		for _, got := range []string{call(t, client, "undo", undo, "recovery_required"), call(t, client, "rename_symbol", rename, "recovery_required")} {
			if strings.Contains(got, "recovery_id") {
				t.Fatal(got)
			}
		}
	})
	if !maps.Equal(edited, snapshot(t, root)) || !maps.Equal(original, snapshot(t, fixture)) {
		t.Fatal("lost external or original bytes")
	}
}
