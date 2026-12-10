package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestCWE150SanitizationAcrossColorASCIIMarkdownAndOSCLink(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "iTerm.app")

	// 1. OSCLink rejects spaces, C0/C1, Bidi, LineSep, and invalid UTF-8.
	badURLs := []string{
		"https://example.com/a b",
		"https://example.com/\x1b]8;;evil",
		"https://example.com/\u202eevil",
		"https://example.com/\u2028line",
		"https://example.com/\xc2\x9b31m",
		"https://example.com/\xff\xfe",
		"javascript:alert(1)",
	}
	for _, u := range badURLs {
		got := OSCLink(u, "label\x1b[31m\u202e", ModeColor)
		if strings.Contains(got, "\x1b]8;") {
			t.Errorf("OSCLink allowed unsafe URL %q: %q", u, got)
		}
		if strings.Contains(got, "\x1b") || strings.Contains(got, "\u202e") {
			t.Errorf("OSCLink leaked control/bidi in label: %q", got)
		}
	}
	if ok := OSCLink("https://support.apple.com/en-us/123456", "Apple", ModeColor); !strings.Contains(ok, "\x1b]8;;https://support.apple.com/en-us/123456\x1b\\") {
		t.Errorf("OSCLink rejected valid HTTPS URL: %q", ok)
	}

	// 2. RenderReport strips adversarial Bidi/OSC/C1 in Sparkle, macOS, and Deferred fields across Color/ASCII/MD.
	evil := "Evil\x1b[31mRed\x1b[0m\u202eSpoof\u2028Break"
	rec := &state.RunRecord{
		Version: "v6.3.0",
		Start:   time.Now().Add(-3 * time.Second),
		End:     time.Now(),
		Result:  "warnings",
		Steps: []state.StepRecord{
			{
				ID:        "apps-audit",
				ShortName: "Apps " + evil,
				Status:    state.StatusWarn,
				SparkleUpdates: []state.SparkleUpdate{
					{AppName: evil, Current: "1.0", Latest: "2.0", HomebrewCask: "cask" + evil},
				},
			},
			{
				ID:        "macos-updates",
				ShortName: "macOS",
				Status:    state.StatusWarn,
				MacOSUpdates: []state.MacOSUpdate{
					{Name: "Command Line Tools " + evil, Label: "Command Line Tools", IsCLT: true},
				},
				MacOSAdvisory: &state.MacOSSecurityAdvisory{
					CurrentVersion:        "26.4",
					LatestVersion:         "26.4.1",
					UniqueCVECount:        14,
					ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
				},
			},
		},
	}

	// Static ASCII report must be pure 7-bit ASCII AND preserve MDM-hidden KEV alongside CLT!
	plain := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
	for i := 0; i < len(plain); i++ {
		if plain[i] == 0x1b || plain[i] >= 0x80 {
			t.Fatalf("ModeASCII report leaked byte 0x%02x at offset %d", plain[i], i)
		}
	}
	if !strings.Contains(plain, "[KEV]") || !strings.Contains(plain, "macOS 26.4.1 security advisory") {
		t.Errorf("ModeASCII dropped MDM-hidden macOS KEV when CLT update was present:\n%s", plain)
	}

	// Markdown report must preserve MDM-hidden KEV alongside CLT AND strip Bidi/ANSI.
	md := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeMD, Full: true})
	if strings.Contains(md, "\x1b") || strings.Contains(md, "\u202e") || strings.Contains(md, "\u2028") {
		t.Fatalf("ModeMD leaked ANSI/Bidi/LineSep:\n%q", md)
	}
	if !strings.Contains(md, "`KEV`") || !strings.Contains(md, "CVE-2026-9999") {
		t.Errorf("ModeMD dropped MDM-hidden macOS KEV when CLT update was present:\n%s", md)
	}

	// Color report must not contain raw Bidi or LineSep even in styled mode.
	col := RenderReport(rec, ReportOptions{Width: 116, Mode: ModeColor, Full: true})
	if strings.Contains(col, "\u202e") || strings.Contains(col, "\u2028") {
		t.Fatalf("ModeColor leaked raw Bidi/LineSep")
	}
}

func TestStatusCardRespectsSnoozedKEVRulesAndTransliteratesASCII(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("macos", "26.4.1"), IgnoreVersion: "26.4.1"})

	p := &state.PendingStatus{
		CheckedAt: now.Add(-10 * time.Minute),
		Mode:      "prefetch",
		Security: &state.PendingSecurity{
			MacOSLatest:   "26.4.1",
			MacOSCVECount: 14,
			MacOSKEVs:     []string{"CVE-2026-9999"},
		},
	}

	card := RenderStatusCard(StatusCardInput{
		Pending: p,
		Rules:   rules,
		Mode:    "prefetch",
		Now:     now,
	}, NewTheme(ModeASCII), 78)
	if strings.Contains(card, "Security") {
		t.Errorf("RenderStatusCard painted snoozed KEV as active Security alert:\n%s", card)
	}
	if !strings.Contains(card, "No unsnoozed actions pending") || !strings.Contains(card, "1 snoozed") {
		t.Errorf("RenderStatusCard should report 0 unsnoozed + 1 snoozed:\n%s", card)
	}

	// Verify state.ToASCIIPlain transliterates em-dash, arrow, middot instead of dropping them.
	if got := state.ToASCIIPlain("foo — bar · 1.0 → 2.0"); got != "foo - bar | 1.0 -> 2.0" {
		t.Errorf("state.ToASCIIPlain = %q, want %q", got, "foo - bar | 1.0 -> 2.0")
	}
}
