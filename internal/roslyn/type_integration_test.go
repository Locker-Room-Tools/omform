//go:build integration

package roslyn

import (
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

func TestSignatureTypes(t *testing.T) {
	type edit = application.SignatureEdit
	mods := func(values ...string) edit {
		set := append([]string{}, values...)
		return edit{Modifiers: "x", Set: set}
	}
	long := edit{ReturnType: "long"}
	const direct = "int Run(int v) => Calc.F(v);"
	const use = "long Run(int v) => Calc.F(v);"
	const method = "int F(int x) => x;"
	for _, tc := range []struct {
		name, decl, param, caller string
		edits                     []edit
		want, call, reason        string
		errors                    int
	}{
		{"widen", method, "int", use, []edit{long}, "long F(int x)", use, "", 0},
		{"consumer", method, "int", direct, []edit{long}, "long F(int x)", direct, "", 1},
		{"body and caller", method, "int", direct + " int Other()=>unknown;", []edit{{ReturnType: "string"}}, "string F(int x)", direct, "", 2},
		{"missing type", method, "int", direct, []edit{{ReturnType: "NoType"}}, "", "", "rename_conflict", -1},
		{"overload", method, "int", "int G(int a)=>1; int G(long a)=>2; int Run()=>G(Calc.F(1));", []edit{long}, "", "", "rename_conflict", 0},
		{"indexer", method, "int", "int this[int i]=>1; int this[long i]=>2; int Run()=>this[Calc.F(0)];", []edit{long}, "", "", "rename_conflict", 0},
		{"operator", method, "int", "public static int operator +(Check a,int b)=>1; public static int operator +(Check a,long b)=>2; int Run()=>this+Calc.F(0);", []edit{long}, "", "", "rename_conflict", 0},
		{"inferred", method, "int", "int G(int a)=>1; int G(long a)=>2; int Run(){var v=Calc.F(1);return G(v);}", []edit{long}, "", "", "rename_conflict", 0},
		{"ref", method, "int", direct, []edit{mods("ref")}, "int F(ref int x)", "Calc.F(ref v)", "", 0},
		{"out", "int F(int x) => x = 7;", "int", direct, []edit{mods("out")}, "int F(out int x)", "Calc.F(out v)", "", 0},
		{"in", method, "int", direct, []edit{mods("in")}, "int F(in int x)", direct, "", 0},
		{"clear", "int F(ref int x) => x;", "ref int", "int Run(int v) => Calc.F(x: ref v);", []edit{mods()}, "int F(int x)", "Calc.F(x: v)", "", 0},
		{"params", "int F(int[] x) => x.Length;", "int[]", "int Run(int[] v) => Calc.F(v);", []edit{mods("params")}, "int F(params int[] x)", "Calc.F(v)", "", 0},
		{"combined", method, "int", use, []edit{long, mods("ref")}, "long F(ref int x)", "Calc.F(ref v)", "", 0},
		{"unsupported", method, "int", direct, []edit{long, mods("ref", "out")}, "", "", "unsupported", 0},
		{"literal", method, "int", "int Run()=>Calc.F(1);", []edit{mods("ref")}, "", "", "rename_conflict", 0},
		{"used", method, "int", direct, []edit{long, {Remove: "x"}}, "", "", "rename_conflict", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := fixture(t)
			const app = "Consumer/Usage.cs"
			r := application.Rename{File: request.File, Symbol: "Calc.F(" + tc.param + ")", Changes: tc.edits}
			inputs[r.File] = append(inputs[r.File], ("\npublic static class Calc { public static " + tc.decl + " }")...)
			inputs[app] = append(inputs[app], ("\nclass Check { " + tc.caller + " }")...)
			changes, ds, reason := (Engine{DLL: worker(t)}).Rename(t.Context(), snapshot(inputs), r)
			if reason != tc.reason || tc.errors >= 0 && len(ds) != tc.errors {
				t.Fatalf("%q %+v", reason, ds)
			}
			if reason != "" {
				if len(changes) != 0 {
					t.Fatal("edits on refusal")
				}
				return
			}
			for _, c := range changes {
				inputs[c.Path] = c.Data
			}
			if !strings.Contains(string(inputs[r.File]), tc.want) || !strings.Contains(string(inputs[app]), tc.call) {
				t.Fatal(string(inputs[r.File]), string(inputs[app]))
			}
		})
	}
}
