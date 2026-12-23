package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yakovlef/tidemark/internal/index"
	"github.com/yakovlef/tidemark/internal/search"
	"github.com/yakovlef/tidemark/internal/store"
)

const (
	maxGet       = 16 << 10
	maxNeighbour = 5
	timeFormat   = "2006-01-02 15:04"
)

type Options struct {
	Version string
	CWD     string
	Exclude string
	// Patterns are the user's redaction regexes, applied to notes.
	Patterns []string
	// Fresh runs before every read tool call to bring the index up to date. Its errors must not fail the call.
	Fresh func(ctx context.Context)
}

type SearchIn struct {
	Query   string `json:"query" jsonschema:"keywords: error text, command, file name, library, topic. Russian and English both work"`
	Limit   int    `json:"limit,omitempty" jsonschema:"max hits, default 8"`
	Source  string `json:"source,omitempty" jsonschema:"only this agent, e.g. claude-code"`
	Project string `json:"project,omitempty" jsonschema:"only sessions in this directory and its subdirectories"`
	Since   string `json:"since,omitempty" jsonschema:"only turns from this date on, YYYY-MM-DD"`
}

type Hit struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Source    string `json:"source"`
	Project   string `json:"project"`
	Title     string `json:"title"`
	Time      string `json:"time"`
	Snippet   string `json:"snippet"`
	// ReplacedBy is the id of the note that superseded this one.
	ReplacedBy string `json:"replaced_by,omitempty"`
}

type SearchOut struct {
	Hits []Hit `json:"hits"`
}

type GetIn struct {
	ID         string `json:"id" jsonschema:"segment id from a search hit"`
	Neighbours *int   `json:"neighbours,omitempty" jsonschema:"turns to include before and after, default 1, max 5"`
	Cursor     string `json:"cursor,omitempty" jsonschema:"next_cursor from the previous get call, to read the rest"`
}

type GetOut struct {
	ID         string `json:"id"`
	SessionID  string `json:"session_id"`
	Source     string `json:"source"`
	Project    string `json:"project"`
	Title      string `json:"title"`
	Text       string `json:"text"`
	NextCursor string `json:"next_cursor,omitempty"`
	ReplacedBy string `json:"replaced_by,omitempty"`
}

type NoteIn struct {
	Text     string   `json:"text" jsonschema:"the decision, convention or fact, self-contained"`
	Vault    string   `json:"vault,omitempty" jsonschema:"named group for the note, e.g. youtube"`
	Tags     []string `json:"tags,omitempty" jsonschema:"keywords that help find the note later"`
	Replaces string   `json:"replaces,omitempty" jsonschema:"id of an older note this one supersedes"`
}

type NoteOut struct {
	ID string `json:"id"`
}

func New(st *store.Store, opt Options) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "tidemark", Version: opt.Version}, nil)
	fresh := func(ctx context.Context) {
		if opt.Fresh != nil {
			opt.Fresh(ctx)
		}
	}

	mcp.AddTool(srv, &mcp.Tool{
		Name: "search",
		Description: "Search the user's past AI coding agent sessions (local history, secrets masked). " +
			"Call it when the user refers to earlier work, a decision made before, an error seen before, " +
			"or how something was done in a known repo. Returns up to 8 hits; pass a hit id to get to read the turn.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in SearchIn) (*mcp.CallToolResult, SearchOut, error) {
		fresh(ctx)
		q := search.Query{Text: in.Query, Limit: in.Limit, Source: in.Source, Project: in.Project, CWD: opt.CWD, Exclude: opt.Exclude}
		if in.Since != "" {
			t, err := time.ParseInLocation(time.DateOnly, in.Since, time.Local)
			if err != nil {
				return nil, SearchOut{}, fmt.Errorf("bad since %q, want YYYY-MM-DD", in.Since)
			}
			q.Since = t
		}
		hits, err := search.Search(ctx, st, q)
		if err != nil {
			return nil, SearchOut{}, err
		}
		out := SearchOut{Hits: []Hit{}}
		var b strings.Builder
		for i, h := range hits {
			hit := Hit{
				ID: h.ID, SessionID: h.SessionID, Source: h.Source, Project: h.Project, Title: h.Title,
				Time: h.Time.Local().Format(timeFormat), Snippet: strings.Join(strings.Fields(h.Snippet), " "),
				ReplacedBy: h.ReplacedBy,
			}
			out.Hits = append(out.Hits, hit)
			fmt.Fprintf(&b, "%d. %s\n   %s · %s · %s\n   %s\n   id: %s\n", i+1, hit.Title, hit.Project, hit.Time, hit.Source, hit.Snippet, hit.ID)
			if hit.ReplacedBy != "" {
				fmt.Fprintf(&b, "   outdated, replaced by note %s\n", hit.ReplacedBy)
			}
			b.WriteByte('\n')
		}
		if len(hits) == 0 {
			b.WriteString("no matches")
		}
		return text(strings.TrimRight(b.String(), "\n")), out, nil
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name: "get",
		Description: "Read a turn from a past session found by search, with the turns around it. " +
			"Use the id of a search hit. Long output is cut at 16 KB; call again with next_cursor for the rest.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in GetIn) (*mcp.CallToolResult, GetOut, error) {
		fresh(ctx)
		n := 1
		if in.Neighbours != nil {
			n = min(max(*in.Neighbours, 0), maxNeighbour)
		}
		from := 0
		if in.Cursor != "" {
			c, err := strconv.Atoi(in.Cursor)
			if err != nil || c < 0 {
				return nil, GetOut{}, fmt.Errorf("bad cursor %q", in.Cursor)
			}
			from = c
		}
		ses, turns, err := st.Around(ctx, in.ID, n)
		if errors.Is(err, store.ErrNotFound) {
			return nil, GetOut{}, fmt.Errorf("no segment with id %q, it may have been reindexed: search again", in.ID)
		}
		if err != nil {
			return nil, GetOut{}, err
		}

		full := render(ses, turns, in.ID)
		page, next := cut(full, from)
		out := GetOut{ID: in.ID, SessionID: ses.ID, Source: ses.Source, Project: ses.Project, Title: ses.Title, Text: page, ReplacedBy: ses.ReplacedBy}
		if next > 0 {
			out.NextCursor = strconv.Itoa(next)
			page += fmt.Sprintf("\n\n[cut, call get with cursor %q for the rest]", out.NextCursor)
		}
		return text(page), out, nil
	})

	additive := false
	mcp.AddTool(srv, &mcp.Tool{
		Name: "note",
		Description: "Save a note to the user's local memory. Call it only when the user asks to remember or save " +
			"a decision, convention or fact for later. It is linked to the current project and found by search. " +
			"To change an earlier note, pass its id as replaces.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &additive},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in NoteIn) (*mcp.CallToolResult, NoteOut, error) {
		id, err := index.AddNote(ctx, st, opt.Patterns, store.Note{
			Text: in.Text, Project: opt.CWD, Vault: in.Vault, Tags: in.Tags, Replaces: in.Replaces,
		})
		if err != nil {
			return nil, NoteOut{}, err
		}
		return text("saved note " + id), NoteOut{ID: id}, nil
	})

	return srv
}

func render(ses store.Session, turns []store.Turn, id string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n%s", ses.Title, ses.Project)
	if ses.Branch != "" {
		fmt.Fprintf(&b, " · %s", ses.Branch)
	}
	fmt.Fprintf(&b, " · %s · session %s\n", ses.Source, ses.ID)
	if ses.ReplacedBy != "" {
		fmt.Fprintf(&b, "outdated, replaced by note %s\n", ses.ReplacedBy)
	}
	for _, t := range turns {
		fmt.Fprintf(&b, "\n## turn %d", t.Seq)
		if t.Part > 1 {
			fmt.Fprintf(&b, " part %d", t.Part)
		}
		fmt.Fprintf(&b, " · %s", time.Unix(t.TS, 0).Local().Format(timeFormat))
		if t.ID == id {
			b.WriteString(" · this hit")
		}
		fmt.Fprintf(&b, "\n\n%s\n", strings.TrimSpace(t.Text))
	}
	return b.String()
}

// cut returns up to maxGet bytes of s from offset from, ending on a rune boundary, and the offset of the rest or 0.
func cut(s string, from int) (string, int) {
	if from >= len(s) {
		return "", 0
	}
	for from > 0 && !utf8.RuneStart(s[from]) {
		from--
	}
	end := from + maxGet
	if end >= len(s) {
		return s[from:], 0
	}
	for end > from && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[from:end], end
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}
