package redact

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/zricethezav/gitleaks/v8/detect"
)

const Version = "2"

type rule struct {
	name string
	re   *regexp.Regexp
}

var builtin = []rule{
	{"bearer", regexp.MustCompile(`(?i)\bauthorization:\s*bearer\s+([^\s"'\x60$<]+)`)},
	{"env", regexp.MustCompile(`(?m)^\s*(?:export\s+)?[A-Z0-9_]*(?:SECRET|TOKEN|PASSWORD|PASSWD|API_KEY|APIKEY)[A-Z0-9_]*\s*[=:]\s*["']?([^\s"'#$<]+)`)},
	{"anthropic", regexp.MustCompile(`\b(sk-ant-[a-z]+\d*-[A-Za-z0-9_-]{20,})`)},
	{"dsn", regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]+:([^\s@/$<]+)@`)},
}

// generic-api-key is entropy based and hides hashes and addresses that should stay searchable.
var skipGitleaks = map[string]bool{"generic-api-key": true}

type Redactor struct {
	gitleaks *detect.Detector
	rules    []rule
}

func New(patterns []string) (*Redactor, error) {
	d, err := detect.NewDetectorDefaultConfig()
	if err != nil {
		return nil, err
	}
	rules := append([]rule{}, builtin...)
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("redact pattern %q: %w", p, err)
		}
		rules = append(rules, rule{"custom", re})
	}
	return &Redactor{gitleaks: d, rules: rules}, nil
}

type span struct {
	start, end int
	rule       string
}

func (r *Redactor) Redact(text string) string {
	var spans []span
	for _, f := range r.gitleaks.DetectString(text) {
		if skipGitleaks[f.RuleID] || f.Secret == "" {
			continue
		}
		in := strings.Index(f.Match, f.Secret)
		if in < 0 {
			continue
		}
		for off := 0; ; {
			i := strings.Index(text[off:], f.Match)
			if i < 0 {
				break
			}
			s := off + i + in
			spans = append(spans, span{s, s + len(f.Secret), f.RuleID})
			off += i + len(f.Match)
		}
	}
	for _, ru := range r.rules {
		for _, m := range ru.re.FindAllStringSubmatchIndex(text, -1) {
			if len(m) >= 4 && m[2] >= 0 {
				spans = append(spans, span{m[2], m[3], ru.name})
			} else {
				spans = append(spans, span{m[0], m[1], ru.name})
			}
		}
	}
	if len(spans) == 0 {
		return text
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end > spans[j].end
	})
	var b strings.Builder
	pos := 0
	for _, s := range spans {
		if s.start < pos {
			continue
		}
		b.WriteString(text[pos:s.start])
		b.WriteString("[REDACTED:" + s.rule + "]")
		pos = s.end
	}
	b.WriteString(text[pos:])
	return b.String()
}

// Split so secret scanners don't flag this file.
var selfTest = [][2]string{
	{"gh" + "p_aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3zA5", "git remote set-url origin https://x:%s@github.com/acme/shop.git"},
	{"sk-" + "ant-api03-Xk2mN4pQ6rS8tU0vW2xY4zA6bC8dE0fG2hJ4kL6mN8pQ0rS2tU4vW6xY8zA0bC2dE4fG6hJ8kL0mN2pQ4rS6tU8vW0xY2zA-Bc4dEfAA", "ANTHROPIC_API_KEY=%s"},
	{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyLTQyIn0.Qm9ndXNTaWduYXR1cmVGb3JUZXN0cw", "Authorization: Bearer %s"},
	{"hunter2-but-longer", `DB_PASSWORD="%s"`},
	{"s3cr3tP4ss", "postgres://app:%s@db.internal:5432/shop"},
}

// SelfTest masks known fake secrets and returns how many it checked.
func (r *Redactor) SelfTest() (int, error) {
	for _, c := range selfTest {
		if strings.Contains(r.Redact(fmt.Sprintf(c[1], c[0])), c[0]) {
			return 0, fmt.Errorf("secret not masked in %q", fmt.Sprintf(c[1], "…"))
		}
	}
	return len(selfTest), nil
}
