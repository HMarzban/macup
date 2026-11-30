package runner

import (
	"regexp"
)

var secretRedactors = []struct {
	re   *regexp.Regexp
	repl string
}{
	// HTTP Authorization headers (Bearer / Basic / token, optional quotes)
	{
		re:   regexp.MustCompile(`(?i)(authorization\s*[:=]\s*["']?(?:bearer|basic|token)\s+)[^\s'",;]+`),
		repl: `${1}[REDACTED]`,
	},
	// Standalone Bearer / Basic credentials
	{
		re:   regexp.MustCompile(`(?i)\b((?:bearer|basic)\s+)[A-Za-z0-9._~+/=-]{16,}`),
		repl: `${1}[REDACTED]`,
	},
	// URL embedded credentials: scheme://user:secret@host or scheme://token@host
	{
		re:   regexp.MustCompile(`((?:https?|git|ssh|socks5h?)://[^/\s:@]+:)[^/\s@]+(@)`),
		repl: `${1}[REDACTED]${2}`,
	},
	{
		re:   regexp.MustCompile(`((?:https?|git|socks5h?)://)[A-Za-z0-9._~-]{20,}(@)`),
		repl: `${1}[REDACTED]${2}`,
	},
	// URL query string secrets (?token=..., &api_key=..., &X-Amz-Signature=..., etc.)
	{
		re:   regexp.MustCompile(`(?i)([?&](?:token|access_token|api_key|apikey|private_token|secret|sig|x-amz-signature|x-amz-security-token)=)[^&\s'"]+`),
		repl: `${1}[REDACTED]`,
	},
	// Toolchain & CI secret env vars
	{
		re:   regexp.MustCompile(`(?i)\b((?:HOMEBREW_GITHUB_API_TOKEN|GITHUB_TOKEN|GH_TOKEN|NPM_TOKEN|CARGO_REGISTRY_TOKEN|AWS_SECRET_ACCESS_KEY|AWS_SESSION_TOKEN|PYPI_API_TOKEN|PRIVATE_TOKEN|MACUP_PUSHOVER_TOKEN|MACUP_PUSHOVER_USER|_authToken)\s*=\s*["']?)[^\s'"]+`),
		repl: `${1}[REDACTED]`,
	},
	// Slack & Discord webhook URLs containing embedded secret tokens
	{
		re:   regexp.MustCompile(`(https?://hooks\.slack\.com/services/)[^\s'"<>]+`),
		repl: `${1}[REDACTED_SLACK_WEBHOOK]`,
	},
	{
		re:   regexp.MustCompile(`(https?://(?:discord\.com|discordapp\.com)/api/webhooks/[^/\s'"<>]+/)[^\s'"<>]+`),
		repl: `${1}[REDACTED_DISCORD_WEBHOOK]`,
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
	// GitLab, PyPI, Supabase, Slack tokens
	{
		re:   regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`),
		repl: `[REDACTED_GL_TOKEN]`,
	},
	{
		re:   regexp.MustCompile(`\bpypi-[A-Za-z0-9_-]{20,}\b`),
		repl: `[REDACTED_PYPI_TOKEN]`,
	},
	{
		re:   regexp.MustCompile(`\bsbp_[A-Za-z0-9]{20,}\b`),
		repl: `[REDACTED_SUPABASE_TOKEN]`,
	},
	{
		re:   regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
		repl: `[REDACTED_SLACK_TOKEN]`,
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
	// AWS access key IDs (long-term AKIA & STS ASIA)
	{
		re:   regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		repl: `[REDACTED_AWS_KEY]`,
	},
}

// RedactSecrets scrubs common API keys, OAuth tokens, env secrets, and URL credentials
// from log lines, error summaries, and webhook payloads before persistence or display.
func RedactSecrets(line string) string {
	if line == "" {
		return line
	}
	out := line
	for _, r := range secretRedactors {
		out = r.re.ReplaceAllString(out, r.repl)
	}
	return out
}
