package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yakovlef/tidemark/internal/store"
)

func runOK(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), args, &stdout, &stderr); code != 0 {
		t.Fatalf("run(%v) = %d, stderr %q", args, code, stderr.String())
	}
	return stdout.String()
}

func listNotes(t *testing.T, args ...string) []store.Note {
	t.Helper()
	var notes []store.Note
	if err := json.Unmarshal([]byte(runOK(t, append([]string{"notes", "--json"}, args...)...)), &notes); err != nil {
		t.Fatal(err)
	}
	return notes
}

func noteIDs(notes []store.Note) string {
	var ids []string
	for _, n := range notes {
		ids = append(ids, n.ID)
	}
	return strings.Join(ids, " ")
}

func TestNotes(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("..", "..", "internal", "source", "claudecode", "testdata"))
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())
	shop, blog := t.TempDir(), t.TempDir()

	t.Chdir(shop)
	old := strings.TrimSpace(runOK(t, "note", "thumbnails use font Inter", "--vault", "youtube", "--tags", "design, fonts"))
	secret := "s3cr3tP4ss"
	db := strings.TrimSpace(runOK(t, "note", "staging db is postgres://app:"+secret+"@db.internal:5432/shop"))
	t.Chdir(blog)
	other := strings.TrimSpace(runOK(t, "note", "blog posts go out on Tuesday"))
	t.Chdir(shop)
	cur := strings.TrimSpace(runOK(t, "note", "--replaces", old, "--vault", "youtube", "thumbnails use font Manrope"))

	if got := noteIDs(listNotes(t)); got != strings.Join([]string{cur, other, db}, " ") {
		t.Errorf("notes = %s", got)
	}
	all := listNotes(t, "--all")
	if len(all) != 4 || all[3].ID != old || all[3].ReplacedBy != cur || strings.Join(all[3].Tags, ",") != "design,fonts" {
		t.Errorf("all = %+v", all)
	}
	if got := noteIDs(listNotes(t, "--vault", "youtube")); got != cur {
		t.Errorf("vault notes = %s", got)
	}
	if got := noteIDs(listNotes(t, "--project", blog)); got != other {
		t.Errorf("project notes = %s", got)
	}
	if out := runOK(t, "notes"); strings.Contains(out, secret) || !strings.Contains(out, "[REDACTED:dsn]") {
		t.Errorf("secret not masked: %q", out)
	}

	runOK(t, "sync")
	runOK(t, "sync", "--reindex")
	if got := listNotes(t, "--all"); len(got) != 4 {
		t.Errorf("after reindex notes = %+v", got)
	}
	out := runOK(t, "search", "thumbnails", "font")
	if strings.Index(out, "id "+cur) > strings.Index(out, "id "+old) || !strings.Contains(out, "replaced by note "+cur) {
		t.Errorf("search = %q", out)
	}
	if out := runOK(t, "search", "fonts", "--source", "note"); !strings.Contains(out, old) {
		t.Errorf("search by tag = %q", out)
	}

	runOK(t, "notes", "--delete", cur)
	if got := noteIDs(listNotes(t, "--vault", "youtube")); got != old {
		t.Errorf("after delete = %s", got)
	}
	if out := runOK(t, "search", "Manrope"); out != "" {
		t.Errorf("deleted note found: %q", out)
	}

	for _, args := range [][]string{
		{"note", " "},
		{"note", "x", "--replaces", "nope"},
		{"notes", "--delete", "nope"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), args, &stdout, &stderr); code != 1 {
			t.Errorf("run(%v) = %d, want 1", args, code)
		}
	}
}

func TestContextNotes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("TIDEMARK_DATA_DIR", t.TempDir())
	t.Setenv("TIDEMARK_CONFIG_DIR", t.TempDir())
	t.Setenv(sessionEnv, "")
	shop := t.TempDir()
	t.Chdir(shop)

	old := strings.TrimSpace(runOK(t, "note", "deploy on Friday"))
	runOK(t, "note", "deploy on Monday", "--replaces", old)
	out := runOK(t, "context", "--project", shop)
	if strings.Contains(out, "Recent sessions") || !strings.Contains(out, "deploy on Monday") || strings.Contains(out, "Friday") {
		t.Errorf("notes only = %q", out)
	}

	writeSession(t, root, "00000001-0000-4000-8000-000000000000", shop, "shop task", 1)
	runOK(t, "sync")
	for i := range 20 {
		runOK(t, "note", fmt.Sprintf("rule %02d %s", i, strings.Repeat("я", 500)))
	}
	out = runOK(t, "context", "--project", shop)
	if len(out) > contextMax {
		t.Errorf("output is %d bytes", len(out))
	}
	for _, want := range []string{"shop task", "rule 19", "…", "`search`"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q: %q", want, out)
		}
	}
	if strings.Contains(out, "rule 00") || strings.Contains(out, "Monday") {
		t.Errorf("oldest notes not dropped: %q", out)
	}
}
