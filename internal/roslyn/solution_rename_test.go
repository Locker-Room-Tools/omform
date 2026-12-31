package roslyn

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/workspace"
)

func TestSolutionRenameEvidence(t *testing.T) {
	root := t.TempDir()
	const entry = "Service.slnx"
	const project = "Api.csproj"
	const source = "Api.cs"
	const other = "Other.cs"
	const code = "class Api { void Run() {} }"
	for path, data := range map[string]string{entry: "<Solution/>", project: "<Project/>", source: code, other: "class Other {}"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := workspace.OpenSession(t.Context(), root, entry)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	before, err := capture(t.Context(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	r := application.Rename{File: source, Symbol: "Api.Run()", NewName: "Start"}
	for _, tc := range []struct {
		name   string
		mutate func(*renameReply)
		want   error
	}{
		{"valid", func(*renameReply) {}, nil},
		{"shared source", func(reply *renameReply) {
			second := reply.Projects[0]
			second.Framework = "net8.0"
			reply.Projects = append(reply.Projects, second)
		}, nil},
		{"duplicate source", func(reply *renameReply) {
			reply.Projects[0].Sources = []string{source, source}
		}, errIncompleteProject},
		{"duplicate framework", func(reply *renameReply) {
			reply.Projects = append(reply.Projects, reply.Projects[0])
		}, errIncompleteProject},
		{"method instead of parameter", func(*renameReply) {}, errWorker},
		{"missing unchanged input", func(reply *renameReply) { delete(reply.Inputs, other) }, errIncompleteProject},
		{"changed source", func(reply *renameReply) { reply.Inputs[source] = digest(nil) }, errStale},
		{"wrong project", func(reply *renameReply) { reply.Candidate.Target.Project = "Other.csproj" }, errIncompleteProject},
		{"edit project file", func(reply *renameReply) { reply.Candidate.Files[0].Path = project }, errIncompleteProject},
		{"missing candidate", func(reply *renameReply) { reply.Candidate = Candidate{} }, errWorker},
		{"mixed refusal", func(reply *renameReply) {
			reply.Candidate.Status = "ambiguous"
			reply.Candidate.Reason = "multiple_bindings"
		}, errWorker},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := renameReply{
				Solution: Solution{Status: "ok", Solution: entry, Configuration: "Debug", SDK: "10.0.404", Inputs: maps.Clone(before),
					Projects: []EvaluatedProject{{Project: project, Sources: []string{source, other}, Framework: "net10.0"}}},
				Candidate: Candidate{Status: "ok", Target: Target{project, source, 17, "Run", r.Symbol}, Files: []File{{source, []Edit{{17, 20, "Run", "Start"}}}}},
			}
			tc.mutate(&reply)
			r := r
			if tc.name == "method instead of parameter" {
				r.Parameter = "count"
			}
			err := reply.validateRename(s, before, map[string][]byte{source: []byte(code)}, r)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	engine := Engine{DLL: filepath.Join(root, "Worker.dll")}
	if got, _, reason := engine.RenameSolution(ctx, s, r); reason != "cancelled" || len(got) != 0 {
		t.Fatalf("cancel: %s %v", reason, got)
	}
}
