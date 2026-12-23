package search

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/yakovlef/tidemark/internal/store"
)

const (
	DefaultLimit = 8
	candidates   = 50
	perSession   = 2
	halfLifeDays = 120
	minDecay     = 0.2
	projectBoost = 1.5
	noteBoost    = 2.0
	stalePenalty = 0.5
)

type Query struct {
	Text    string
	Limit   int
	Source  string
	Project string
	Since   time.Time
	CWD     string
	Exclude string
	Now     time.Time
}

type Hit struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	Source    string    `json:"source"`
	Project   string    `json:"project"`
	Title     string    `json:"title"`
	Time      time.Time `json:"time"`
	Snippet   string    `json:"snippet"`
	Score     float64   `json:"score"`
	// ReplacedBy is the id of the note that superseded this one.
	ReplacedBy string `json:"replaced_by,omitempty"`
}

func Search(ctx context.Context, st *store.Store, q Query) ([]Hit, error) {
	terms := Terms(q.Text)
	if len(terms) == 0 {
		return nil, nil
	}
	if q.Limit <= 0 {
		q.Limit = DefaultLimit
	}
	if q.Now.IsZero() {
		q.Now = time.Now()
	}
	f := store.Filter{Source: q.Source, Project: q.Project, Exclude: q.Exclude}
	if !q.Since.IsZero() {
		f.Since = q.Since.Unix()
	}

	var hits []Hit
	seen := map[string]bool{}
	perSess := map[string]int{}
	for i, match := range []string{Match(terms, " "), Match(terms, " OR ")} {
		if i == 1 && (len(terms) == 1 || len(hits) >= q.Limit) {
			break
		}
		cands, err := st.Candidates(ctx, match, f, perSession, candidates)
		if err != nil {
			return nil, err
		}
		for _, h := range rank(cands, q) {
			if len(hits) == q.Limit {
				break
			}
			if seen[h.ID] || perSess[h.SessionID] == perSession {
				continue
			}
			seen[h.ID] = true
			perSess[h.SessionID]++
			hits = append(hits, h)
		}
	}
	return hits, nil
}

func rank(cands []store.Candidate, q Query) []Hit {
	hits := make([]Hit, 0, len(cands))
	lowestNote := math.Inf(1)
	for _, c := range cands {
		t := time.Unix(c.TS, 0)
		score := -c.BM25
		// Notes don't decay with age: an outdated one is superseded instead.
		switch {
		case c.Source != store.NoteSource:
			score *= decay(q.Now.Sub(t))
		case c.ReplacedBy == "":
			score *= noteBoost
		default:
			score *= stalePenalty
		}
		if sameProject(c.Project, q.CWD) {
			score *= projectBoost
		}
		if c.Source == store.NoteSource && c.ReplacedBy == "" {
			lowestNote = min(lowestNote, score)
		}
		hits = append(hits, Hit{
			ID: c.ID, SessionID: c.SessionID, Source: c.Source, Project: c.Project,
			Title: c.Title, Time: t, Snippet: c.Snippet, Score: score, ReplacedBy: c.ReplacedBy,
		})
	}
	for i := range hits {
		if hits[i].ReplacedBy != "" {
			hits[i].Score = min(hits[i].Score, lowestNote*0.99)
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Score > hits[j].Score })
	return hits
}

func decay(age time.Duration) float64 {
	days := max(age.Hours()/24, 0)
	return max(minDecay, math.Pow(0.5, days/halfLifeDays))
}

func sameProject(project, cwd string) bool {
	if project == "" || cwd == "" {
		return false
	}
	return cwd == project || strings.HasPrefix(cwd, strings.TrimSuffix(project, "/")+"/")
}

// Terms splits a query into words, dropping FTS5 syntax so user input can never break the MATCH.
func Terms(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

// Match quotes every term and makes the last one a prefix, so a half-typed word still matches.
func Match(terms []string, sep string) string {
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = `"` + t + `"`
	}
	parts[len(parts)-1] += "*"
	return strings.Join(parts, sep)
}
