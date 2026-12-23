package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yakovlef/tidemark/internal/store"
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

func writeSession(t *testing.T, root, id, cwd, prompt string, day int) {
	t.Helper()
	dir := filepath.Join(root, "projects", strings.ReplaceAll(cwd, "/", "-"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 10, day, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)
	line := fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":%q}}`+"\n", id, cwd, ts, prompt)
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestContext(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())
	t.Setenv(sessionEnv, "")

	for day := 1; day <= 7; day++ {
		writeSession(t, root, fmt.Sprintf("0000000%d-0000-4000-8000-000000000000", day), "/home/dev/shop", fmt.Sprintf("shop task %d", day), day)
	}
	writeSession(t, root, "00000008-0000-4000-8000-000000000000", "/home/dev/shop/api", "api task", 8)
	writeSession(t, root, "00000009-0000-4000-8000-000000000000", "/home/dev/shopping", "other project task", 9)
	writeSession(t, root, "00000010-0000-4000-8000-000000000000", "/home/dev/blog", "blog task", 10)

	hookInput := func(s string) {
		stdin = io.NopCloser(strings.NewReader(s))
		t.Cleanup(func() { stdin = os.Stdin })
	}
	ctxOut := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), append([]string{"context"}, args...), &stdout, &stderr); code != 0 {
			t.Fatalf("context = %d, stderr %q", code, stderr.String())
		}
		if strings.Contains(stdout.String(), "level=") {
			t.Errorf("log leaked to stdout: %q", stdout.String())
		}
		return stdout.String()
	}

	hookInput("")
	out := ctxOut("--project", "/home/dev/shop")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 1+5+1 {
		t.Fatalf("output = %q, want header, 5 sessions, hint", out)
	}
	for i, want := range []string{"api task", "shop task 7", "shop task 6", "shop task 5", "shop task 4"} {
		if !strings.Contains(lines[1+i], want) {
			t.Errorf("line %d = %q, want %q", 1+i, lines[1+i], want)
		}
	}
	if !strings.Contains(lines[1], "2026-10-08 api task (00000008)") || !strings.Contains(lines[6], "`search`") {
		t.Errorf("output = %q", out)
	}
	for _, s := range []string{"other project task", "blog task"} {
		if strings.Contains(out, s) {
			t.Errorf("output has %q from another project", s)
		}
	}
	if len(out) > 2048 {
		t.Errorf("output is %d bytes", len(out))
	}

	hookInput(`{"session_id":"00000007-0000-4000-8000-000000000000","cwd":"/home/dev/shop","source":"startup"}`)
	out = ctxOut()
	if strings.Contains(out, "shop task 7") || !strings.Contains(out, "shop task 3") || strings.Contains(out, "blog task") {
		t.Errorf("hook input output = %q", out)
	}

	hookInput(`{"cwd":"/home/dev/blog"}`)
	if out = ctxOut(); !strings.Contains(out, "blog task") || strings.Contains(out, "shop") {
		t.Errorf("blog output = %q", out)
	}

	hookInput("not json")
	if out = ctxOut("--project", "/home/dev/nothing"); out != "" {
		t.Errorf("empty project output = %q, want nothing", out)
	}
}

func TestContextTruncatesTitles(t *testing.T) {
	var buf bytes.Buffer
	writeContext(&buf, []store.RecentSession{{ID: "abcdef123456", Title: strings.Repeat("я", 500), Time: time.Unix(0, 0)}}, nil)
	if !strings.Contains(buf.String(), strings.Repeat("я", contextTitleMax-1)+"…") || buf.Len() > 2048 {
		t.Errorf("output = %q", buf.String())
	}
}

func TestInitInstallClaude(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())

	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"init"}, &stdout, &stderr); code != 0 {
		t.Fatalf("init = %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, "settings.json")); err == nil {
		t.Error("init without --install touched settings.json")
	}

	for _, want := range []string{"added SessionStart hook", "already in"} {
		stdout.Reset()
		if code := run(context.Background(), []string{"init", "--install", "claude"}, &stdout, &stderr); code != 0 {
			t.Fatalf("init --install = %d, stderr %q", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want %q", stdout.String(), want)
		}
	}
	b, err := os.ReadFile(filepath.Join(root, "settings.json"))
	if err != nil || strings.Count(string(b), " context") != 1 {
		t.Errorf("settings = %q, %v", b, err)
	}

	if code := run(context.Background(), []string{"init", "--install", "cursor"}, &stdout, &stderr); code != 2 {
		t.Errorf("unknown target = %d, want 2", code)
	}
}
