package operationwire

import (
	"errors"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

type Receipt map[string]any

func (r Receipt) Failed() bool { return r["status"] != "success" }

func Invalid(err error) Receipt {
	return Receipt{"status": "failed", "reason": "invalid_arguments", "message": err.Error()}
}

func Outcome(o application.Outcome) (Receipt, error) {
	if o.Status == "partial" || o.Status == "unknown" {
		payload := map[string]any{"status": o.Status, "reason": o.Reason, "recovery_required": true}
		if o.Status == "partial" {
			payload["written"], payload["remaining"] = len(o.Written), o.Files-len(o.Written)
			payload["paths"] = o.Written
			if o.RecoveryID != "" {
				payload["recovery_id"] = o.RecoveryID
			}
		}
		return payload, nil
	}
	if o.Reason != "" {
		payload := Refusal(o.Reason)
		if o.Reason == "recovery_required" && o.RecoveryID != "" {
			payload["recovery_id"] = o.RecoveryID
		}
		if o.Reason == "undo_conflict" && len(o.Conflicts) != 0 {
			payload["paths"] = o.Conflicts
		}
		return payload, nil
	}
	if o.RecoveryID != "" && o.OperationID == "" && o.Files > 0 {
		return Receipt{"status": "success", "recovery_id": o.RecoveryID, "files": o.Files}, nil
	}
	if o.OperationID == "" || o.RecoveryID != "" || o.Files <= 0 {
		return nil, errors.New("incomplete operation outcome")
	}
	payload := map[string]any{"status": "success", "operation_id": o.OperationID, "files": o.Files}
	attachDiagnostics(payload, o.Diagnostics)
	if o.Scope != "" {
		payload["scope"], payload["edits"] = o.Scope, o.Edits
	}
	return payload, nil
}

func attachDiagnostics(payload map[string]any, diagnostics []application.Diagnostic) {
	if len(diagnostics) == 0 {
		return
	}
	type key struct{ code, message string }
	files := map[string]int{}
	groups := map[key]int{}
	var paths []string
	var rows [][]any
	for _, d := range diagnostics {
		k := key{d.Code, d.Message}
		i, ok := groups[k]
		if !ok {
			i = len(rows)
			groups[k] = i
			rows = append(rows, []any{d.Code, d.Message, [][3]int{}})
		}
		sites := rows[i][2].([][3]int)
		if len(sites) >= 10 {
			if len(rows[i]) == 3 {
				rows[i] = append(rows[i], 0)
			}
			rows[i][3] = rows[i][3].(int) + 1
			continue
		}
		f, ok := files[d.Path]
		if !ok {
			f = len(paths)
			files[d.Path] = f
			paths = append(paths, d.Path)
		}
		rows[i][2] = append(sites, [3]int{f, d.Line, d.Column})
	}
	payload["diagnostics"] = map[string]any{"errors": len(diagnostics), "paths": paths, "group_fields": []string{"code", "message", "sites", "more"}, "site_fields": []string{"f", "line", "column"}, "groups": rows}
}
