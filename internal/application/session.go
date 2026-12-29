package application

import (
	"context"
	"errors"
)

var ErrRecoveryRequired = errors.New("recovery required")

// A successful startup load does not authorize edits or Undo.
type ReadOnlySession struct {
	Binding interface {
		Check(context.Context, string) error
	}
}

func (s ReadOnlySession) Rename(ctx context.Context, r Rename) Outcome {
	return s.check(ctx, r.File)
}

func (s ReadOnlySession) Undo(ctx context.Context, _ string) Outcome {
	return s.check(ctx, "")
}

func (s ReadOnlySession) check(ctx context.Context, source string) Outcome {
	err := s.Binding.Check(ctx, source)
	if ctx.Err() != nil {
		return Cancelled(ctx)
	}
	if errors.Is(err, ErrRecoveryRequired) {
		return Outcome{Reason: "recovery_required"}
	}
	if err != nil {
		return refusal(err)
	}
	return Outcome{Reason: "unsupported"}
}
