package roslyn

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

var request = application.Rename{File: "Library/Measurements.cs", Symbol: "Measurements.Measure(int, int)", NewName: "Compute"}

func fixture(t *testing.T) map[string][]byte {
	t.Helper()
	data := make(map[string][]byte)
	for _, name := range inputNames {
		src, err := os.ReadFile("../../research/probes/roslyn/fixture/" + name)
		if err != nil {
			t.Fatal(err)
		}
		data[name] = src
	}
	return data
}

func snapshot(inputs map[string][]byte) application.Snapshot {
	before := make(application.Snapshot, len(inputs))
	for name, src := range inputs {
		before[name] = application.Entry{Data: src, Hash: sha256.Sum256(src)}
	}
	return before
}

func TestEngineMissing(t *testing.T) {
	before := snapshot(fixture(t))
	for _, path := range []string{"", filepath.Join(t.TempDir(), "missing.dll")} {
		engine := Engine{DLL: path}
		if changes, _, reason := engine.Rename(t.Context(), before, request); len(changes) != 0 || reason != "engine_failed" {
			t.Fatalf("want engine_failed, got %q with %d changes", reason, len(changes))
		}
	}
}

func TestEngineChecksCapturedInputs(t *testing.T) {
	engine := Engine{DLL: filepath.Join(t.TempDir(), "Worker.dll")}
	if err := os.WriteFile(engine.DLL, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		mutate func(application.Snapshot)
		reason string
	}{
		{func(s application.Snapshot) { delete(s, "Consumer/Other.cs") }, "incomplete_project"},
		{func(s application.Snapshot) { s["Consumer/Other.cs"].Data[0] ^= 0x80 }, "stale"},
	} {
		before := snapshot(fixture(t))
		test.mutate(before)
		if changes, _, reason := engine.Rename(t.Context(), before, request); len(changes) != 0 || reason != test.reason {
			t.Fatalf("want %q, got %q with %d changes", test.reason, reason, len(changes))
		}
	}
}

func TestPostimagePreservesOriginal(t *testing.T) {
	src := []byte("🌱Hit\r\nLastHit")
	got := postimage(src, []Edit{
		{4, 7, "Hit", "NewLong"},
		{13, 16, "Hit", "X"},
	})
	if string(got) != "🌱NewLong\r\nLastX" || string(src) != "🌱Hit\r\nLastHit" {
		t.Fatalf("wrong postimage %q or modified source %q", got, src)
	}
}

func TestStrictReply(t *testing.T) {
	const good = `{"jsonrpc":"2.0","id":2,"result":{"status":"unsupported","reason":"incomplete_project"}}` + "\n"
	for _, bad := range []string{
		strings.TrimSuffix(good, "\n"),
		strings.Replace(good, `"id":2`, `"id":3`, 1),
		strings.Replace(good, `"id":2`, `"id":2,"id":2`, 1),
		strings.Replace(good, `"reason"`, `"Reason"`, 1),
		strings.Replace(good, `"status"`, `"apply":true,"status"`, 1),
		strings.Replace(good, `"status"`, `"files":null,"status"`, 1),
		strings.Replace(good, "incomplete_project", "\xff", 1),
		strings.Repeat(" ", frameLimit) + good,
	} {
		var got Candidate
		if err := call(io.Discard, bufio.NewReader(strings.NewReader(bad)), 2, "rename", nil, &got); err == nil {
			t.Fatalf("accepted malformed reply %.100q", bad)
		}
	}
	var got Candidate
	if err := call(io.Discard, bufio.NewReader(strings.NewReader(good)), 2, "rename", nil, &got); err != nil || got.Reason != "incomplete_project" {
		t.Fatalf("valid refusal: %+v, %v", got, err)
	}
}

func TestRejectInvalidEvidence(t *testing.T) {
	inputs := fixture(t)
	for _, test := range []struct {
		corrupt func(*Candidate)
		reason  error
	}{
		{func(c *Candidate) { delete(c.Inputs, "Consumer/Other.cs") }, errIncompleteProject},
		{func(c *Candidate) { c.Inputs[request.File] = "incorrect" }, errIncompleteProject},
		{func(c *Candidate) { c.Inputs[request.File] = strings.Repeat("0", 64) }, errStale},
		{func(c *Candidate) { c.Scope = c.Scope[:1] }, errIncompleteProject},
		{func(c *Candidate) { c.Files[0].Path = "Consumer/Spare.cs" }, errWorker},
		{func(c *Candidate) { c.Files[0].Edits[0].Start = -1 }, errWorker},
		{func(c *Candidate) { c.Files[0].Edits[0].Old = "wrong" }, errWorker},
		{func(c *Candidate) { c.Files[0].Edits[0].New = "Wrong" }, errWorker},
		{func(c *Candidate) { c.Files[0].Edits[0] = Edit{0, 9, "namespace", "public"} }, errWorker},
		{func(c *Candidate) { c.Files[0].Edits = append(c.Files[0].Edits, Edit{78, 80, "ea", "x"}) }, errWorker},
		{func(c *Candidate) { c.Target.Offset++ }, errWorker},
		{func(c *Candidate) { c.Target.Identifier = "Other" }, errWorker},
		{func(c *Candidate) { c.Target.Signature = "Unrelated.Measure(int, int)" }, errWorker},
		{func(c *Candidate) { c.Status = "ambiguous"; c.Reason = "multiple_bindings" }, errWorker},
	} {
		c := Candidate{Status: "ok", Scope: scope, Inputs: map[string]string{},
			Target: Target{"Library/Library.csproj", request.File, 77, "Measure", request.Symbol},
			Files:  []File{{request.File, []Edit{{77, 83, "Measur", "Comput"}}}},
		}
		for name, src := range inputs {
			c.Inputs[name] = digest(src)
		}
		if err := c.validate(inputs, request); err != nil {
			t.Fatal("invalid positive control", err)
		}
		test.corrupt(&c)
		if err := c.validate(inputs, request); !errors.Is(err, test.reason) {
			t.Fatalf("wanted %v, got %v for %+v", test.reason, err, c)
		}
	}
}

func apply(t *testing.T, src []byte, edits []Edit) []byte {
	t.Helper()
	data := bytes.Clone(src)
	for i := len(edits) - 1; i >= 0; i-- {
		e := edits[i]
		if string(data[e.Start:e.End]) != e.Old {
			t.Fatalf("wrong original for %+v", e)
		}
		data = bytes.Join([][]byte{data[:e.Start], []byte(e.New), data[e.End:]}, nil)
	}
	return data
}

func TestSignatureRequiresParameterListEvidence(t *testing.T) {
	r := application.Rename{File: "A.cs", Symbol: "A.F(int)", Changes: []application.SignatureEdit{{Remove: "unused"}}}
	const prefix = "class A { void F"
	const params = "(int unused)"
	inputs := map[string][]byte{r.File: []byte(prefix + params + " {} }")}
	c := Candidate{Target: Target{File: r.File, Offset: len(prefix), Identifier: params, Signature: r.Symbol},
		Files: []File{{r.File, []Edit{{len(prefix), len(prefix + params), params, "()"}}}}}
	if err := c.validateEdits(inputs, r); err != nil {
		t.Fatal(err)
	}
	c.Files[0].Edits[0].New = "G"
	if !errors.Is(c.validateEdits(inputs, r), errWorker) {
		t.Fatal("accepted a non-list replacement")
	}
	c.Files[0].Edits[0].New = "()"
	c.Target.Offset++
	if !errors.Is(c.validateEdits(inputs, r), errWorker) {
		t.Fatal("accepted a mismatched parameter span")
	}
}

func TestAdditionDiagnosticEvidence(t *testing.T) {
	r := application.Rename{Changes: []application.SignatureEdit{{Add: "limit", Type: "int"}}}
	c := Candidate{Status: "ok", Diagnostics: []application.Diagnostic{{
		Path: "Consumer/Usage.cs", Code: "CS7036", Message: "Missing argument", Line: 3, Column: 1,
	}}}
	if err := c.validateDiagnostics(r, editable); err != nil {
		t.Fatal(err)
	}
	r.Changes[0].Default = "30"
	if c.validateDiagnostics(r, editable) == nil {
		t.Fatal("accepted a missing argument for an optional addition")
	}
	r.Changes[0].Default = ""
	c.Diagnostics[0].Path = "../External.cs"
	if c.validateDiagnostics(r, editable) == nil {
		t.Fatal("accepted a diagnostic outside the scope")
	}
}

func TestReturnTypeEvidence(t *testing.T) {
	r := application.Rename{File: "A.cs", Symbol: "A.F(int)", Changes: []application.SignatureEdit{{ReturnType: "long"}}}
	inputs := map[string][]byte{r.File: []byte("int F(int x) => x;")}
	c := Candidate{Target: Target{File: r.File, Identifier: "int", Signature: r.Symbol},
		Files: []File{{r.File, []Edit{{0, 3, "int", "long"}}}}}
	if err := c.validateEdits(inputs, r); err != nil {
		t.Fatal(err)
	}
	c.Files[0].Edits[0].New = "string"
	if c.validateEdits(inputs, r) == nil {
		t.Fatal("wrong return type")
	}
	r.Changes = append(r.Changes, application.SignatureEdit{Rename: "x", To: "y"})
	c.Target.Offset, c.Target.Identifier = 5, "(int x)"
	c.Files[0].Edits = []Edit{{5, 12, "(int x)", "(int y)"}}
	if c.validateEdits(inputs, r) == nil {
		t.Fatal("missing return type edit")
	}
}

func TestCandidateProtectsPreamble(t *testing.T) {
	r := application.Rename{File: "A.cs", Symbol: "A.F()", NewName: "G"}
	const prefix = "\uFEFFclass A { void "
	inputs := map[string][]byte{r.File: []byte(prefix + "F() {} }")}
	rename := Edit{len(prefix), len(prefix) + 1, "F", "G"}
	c := Candidate{Target: Target{File: r.File, Offset: len(prefix), Identifier: "F", Signature: r.Symbol}, Files: []File{{r.File, []Edit{rename}}}}
	if err := c.validateEdits(inputs, r); err != nil {
		t.Fatal(err)
	}
	c.Files[0].Edits = []Edit{{0, 3, "\uFEFF", ""}, rename}
	if !errors.Is(c.validateEdits(inputs, r), errWorker) {
		t.Fatal("accepted removal of the UTF-8 preamble")
	}
}

func TestRejectUnexpectedLoadBlocker(t *testing.T) {
	for _, status := range []string{"ok", "incomplete_project"} {
		report := Solution{Status: status, Blocker: "private-path/secret.props"}
		if err := report.validate(nil, nil); err != errWorker || LoadReason(err) != "" {
			t.Fatal(status, err)
		}
	}
}
