package store

import (
	"context"
	"database/sql"
	"errors"
)

var ErrNotFound = errors.New("not found")

type Session struct {
	ID      string
	Source  string
	Project string
	Branch  string
	Title   string
	// ReplacedBy is set when the session is a superseded note.
	ReplacedBy string
}

type Turn struct {
	ID   string
	Seq  int
	Part int
	TS   int64
	Text string
}

// Around returns the session of segment id and its turns from seq-neighbours to seq+neighbours, all parts included.
func (s *Store) Around(ctx context.Context, id string, neighbours int) (Session, []Turn, error) {
	var ses Session
	var seq int
	err := s.db.QueryRowContext(ctx, `
		SELECT ses.id, ses.source, ses.project, ses.branch, ses.title, seg.seq, `+replacedBy+`
		FROM segments seg JOIN sessions ses ON ses.id = seg.session_id
		WHERE seg.id = ?`, id).
		Scan(&ses.ID, &ses.Source, &ses.Project, &ses.Branch, &ses.Title, &seq, &ses.ReplacedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return ses, nil, ErrNotFound
	}
	if err != nil {
		return ses, nil, err
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, seq, part, ts, text FROM segments
		WHERE session_id = ? AND seq BETWEEN ? AND ?
		ORDER BY seq, part`, ses.ID, seq-neighbours, seq+neighbours)
	if err != nil {
		return ses, nil, err
	}
	defer func() { _ = rows.Close() }()
	var turns []Turn
	for rows.Next() {
		var t Turn
		if err := rows.Scan(&t.ID, &t.Seq, &t.Part, &t.TS, &t.Text); err != nil {
			return ses, nil, err
		}
		turns = append(turns, t)
	}
	return ses, turns, rows.Err()
}
