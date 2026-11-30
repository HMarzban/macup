package providers

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// BrewErrorTriage classifies common Homebrew download/install errors into human-readable
// diagnoses and concrete fixes (SHA256 mismatch, Cloudflare 403, GitHub 403, ghcr.io timeout).
type BrewErrorTriage struct {
	Tag     string // "" | "sha256!" | "http 403" | "github-403" | "ghcr-timeout"
	Summary string
	FixHint string
}

// ClassifyBrewError inspects captured brew output and returns a structured diagnosis.
func ClassifyBrewError(pkgName, kind, output string, exitCode int) BrewErrorTriage {
	low := strings.ToLower(output)
	upgradeCmd := "brew upgrade " + pkgName
	if strings.EqualFold(kind, "cask") {
		upgradeCmd = "brew upgrade --cask " + pkgName
	} else if strings.EqualFold(kind, "formula") {
		upgradeCmd = "brew upgrade --formula " + pkgName
	}
	isCloudflareChallenge := strings.Contains(low, "cf-mitigated") ||
		strings.Contains(low, "cf-ray") ||
		strings.Contains(low, "just a moment...") ||
		strings.Contains(low, "attention required! | cloudflare") ||
		(strings.Contains(low, "cloudflare") && (strings.Contains(low, "403") || strings.Contains(low, "challenge") || strings.Contains(low, "captcha")))
	switch {
	case strings.Contains(low, "sha256 mismatch") ||
		(strings.Contains(low, "checksum") && strings.Contains(low, "does not match")) ||
		strings.Contains(low, "does not match expected sha256"):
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

	case strings.Contains(low, "the requested url returned error: 403") ||
		strings.Contains(low, "http/2 403") ||
		strings.Contains(low, "http/1.1 403") ||
		strings.Contains(low, "403 forbidden") ||
		isCloudflareChallenge:
		return BrewErrorTriage{
			Tag:     "http 403",
			Summary: fmt.Sprintf("HTTP 403 blocked by vendor CDN/Cloudflare downloading %s — download via browser or toggle VPN", pkgName),
			FixHint: upgradeCmd,
		}

	case strings.Contains(low, "ghcr.io") &&
		(strings.Contains(low, "timed out") ||
			strings.Contains(low, "timeout") ||
			strings.Contains(low, "connection reset") ||
			strings.Contains(low, "could not resolve") ||
			strings.Contains(low, "ssl") ||
			strings.Contains(low, "operation too slow")):
		return BrewErrorTriage{
			Tag:     "ghcr-timeout",
			Summary: fmt.Sprintf("ghcr.io bottle download stalled for %s — check VPN/corporate proxy or HOMEBREW_BOTTLE_DOMAIN", pkgName),
			FixHint: "brew fetch --retry " + pkgName,
		}

	default:
		return BrewErrorTriage{
			Summary: fmt.Sprintf("%s upgrade failed: %s", pkgName, firstErrorLine(output, exitCode)),
		}
	}
}

// ClassifyGitHubAuthError detects stale GitHub tokens or 403 rate limits in gh/bun/brew output.
func ClassifyGitHubAuthError(output string) (matched bool, summary, fix string) {
	low := strings.ToLower(output)
	if !isGitHubAuth403(low) {
		return false, "", ""
	}
	if strings.Contains(low, "homebrew_github_api_token") || strings.Contains(low, "bad credentials") {
		return true, "GitHub API 403 / Bad credentials (stale token)", "unset HOMEBREW_GITHUB_API_TOKEN && gh auth refresh"
	}
	return true, "GitHub API 403 rate limit exceeded", "gh auth login || gh auth refresh"
}

func isGitHubAuth403(low string) bool {
	if strings.Contains(low, "bad credentials") && (strings.Contains(low, "github") || strings.Contains(low, "401") || strings.Contains(low, "403")) {
		return true
	}
	if strings.Contains(low, "api rate limit exceeded") && strings.Contains(low, "github") {
		return true
	}
	if strings.Contains(low, "homebrew_github_api_token") && (strings.Contains(low, "401") || strings.Contains(low, "403")) {
		return true
	}
	return false
}

// IsMDMOrRootOwnedApp reports whether an .app bundle on disk is owned by root (uid 0)
// without user ownership or group-write permission (typical of corporate MDM-managed apps
// like CrowdStrike Falcon, Jamf, Kandji, Okta Verify, Zscaler, or root-locked enterprise pkgs).
func IsMDMOrRootOwnedApp(appPath string) bool {
	if strings.TrimSpace(appPath) == "" {
		return false
	}
	info, err := os.Lstat(appPath)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	myUID := os.Getuid()
	if myUID == 0 {
		return false
	}
	if st.Uid != 0 {
		return false
	}
	// Root-owned app that is not group-writable (e.g. root:wheel 0755 or root:admin 0755).
	return info.Mode().Perm()&0o020 == 0 || st.Gid == 0
}
