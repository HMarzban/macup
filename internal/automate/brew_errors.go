package automate

import (
	"fmt"
	"os"
	"strings"
	"syscall"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// BrewErrorTriage classifies common Homebrew download/install errors into human-readable
// diagnoses and concrete fixes (SHA256 mismatch, Cloudflare 403, GitHub 403, ghcr.io timeout,
// disabled, App Management TCC block, or transient network drops).
type BrewErrorTriage struct {
	Tag     string // "" | "sha256!" | "http 403" | "github-403" | "ghcr-timeout" | "disabled" | "app-mgmt" | "net"
	Summary string
	FixHint string
}

// IsPreInstallBrewTag recognizes common download and eligibility errors.
// The tag alone cannot establish whether the app changed.
func IsPreInstallBrewTag(tag string) bool {
	switch tag {
	case "disabled", "http 403", "github-403", "sha256!", "ghcr-timeout", "net":
		return true
	default:
		return false
	}
}

func containsAnySub(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// FirstErrorLine extracts the first clean, secret-redacted error line from command output.
func FirstErrorLine(out string, exitCode int) string {
	for _, l := range strings.Split(out, "\n") {
		low := strings.ToLower(l)
		if strings.Contains(low, "error:") || strings.Contains(low, "failed") || strings.Contains(low, "fatal:") {
			clean := runner.CleanActivityLine(runner.RedactSecrets(l))
			if i := strings.Index(strings.ToLower(clean), "error:"); i >= 0 {
				clean = strings.TrimSpace(clean[i+6:])
			}
			clean = runner.RedactSecrets(clean)
			if clean != "" {
				if runes := []rune(clean); len(runes) > 120 {
					clean = string(runes[:120])
				}
				return clean
			}
		}
	}
	return fmt.Sprintf("exit %d, see log", exitCode)
}

// ClassifyBrewError inspects captured brew output and returns a structured diagnosis.
func ClassifyBrewError(pkgName, kind, output string, exitCode int) BrewErrorTriage {
	low := strings.ToLower(output)
	upgradeCmd := "brew upgrade " + pkgName
	switch strings.ToLower(kind) {
	case "cask":
		upgradeCmd = "brew upgrade --cask " + pkgName
	case "formula":
		upgradeCmd = "brew upgrade --formula " + pkgName
	}
	isCloudflareChallenge := containsAnySub(low, "cf-mitigated", "cf-ray", "just a moment...", "attention required! | cloudflare") ||
		(strings.Contains(low, "cloudflare") && containsAnySub(low, "403", "challenge", "captcha"))
	switch {
	case IsBrewDisabledError(output):
		return BrewErrorTriage{
			Tag:     "disabled",
			Summary: ExtractBrewDisabledSummary(pkgName, output),
			FixHint: "",
		}

	case containsAnySub(low, "sha256 mismatch", "does not match expected sha256") ||
		(strings.Contains(low, "checksum") && strings.Contains(low, "does not match")):
		return BrewErrorTriage{
			Tag:     "sha256!",
			Summary: fmt.Sprintf("SHA256 checksum mismatch for %s — upstream may have re-uploaded silently or a proxy altered the download; refused to install", pkgName),
			FixHint: "brew update && " + upgradeCmd,
		}

	case isGitHubAuth403(low):
		return BrewErrorTriage{
			Tag:     "github-403",
			Summary: fmt.Sprintf("GitHub API 403 / bad credentials while upgrading %s — check stale HOMEBREW_GITHUB_API_TOKEN or gh auth", pkgName),
			FixHint: "unset HOMEBREW_GITHUB_API_TOKEN && gh auth refresh",
		}

	case isCloudflareChallenge || containsAnySub(low, "the requested url returned error: 403", "http/2 403", "http/1.1 403", "403 forbidden"):
		return BrewErrorTriage{
			Tag:     "http 403",
			Summary: fmt.Sprintf("HTTP 403 blocked by vendor CDN/Cloudflare downloading %s — download via browser or toggle VPN", pkgName),
			FixHint: upgradeCmd,
		}

	case strings.Contains(low, "ghcr.io") && containsAnySub(low, "timed out", "timeout", "connection reset", "could not resolve", "ssl", "operation too slow"):
		return BrewErrorTriage{
			Tag:     "ghcr-timeout",
			Summary: fmt.Sprintf("ghcr.io bottle download stalled for %s — check VPN/corporate proxy or HOMEBREW_BOTTLE_DOMAIN", pkgName),
			FixHint: "brew fetch --retry " + pkgName,
		}

	case (strings.Contains(low, "operation not permitted") || strings.Contains(low, "app management")) &&
		containsAnySub(low, "/applications/", ".app", "app management"):
		return BrewErrorTriage{
			Tag:     "app-mgmt",
			Summary: fmt.Sprintf("macOS blocked updating %s — grant App Management permission in System Settings -> Privacy & Security -> App Management", pkgName),
			FixHint: "System Settings -> Privacy & Security -> App Management (enable for your terminal), then: " + upgradeCmd,
		}

	case state.IsNetworkError(output, false):
		return BrewErrorTriage{
			Tag:     "net",
			Summary: fmt.Sprintf("network interrupted downloading %s — retries exhausted; check connection and retry", pkgName),
			FixHint: upgradeCmd,
		}

	default:
		return BrewErrorTriage{
			Summary: fmt.Sprintf("%s upgrade failed: %s", pkgName, FirstErrorLine(output, exitCode)),
		}
	}
}

// IsBrewDisabledError reports whether Homebrew output indicates a disabled cask or formula.
func IsBrewDisabledError(output string) bool {
	return strings.Contains(strings.ToLower(output), "has been disabled")
}

// ExtractBrewDisabledSummary returns a concise, redacted single-line summary for a
// Homebrew disabled-package error (including the disable date when present).
func ExtractBrewDisabledSummary(pkgName, output string) string {
	pkg := runner.CleanActivityLine(pkgName)
	scrubbed := runner.RedactSecrets(output)
	date := extractBrewDisabledDate(scrubbed)
	isCask := strings.Contains(strings.ToLower(scrubbed), "cask ")

	var b strings.Builder
	if pkg != "" {
		b.WriteString(pkg)
		b.WriteString(" has been disabled by Homebrew")
	} else {
		b.WriteString("disabled by Homebrew")
	}
	if date != "" {
		b.WriteString(" (")
		b.WriteString(date)
		b.WriteString(")")
	}
	if isCask {
		b.WriteString(" — update in-app instead")
	}
	return runner.CleanActivityLine(b.String())
}

func extractBrewDisabledDate(output string) string {
	low := strings.ToLower(output)
	const marker = "disabled on "
	for {
		idx := strings.Index(low, marker)
		if idx < 0 {
			return ""
		}
		rest := strings.TrimSpace(low[idx+len(marker):])
		if len(rest) >= 10 && isISODate(rest[:10]) {
			return rest[:10]
		}
		low = low[idx+len(marker):]
	}
}

func isISODate(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for i, b := range []byte(s) {
		if i == 4 || i == 7 {
			continue
		}
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}

// ClassifyGitHubAuthError detects stale GitHub tokens or 403 rate limits in gh/bun/brew output.
func ClassifyGitHubAuthError(output string) (matched bool, summary, fix string) {
	low := strings.ToLower(output)
	if !isGitHubAuth403(low) {
		return false, "", ""
	}
	if containsAnySub(low, "homebrew_github_api_token", "bad credentials") {
		return true, "GitHub API 403 / Bad credentials (stale token)", "unset HOMEBREW_GITHUB_API_TOKEN && gh auth refresh"
	}
	return true, "GitHub API 403 rate limit exceeded", "gh auth login || gh auth refresh"
}

func isGitHubAuth403(low string) bool {
	return (strings.Contains(low, "bad credentials") && containsAnySub(low, "github", "401", "403")) ||
		(strings.Contains(low, "api rate limit exceeded") && strings.Contains(low, "github")) ||
		(strings.Contains(low, "homebrew_github_api_token") && containsAnySub(low, "401", "403"))
}

// IsMDMOrRootOwnedApp reports whether an .app bundle on disk is owned by root (uid 0)
// without user ownership or group-write permission (typical of corporate MDM-managed apps).
func IsMDMOrRootOwnedApp(appPath string) bool {
	if strings.TrimSpace(appPath) == "" || os.Getuid() == 0 {
		return false
	}
	info, err := os.Lstat(appPath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 {
		return false
	}
	return info.Mode().Perm()&0o020 == 0 || st.Gid == 0
}
