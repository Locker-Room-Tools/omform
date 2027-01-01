// Package typescript adapts a read-only Language Service to the checked writer.
package typescript

import (
	"bytes"
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/Locker-Room-Tools/sifilis/internal/language"
	"github.com/go-json-experiment/json"
)

type Engine struct {
	Worker    string
	Authorize func([]string, []string) error
	scope     map[string][32]byte
}

type location struct {
	File   string `json:"file"`
	Offset int    `json:"offset"`
}

type reply struct {
	Reason  string     `json:"reason"`
	Sources []string   `json:"sources"`
	Configs []string   `json:"configs"`
	Old     string     `json:"old"`
	Offset  int        `json:"offset"`
	Edits   []location `json:"edits"`
}

// Bind configuration bytes and membership. Source text can change between calls.
func scope(s application.Snapshot) map[string][32]byte {
	m := map[string][32]byte{}
	for name, f := range s {
		switch strings.ToLower(filepath.Ext(name)) {
		case ".json":
			m[name] = f.Hash
		case ".ts", ".js", ".tsx", ".jsx", ".cts", ".mts", ".cjs", ".mjs":
			m[name] = [32]byte{}
		}
	}
	return m
}

func (e *Engine) Bind(s application.Snapshot) { e.scope = scope(s) }

func (e *Engine) Rename(ctx context.Context, s application.Snapshot, r application.Rename) ([]application.Change, []application.Diagnostic, string) {
	if len(r.Changes) > 0 || r.Parameter != "" {
		return nil, nil, "unsupported"
	}
	if e.scope == nil || !maps.Equal(e.scope, scope(s)) {
		return nil, nil, "stale"
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if entry, ok := s["node_modules/typescript/package.json"]; ok {
		if json.Unmarshal(entry.Data, &manifest) != nil ||
			!slices.Contains([]string{"3.9.7", "6.0.3", "7.1.2"}, manifest.Version) {
			return nil, nil, "typescript_version"
		}
	}
	native := manifest.Version == "7.1.2"
	files := map[string]string{}
	var configs []string
	for _, name := range slices.Sorted(maps.Keys(e.scope)) {
		data := s[name].Data
		if native && (name == "node_modules/typescript/lib/version.cjs" || name == "node_modules/typescript/lib/version.d.cts") {
			// The compiler's own version shims are never editable project sources.
			continue
		}
		if !utf8.Valid(data) {
			return nil, nil, "incomplete_project"
		}
		files[name] = string(data)
		if filepath.Ext(name) == ".json" {
			if name != language.TSConfig {
				configs = append(configs, name)
			}
		} else if !language.TypeScript.Source(name) {
			return nil, nil, "unsupported_" + strings.ToLower(filepath.Ext(name)[1:])
		}
	}
	if _, ok := files[r.File]; !ok || !editable(r.File) {
		return nil, nil, "unauthorized"
	}
	input, err := json.Marshal(map[string]any{"entry": language.TSConfig, "files": files, "file": r.File, "symbol": r.Symbol, "newName": r.NewName})
	if err != nil {
		return nil, nil, "invalid_arguments"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", e.Worker)
	cmd.Dir = filepath.Dir(e.Worker)
	cmd.Env = []string{}
	cmd.Stdin = bytes.NewReader(input)
	if native {
		// The host owns cleanup even if cancellation interrupts the worker.
		dir, err := os.MkdirTemp("", "omform-ts-")
		if err != nil {
			return nil, nil, "engine_failed"
		}
		defer os.RemoveAll(dir)
		cmd.Env = []string{"OMFORM_TS_STAGE=" + dir}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	}
	out, err := cmd.Output()
	var result reply
	if ctx.Err() != nil {
		return nil, nil, application.Cancelled(ctx).Reason
	}
	if err != nil || json.Unmarshal(out, &result, json.RejectUnknownMembers(true)) != nil {
		return nil, nil, "engine_failed"
	}
	switch result.Reason {
	case "typescript_version", "tsconfig", "project_references", "missing_ts_helper", "typescript_diagnostics",
		"unsupported", "invalid_name", "symbol_not_found", "ambiguous_target", "incomplete_project", "rename_conflict", "unauthorized":
		return nil, nil, result.Reason
	case "":
	default:
		return nil, nil, "engine_failed"
	}
	if len(result.Configs) == 0 || result.Configs[0] != language.TSConfig {
		return nil, nil, "engine_failed"
	}
	seen := map[string]bool{}
	for _, name := range result.Configs {
		if seen[name] || filepath.Ext(name) != ".json" || files[name] == "" {
			return nil, nil, "engine_failed"
		}
		seen[name] = true
	}
	for _, name := range result.Sources {
		if seen[name] || !editable(name) {
			return nil, nil, "engine_failed"
		}
		if _, ok := files[name]; !ok {
			return nil, nil, "engine_failed"
		}
		seen[name] = true
	}
	changes := result.changes(files, result.Sources, r)
	if len(changes) == 0 {
		return nil, nil, "engine_failed"
	}
	if err := e.Authorize(configs, result.Sources); err != nil {
		return nil, nil, "unauthorized"
	}
	return changes, nil, ""
}

func editable(name string) bool {
	return language.TypeScript.Source(name) && !strings.Contains("/"+name, "/node_modules/")
}

// The worker supplies byte positions only. Reconstruct each replacement from the request.
func (p reply) changes(files map[string]string, sources []string, r application.Rename) []application.Change {
	if p.Old == "" || p.Old == r.NewName || r.NewName == "" {
		return nil
	}
	offsets := map[string][]int{}
	found := false
	for _, edit := range p.Edits {
		if edit.File == r.File && edit.Offset == p.Offset {
			found = true
		}
		offsets[edit.File] = append(offsets[edit.File], edit.Offset)
	}
	if !found {
		return nil
	}
	slices.Sort(sources)
	var changes []application.Change
	for _, name := range sources {
		positions := offsets[name]
		if len(positions) == 0 {
			continue
		}
		delete(offsets, name)
		slices.Sort(positions)
		text := files[name]
		var data bytes.Buffer
		start := 0
		for _, at := range positions {
			if at < start || at > len(text) || !strings.HasPrefix(text[at:], p.Old) {
				return nil
			}
			data.WriteString(text[start:at])
			data.WriteString(r.NewName)
			start = at + len(p.Old)
		}
		data.WriteString(text[start:])
		changes = append(changes, application.Change{Path: name, Data: data.Bytes(), Edits: len(positions)})
	}
	if len(offsets) != 0 {
		return nil
	}
	return changes
}
