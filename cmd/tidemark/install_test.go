package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const testCommand = "/usr/local/bin/tidemark context"

func readSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func sessionStart(t *testing.T, m map[string]any) []any {
	t.Helper()
	return m["hooks"].(map[string]any)["SessionStart"].([]any)
}

func TestInstallCreatesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.json")
	changed, err := installClaudeHook(path, testCommand)
	if err != nil || !changed {
		t.Fatalf("changed = %v, %v", changed, err)
	}
	want := []any{map[string]any{
		"matcher": "startup|resume|clear|compact",
		"hooks":   []any{map[string]any{"type": "command", "command": testCommand}},
	}}
	if got := sessionStart(t, readSettings(t, path)); !reflect.DeepEqual(got, want) {
		t.Errorf("SessionStart = %v, want %v", got, want)
	}
	b, _ := os.ReadFile(path)
	if string(b[:4]) != "{\n  " {
		t.Errorf("not indented by 2 spaces: %q", b)
	}
}

func TestInstallPreservesSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	orig := `{
  "model": "opus",
  "limit": 12345678901234567890,
  "permissions": {"allow": ["Bash(ls:*)"]},
  "hooks": {
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "check.sh"}]}],
    "SessionStart": [{"matcher": "startup", "hooks": [{"type": "command", "command": "other.sh"}]}]
  }
}`
	if err := os.WriteFile(path, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	if changed, err := installClaudeHook(path, testCommand); err != nil || !changed {
		t.Fatalf("changed = %v, %v", changed, err)
	}

	m := readSettings(t, path)
	if m["model"] != "opus" || m["permissions"] == nil || m["hooks"].(map[string]any)["PreToolUse"] == nil {
		t.Errorf("settings lost keys: %v", m)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "12345678901234567890") {
		t.Errorf("number changed: %s", b)
	}
	entries := sessionStart(t, m)
	if len(entries) != 2 || entries[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"] != "other.sh" {
		t.Errorf("SessionStart = %v", entries)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", fi.Mode().Perm())
	}
}

func TestInstallKeepsOrderAndFormatting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	orig := `{
  "theme": "auto",
  "permissions": {
    "allow": [
      "Bash(ls *)", "Bash(cat *)"
    ]
  },
  "env": {"A": "1"}
}
`
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := installClaudeHook(path, testCommand); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	head := strings.TrimSuffix(orig, "\n}\n")
	if !strings.HasPrefix(string(b), head+",\n  \"hooks\": {") {
		t.Errorf("existing keys reformatted or reordered:\n%s", b)
	}
	readSettings(t, path)
}

func TestInstallIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if _, err := installClaudeHook(path, testCommand); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	for _, command := range []string{testCommand, "/opt/moved/tidemark context"} {
		changed, err := installClaudeHook(path, command)
		if err != nil || changed {
			t.Fatalf("second install: changed = %v, %v", changed, err)
		}
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Errorf("file changed: %s", after)
	}
}

func TestInstallRejectsBadSettings(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"broken.json": "{",
		"hooks.json":  `{"hooks": []}`,
		"start.json":  `{"hooks": {"SessionStart": {}}}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := installClaudeHook(path, testCommand); err == nil {
			t.Errorf("%s: want an error", name)
		}
		if b, _ := os.ReadFile(path); string(b) != body {
			t.Errorf("%s was modified: %s", name, b)
		}
	}
}
