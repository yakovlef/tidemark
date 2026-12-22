package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yakovlef/tidemark/internal/source/claudecode"
)

const hookMatcher = "startup|resume|clear|compact"

func claudeSettingsPath() string {
	return filepath.Join(claudecode.ConfigDir(), "settings.json")
}

func hookCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(exe, " \t") {
		exe = "'" + exe + "'"
	}
	return exe + " context", nil
}

type field struct {
	key string
	val json.RawMessage
}

func installClaudeHook(path, command string) (bool, error) {
	var root []field
	mode := os.FileMode(0o600)
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return false, err
	default:
		if fi, err := os.Stat(path); err == nil {
			mode = fi.Mode().Perm()
		}
		if root, err = parseObject(b); err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
	}

	var hooks []field
	if raw := lookup(root, "hooks"); raw != nil {
		if hooks, err = parseObject(raw); err != nil {
			return false, fmt.Errorf("%s: \"hooks\" has an unexpected type, edit it by hand", path)
		}
	}
	var entries []any
	if raw := lookup(hooks, "SessionStart"); raw != nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&entries); err != nil {
			return false, fmt.Errorf("%s: \"SessionStart\" has an unexpected type, edit it by hand", path)
		}
	}
	if hasHook(entries, command) {
		return false, nil
	}
	entries = append(entries, struct {
		Matcher string           `json:"matcher"`
		Hooks   []map[string]any `json:"hooks"`
	}{hookMatcher, []map[string]any{{"type": "command", "command": command}}})

	var start bytes.Buffer
	enc := json.NewEncoder(&start)
	enc.SetIndent("    ", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(entries); err != nil {
		return false, err
	}
	hooks = set(hooks, "SessionStart", bytes.TrimRight(start.Bytes(), "\n"))
	root = set(root, "hooks", writeObject(hooks, "  "))
	return true, writeAtomic(path, append(writeObject(root, ""), '\n'), mode)
}

func parseObject(b []byte) ([]field, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var fields []field
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		fields = append(fields, field{tok.(string), val})
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return fields, nil
}

func lookup(fields []field, key string) json.RawMessage {
	for _, f := range fields {
		if f.key == key {
			return f.val
		}
	}
	return nil
}

func set(fields []field, key string, val json.RawMessage) []field {
	for i := range fields {
		if fields[i].key == key {
			fields[i].val = val
			return fields
		}
	}
	return append(fields, field{key, val})
}

func writeObject(fields []field, indent string) []byte {
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, f := range fields {
		key, _ := json.Marshal(f.key)
		b.WriteString(indent + "  ")
		b.Write(key)
		b.WriteString(": ")
		b.Write(f.val)
		if i < len(fields)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString(indent + "}")
	return b.Bytes()
}

func hasHook(entries []any, command string) bool {
	for _, e := range entries {
		entry, _ := e.(map[string]any)
		list, _ := entry["hooks"].([]any)
		for _, h := range list {
			hook, _ := h.(map[string]any)
			cmd, _ := hook["command"].(string)
			if cmd == command || strings.HasSuffix(cmd, "tidemark context") {
				return true
			}
		}
	}
	return false
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
