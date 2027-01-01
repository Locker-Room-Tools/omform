// Package language defines the host rules for a trusted project entry.
package language

import (
	"io/fs"
	"path"
	"strings"
)

type Kind uint8

const (
	Unknown Kind = iota
	CSharp
	TypeScript
	Go
)
const TSConfig = "tsconfig.json"

func ForEntry(entry string) Kind {
	if !fs.ValidPath(entry) || strings.ContainsAny(entry, "\\\x00") {
		return Unknown
	}
	if entry == "go.mod" {
		return Go
	}
	if entry == TSConfig {
		return TypeScript
	}
	switch strings.ToLower(path.Ext(entry)) {
	case ".sln", ".slnx":
		return CSharp
	}
	return Unknown
}

func (k Kind) Source(name string) bool {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	switch k {
	case Go:
		return strings.HasSuffix(name, ".go")
	case CSharp:
		return strings.EqualFold(path.Ext(name), ".cs")
	case TypeScript:
		return strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".js")
	}
	return false
}

func (k Kind) AllowsEntryOnly() bool         { return k == TypeScript || k == Go }
func (k Kind) SkipDir(name string) bool      { return k == CSharp && (name == "bin" || name == "obj") }
func (k Kind) SupportsChangeSignature() bool { return k == CSharp || k == Go }
func (k Kind) SupportsDisposableCopy() bool  { return k == CSharp }
