package runner

import (
	"regexp"
	"strings"
)

var secretRedactors = []struct {
	re   *regexp.Regexp
	repl string
}{
	// HTTP Authorization headers (Bearer / Basic / token)
	{
		re:   regexp.MustCompile(`(?i)(authorization\s*[:=]\s*(?:bearer|basic|token)\s+)[^\s'",;]+`),
		repl: `${1}[REDACTED]`,
	},
	// URL embedded credentials: https://user:secret@host -> https://user:[REDACTED]@host
	{
		re:   regexp.MustCompile(`(https?://[^/\s:@]+:)[^/\s@]+(@)`),
		repl: `${1}[REDACTED]${2}`,
	},
	// npm _authToken=...
	{
		re:   regexp.MustCompile(`(_authToken\s*=\s*)[^\s'"]+`),
		repl: `${1}[REDACTED]`,
	},
	// GitHub personal/OAuth/fine-grained tokens
	{
		re:   regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{20,}\b`),
		repl: `[REDACTED_GH_TOKEN]`,
	},
	{
		re:   regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
		repl: `[REDACTED_GH_TOKEN]`,
	},
	// npm granular/classic tokens
	{
		re:   regexp.MustCompile(`\bnpm_[A-Za-z0-9]{20,}\b`),
		repl: `[REDACTED_NPM_TOKEN]`,
	},
	// Anthropic / OpenAI API keys
	{
		re:   regexp.MustCompile(`\bsk-(?:ant-)?[A-Za-z0-9_-]{20,}\b`),
		repl: `[REDACTED_API_KEY]`,
	},
	// AWS access key IDs
	{
		re:   regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		repl: `[REDACTED_AWS_KEY]`,
	},
}

// RedactSecrets scrubs common API keys, OAuth tokens, and URL credentials from log lines
// before persisting to ~/Library/Logs/macup/ or showing in the TUI log viewer.
func RedactSecrets(line string) string {
	if line == "" {
		return line
	}
	// Fast skip when no common token prefixes or auth markers are present.
	low := strings.ToLower(line)
	if !strings.Contains(low, "auth") &&
		!strings.Contains(line, "://") &&
		!strings.Contains(line, "gh") &&
		!strings.Contains(line, "npm_") &&
		!strings.Contains(line, "sk-") &&
		!strings.Contains(line, "AKIA") {
		return line
	}
	out := line
	for _, r := range secretRedactors {
		out = r.re.ReplaceAllString(out, r.repl)
	}
	return out
}
