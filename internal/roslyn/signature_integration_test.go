//go:build integration

package roslyn

import (
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestOrderedSignature(t *testing.T) {
	engine := Engine{DLL: worker(t)}
	const caller = "Consumer/Usage.cs"
	for _, tc := range []struct {
		name, call   string
		edits        []application.SignatureEdit
		params, want string
	}{
		{"move before fixed tail", "F(Next(), 2, 3)", []application.SignatureEdit{{Move: "skip", Position: new(0)}}, "int skip, int x, int y", "F(x: Next(), skip: 2, y: 3)"},
		{"move to end", "F(Next(), 2, 3)", []application.SignatureEdit{{Move: "x", Position: new(2)}}, "int skip, int y, int x", "F(x: Next(), skip: 2, y: 3)"},
		{"keep named order", "F(y: Next(), x: Next(), skip: 0)", []application.SignatureEdit{{Move: "y", Position: new(0)}}, "int y, int x, int skip", "F(y: Next(), x: Next(), skip: 0)"},
		{"remove middle", "F(Next(), 0, Next())", []application.SignatureEdit{{Remove: "skip"}}, "int x, int y", "F(Next(), Next())"},
		{"remove last argument", "F(x: 1, y: 2, skip: 3)", []application.SignatureEdit{{Remove: "skip"}}, "int x, int y", "F(x: 1, y: 2)"},
		{"used parameter", "F(1, 0, 3)", []application.SignatureEdit{{Remove: "x"}}, "", ""},
		{"effectful positional", "F(1, Next(), 3)", []application.SignatureEdit{{Remove: "skip"}}, "", ""},
		{"effectful named", "F(y: 3, skip: Next(), x: 1)", []application.SignatureEdit{{Move: "y", Position: new(0)}, {Remove: "skip"}}, "", ""},
		{"invalid after remove", "F(1, 0, 3)", []application.SignatureEdit{{Remove: "skip"}, {Move: "x", Position: new(2)}}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := fixture(t)
			r := application.Rename{File: request.File, Symbol: "Calc.F(int, int, int)", Changes: tc.edits}
			inputs[r.File] = append(inputs[r.File], "\npublic static class Calc { public static int F(int x, int skip, int y) => x - y; }"...)
			inputs[caller] = append(inputs[caller], ("\nclass Check { int Next() => 1; int Run() => Calc." + tc.call + "; }")...)
			changes, _, reason := engine.Rename(t.Context(), snapshot(inputs), r)
			if tc.want == "" {
				if reason != "rename_conflict" || len(changes) != 0 {
					t.Fatalf("unsafe result: %s %+v", reason, changes)
				}
				return
			}
			if reason != "" {
				t.Fatal(reason)
			}
			expected := map[string]string{r.File: strings.Replace(string(inputs[r.File]), "int x, int skip, int y", tc.params, 1)}
			if tc.want != tc.call {
				expected[caller] = strings.Replace(string(inputs[caller]), tc.call, tc.want, 1)
			}
			for _, change := range changes {
				if string(change.Data) != expected[change.Path] {
					t.Fatalf("unexpected %s: %s", change.Path, change.Data)
				}
				delete(expected, change.Path)
			}
			if len(expected) != 0 {
				t.Fatal("missing edits", expected)
			}
		})
	}
}

func TestRemoveDoesNotChangeInference(t *testing.T) {
	inputs := fixture(t)
	r := application.Rename{File: request.File, Symbol: "Calc.Pick<T>(T, T)", Changes: []application.SignatureEdit{{Remove: "unused"}}}
	inputs[r.File] = append(inputs[r.File], "\npublic static class Calc { public static T Pick<T>(T first, T unused) => first; }"...)
	inputs["Consumer/Usage.cs"] = append(inputs["Consumer/Usage.cs"], `
class Check {
    int Outer(int x) => 1;
    int Outer(long x) => 2;
    int Run() => Outer(Calc.Pick(1, 2L));
}`...)
	engine := Engine{DLL: worker(t)}
	changes, _, reason := engine.Rename(t.Context(), snapshot(inputs), r)
	if reason != "rename_conflict" || len(changes) != 0 {
		t.Fatalf("inference changed: %q %+v", reason, changes)
	}
}
