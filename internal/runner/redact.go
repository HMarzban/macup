package runner

import (
	"regexp"
)

var secretRedactors = []struct {
	re   *regexp.Regexp
	repl string
}{
	// 1. HTTP Authorization headers (Bearer / Basic / token, optional quotes)
	{
		re:   regexp.MustCompile(`(?i)(authorization\s*[:=]\s*["']?(?:bearer|basic|token)\s+)[^\s'",;]+`),
		repl: `${1}[REDACTED]`,
	},
	// 2. Standalone Bearer / Basic credentials
	{
		re:   regexp.MustCompile(`(?i)\b((?:bearer|basic)\s+)[A-Za-z0-9._~+/=-]{16,}`),
		repl: `${1}[REDACTED]`,
	},
	// 3. URL embedded credentials: scheme://user:secret@host or scheme://:secret@host
	{
		re:   regexp.MustCompile(`((?:https?|ftp|git|ssh|oci|socks5h?)://[^/\s:@]*:)[^/\s@]+(@)`),
		repl: `${1}[REDACTED]${2}`,
	},
	// 4. URL embedded single token: scheme://token@host
	{
		re:   regexp.MustCompile(`((?:https?|ftp|git|oci|socks5h?)://)[A-Za-z0-9._~-]{20,}(@)`),
		repl: `${1}[REDACTED]${2}`,
	},
	// 5. URL query string secrets (?token=..., &api_key=..., &X-Amz-Signature=..., etc.)
	{
		re:   regexp.MustCompile(`(?i)([?&](?:token|access_token|api_key|apikey|private_token|secret|sig|x-amz-signature|x-amz-security-token)=)[^&\s'"]+`),
		repl: `${1}[REDACTED]`,
	},
	// 6. Slack webhook URLs containing embedded secret tokens
	{
		re:   regexp.MustCompile(`(https?://hooks\.slack\.com/services/)[^\s'"<>]+`),
		repl: `${1}[REDACTED_SLACK_WEBHOOK]`,
	},
	// 7. Discord webhook URLs containing embedded secret tokens
	{
		re:   regexp.MustCompile(`(https?://(?:discord\.com|discordapp\.com)/api/webhooks/[^/\s'"<>]+/)[^\s'"<>]+`),
		repl: `${1}[REDACTED_DISCORD_WEBHOOK]`,
	},
	// 8. Composer JSON auth env var (may contain inner quotes, braces, and spaces)
	{
		re:   regexp.MustCompile(`(?i)\b(COMPOSER_AUTH\s*=\s*)(?:'[^']*'|"[^"\\]*(?:\\.[^"\\]*)*"|\{[^\r\n]*\})`),
		repl: `${1}[REDACTED]`,
	},
	// 9. Anthropic / OpenAI API keys (run before generic env-var redactor to preserve specific tag)
	{
		re:   regexp.MustCompile(`\bsk-(?:ant-)?[A-Za-z0-9_-]{20,}\b`),
		repl: `[REDACTED_API_KEY]`,
	},
	// 10. JSON string values under secret-looking keys
	{
		re:   regexp.MustCompile(`(?i)("[A-Z0-9_.-]*(?:token|secret|password|passwd|api[_-]?key|auth[_-]?key|access[_-]?key|_auth)s?"\s*:\s*")(?:[^\["\\\r\n]|\\.)(?:[^"\\\r\n]|\\.)*(")`),
		repl: `${1}[REDACTED]${2}`,
	},
	// 11. Generic sensitive env vars, toolchain auth keys, secret HTTP headers and
	// secret command-line flags; a quoted value is taken whole.
	{
		re:   regexp.MustCompile(`(?i)((?:\b(?:[A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|API_KEY|AUTH_KEY|ACCESS_KEY|SAS_TOKEN|CLIENT_SECRET|PRIVATE_TOKEN)(?:S|_[A-Z0-9_]+)*|MACUP_PUSHOVER_USER|COMPOSER_AUTH|_auth(?:Token)?|access-tokens|x-api-key|x-auth-token|private-token)\s*[:=]\s*|--(?:[a-z0-9]+-)*(?:token|password|secret|api-key|access-key)\s+))(?:(")(?:[^\["\\\r\n]|\\.)(?:[^"\\\r\n]|\\.)*(")|(')[^\['\r\n][^'\r\n]*(')|(["']?)[^\[\s'",;][^\s'",;]*)`),
		repl: `${1}${2}${4}${6}[REDACTED]${3}${5}`,
	},
	// 12. GitHub personal / OAuth / fine-grained tokens
	{
		re:   regexp.MustCompile(`\b(?:(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
		repl: `[REDACTED_GH_TOKEN]`,
	},
	// 13. AWS access key IDs (long-term AKIA & STS ASIA)
	{
		re:   regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		repl: `[REDACTED_AWS_KEY]`,
	},
	// 14. Azure Storage account keys and Shared Access Signatures
	{
		re:   regexp.MustCompile(`(?i)\b(?:(AccountKey=)[A-Za-z0-9+/=]{16,}|(SharedAccessSignature=)[^\s;"']+)`),
		repl: `${1}${2}[REDACTED]`,
	},
	// 15. Provider tokens: Google OAuth (ya29.), GitLab, PyPI, Supabase, Slack, npm, Hugging Face, RubyGems
	{
		re:   regexp.MustCompile(`\b(?:ya29\.[A-Za-z0-9._-]{20,}|(?:glpat-[A-Za-z0-9_-]{20,}|pypi-[A-Za-z0-9_-]{20,}|sbp_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|npm_[A-Za-z0-9]{20,}|hf_[A-Za-z0-9]{20,}|rubygems_[a-fA-F0-9]{48})\b)`),
		repl: `[REDACTED_TOKEN]`,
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
