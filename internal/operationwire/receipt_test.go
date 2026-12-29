package operationwire

import (
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestRepeatedDiagnosticCountsOmittedSites(t *testing.T) {
	var sites []application.Diagnostic
	for line := 1; line <= 12; line++ {
		sites = append(sites, application.Diagnostic{Code: "CS7036", Message: "Missing argument", Path: "Calls.cs", Line: line, Column: 1})
	}
	payload := map[string]any{}
	attachDiagnostics(payload, sites)
	d := payload["diagnostics"].(map[string]any)
	rows := d["groups"].([][]any)
	if d["errors"] != 12 || len(d["paths"].([]string)) != 1 || len(rows) != 1 || len(rows[0]) != 4 || len(rows[0][2].([][3]int)) != 10 || rows[0][3] != 2 {
		t.Fatal(d)
	}
}

func TestRefusalGuidance(t *testing.T) {
	for _, tc := range []struct{ code, reason, blocker, hint string }{
		{"prepared_snapshot_changed", "stale", "prepared_snapshot_changed", "--restore-from"},
		{"missing_restore_assets", "incomplete_project", "missing_restore_assets", "--restore-from"},
		{"visual_studio_import", "incomplete_project", "visual_studio_import", "MSB4278"},
		{"missing_ts_helper", "incomplete_project", "missing_ts_helper", "TS2354"},
		{"unsupported_mjs", "unsupported", "unsupported_source_extension", ".mjs"},
		{"ambiguous_target", "ambiguous_target", "", "unique"},
		{"symbol_not_found", "symbol_not_found", "", "Owner.method(types)"},
	} {
		got, err := Outcome(application.Outcome{Reason: tc.code})
		message, _ := got["message"].(string)
		blocker, hasBlocker := got["blocker"].(string)
		if err != nil || got["status"] != "failed" || got["reason"] != tc.reason || blocker != tc.blocker || hasBlocker != (tc.blocker != "") || !strings.Contains(message, tc.hint) {
			t.Fatal(tc, got, err)
		}
	}
}

func TestOrdinaryStaleHasNoPreparationAdvice(t *testing.T) {
	r := Refusal("stale")
	if r["blocker"] != nil || r["message"] != nil {
		t.Fatal(r)
	}
}
