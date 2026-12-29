package roslyn

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
)

type Candidate struct {
	Diagnostics []application.Diagnostic `json:"diagnostics,omitempty"`
	Status      string                   `json:"status"`
	Reason      string                   `json:"reason,omitempty"`
	Target      Target                   `json:"target,omitzero"`
	Scope       []Project                `json:"scope,omitempty"`
	Inputs      map[string]string        `json:"inputs,omitempty"`
	Files       []File                   `json:"files,omitempty"`
}

type Target struct {
	Project    string `json:"project"`
	File       string `json:"file"`
	Offset     int    `json:"offset"`
	Identifier string `json:"identifier"`
	Signature  string `json:"signature"`
}

type Project struct {
	Project string   `json:"project"`
	Sources []string `json:"sources"`
}

type File struct {
	Path  string `json:"path"`
	Edits []Edit `json:"edits"`
}

type Edit struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Old   string `json:"old"`
	New   string `json:"new"`
}

var scope = []Project{
	{"Consumer/Consumer.csproj", []string{"Consumer/Other.cs", "Consumer/Usage.cs"}},
	{"Library/Library.csproj", []string{"Library/Measurements.cs"}},
}

var inputNames = []string{
	"Fixture.slnx", "Consumer/Consumer.csproj", "Library/Library.csproj",
	"Consumer/Other.cs", "Consumer/Usage.cs", "Library/Measurements.cs",
}

func editable(name string) bool {
	for _, project := range scope {
		if slices.Contains(project.Sources, name) {
			return true
		}
	}
	return false
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (c Candidate) validateRefusal() error {
	if c.Target != (Target{}) || len(c.Inputs)+len(c.Scope)+len(c.Files) != 0 {
		return errWorker
	}
	switch c.Status {
	case "stale":
		if c.Reason == "input_changed" {
			return nil
		}
	case "ambiguous":
		if c.Reason == "multiple_bindings" {
			return nil
		}
	case "unsupported":
		if slices.Contains([]string{"incomplete_project", "invalid_name", "rename_conflict", "symbol_not_found", "unsupported"}, c.Reason) {
			return nil
		}
	}
	return errWorker
}

func (c Candidate) validateDiagnostics(r application.Rename, allowed func(string) bool) error {
	if len(c.Diagnostics) == 0 {
		return nil
	}
	if c.Status != "ok" && (c.Status != "unsupported" || c.Reason != "rename_conflict") {
		return errWorker
	}
	returns := slices.ContainsFunc(r.Changes, func(e application.SignatureEdit) bool { return e.ReturnType != "" })
	missing := slices.ContainsFunc(r.Changes, func(e application.SignatureEdit) bool {
		return e.Add != "" && (c.Status != "ok" || e.Default == "" && e.Argument == "")
	})
	if !returns && !missing {
		return errWorker
	}
	for _, d := range c.Diagnostics {
		expected := missing && d.Code == "CS7036" || returns && (d.Code == "CS0029" || d.Code == "CS0266")
		if !allowed(d.Path) || d.Line < 1 || d.Column < 1 || d.Code == "" || d.Message == "" || (c.Status == "ok" && !expected) {
			return errWorker
		}
	}
	return nil
}

func (c Candidate) validate(inputs map[string][]byte, r application.Rename) error {
	if err := c.validateDiagnostics(r, editable); err != nil {
		return err
	}
	if c.Status != "ok" {
		return c.validateRefusal()
	}
	for _, f := range c.Files {
		if !editable(f.Path) {
			return errWorker
		}
	}
	if len(c.Scope) != len(scope) || len(c.Inputs) != len(inputNames) {
		return errIncompleteProject
	}
	for i, project := range scope {
		if c.Scope[i].Project != project.Project || !slices.Equal(c.Scope[i].Sources, project.Sources) {
			return errIncompleteProject
		}
		if slices.Contains(project.Sources, r.File) && c.Target.Project != project.Project {
			return errWorker
		}
	}
	for _, name := range inputNames {
		seen := c.Inputs[name]
		if len(seen) != sha256.Size*2 || strings.ContainsAny(seen, "ABCDEF") {
			return errIncompleteProject
		}
		if _, err := hex.DecodeString(seen); err != nil {
			return errIncompleteProject
		}
		if seen != digest(inputs[name]) {
			return errStale
		}
	}
	return c.validateEdits(inputs, r)
}

func (c Candidate) validateEdits(inputs map[string][]byte, r application.Rename) error {
	file, symbol, newName := r.File, r.Symbol, r.NewName
	if r.Parameter != "" && c.Target.Identifier != r.Parameter {
		return errWorker
	}
	if c.Reason != "" || c.Target.File != file || symbol == "" || c.Target.Signature != symbol {
		return errWorker
	}
	// Roslyn may leave a shared prefix or suffix outside the replacement.
	offset, oldName := c.Target.Offset, c.Target.Identifier
	if oldName == "" || offset < 0 || offset > len(inputs[file]) ||
		!strings.HasPrefix(string(inputs[file][offset:]), oldName) {
		return errWorker
	}
	var resultType string
	parameters := false
	for _, edit := range r.Changes {
		if edit.ReturnType != "" {
			resultType = edit.ReturnType
		} else {
			parameters = true
		}
	}
	changedReturn := false
	changedTarget := false
	for i, f := range c.Files {
		if inputs[f.Path] == nil || len(f.Edits) == 0 || i > 0 && c.Files[i-1].Path >= f.Path {
			return errWorker
		}
		src := inputs[f.Path]
		first := 0
		if bytes.HasPrefix(src, []byte("\uFEFF")) {
			first = len("\uFEFF")
		}
		for j, e := range f.Edits {
			if e.Start < first || e.End < e.Start || e.End > len(src) || e.New == e.Old ||
				j > 0 && (e.Start < f.Edits[j-1].End || e.Start == f.Edits[j-1].Start) ||
				!boundary(src, e.Start) || !boundary(src, e.End) || string(src[e.Start:e.End]) != e.Old {
				return errWorker
			}
			if len(r.Changes) > 0 {
				if resultType != "" && f.Path == file && e.New == resultType {
					if parameters && e.End <= offset || !parameters && e.Start == offset && e.Old == oldName {
						changedReturn = true
						changedTarget = !parameters
					}
				}
				if parameters && f.Path == file && e.Start == offset && e.Old == oldName && strings.HasPrefix(oldName, "(") && strings.HasSuffix(oldName, ")") && strings.HasPrefix(e.New, "(") && strings.HasSuffix(e.New, ")") {
					changedTarget = true
				}
				continue
			}
			if f.Path == file && e.Start >= offset && e.End <= offset+len(oldName) {
				replaced := oldName[:e.Start-offset] + e.New + oldName[e.End-offset:]
				if replaced != newName || changedTarget {
					return errWorker
				}
				changedTarget = true
			}
		}
	}
	if !changedTarget || resultType != "" && !changedReturn {
		return errWorker
	}
	return nil
}

func boundary(src []byte, pos int) bool {
	return pos == len(src) || utf8.RuneStart(src[pos])
}
