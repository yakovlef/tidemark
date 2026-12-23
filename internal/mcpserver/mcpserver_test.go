package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yakovlef/tidemark/internal/segment"
	"github.com/yakovlef/tidemark/internal/store"
)

func connect(t *testing.T, texts ...string) (*mcp.ClientSession, *int) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "tidemark.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ts := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	u := store.FileUpdate{
		Path:    "/logs/s1.jsonl",
		Source:  "claudecode",
		Session: segment.Session{ID: "s1", Project: "/home/dev/shop", Branch: "main", Title: "checkout bug", Start: ts, End: ts},
	}
	for i, text := range texts {
		u.Segments = append(u.Segments, segment.Segment{
			ID: fmt.Sprintf("s1-%d", i), SessionID: "s1", Seq: i, Part: 1, Time: ts, Text: text, Hash: fmt.Sprint(i),
		})
	}
	if err := st.WriteFile(ctx, u); err != nil {
		t.Fatal(err)
	}

	calls := 0
	srv := New(st, Options{Version: "test", Fresh: func(context.Context) { calls++ }})
	ct, sst := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, sst, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, &calls
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, out any) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		return text
	}
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatal(err)
	}
	return text
}

func TestSearch(t *testing.T) {
	cs, calls := connect(t, "stripe webhook returns 400", "fixed the checkout timezone")

	var out SearchOut
	text := call(t, cs, "search", map[string]any{"query": "timezone"}, &out)
	if len(out.Hits) != 1 || out.Hits[0].ID != "s1-1" || out.Hits[0].Project != "/home/dev/shop" {
		t.Fatalf("hits = %+v", out.Hits)
	}
	if !strings.Contains(text, "checkout bug") || !strings.Contains(text, "id: s1-1") {
		t.Errorf("text = %q", text)
	}
	if *calls != 1 {
		t.Errorf("fresh called %d times, want 1", *calls)
	}

	text = call(t, cs, "search", map[string]any{"query": "nothinglikethis"}, &out)
	if text != "no matches" || out.Hits == nil || len(out.Hits) != 0 {
		t.Errorf("text = %q, hits = %v", text, out.Hits)
	}

	if text := call(t, cs, "search", map[string]any{"query": "x", "since": "yesterday"}, nil); !strings.Contains(text, "bad since") {
		t.Errorf("text = %q", text)
	}
}

func TestGet(t *testing.T) {
	cs, _ := connect(t, "turn zero", "turn one", "turn two", "turn three")

	var out GetOut
	text := call(t, cs, "get", map[string]any{"id": "s1-1"}, &out)
	for _, want := range []string{"# checkout bug", "main · claudecode · session s1", "## turn 0", "## turn 1 · 2026-", "this hit", "turn two"} {
		if !strings.Contains(text, want) {
			t.Errorf("text misses %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "turn three") || out.NextCursor != "" || out.SessionID != "s1" {
		t.Errorf("out = %+v", out)
	}

	text = call(t, cs, "get", map[string]any{"id": "s1-1", "neighbours": 0}, &out)
	if strings.Contains(text, "turn zero") || strings.Contains(text, "turn two") {
		t.Errorf("neighbours 0 text = %q", text)
	}

	if text := call(t, cs, "get", map[string]any{"id": "nope"}, nil); !strings.Contains(text, "search again") {
		t.Errorf("text = %q", text)
	}
}

func TestGetCursor(t *testing.T) {
	long := strings.Repeat("привет ", 4000)
	cs, _ := connect(t, long)

	var got strings.Builder
	var out GetOut
	args := map[string]any{"id": "s1-0"}
	for range 5 {
		out = GetOut{}
		text := call(t, cs, "get", args, &out)
		if len(out.Text) > maxGet {
			t.Fatalf("page is %d bytes", len(out.Text))
		}
		got.WriteString(out.Text)
		if out.NextCursor == "" {
			break
		}
		if !strings.Contains(text, out.NextCursor) {
			t.Errorf("text does not mention cursor %q", out.NextCursor)
		}
		args["cursor"] = out.NextCursor
	}
	if out.NextCursor != "" || !strings.Contains(got.String(), strings.TrimSpace(long)) {
		t.Errorf("pages do not add up, %d bytes", got.Len())
	}
}

func TestNote(t *testing.T) {
	cs, calls := connect(t, "turn zero")

	var saved, updated NoteOut
	text := call(t, cs, "note", map[string]any{"text": "use pgx for postgres", "vault": "shop", "tags": []string{"db"}}, &saved)
	if saved.ID == "" || text != "saved note "+saved.ID || *calls != 0 {
		t.Fatalf("text = %q, id = %q, fresh calls %d", text, saved.ID, *calls)
	}
	call(t, cs, "note", map[string]any{"text": "use sqlc with pgx", "replaces": saved.ID}, &updated)

	var out SearchOut
	text = call(t, cs, "search", map[string]any{"query": "pgx"}, &out)
	if len(out.Hits) != 2 || out.Hits[0].ID != updated.ID || out.Hits[0].Source != "note" || out.Hits[1].ReplacedBy != updated.ID {
		t.Fatalf("hits = %+v", out.Hits)
	}
	if !strings.Contains(text, "replaced by note "+updated.ID) {
		t.Errorf("text = %q", text)
	}

	var got GetOut
	text = call(t, cs, "get", map[string]any{"id": saved.ID}, &got)
	if !strings.Contains(text, "use pgx for postgres") || !strings.Contains(text, "replaced by note "+updated.ID) || got.ReplacedBy != updated.ID {
		t.Errorf("get = %q", text)
	}

	for _, args := range []map[string]any{{"text": ""}, {"text": "x", "replaces": "nope"}} {
		if res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "note", Arguments: args}); err != nil || !res.IsError {
			t.Errorf("note %v: %v, %v", args, res, err)
		}
	}
}
