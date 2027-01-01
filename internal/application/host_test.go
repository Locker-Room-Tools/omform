package application

import (
	"context"
	"testing"
)

type observedSession struct {
	result       Outcome
	observations [][]Change
	cancel       context.CancelFunc
}

func (s *observedSession) Ready() error                                       { return nil }
func (s *observedSession) Capture() (Snapshot, error)                         { return Snapshot{"A.cs": {}}, nil }
func (s *observedSession) Commit(context.Context, Snapshot, []Change) Outcome { return s.result }
func (s *observedSession) Restore(context.Context, Snapshot, string) Outcome  { return s.result }
func (s *observedSession) RecoveryID(context.Context) string                  { return "incident" }
func (s *observedSession) Recover(context.Context, string) Outcome            { return s.result }
func (s *observedSession) Rename(context.Context, Snapshot, Rename) ([]Change, []Diagnostic, string) {
	if s.cancel != nil {
		s.cancel()
	}
	return []Change{{Path: "A.cs", Data: []byte("updated")}}, nil, ""
}
func (s *observedSession) AfterWrite(changes []Change) {
	s.observations = append(s.observations, changes)
}

func TestOnlyCommittedEditsAdvanceSession(t *testing.T) {
	for _, result := range []Outcome{{OperationID: "first"}, {Reason: "write_failed"}, {Reason: "cancelled"}, {Status: "partial", Reason: "destination_changed"}, {Status: "unknown", Reason: "finalization_failed"}} {
		s := &observedSession{result: result}
		h := Host{Engine: s, Workspace: s}
		out := h.Rename(t.Context(), Rename{File: "A.cs"})
		if out.OperationID != result.OperationID || len(s.observations) != 1 {
			t.Fatal(out, s.observations)
		}
		changes := s.observations[0]
		if result.OperationID != "" {
			if len(changes) != 1 || string(changes[0].Data) != "updated" {
				t.Fatal(changes)
			}
		} else if changes != nil {
			t.Fatal(changes)
		}
	}
	s := &observedSession{}
	h := Host{Engine: s, Workspace: s}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.cancel = cancel
	if out := h.Rename(ctx, Rename{File: "A.cs"}); out.Reason != "cancelled" || len(s.observations) != 0 {
		t.Fatal(out, s.observations)
	}
	h.Undo(t.Context(), "first")
	h.Recover(t.Context(), "incident")
	if len(s.observations) != 2 || s.observations[0] != nil || s.observations[1] != nil {
		t.Fatal(s.observations)
	}
}
