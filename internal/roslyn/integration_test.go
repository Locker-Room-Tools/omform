//go:build integration

package roslyn

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func worker(t *testing.T) string {
	t.Helper()
	dll, err := filepath.Abs("../../engines/roslyn/bin/Release/net10.0/Worker.dll")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dll); err != nil {
		t.Fatal("first run dotnet build engines/roslyn -c Release", err)
	}
	return dll
}

func TestCrossProjectRename(t *testing.T) {
	inputs := fixture(t)
	c, err := Compute(t.Context(), worker(t), inputs, request)
	if err != nil || c.Status != "ok" {
		t.Fatalf("%v %+v", err, c)
	}
	if c.Target.Signature != request.Symbol || c.Target.Offset != 77 || len(c.Files) != 2 || len(c.Inputs) != 6 {
		t.Fatalf("unexpected evidence: %+v", c)
	}
	for i, path := range []string{"Consumer/Usage.cs", request.File} {
		f := c.Files[i]
		if f.Path != path || len(f.Edits) != 1 {
			t.Fatalf("unexpected edits: %+v", f)
		}
		want := bytes.Replace(inputs[path], []byte("Measure("), []byte("Compute("), 1)
		if !bytes.Equal(apply(t, inputs[path], f.Edits), want) {
			t.Fatalf("wrong edit in %s", path)
		}
	}
	if !reflect.DeepEqual(inputs, fixture(t)) {
		t.Fatal("changed input bytes")
	}
}

func TestUTF8AndAdditionalCaller(t *testing.T) {
	inputs := fixture(t)
	r := request
	r.NewName = "Calculate"
	inputs[r.File] = []byte("// 🌱\r\n" + strings.ReplaceAll(string(inputs[r.File]), "\n", "\r\n"))
	const other = "Consumer/Other.cs"
	inputs[other] = bytes.Replace(inputs[other], []byte("=> 0;"), []byte("=> Measurements.Measure(8, 2);"), 1)
	inputs["Consumer/Spare.cs"] = []byte("not part of the project")
	before := snapshot(inputs)
	engine := Engine{DLL: worker(t)}
	changes, _, reason := engine.Rename(t.Context(), before, r)
	if reason != "" || len(changes) != 3 {
		t.Fatalf("wrong result: %q %+v", reason, changes)
	}
	for i, path := range []string{other, "Consumer/Usage.cs", r.File} {
		change := changes[i]
		src := inputs[path]
		if change.Path != path || change.Edits != 1 || !bytes.Equal(change.Data,
			bytes.Replace(src, []byte("Measure("), []byte("Calculate("), 1)) {
			t.Fatalf("wrong change for %s: %+v", path, change)
		}
		change.Data[0] ^= 0x80
	}
	if !reflect.DeepEqual(before, snapshot(inputs)) {
		t.Fatal("reference computation changed input bytes")
	}
}

func TestSourceSignature(t *testing.T) {
	inputs := fixture(t)
	const overloads = `
public class Outer<T> {
    public class Inner {
        public void Map<U>(T key, ref U value, string? label = null) where U : struct { }
        public void Map<U>(T key, U value, string? label = null) where U : struct { }
        public void Run(T key) {
            var n = 1;
            Map(key, ref n);
            Map(key, n);
        }
    }
}
`
	inputs[request.File] = append(inputs[request.File], overloads...)
	r := request
	engine := Engine{DLL: worker(t)}
	before := snapshot(inputs)
	r.Symbol = " Outer<T>.Inner.Map<U>(T,ref U, string? ) "
	changes, _, reason := engine.Rename(t.Context(), before, r)
	want := strings.Replace(string(inputs[r.File]), "Map<U>(T key, ref", "Compute<U>(T key, ref", 1)
	want = strings.Replace(want, "Map(key, ref", "Compute(key, ref", 1)
	if reason != "" || len(changes) != 1 || changes[0].Path != r.File || string(changes[0].Data) != want {
		t.Fatalf("wrong overload: %q %+v", reason, changes)
	}
	for _, selector := range []string{
		"Map", "Inner.Map<U>(T, ref U, string?)", "Outer<T>.Inner.Map(T, ref U, string?)",
		"Outer<T>.Inner.Map<U>(T, ref U, string)", "Outer<T>.Inner.Map<U>(T, refU, string?)",
		"Outer<T>.Inner.Map<U>(T, ref U, System.String?)", "Outer<T>.Inner.Map<U>(T, ref U, string?) // extra",
	} {
		r.Symbol = selector
		if changes, _, reason := engine.Rename(t.Context(), before, r); reason != "symbol_not_found" || len(changes) > 0 {
			t.Errorf("%s: %q, %v", selector, reason, changes)
		}
	}
}

func TestParameterRename(t *testing.T) {
	inputs := fixture(t)
	r := request
	r.Parameter = "minuend"
	r.NewName = "left"
	engine := Engine{DLL: worker(t)}
	changes, _, reason := engine.Rename(t.Context(), snapshot(inputs), r)
	want := bytes.ReplaceAll(inputs[r.File], []byte("minuend"), []byte("left"))
	if reason != "" || len(changes) != 1 || changes[0].Path != r.File || !bytes.Equal(changes[0].Data, want) {
		t.Fatalf("wrong parameter edits: %q %+v", reason, changes)
	}
	r.Symbol = "Derived.Send(int)"
	r.Parameter = "count"
	inputs[r.File] = append(inputs[r.File], "interface I { void Send(int count); } class Derived : I { public void Send(int count) {} }"...)
	if changes, _, reason := engine.Rename(t.Context(), snapshot(inputs), r); reason != "unsupported" || len(changes) > 0 {
		t.Fatalf("interface implementation: %q %+v", reason, changes)
	}
}

func TestSemanticRefusals(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"ambiguous", "ambiguous_target"}, {"same owner across namespaces", "ambiguous_target"}, {"broken caller", "incomplete_project"}, {"explicit interface", "unsupported"},
		{"changed project", "incomplete_project"}, {"wrong signature", "symbol_not_found"},
		{"invalid name", "invalid_name"}, {"conflict", "rename_conflict"},
		{"overload rebind", "rename_conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := fixture(t)
			r := request
			switch tc.name {
			case "same owner across namespaces":
				source := strings.Replace(string(inputs[r.File]), "namespace Fixture;", "namespace Fixture {", 1)
				inputs[r.File] = []byte(source + "} namespace Other { class Measurements { int Measure(int x, int y) => 0; } }")
			case "ambiguous", "conflict":
				name := "Measure"
				if tc.name == "conflict" {
					name = r.NewName
				}
				inputs[r.File] = bytes.Replace(inputs[r.File], []byte("\n}"), []byte("\n    public static int "+name+"(int a, int b) => 0;\n}"), 1)
			case "explicit interface":
				inputs[r.File] = append(inputs[r.File], "interface I { void F(); } class C : I { void I.F() {} }"...)
				r.Symbol = "C.I.F()"
			case "broken caller":
				inputs["Consumer/Other.cs"] = []byte("class Broken {")
			case "changed project":
				inputs["Consumer/Consumer.csproj"] = []byte("<Project/>")
			case "wrong signature":
				r.Symbol = "Measurements.Measure(long, long)"
			case "invalid name":
				r.NewName = "bad name"
			case "overload rebind":
				// An existing Compute(9, 4) must keep binding to the long overload.
				inputs[r.File] = bytes.Replace(inputs[r.File], []byte("\n}"),
					[]byte("\n    public static int Compute(long a, long b) => 0;\n}"), 1)
				inputs["Consumer/Other.cs"] = bytes.Replace(inputs["Consumer/Other.cs"],
					[]byte("=> 0;"), []byte("=> Measurements.Compute(9, 4);"), 1)
			}
			engine := Engine{DLL: worker(t)}
			changes, _, reason := engine.Rename(t.Context(), snapshot(inputs), r)
			if reason != tc.reason || len(changes) > 0 {
				t.Fatalf("wanted %q, got %q %+v", tc.reason, reason, changes)
			}
		})
	}
}

func TestEngineRejectsReferenceDrift(t *testing.T) {
	bundle := t.TempDir()
	if err := os.CopyFS(bundle, os.DirFS(filepath.Dir(worker(t)))); err != nil {
		t.Fatal(err)
	}
	ref := filepath.Join(bundle, "refs", "System.Runtime.dll")
	data, err := os.ReadFile(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ref, append(data, 0), 0600); err != nil {
		t.Fatal(err)
	}
	engine := Engine{DLL: filepath.Join(bundle, "Worker.dll")}
	if changes, _, reason := engine.Rename(t.Context(), snapshot(fixture(t)), request); reason != "incomplete_project" || len(changes) != 0 {
		t.Fatalf("tampered reference: %q %+v", reason, changes)
	}
}

func TestWorkerSnapshotAndStaleDigest(t *testing.T) {
	dir := t.TempDir()
	inputs := fixture(t)
	for name, src := range inputs {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, src, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, sha := range []string{digest(inputs[request.File]), strings.Repeat("0", 64)} {
		cmd := exec.CommandContext(t.Context(), "dotnet", worker(t))
		cmd.Dir = dir
		var c Candidate
		err := exchange(cmd, "Fixture.slnx", "rename", map[string]any{"file": request.File, "symbol": request.Symbol, "sha256": sha, "newName": request.NewName}, &c)
		if err != nil || sha == digest(inputs[request.File]) && c.Status != "ok" || sha != digest(inputs[request.File]) && c.Status != "stale" {
			t.Fatalf("%v %+v", err, c)
		}
		for name, src := range inputs {
			got, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || !bytes.Equal(got, src) {
				t.Fatalf("worker modified %s", name)
			}
		}
	}
}

func TestCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Compute(ctx, worker(t), fixture(t), request); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestWorkerRejectsMalformedRequests(t *testing.T) {
	const hello = `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"version":2,"solution":"Fixture.slnx"}}`
	load := strings.Replace(hello, `"version":2`, `"version":2,"operation":"load"`, 1)
	for _, frame := range []string{
		strings.Replace(load, "Fixture.slnx", "../Other.sln", 1),
		strings.Replace(load, "Fixture.slnx", "/tmp/Other.sln", 1),
		strings.Replace(load, "Fixture.slnx", "Other.csproj", 1),
		load + "\n" + `{"jsonrpc":"2.0","id":2,"method":"load","params":{"solution":"Other.sln"}}`,
		strings.Replace(hello, `"version":2`, `"version":1`, 1),
		strings.Replace(hello, `"version":2`, `"version":2,"version":2`, 1),
		strings.Replace(hello, `"version":2`, `"version":2,"mode":"private-value"`, 1),
		strings.Replace(hello, "hello", "rename", 1),
		strings.Replace(hello, "Fixture.slnx", "../Fixture.slnx", 1),
		hello + "\n" + hello,
		hello + "\n" + `{"jsonrpc":"2.0","id":2,"method":"rename","params":{"file":"Library/Measurements.cs","offset":77,"sha256":"` + digest(nil) + `","newName":"Compute"}}`,
	} {
		cmd := exec.CommandContext(t.Context(), "dotnet", worker(t))
		cmd.Dir = t.TempDir()
		cmd.Stdin = strings.NewReader(frame + "\n")
		out, err := cmd.Output()
		if err == nil || !bytes.Contains(out, []byte(`"error"`)) || bytes.Contains(out, []byte("private-value")) {
			t.Fatalf("want a bounded protocol failure, got %v %s", err, out)
		}
	}
}
