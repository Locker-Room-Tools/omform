//go:build integration

package roslyn

import (
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestAddParameter(t *testing.T) {
	const caller = "Consumer/Usage.cs"
	const declaration = "public static int F(int x) => x;"
	const use = "int Run(int limit) => Calc.F(3);"
	for _, tc := range []struct {
		name                                     string
		edit                                     application.SignatureEdit
		extra, calls, params, invocation, reason string
		errors                                   int
	}{
		{"argument", application.SignatureEdit{Argument: "limit"}, "", use, "int x, int n", "Calc.F(3, n: limit)", "", 0},
		{"default", application.SignatureEdit{Default: "4"}, "", use, "int x, int n = 4", "Calc.F(3)", "", 0},
		{"both", application.SignatureEdit{Default: "4", Argument: "4"}, "", use, "int x, int n = 4", "Calc.F(3, n: 4)", "", 0},
		{"neither", application.SignatureEdit{}, "", use, "int x, int n", "Calc.F(3)", "", 1},
		{"insert", application.SignatureEdit{Position: new(0), Argument: "limit"}, "", use, "int n, int x", "Calc.F(x: 3, n: limit)", "", 0},
		{"insert missing", application.SignatureEdit{Position: new(0)}, "", use, "int n, int x", "Calc.F(x: 3)", "", 1},
		{"unbound", application.SignatureEdit{Default: "4", Argument: "missing"}, "", use, "", "", "rename_conflict", 1},
		{"invalid order", application.SignatureEdit{Position: new(0), Default: "4"}, "", use, "", "", "rename_conflict", 1},
		{"invalid default", application.SignatureEdit{Default: "Next()"}, "static int Next()=>4;", use, "", "", "rename_conflict", 1},
		{"overload capture", application.SignatureEdit{}, "public static int F(long x) => 77;", use, "", "", "rename_conflict", 0},
		{"injection", application.SignatureEdit{Argument: "1); Calc.F(5"}, "", use, "", "", "rename_conflict", 0},
		{"delta", application.SignatureEdit{Position: new(0)}, "", use + " int Other()=>unknown;", "int n, int x", "Calc.F(x: 3)", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := fixture(t)
			tc.edit.Add, tc.edit.Type = "n", "int"
			r := application.Rename{File: request.File, Symbol: "Calc.F(int)", Changes: []application.SignatureEdit{tc.edit}}
			inputs[r.File] = append(inputs[r.File], ("\npublic static class Calc { " + declaration + tc.extra + " }")...)
			inputs[caller] = append(inputs[caller], ("\nclass Check { " + tc.calls + " }")...)
			engine := Engine{DLL: worker(t)}
			changes, diags, reason := engine.Rename(t.Context(), snapshot(inputs), r)
			if reason != tc.reason || len(diags) != tc.errors {
				t.Fatalf("reason %q, diagnostics %+v, %d files", reason, diags, len(changes))
			}
			if reason != "" {
				if len(changes) != 0 {
					t.Fatal("edits on refusal")
				}
				return
			}
			if len(diags) > 0 && (diags[0].Code != "CS7036" || diags[0].Path != caller) {
				t.Fatal(diags)
			}
			want := map[string]string{r.File: strings.Replace(string(inputs[r.File]), "F(int x)", "F("+tc.params+")", 1)}
			if tc.invocation != "Calc.F(3)" {
				want[caller] = strings.Replace(string(inputs[caller]), "Calc.F(3)", tc.invocation, 1)
			}
			for _, change := range changes {
				if string(change.Data) != want[change.Path] {
					t.Fatalf("unexpected edit %s", change.Data)
				}
				delete(want, change.Path)
			}
			if len(want) != 0 {
				t.Fatal("missing files", want)
			}
		})
	}
}
