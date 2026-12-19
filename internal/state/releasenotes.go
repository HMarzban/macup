package state

import (
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// ReleaseNoteSource identifies where on-demand release notes were resolved from.
type ReleaseNoteSource string

const (
	NotesSourceSparkleInline ReleaseNoteSource = "sparkle-inline"
	NotesSourceSparkleLink   ReleaseNoteSource = "sparkle-link"
	NotesSourceGitHubAtom    ReleaseNoteSource = "github-atom"
	NotesSourceFallbackLink  ReleaseNoteSource = "fallback-link"
)

// ReleaseNoteStatus classifies the outcome of an on-demand release notes fetch.
type ReleaseNoteStatus string

const (
	NotesStatusOK       ReleaseNoteStatus = "ok"
	NotesStatusFallback ReleaseNoteStatus = "fallback"
	NotesStatusOffline  ReleaseNoteStatus = "offline"
	NotesStatusError    ReleaseNoteStatus = "error"
)

// ReleaseNoteRequest carries pure metadata from the UI to the on-demand release notes fetcher.
type ReleaseNoteRequest struct {
	Kind            string   `json:"kind"` // "formula" | "cask" | "app"
	Name            string   `json:"name"`
	DisplayName     string   `json:"display_name,omitempty"`
	Group           string   `json:"group,omitempty"`
	OldVersion      string   `json:"old_version,omitempty"`
	NewVersion      string   `json:"new_version,omitempty"`
	FeedURL         string   `json:"feed_url,omitempty"`
	DownloadURL     string   `json:"download_url,omitempty"`
	ReleaseNotesURL string   `json:"release_notes_url,omitempty"`
	AppPath         string   `json:"app_path,omitempty"`
	HomebrewCask    string   `json:"homebrew_cask,omitempty"`
	HomepageURL     string   `json:"homepage_url,omitempty"`
	SourceTab       string   `json:"source_tab,omitempty"` // "changes" | "attention" | "apps"
	SecurityCVEs    []string `json:"security_cves,omitempty"`
	SecurityKEV     bool     `json:"security_kev,omitempty"`
}

// ReleaseEntry represents a single sanitized release note entry (newest-first).
type ReleaseEntry struct {
	Tag         string    `json:"tag"`
	Title       string    `json:"title"`
	PublishedAt time.Time `json:"published_at,omitempty"`
	URL         string    `json:"url,omitempty"`
	Body        string    `json:"body"`
	Prerelease  bool      `json:"prerelease,omitempty"`
}

// ReleaseNoteResult is returned by on-demand FetchReleaseNotes callbacks.
type ReleaseNoteResult struct {
	Status         ReleaseNoteStatus `json:"status"`
	Source         ReleaseNoteSource `json:"source"`
	SourceLabel    string            `json:"source_label,omitempty"`
	Repo           string            `json:"repo,omitempty"`
	Entries        []ReleaseEntry    `json:"entries,omitempty"`
	TotalMatched   int               `json:"total_matched,omitempty"`
	Truncated      bool              `json:"truncated,omitempty"`
	HomepageURL    string            `json:"homepage_url,omitempty"`
	ChangelogURL   string            `json:"changelog_url,omitempty"`
	FromCache      bool              `json:"from_cache,omitempty"`
	StaleOffline   bool              `json:"stale_offline,omitempty"`
	FallbackReason string            `json:"fallback_reason,omitempty"`
	Err            string            `json:"err,omitempty"`
}

// IsUnsafeBidiOrLineSep reports whether r is a Unicode line/paragraph separator,
// BOM, or bidirectional override/isolate rune that can spoof terminal or log output.
func IsUnsafeBidiOrLineSep(r rune) bool {
	return isUnsafeBidiOrLineSep(r)
}

func isUnsafeBidiOrLineSep(r rune) bool {
	switch {
	case r == 0x2028 || r == 0x2029 || r == 0xfeff:
		return true
	case r == 0x061c || r == 0x200e || r == 0x200f:
		return true
	case r >= 0x202a && r <= 0x202e:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	default:
		return false
	}
}

var asciiPlainReplacer = strings.NewReplacer(
	"\u2018", "'", "\u2019", "'",
	"\u201C", `"`, "\u201D", `"`,
	"—", "-", "–", "-",
	"→", "->", "←", "<-",
	"·", "|", "…", "...",
	"•", "*", "↑", "^", "↓", "v",
)

// ToASCIIPlain sanitizes s into a pure 7-bit printable ASCII single-line string,
// transliterating common typographic glyphs instead of silently dropping them.
func ToASCIIPlain(s string) string {
	s = SanitizeSingleLine(s)
	if s == "" {
		return ""
	}
	s = asciiPlainReplacer.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

// SanitizeMultilineText strips ANSI/CSI/OSC/DCS/APC escapes, invalid UTF-8, C0 (except \n),
// DEL, C1 (0x80..0x9F), Unicode line separators (U+2028/U+2029), BOM, and Bidi overrides,
// expanding tabs to 2 spaces so fixed-width terminal layouts cannot be broken or spoofed.
func SanitizeMultilineText(s string) string {
	if s == "" {
		return ""
	}
	s = ansi.Strip(s)
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\t", "  ")
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || isUnsafeBidiOrLineSep(r) {
			return -1
		}
		return r
	}, s)
}

// SanitizeSingleLine strips terminal controls, newlines, U+2028/U+2029, and Bidi overrides
// into a safe single-line string suitable for logs, shell greetings, and AppleScript notifications.
func SanitizeSingleLine(s string) string {
	if s == "" {
		return ""
	}
	s = ansi.Strip(s)
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r == '\t' || r == '\r' || r == '\n' || r == 0x2028 || r == 0x2029 {
			return ' '
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || isUnsafeBidiOrLineSep(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}
