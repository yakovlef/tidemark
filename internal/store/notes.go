package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// NoteSource marks notes. No history source has this name, so sync and reindex never delete them.
const NoteSource = "note"

const (
	noteTitleMax = 80
	replacedBy   = "COALESCE((SELECT id FROM notes WHERE replaces = seg.id ORDER BY rowid DESC LIMIT 1), '')"
)

type Note struct {
	ID         string    `json:"id"`
	Text       string    `json:"text"`
	Project    string    `json:"project"`
	Vault      string    `json:"vault,omitempty"`
	Tags       []string  `json:"tags,omitempty"`
	Replaces   string    `json:"replaces,omitempty"`
	ReplacedBy string    `json:"replaced_by,omitempty"`
	Time       time.Time `json:"time"`
}

type NoteFilter struct {
	Vault   string
	Project string
	All     bool
}

// AddNote stores a note as the only segment of its own session, so search and get treat it like history.
func (s *Store) AddNote(ctx context.Context, n Note, atoms []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if n.Replaces != "" {
		var found int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM notes WHERE id = ?", n.Replaces).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("replaces: no note with id %q: %w", n.Replaces, ErrNotFound)
		}
		if err != nil {
			return err
		}
	}

	title := strings.Join(strings.Fields(n.Text), " ")
	if utf8.RuneCountInString(title) > noteTitleMax {
		title = string([]rune(title)[:noteTitleMax])
	}
	ts, joined := n.Time.Unix(), strings.Join(atoms, "\n")
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO sessions (id, source, project, title, started_at, ended_at) VALUES (?, ?, ?, ?, ?, ?)",
		n.ID, NoteSource, n.Project, title, ts, ts); err != nil {
		return err
	}
	var rowid int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO segments (id, session_id, seq, ts, text, atoms, path, byte_offset, content_hash)
		VALUES (?, ?, 0, ?, ?, ?, '', 0, '')
		RETURNING rowid`, n.ID, n.ID, ts, n.Text, joined).Scan(&rowid); err != nil {
		return err
	}
	keywords := strings.TrimSpace(n.Vault + " " + strings.Join(n.Tags, " "))
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO fts (rowid, title, keywords, questions, atoms, summary, text) VALUES (?, ?, ?, '', ?, '', ?)",
		rowid, title, keywords, joined, n.Text); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO notes (id, vault, tags, replaces) VALUES (?, ?, ?, ?)",
		n.ID, n.Vault, strings.Join(n.Tags, ","), n.Replaces); err != nil {
		return err
	}
	return tx.Commit()
}

// Notes returns notes newest first, superseded ones only with All.
func (s *Store) Notes(ctx context.Context, f NoteFilter) ([]Note, error) {
	q := `
		SELECT n.id, seg.text, ses.project, n.vault, n.tags, n.replaces, ` + replacedBy + `, seg.ts
		FROM notes n
		JOIN segments seg ON seg.id = n.id
		JOIN sessions ses ON ses.id = seg.session_id
		WHERE 1 = 1`
	var args []any
	if f.Vault != "" {
		q += " AND n.vault = ?"
		args = append(args, f.Vault)
	}
	if f.Project != "" {
		q += " AND " + projectClause
		args = append(args, projectArgs(f.Project)...)
	}
	if !f.All {
		q += " AND NOT EXISTS (SELECT 1 FROM notes newer WHERE newer.replaces = n.id)"
	}
	q += " ORDER BY seg.ts DESC, seg.rowid DESC"

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Note
	for rows.Next() {
		var n Note
		var tags string
		var ts int64
		if err := rows.Scan(&n.ID, &n.Text, &n.Project, &n.Vault, &tags, &n.Replaces, &n.ReplacedBy, &ts); err != nil {
			return nil, err
		}
		if tags != "" {
			n.Tags = strings.Split(tags, ",")
		}
		n.Time = time.Unix(ts, 0)
		out = append(out, n)
	}
	return out, rows.Err()
}

// DeleteNote removes a note. A note that replaced it takes over what it replaced.
func (s *Store) DeleteNote(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var replaces string
	err = tx.QueryRowContext(ctx, "SELECT replaces FROM notes WHERE id = ?", id).Scan(&replaces)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("no note with id %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE notes SET replaces = ? WHERE replaces = ?", replaces, id); err != nil {
		return err
	}
	for _, q := range []string{
		"DELETE FROM fts WHERE rowid IN (SELECT rowid FROM segments WHERE session_id = ?)",
		"DELETE FROM sessions WHERE id = ?",
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
