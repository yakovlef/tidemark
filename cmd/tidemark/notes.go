package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/yakovlef/tidemark/internal/config"
	"github.com/yakovlef/tidemark/internal/index"
	"github.com/yakovlef/tidemark/internal/store"
)

func runNote(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("note", flag.ContinueOnError)
	fs.SetOutput(stderr)
	vault := fs.String("vault", "", "named group, e.g. youtube")
	tags := fs.String("tags", "", "comma separated tags")
	replaces := fs.String("replaces", "", "id of the note this one supersedes")
	words, err := parseWords(fs, args)
	if err != nil {
		return 2
	}
	if len(words) == 0 {
		fmt.Fprintln(stderr, "usage: tidemark note <text> [flags]")
		return 2
	}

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

	cwd, _ := os.Getwd()
	id, err := index.AddNote(ctx, st, cfg.Redact.Patterns, store.Note{
		Text: strings.Join(words, " "), Project: cwd, Vault: *vault, Tags: strings.Split(*tags, ","), Replaces: *replaces,
	})
	if err != nil {
		return fail(stderr, err)
	}
	fmt.Fprintln(stdout, id)
	return 0
}

func runNotes(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("notes", flag.ContinueOnError)
	fs.SetOutput(stderr)
	vault := fs.String("vault", "", "only this vault")
	project := fs.String("project", "", "only this project path and its subfolders")
	all := fs.Bool("all", false, "include superseded notes")
	asJSON := fs.Bool("json", false, "print notes as JSON")
	del := fs.String("delete", "", "delete the note with this id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: tidemark notes [flags]")
		return 2
	}

	st, err := openStore(ctx)
	if err != nil {
		return fail(stderr, err)
	}
	defer func() { _ = st.Close() }()

	if *del != "" {
		if err := st.DeleteNote(ctx, *del); err != nil {
			return fail(stderr, err)
		}
		return 0
	}

	f := store.NoteFilter{Vault: *vault, All: *all}
	if *project != "" {
		if f.Project, err = filepath.Abs(*project); err != nil {
			return fail(stderr, err)
		}
	}
	notes, err := st.Notes(ctx, f)
	if err != nil {
		return fail(stderr, err)
	}
	if *asJSON {
		if notes == nil {
			notes = []store.Note{}
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(notes); err != nil {
			return fail(stderr, err)
		}
		return 0
	}
	if len(notes) == 0 {
		fmt.Fprintln(stderr, "no notes")
		return 0
	}
	home, _ := os.UserHomeDir()
	for _, n := range notes {
		meta := []string{n.ID, n.Time.Local().Format("2006-01-02 15:04"), shortPath(n.Project, home)}
		if n.Vault != "" {
			meta = append(meta, "vault "+n.Vault)
		}
		if len(n.Tags) > 0 {
			meta = append(meta, "tags "+strings.Join(n.Tags, ","))
		}
		if n.ReplacedBy != "" {
			meta = append(meta, "replaced by "+n.ReplacedBy)
		}
		fmt.Fprintf(stdout, "%s\n   %s\n\n", strings.Join(meta, " · "), strings.ReplaceAll(n.Text, "\n", "\n   "))
	}
	return 0
}
