package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestCLIHelpAndInvalidArguments(t *testing.T) {
	bin := buildHost(t)
	for _, args := range [][]string{{"--help"}, {"change-signature", "--help"}} {
		out, err := exec.CommandContext(t.Context(), bin, args...).Output()
		if err != nil || !bytes.Contains(out, []byte("'Measurements.Compute(int, int)'")) {
			t.Fatalf("help %v: %s (%v)", args, out, err)
		}
		if args[0] == "change-signature" && !bytes.Contains(out, []byte(`--symbol 'NewLineExtensions.AsString(this Newline)' --changes '[{"rename":"newline","to":"newLine"}]'`)) {
			t.Fatalf("missing extension method example: %s", out)
		}
	}
	binding := []string{"--root", t.TempDir(), "--trust-solution", "Fixture.slnx"}
	target := []string{"--file", "Library/Measurements.cs", "--symbol", "Measurements.Measure(int, int)"}
	for _, tc := range []struct {
		command string
		extra   []string
		message string
	}{
		{"rename", []string{"--allow-writes", "--new-name", "--help"}, "missing value for --new-name"},
		{"rename", []string{"--allow-writes", "--new-name", "Compute", "--restore-from", "relative"}, "absolute package directory"},
		{"rename", []string{"--restore-from", "/feed", "--restore-from", "/other"}, "expected --restore-from exactly once"},
		{"rename", []string{"--allow-writes", "--new-name", "Compute", "--build-from", "relative"}, "absolute package directory"},
		{"rename", []string{"--allow-writes", "--new-name", "Compute", "--restore-from", "/feed", "--build-from", "/feed"}, "choose only one"},
		{"rename", []string{"--allow-writes", "--scope", "all"}, "unexpected argument"},
		{"rename", []string{"--allow-writes", "--allow-writes"}, "expected --allow-writes exactly once"},
		{"change-signature", []string{"--allow-writes", "--changes", "[]"}, "nonempty array"},
		{"rename", []string{"--new-name", "Compute"}, "missing required argument --allow-writes"},
		{"rename", []string{"--allow-writes", "--new-name", "Compute", "--new-name", "Report"}, "expected --new-name exactly once"},
		{"change-signature", []string{"--allow-writes", "--changes", `[{"rename":"id","rename":"key","to":"input"}]`}, "unique keys"},
	} {
		args := slices.Concat([]string{tc.command}, binding, target, tc.extra)
		cmd := exec.CommandContext(t.Context(), bin, args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		var receipt struct {
			Status, Reason, Message string
		}
		if err == nil || json.Unmarshal(out, &receipt) != nil || receipt.Status != "failed" ||
			receipt.Reason != "invalid_arguments" || !strings.Contains(receipt.Message, tc.message) ||
			!strings.Contains(stderr.String(), tc.message) {
			t.Fatalf("%s: stdout %s stderr %s error %v", tc.command, out, stderr.String(), err)
		}
	}
}
