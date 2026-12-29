package roslyn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

type Engine struct {
	DLL      string
	prepared *preparedTree
}

func (e Engine) Rename(ctx context.Context, before application.Snapshot, request application.Rename) ([]application.Change, []application.Diagnostic, string) {
	if !editable(request.File) {
		return nil, nil, "unsupported"
	}
	if !filepath.IsAbs(e.DLL) {
		return nil, nil, "engine_failed"
	}
	if info, err := os.Stat(e.DLL); err != nil || !info.Mode().IsRegular() {
		return nil, nil, "engine_failed"
	}
	if request.NewName == "" && len(request.Changes) == 0 {
		return nil, nil, "invalid_name"
	}
	inputs := make(map[string][]byte, len(inputNames))
	for _, path := range inputNames {
		entry, ok := before[path]
		if !ok {
			return nil, nil, "incomplete_project"
		}
		if sha256.Sum256(entry.Data) != entry.Hash {
			return nil, nil, "stale"
		}
		if !utf8.Valid(entry.Data) || bytes.HasPrefix(entry.Data, []byte("\uFEFF")) {
			return nil, nil, "incomplete_project"
		}
		inputs[path] = entry.Data
	}
	candidate, err := Compute(ctx, e.DLL, inputs, request)
	return candidateChanges(candidate, inputs, err)
}

func candidateChanges(candidate Candidate, inputs map[string][]byte, err error) ([]application.Change, []application.Diagnostic, string) {
	switch {
	case errors.Is(err, context.Canceled):
		return nil, nil, "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return nil, nil, "deadline_exceeded"
	case errors.Is(err, errIncompleteProject):
		return nil, nil, LoadReason(err)
	case errors.Is(err, errStale):
		return nil, nil, "stale"
	case err != nil:
		return nil, nil, "engine_failed"
	}
	switch candidate.Status {
	case "stale":
		return nil, nil, "stale"
	case "ambiguous":
		return nil, nil, "ambiguous_target"
	case "unsupported":
		return nil, candidate.Diagnostics, candidate.Reason
	case "ok":
		changes := make([]application.Change, 0, len(candidate.Files))
		for _, file := range candidate.Files {
			changes = append(changes, application.Change{
				Path: file.Path, Data: postimage(inputs[file.Path], file.Edits), Edits: len(file.Edits),
			})
		}
		return changes, candidate.Diagnostics, ""
	default:
		return nil, nil, "engine_failed"
	}
}

func postimage(src []byte, edits []Edit) []byte {
	data := bytes.Clone(src)
	for i := len(edits) - 1; i >= 0; i-- {
		edit := edits[i]
		data = slices.Replace(data, edit.Start, edit.End, []byte(edit.New)...)
	}
	return data
}
