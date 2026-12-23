package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/gofrs/flock"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/yakovlef/tidemark/internal/config"
	"github.com/yakovlef/tidemark/internal/index"
	"github.com/yakovlef/tidemark/internal/mcpserver"
	"github.com/yakovlef/tidemark/internal/redact"
	"github.com/yakovlef/tidemark/internal/search"
	"github.com/yakovlef/tidemark/internal/source"
	"github.com/yakovlef/tidemark/internal/source/claudecode"
	"github.com/yakovlef/tidemark/internal/store"
)

var (
	version               = "dev"
	stdin   io.ReadCloser = os.Stdin
)

const (
	lastSyncKey  = "last_sync"
	syncErrorKey = "sync_error:"
	syncEvery    = 5 * time.Minute
	// Set by Claude Code for its child processes. The live session always matches its own query, so search skips it.
	sessionEnv = "CLAUDE_CODE_SESSION_ID"
)

const usage = `tidemark: searchable memory from the history your AI agents already wrote

Usage:
  tidemark <command> [flags]

Commands:
  init      create the config, find sources and run the first sync [--install claude]
  sync      index new and changed sessions [--source NAME] [--reindex]
  search    search the index [--json] [-n N] [--source NAME] [--project PATH] [--since YYYY-MM-DD]
  note      save a note <text> [--vault NAME] [--tags a,b] [--replaces ID]
  notes     list notes [--vault NAME] [--project PATH] [--all] [--json] [--delete ID]
  context   print recent sessions and notes of a project for a SessionStart hook [--project PATH]
  mcp       run the MCP server on stdin/stdout
  doctor    check config, database, sources and redaction
  version   print version
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "init":
		return runInit(ctx, args[1:], stdout, stderr)
	case "sync":
		return runSync(ctx, args[1:], stderr)
	case "search":
		return runSearch(ctx, args[1:], stdout, stderr)
	case "note":
		return runNote(ctx, args[1:], stdout, stderr)
	case "notes":
		return runNotes(ctx, args[1:], stdout, stderr)
	case "context":
		return runContext(ctx, args[1:], stdout, stderr)
	case "mcp":
		return runMCP(ctx, args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(ctx, args[1:], stdout, stderr)
	case "version":
		fmt.Fprintln(stdout, version)
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func sources() []source.Source {
	return []source.Source{claudecode.New(claudecode.DefaultRoot())}
}

func runSync(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	only := fs.String("source", "", "sync only this source")
	reindex := fs.Bool("reindex", false, "drop the index and re-read every file")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var srcs []source.Source
	for _, s := range sources() {
		if *only == "" || s.Name() == *only {
			srcs = append(srcs, s)
		}
	}
	if len(srcs) == 0 {
		fmt.Fprintf(stderr, "unknown source %q\n", *only)
		return 2
	}

	return syncAll(ctx, srcs, *reindex, stderr)
}

func syncAll(ctx context.Context, srcs []source.Source, reindex bool, stderr io.Writer) int {
	cfgPath, err := config.DefaultPath()
	if err != nil {
		return fail(stderr, err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fail(stderr, err)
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
	if err := lock.Lock(); err != nil {
		return fail(stderr, err)
	}
	defer func() { _ = lock.Unlock() }()

	progress := false
	err = indexSources(ctx, st, srcs, cfg.Redact.Patterns, reindex,
		func(name string, done, total int) {
			progress = true
			fmt.Fprintf(stderr, "\r%s: %d/%d files", name, done, total)
		},
		func(name string, stats index.Stats) {
			if progress {
				fmt.Fprintln(stderr)
				progress = false
			}
			note := ""
			if stats.Reindex {
				note = ", reindexed"
			}
			fmt.Fprintf(stderr, "%s: %d files, %d changed, %d segments%s\n", name, stats.Files, stats.Changed, stats.Segments, note)
		})
	if err != nil {
		if progress {
			fmt.Fprintln(stderr)
		}
		return fail(stderr, err)
	}
	return 0
}

func indexSources(ctx context.Context, st *store.Store, srcs []source.Source, patterns []string, reindex bool,
	progress func(name string, done, total int), report func(name string, stats index.Stats),
) error {
	for _, src := range srcs {
		name := src.Name()
		opt := index.Options{Patterns: patterns, Reindex: reindex}
		if progress != nil {
			opt.Progress = func(done, total int) { progress(name, done, total) }
		}
		stats, err := index.Sync(ctx, st, src, opt)
		if err != nil {
			_ = st.SetMeta(ctx, syncErrorKey+name, err.Error())
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := st.SetMeta(ctx, syncErrorKey+name, ""); err != nil {
			return err
		}
		report(name, stats)
	}
	return st.SetMeta(ctx, lastSyncKey, strconv.FormatInt(time.Now().Unix(), 10))
}

func syncLock() (*flock.Flock, error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, err
	}
	return flock.New(filepath.Join(filepath.Dir(path), "sync.lock")), nil
}

const connect = `
Connect an agent:

  Claude Code:  claude mcp add tidemark -- tidemark mcp

  Codex (~/.codex/config.toml):
    [mcp_servers.tidemark]
    command = "tidemark"
    args = ["mcp"]
`

func runInit(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	install := fs.String("install", "", "also register the SessionStart hook in this tool's settings (claude)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *install != "" && *install != "claude" {
		fmt.Fprintf(stderr, "unknown --install target %q, want claude\n", *install)
		return 2
	}

	cfgPath, err := config.DefaultPath()
	if err != nil {
		return fail(stderr, err)
	}
	created, err := config.Init(cfgPath)
	if err != nil {
		return fail(stderr, err)
	}
	if created {
		fmt.Fprintf(stdout, "created %s\n", cfgPath)
	} else {
		fmt.Fprintf(stdout, "config %s already exists, left as is\n", cfgPath)
	}

	var found []source.Source
	for _, src := range sources() {
		files, err := src.Files(ctx)
		if err != nil {
			return fail(stderr, fmt.Errorf("%s: %w", src.Name(), err))
		}
		fmt.Fprintf(stdout, "%s: %d files\n", src.Name(), len(files))
		if len(files) > 0 {
			found = append(found, src)
		}
	}
	if len(found) == 0 {
		fmt.Fprintln(stdout, "no agent history found, nothing to index yet")
	} else if code := syncAll(ctx, found, false, stderr); code != 0 {
		return code
	}

	if *install == "claude" {
		command, err := hookCommand()
		if err != nil {
			return fail(stderr, err)
		}
		path := claudeSettingsPath()
		changed, err := installClaudeHook(path, command)
		if err != nil {
			return fail(stderr, err)
		}
		if changed {
			fmt.Fprintf(stdout, "added SessionStart hook %q to %s\n", command, path)
		} else {
			fmt.Fprintf(stdout, "SessionStart hook already in %s, left as is\n", path)
		}
	}

	fmt.Fprint(stdout, connect)
	return 0
}

func runSearch(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print hits as JSON")
	limit := fs.Int("n", search.DefaultLimit, "max hits")
	src := fs.String("source", "", "only this source")
	project := fs.String("project", "", "only this project path and its subfolders")
	since := fs.String("since", "", "only turns from this date on, YYYY-MM-DD")

	words, err := parseWords(fs, args)
	if err != nil {
		return 2
	}
	if len(words) == 0 {
		fmt.Fprintln(stderr, "usage: tidemark search <query> [flags]")
		return 2
	}

	q := search.Query{Text: strings.Join(words, " "), Limit: *limit, Source: *src, Project: *project}
	if *since != "" {
		t, err := time.ParseInLocation(time.DateOnly, *since, time.Local)
		if err != nil {
			fmt.Fprintf(stderr, "bad --since %q, want YYYY-MM-DD\n", *since)
			return 2
		}
		q.Since = t
	}
	q.CWD, _ = os.Getwd()
	q.Exclude = os.Getenv(sessionEnv)

	st, err := openStore(ctx)
	if err != nil {
		return fail(stderr, err)
	}
	defer func() { _ = st.Close() }()

	hits, err := search.Search(ctx, st, q)
	if err != nil {
		return fail(stderr, err)
	}

	if *asJSON {
		if hits == nil {
			hits = []search.Hit{}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(hits); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	if len(hits) == 0 {
		fmt.Fprintln(stderr, "no matches")
		return 0
	}
	home, _ := os.UserHomeDir()
	for i, h := range hits {
		id := h.ID
		if h.ReplacedBy != "" {
			id += " (outdated, replaced by note " + h.ReplacedBy + ")"
		}
		fmt.Fprintf(stdout, "%d. %s\n   %s · %s · %s\n   %s\n   id %s\n\n",
			i+1, h.Title, shortPath(h.Project, home), h.Time.Local().Format("2006-01-02 15:04"), h.Source,
			strings.Join(strings.Fields(h.Snippet), " "), id)
	}
	return 0
}

// parseWords parses flags placed before, between and after the positional words.
func parseWords(fs *flag.FlagSet, args []string) ([]string, error) {
	var words []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return words, nil
		}
		words = append(words, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func runMCP(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))

	cfgPath, err := config.DefaultPath()
	if err != nil {
		return fail(stderr, err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fail(stderr, err)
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

	fresh := lazySync(st, cfg, lock, log)

	cwd, _ := os.Getwd()
	srv := mcpserver.New(st, mcpserver.Options{Version: version, CWD: cwd, Exclude: os.Getenv(sessionEnv), Patterns: cfg.Redact.Patterns, Fresh: fresh})
	if err := srv.Run(ctx, &mcp.IOTransport{Reader: stdin, Writer: nopCloser{stdout}}); err != nil && ctx.Err() == nil {
		return fail(stderr, err)
	}
	return 0
}

func lazySync(st *store.Store, cfg config.Config, lock *flock.Flock, log *slog.Logger) func(ctx context.Context) {
	var mu sync.Mutex
	return func(ctx context.Context) {
		mu.Lock()
		defer mu.Unlock()
		last, err := st.Meta(ctx, lastSyncKey)
		if err != nil {
			log.Warn("read last sync", "err", err)
			return
		}
		if sec, err := strconv.ParseInt(last, 10, 64); err == nil && time.Since(time.Unix(sec, 0)) < syncEvery {
			return
		}
		if ok, err := lock.TryLock(); !ok {
			if err != nil {
				log.Warn("sync lock", "err", err)
			}
			return
		}
		defer func() { _ = lock.Unlock() }()
		start := time.Now()
		err = indexSources(ctx, st, sources(), cfg.Redact.Patterns, false, nil, func(name string, stats index.Stats) {
			log.Info("synced", "source", name, "changed", stats.Changed, "segments", stats.Segments)
		})
		if err != nil {
			log.Warn("sync", "err", err)
			return
		}
		log.Info("sync done", "took", time.Since(start).Round(time.Millisecond))
	}
}

func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	home, _ := os.UserHomeDir()
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	failed := false
	report := func(check, status, detail string) {
		failed = failed || status == "FAIL"
		fmt.Fprintf(tw, "%s\t%s\t%s\n", check, status, detail)
	}
	done := func() int {
		_ = tw.Flush()
		if failed {
			return 1
		}
		return 0
	}

	cfgPath, err := config.DefaultPath()
	if err != nil {
		return fail(stderr, err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		report("config", "FAIL", err.Error())
	} else if _, err := os.Stat(cfgPath); err != nil {
		report("config", "warn", shortPath(cfgPath, home)+" not found, using defaults")
	} else {
		report("config", "ok", shortPath(cfgPath, home))
	}

	red, err := redact.New(cfg.Redact.Patterns)
	n := 0
	if err == nil {
		n, err = red.SelfTest()
	}
	if err != nil {
		report("redaction", "FAIL", err.Error())
	} else {
		report("redaction", "ok", fmt.Sprintf("%d samples masked, %d custom patterns", n, len(cfg.Redact.Patterns)))
	}

	dbPath, err := store.DefaultPath()
	if err != nil {
		return fail(stderr, err)
	}
	fi, err := os.Stat(dbPath)
	if err != nil {
		report("database", "FAIL", shortPath(dbPath, home)+" not found, run tidemark init")
		return done()
	}
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		report("database", "FAIL", err.Error())
		return done()
	}
	defer func() { _ = st.Close() }()
	schema, err := st.SchemaVersion(ctx)
	if err == nil {
		err = st.Check(ctx)
	}
	if err != nil {
		report("database", "FAIL", err.Error())
		return done()
	}
	report("database", "ok", fmt.Sprintf("%s, schema %d, %.1f MB", shortPath(dbPath, home), schema, float64(fi.Size())/(1<<20)))

	for _, src := range sources() {
		name := src.Name()
		files, err := src.Files(ctx)
		if err != nil {
			report(name, "FAIL", err.Error())
			continue
		}
		indexed, segs, err := st.Indexed(ctx, name)
		if err != nil {
			report(name, "FAIL", err.Error())
			continue
		}
		lastErr, err := st.Meta(ctx, syncErrorKey+name)
		if err != nil {
			report(name, "FAIL", err.Error())
			continue
		}
		detail := fmt.Sprintf("%s, %d files, %d indexed, %d segments", shortPath(src.Root(), home), len(files), indexed, segs)
		switch {
		case lastErr != "":
			report(name, "FAIL", detail+", last sync failed: "+lastErr)
		case len(files) == 0:
			report(name, "warn", detail+", no history found")
		default:
			report(name, "ok", detail)
		}
	}

	last, err := st.Meta(ctx, lastSyncKey)
	if err != nil {
		report("last sync", "FAIL", err.Error())
	} else if sec, err := strconv.ParseInt(last, 10, 64); err != nil {
		report("last sync", "warn", "never, run tidemark sync")
	} else {
		report("last sync", "ok", time.Since(time.Unix(sec, 0)).Round(time.Second).String()+" ago")
	}
	return done()
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func shortPath(p, home string) string {
	if home != "" && (p == home || strings.HasPrefix(p, home+string(filepath.Separator))) {
		return "~" + p[len(home):]
	}
	return p
}

func openStore(ctx context.Context) (*store.Store, error) {
	path, err := store.DefaultPath()
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, path)
}

func fail(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "tidemark: %v\n", err)
	return 1
}
