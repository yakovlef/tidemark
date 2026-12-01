package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		args       []string
		code       int
		wantStdout string
		wantStderr string
	}{
		{nil, 2, "", "Usage:"},
		{[]string{"version"}, 0, "dev\n", ""},
		{[]string{"help"}, 0, "Usage:", ""},
		{[]string{"nope"}, 2, "", `unknown command "nope"`},
		{[]string{"sync", "--source", "codex"}, 2, "", `unknown source "codex"`},
	}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), tt.args, &stdout, &stderr); code != tt.code {
			t.Errorf("run(%v) = %d, want %d", tt.args, code, tt.code)
		}
		if !strings.Contains(stdout.String(), tt.wantStdout) {
			t.Errorf("run(%v) stdout = %q, want %q", tt.args, stdout.String(), tt.wantStdout)
		}
		if !strings.Contains(stderr.String(), tt.wantStderr) {
			t.Errorf("run(%v) stderr = %q, want %q", tt.args, stderr.String(), tt.wantStderr)
		}
	}
}

func TestSync(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("..", "..", "internal", "source", "claudecode", "testdata"))
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())

	for _, want := range []string{"1 files, 1 changed", "1 files, 0 changed"} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), []string{"sync"}, &stdout, &stderr); code != 0 {
			t.Fatalf("sync = %d, stderr %q", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "claudecode: "+want) {
			t.Errorf("stderr = %q, want %q", stderr.String(), want)
		}
	}
}

func TestInit(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("..", "..", "internal", "source", "claudecode", "testdata"))
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("TIDEMARK_CONFIG_DIR", cfgDir)

	for _, want := range []string{"created ", "already exists"} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), []string{"init"}, &stdout, &stderr); code != 0 {
			t.Fatalf("init = %d, stderr %q", code, stderr.String())
		}
		for _, s := range []string{want, "claudecode: 1 files", "claude mcp add tidemark -- tidemark mcp"} {
			if !strings.Contains(stdout.String(), s) {
				t.Errorf("stdout = %q, want %q", stdout.String(), s)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "config.toml")); err != nil {
		t.Error(err)
	}
}

func TestInitNoHistory(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())

	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"init"}, &stdout, &stderr); code != 0 {
		t.Fatalf("init = %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "no agent history found") || stderr.Len() != 0 {
		t.Errorf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}

func TestSearch(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("..", "..", "internal", "source", "claudecode", "testdata"))
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())

	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"sync"}, &stdout, &stderr); code != 0 {
		t.Fatalf("sync = %d, stderr %q", code, stderr.String())
	}

	tests := []struct {
		args       []string
		code       int
		wantStdout string
		wantStderr string
	}{
		{[]string{"search", "checkout", "fail"}, 0, "1. ", ""},
		{[]string{"search", "checkout", "--source", "claudecode", "-n", "1"}, 0, "/home/dev/shop · ", ""},
		{[]string{"search", "--json", "checkout"}, 0, `"session_id": "aaaa1111-0000-4000-8000-000000000001"`, ""},
		{[]string{"search", "--json", "nothinglikethis"}, 0, "[]", ""},
		{[]string{"search", "nothinglikethis"}, 0, "", "no matches"},
		{[]string{"search", "checkout", "--since", "2027-01-01"}, 0, "", "no matches"},
		{[]string{"search", "checkout", "--since", "yesterday"}, 2, "", "bad --since"},
		{[]string{"search"}, 2, "", "usage: tidemark search"},
	}
	for _, tt := range tests {
		stdout.Reset()
		stderr.Reset()
		if code := run(context.Background(), tt.args, &stdout, &stderr); code != tt.code {
			t.Errorf("run(%v) = %d, want %d, stderr %q", tt.args, code, tt.code, stderr.String())
		}
		if !strings.Contains(stdout.String(), tt.wantStdout) {
			t.Errorf("run(%v) stdout = %q, want %q", tt.args, stdout.String(), tt.wantStdout)
		}
		if !strings.Contains(stderr.String(), tt.wantStderr) {
			t.Errorf("run(%v) stderr = %q, want %q", tt.args, stderr.String(), tt.wantStderr)
		}
	}
}

func TestMCP(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("..", "..", "internal", "source", "claudecode", "testdata"))
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	stdin = inR
	t.Cleanup(func() { stdin = os.Stdin })
	var stderr bytes.Buffer
	done := make(chan int)
	go func() {
		done <- run(context.Background(), []string{"mcp"}, outW, &stderr)
		_ = outW.Close()
	}()

	for _, msg := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search","arguments":{"query":"checkout"}}}`,
	} {
		if _, err := io.WriteString(inW, msg+"\n"); err != nil {
			t.Fatal(err)
		}
	}

	sc := bufio.NewScanner(outR)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var resp struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Result  json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(sc.Bytes(), &resp); err != nil || resp.JSONRPC != "2.0" {
			t.Fatalf("stdout line is not JSON-RPC: %q", sc.Text())
		}
		if resp.ID == 2 {
			if !strings.Contains(string(resp.Result), "aaaa1111-0000-4000-8000-000000000001") {
				t.Errorf("search result = %s", resp.Result)
			}
			break
		}
	}
	_ = inW.Close()
	go func() { _, _ = io.Copy(io.Discard, outR) }()
	if code := <-done; code != 0 {
		t.Errorf("mcp = %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "sync done") {
		t.Errorf("stderr = %q, want lazy sync", stderr.String())
	}
}

func TestDoctor(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("..", "..", "internal", "source", "claudecode", "testdata"))
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	cfgDir := t.TempDir()
	t.Setenv("TIDEMARK_CONFIG_DIR", cfgDir)

	doctor := func(code int, want ...string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := run(context.Background(), []string{"doctor"}, &stdout, &stderr); got != code {
			t.Errorf("doctor = %d, want %d, stdout %q", got, code, stdout.String())
		}
		out := strings.Join(strings.Fields(stdout.String()), " ")
		for _, s := range want {
			if !strings.Contains(out, s) {
				t.Errorf("stdout = %q, want %q", out, s)
			}
		}
	}

	doctor(1, "not found, run tidemark init", "redaction ok")

	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"init"}, &stdout, &stderr); code != 0 {
		t.Fatalf("init = %d, stderr %q", code, stderr.String())
	}
	doctor(0, "database ok", "claudecode ok", "1 files, 1 indexed", "last sync ok")

	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte("[redact]\npatterns = ['(']\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := run(context.Background(), []string{"sync"}, &stdout, &stderr); code != 1 {
		t.Fatalf("sync with a bad pattern = %d, want 1", code)
	}
	doctor(1, "redaction FAIL", "last sync failed: redact pattern")
}
