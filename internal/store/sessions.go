package store

import (
	"context"
	"time"
)

type RecentSession struct {
	ID    string
	Title string
	Time  time.Time
}

func (s *Store) RecentSessions(ctx context.Context, project, exclude string, limit int) ([]RecentSession, error) {
	q := "SELECT ses.id, ses.title, ses.ended_at FROM sessions ses WHERE ses.source != ?"
	args := []any{NoteSource}
	if project != "" {
		q += " AND " + projectClause
		args = append(args, projectArgs(project)...)
	}
	if exclude != "" {
		q += " AND ses.id != ?"
		args = append(args, exclude)
	}
	q += " ORDER BY ses.ended_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RecentSession
	for rows.Next() {
		var ses RecentSession
		var ended int64
		if err := rows.Scan(&ses.ID, &ses.Title, &ended); err != nil {
			return nil, err
		}
		ses.Time = time.Unix(ended, 0)
		out = append(out, ses)
	}
	return out, rows.Err()
}
