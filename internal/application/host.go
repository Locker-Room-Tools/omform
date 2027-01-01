package application

import (
	"context"
	"errors"
	"sync"
)

var ErrUnsupported = errors.New("unsupported workspace or filesystem")

type Workspace interface {
	Ready() error
	Capture() (Snapshot, error)
	Commit(context.Context, Snapshot, []Change) Outcome
	Restore(context.Context, Snapshot, string) Outcome
	RecoveryID(context.Context) string
	Recover(context.Context, string) Outcome
}

type Engine interface {
	Rename(context.Context, Snapshot, Rename) ([]Change, []Diagnostic, string)
}

type Change struct {
	Path  string
	Data  []byte
	Edits int
}

type Diagnostic struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
}

type SignatureEdit struct {
	ReturnType string   `json:"return_type,omitempty"`
	Modifiers  string   `json:"modifiers,omitempty"`
	Set        []string `json:"set,omitzero"`
	Add        string   `json:"add,omitempty"`
	Type       string   `json:"type,omitempty"`
	Default    string   `json:"default,omitempty"`
	Argument   string   `json:"argument,omitempty"`
	Rename     string   `json:"rename,omitempty"`
	To         string   `json:"to,omitempty"`
	Move       string   `json:"move,omitempty"`
	Position   *int     `json:"position,omitempty"`
	Remove     string   `json:"remove,omitempty"`
}

type Rename struct {
	Changes               []SignatureEdit
	File, Symbol, NewName string
	Parameter             string
}

type Outcome struct {
	Diagnostics                []Diagnostic
	Status, RecoveryID         string
	Reason, OperationID, Scope string
	Files, Edits               int
	Written                    []string
	Conflicts                  []string
}

type Host struct {
	Workspace Workspace
	Engine    Engine
	active    sync.Mutex
}

// Only a confirmed commit supplies postimages. Other write outcomes invalidate cached inputs.
func (h *Host) afterWrite(changes []Change) {
	if observer, ok := h.Engine.(interface{ AfterWrite([]Change) }); ok {
		observer.AfterWrite(changes)
	}
}

func (h *Host) Rename(ctx context.Context, r Rename) Outcome {
	// shortcut: the standalone host has one slot. Add a FIFO with shared mode.
	if !h.active.TryLock() {
		return Outcome{Reason: "busy"}
	}
	defer h.active.Unlock()
	if err := h.Workspace.Ready(); err != nil {
		return h.withIncident(ctx, Unavailable(err))
	}
	if ctx.Err() != nil {
		return Cancelled(ctx)
	}
	before, err := h.Workspace.Capture()
	if err != nil {
		return refusal(err)
	}
	if _, ok := before[r.File]; !ok {
		return Outcome{Reason: "unauthorized"}
	}
	changes, diagnostics, reason := h.Engine.Rename(ctx, before, r)
	if ctx.Err() != nil {
		return Cancelled(ctx)
	}
	if reason != "" {
		return Outcome{Reason: reason, Diagnostics: diagnostics}
	}
	if len(changes) == 0 {
		return Outcome{Reason: "engine_failed"}
	}
	out := h.withIncident(ctx, h.Workspace.Commit(ctx, before, changes))
	if out.Reason == "" && out.Status == "" && out.OperationID != "" {
		out.Diagnostics = diagnostics
		h.afterWrite(changes)
	} else {
		h.afterWrite(nil)
	}
	return out
}

func (h *Host) Undo(ctx context.Context, id string) Outcome {
	if !h.active.TryLock() {
		return Outcome{Reason: "busy"}
	}
	defer h.active.Unlock()
	if err := h.Workspace.Ready(); err != nil {
		return h.withIncident(ctx, Unavailable(err))
	}
	if ctx.Err() != nil {
		return Cancelled(ctx)
	}
	before, err := h.Workspace.Capture()
	if err != nil {
		return refusal(err)
	}
	h.afterWrite(nil)
	return h.withIncident(ctx, h.Workspace.Restore(ctx, before, id))
}

func (h *Host) withIncident(ctx context.Context, out Outcome) Outcome {
	if out.Status == "partial" || out.Reason == "recovery_required" {
		out.RecoveryID = h.Workspace.RecoveryID(ctx)
	}
	return out
}

func (h *Host) Recover(ctx context.Context, id string) Outcome {
	if !h.active.TryLock() {
		return Outcome{Reason: "busy"}
	}
	defer h.active.Unlock()
	if ctx.Err() != nil {
		return Cancelled(ctx)
	}
	h.afterWrite(nil)
	return h.Workspace.Recover(ctx, id)
}

func Cancelled(ctx context.Context) Outcome {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Outcome{Reason: "deadline_exceeded"}
	}
	return Outcome{Reason: "cancelled"}
}

func Unavailable(err error) Outcome {
	if errors.Is(err, ErrUnsupported) {
		return Outcome{Reason: "unsupported"}
	}
	return Outcome{Reason: "recovery_required"}
}

func refusal(err error) Outcome {
	if errors.Is(err, ErrUnsupported) {
		return Outcome{Reason: "unsupported"}
	}
	return Outcome{Reason: "unauthorized"}
}
