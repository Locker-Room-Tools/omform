package contract_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestRenameExample(t *testing.T) {
	doc, err := os.ReadFile("../../docs/engine-protocol.md")
	if err != nil {
		t.Fatal(err)
	}
	var reply struct {
		Result struct {
			Inputs map[string]string
			Files  []struct {
				Path  string
				Edits []struct {
					Start, End int
					Old, New   string
				}
			}
		}
	}
	for _, block := range regexp.MustCompile("(?s)```json\n(.*?)\n```").FindAllSubmatch(doc, -1) {
		if bytes.Contains(block[1], []byte(`"inputs"`)) {
			if err := json.Unmarshal(block[1], &reply); err != nil {
				t.Fatal(err)
			}
			break
		}
	}

	inputs := map[string][]byte{}
	for _, path := range []string{
		"Fixture.slnx", "Library/Library.csproj", "Consumer/Consumer.csproj",
		"Library/Measurements.cs", "Consumer/Other.cs", "Consumer/Usage.cs",
	} {
		src, err := os.ReadFile("../../research/probes/roslyn/fixture/" + path)
		if err != nil {
			t.Fatal(err)
		}
		if reply.Result.Inputs[path] != fmt.Sprintf("%x", sha256.Sum256(src)) {
			t.Errorf("missing or stale digest for %s", path)
		}
		inputs[path] = src
	}
	if len(reply.Result.Inputs) != len(inputs) || len(reply.Result.Files) != 2 {
		t.Fatal("expected six inputs and two changed files")
	}
	for i, path := range []string{"Consumer/Usage.cs", "Library/Measurements.cs"} {
		file := reply.Result.Files[i]
		if file.Path != path || len(file.Edits) != 1 {
			t.Fatalf("expected one edit in %s", path)
		}
		src, edit := string(inputs[path]), file.Edits[0]
		if edit.Start < 0 || edit.End < edit.Start || edit.End > len(src) || src[edit.Start:edit.End] != edit.Old {
			t.Fatalf("invalid original span in %s", path)
		}
		got := src[:edit.Start] + edit.New + src[edit.End:]
		want := strings.Replace(src, "Measure(", "Compute(", 1)
		if want == src || got != want {
			t.Errorf("wrong rename in %s", path)
		}
	}
}
