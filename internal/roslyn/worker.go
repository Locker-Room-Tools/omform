// Package roslyn computes read-only C# rename candidates.
package roslyn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/go-json-experiment/json"
	"github.com/go-json-experiment/json/jsontext"
)

const frameLimit = 16 << 20

var (
	errWorker            = errors.New("invalid or failed Roslyn worker exchange")
	errIncompleteProject = errors.New("incomplete project evidence")
	errStale             = errors.New("changed input evidence")
)

// Compute gives a fresh worker only the six evaluated inputs. The caller retains
// the full capture for validation before writing. No live path crosses the wire.
func Compute(ctx context.Context, dll string, inputs map[string][]byte, r application.Rename) (Candidate, error) {
	if !filepath.IsAbs(dll) || !editable(r.File) || r.Symbol == "" || (r.NewName == "" && len(r.Changes) == 0) || len(inputs) != len(inputNames) {
		return Candidate{}, application.ErrUnsupported
	}
	dir, err := os.MkdirTemp("", "roslyn-")
	if err != nil {
		return Candidate{}, err
	}
	defer os.RemoveAll(dir)
	for _, name := range inputNames {
		src, ok := inputs[name]
		if !ok {
			return Candidate{}, errors.New("incomplete project")
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return Candidate{}, err
		}
		if err := os.WriteFile(path, src, 0400); err != nil {
			return Candidate{}, err
		}
	}
	params := renameParams(r, digest(inputs[r.File]))
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "dotnet", dll)
	cmd.Dir = dir
	cmd.Env = []string{"DOTNET_NOLOGO=1", "DOTNET_CLI_TELEMETRY_OPTOUT=1"}
	var candidate Candidate
	err = exchange(cmd, "Fixture.slnx", "rename", params, &candidate)
	if ctx.Err() != nil {
		return Candidate{}, ctx.Err()
	}
	if err != nil {
		return Candidate{}, errWorker
	}
	if err := candidate.validate(inputs, r); err != nil {
		return Candidate{}, err
	}
	return candidate, nil
}

func renameParams(r application.Rename, hash string) map[string]any {
	params := map[string]any{"file": r.File, "symbol": r.Symbol, "sha256": hash}
	if len(r.Changes) > 0 {
		params["changes"] = r.Changes
		return params
	}
	params["newName"] = r.NewName
	if r.Parameter != "" {
		params["parameter"] = r.Parameter
	}
	return params
}

func exchange[T any](cmd *exec.Cmd, solution, operation string, params map[string]any, result *T) error {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	reader := bufio.NewReader(stdout)
	var hello struct {
		Version    int      `json:"version"`
		Engine     string   `json:"engine"`
		Build      string   `json:"build"`
		Operations []string `json:"operations"`
		Cancel     bool     `json:"cancel"`
	}
	const wireVersion = 2
	bind := map[string]any{"version": wireVersion, "solution": solution}
	if operation != "rename" {
		bind["operation"] = operation
	}
	if err := call(stdin, reader, 1, "hello", bind, &hello); err != nil {
		return err
	}
	if hello.Version != wireVersion || hello.Engine != "roslyn" || hello.Build != "5.12.0" ||
		len(hello.Operations) != 1 || hello.Operations[0] != operation || hello.Cancel {
		return errWorker
	}
	if err := call(stdin, reader, 2, operation, params, result); err != nil {
		return err
	}
	if err := stdin.Close(); err != nil {
		return err
	}
	if _, err := reader.ReadByte(); err != io.EOF {
		return errWorker
	}
	return cmd.Wait()
}

func call[T any](w io.Writer, reader *bufio.Reader, id int, method string, params map[string]any, result *T) error {
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil || len(data) > frameLimit {
		return errWorker
	}
	if _, err := w.Write(append(data, '\n')); err != nil {
		return err
	}
	var frame jsontext.Value
	for {
		part, err := reader.ReadSlice('\n')
		if len(frame)+len(part) > frameLimit+1 {
			return errWorker
		}
		frame = append(frame, part...)
		if err == nil {
			break
		}
		if err != bufio.ErrBufferFull {
			return errWorker
		}
	}
	var reply struct {
		Version string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  T      `json:"result"`
	}
	if json.Unmarshal(frame, &reply, json.RejectUnknownMembers(true)) != nil || reply.ID != id || reply.Version != "2.0" {
		return errWorker
	}
	// A missing offset or null count must not turn into a valid zero.
	encoded, err := json.Marshal(reply)
	normalized := jsontext.Value(encoded)
	if err != nil || frame.Canonicalize() != nil || normalized.Canonicalize() != nil || !bytes.Equal(frame, normalized) {
		return errWorker
	}
	*result = reply.Result
	return nil
}
