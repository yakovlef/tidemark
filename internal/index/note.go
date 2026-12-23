package index

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/yakovlef/tidemark/internal/atoms"
	"github.com/yakovlef/tidemark/internal/redact"
	"github.com/yakovlef/tidemark/internal/store"
)

// AddNote masks secrets in a note, stores it and returns its new id.
func AddNote(ctx context.Context, st *store.Store, patterns []string, n store.Note) (string, error) {
	n.Text = strings.TrimSpace(n.Text)
	if n.Text == "" {
		return "", errors.New("note text is empty")
	}
	red, err := redact.New(patterns)
	if err != nil {
		return "", err
	}
	n.Text = red.Redact(n.Text)
	n.Vault = red.Redact(strings.TrimSpace(n.Vault))
	var tags []string
	for _, t := range n.Tags {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, red.Redact(t))
		}
	}
	n.Tags = tags

	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	n.ID, n.Time = hex.EncodeToString(id), time.Now()
	return n.ID, st.AddNote(ctx, n, atoms.Extract(n.Text))
}
