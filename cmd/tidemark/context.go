package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yakovlef/tidemark/internal/config"
	"github.com/yakovlef/tidemark/internal/store"
)

const (
	contextSessions = 5
	contextTitleMax = 80
	contextHint     = "Call the tidemark MCP tools `search` and `get` for details of earlier work."
)

type hookInput struct {
	SessionID string `json:"session_id"`
	CWD       string `json:"cwd"`
}

func readHookInput() hookInput {
	var in hookInput
	if f, ok := stdin.(*os.File); ok {
		if fi, err := f.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
			return in
		}
	}
	b, _ := io.ReadAll(io.LimitReader(stdin, 1<<20))
	_ = json.Unmarshal(b, &in)
	return in
}

func runContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "project path, default: cwd from the hook input or the working directory")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))

	in := readHookInput()
	dir := *project
	if dir == "" {
		dir = in.CWD
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	exclude := in.SessionID
	if exclude == "" {
		exclude = os.Getenv(sessionEnv)
	}

	st, err := openStore(ctx)
	if err != nil {
		return fail(stderr, err)
	}
	defer func() { _ = st.Close() }()
	lock, err := syncLock()
	if err != nil {
		return fail(stderr, err)
	}
	cfgPath, err := config.DefaultPath()
	if err == nil {
		var cfg config.Config
		if cfg, err = config.Load(cfgPath); err == nil {
			lazySync(st, cfg, lock, log)(ctx)
		}
	}
	if err != nil {
		log.Warn("sync skipped", "err", err)
	}

	sessions, err := st.RecentSessions(ctx, filepath.Clean(dir), exclude, contextSessions)
	if err != nil {
		return fail(stderr, err)
	}
	if len(sessions) == 0 {
		return 0
	}
	writeContext(stdout, sessions)
	return 0
}

func writeContext(w io.Writer, sessions []store.RecentSession) {
	fmt.Fprintln(w, "Recent sessions in this project (tidemark):")
	for _, s := range sessions {
		fmt.Fprintf(w, "- %s %s (%.8s)\n", s.Time.Local().Format("2006-01-02"), truncate(s.Title, contextTitleMax), s.ID)
	}
	fmt.Fprintln(w, contextHint)
}

func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
