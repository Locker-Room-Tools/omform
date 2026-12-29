package mcpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Flat string fields form a closed object. Keep schema and checks on the same field list.
type fields []string

func (f fields) schema() map[string]any {
	properties := make(map[string]any)
	for _, name := range f {
		properties[name] = map[string]any{"type": "string", "minLength": 1}
	}
	return map[string]any{"type": "object", "required": f, "properties": properties, "additionalProperties": false}
}

// Decoding directly into a struct would merge duplicates and accept case variants.
func (f fields) parse(raw json.RawMessage) (map[string]string, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') || !utf8.Valid(raw) {
		return nil, fmt.Errorf("arguments must be an object with %s", strings.Join(f, ", "))
	}
	args := make(map[string]string)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, errors.New("expected an argument name")
		}
		if !slices.Contains(f, name) {
			return nil, fmt.Errorf("unexpected argument %.64q, expected only %s", name, strings.Join(f, ", "))
		}
		if _, seen := args[name]; seen {
			return nil, fmt.Errorf("expected %s exactly once", name)
		}
		start := d.InputOffset()
		value, err := d.Token()
		s, ok := value.(string)
		if err != nil || !ok || s == "" || strings.ContainsRune(s, utf8.RuneError) && unpairedSurrogate(raw[start:d.InputOffset()]) {
			return nil, fmt.Errorf("%s must be a nonempty Unicode string", name)
		}
		args[name] = s
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') || d.InputOffset() != int64(len(bytes.TrimRight(raw, " \t\r\n"))) {
		return nil, errors.New("expected one argument object")
	}
	for _, name := range f {
		if _, ok := args[name]; !ok {
			return nil, fmt.Errorf("missing required argument %s", name)
		}
	}
	return args, nil
}

// encoding/json substitutes U+FFFD for lone surrogates. Allow a real U+FFFD.
func unpairedSurrogate(raw []byte) bool {
	high := false
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 == len(raw) {
			if high {
				return true
			}
			continue
		}
		i++
		if raw[i] != 'u' || i+4 >= len(raw) {
			if high {
				return true
			}
			continue
		}
		code, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if high != (0xdc00 <= code && code <= 0xdfff) {
			return true
		}
		high = 0xd800 <= code && code <= 0xdbff
	}
	return high
}
