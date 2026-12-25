package state

import (
	"regexp"
	"strings"
	"time"
)

var reBrewToken = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._+/-]*$`)

// IsValidBrewToken rejects leading-dash flags, traversal segments, and whitespace in Homebrew tokens.
func IsValidBrewToken(tok string) bool {
	tok = strings.TrimSpace(tok)
	return reBrewToken.MatchString(tok) && !strings.Contains(tok, "..")
}

// NormalizeISODate converts RFC3339 / ISO-8601 timestamps (e.g. "2026-12-21T00:00:00Z")
// to date-only "YYYY-MM-DD" strings while preserving valid "YYYY-MM-DD" values.
func NormalizeISODate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.Format("2006-01-02")
	}
	if _, err := time.Parse("2006-01-02", s); err == nil {
		return s
	}
	if len(s) > 10 && (s[10] == 'T' || s[10] == ' ') {
		if _, err := time.Parse("2006-01-02", s[:10]); err == nil {
			return s[:10]
		}
	}
	return s
}
