package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestSanitizeTextStripsTerminalControlSequences(t *testing.T) {
	payload := "App\x1b]52;c;cHduZWQ=\x07\x1b[31mName\u009b2J\r\nNext"
	for _, ascii := range []bool{false, true} {
		got := SanitizeText(payload, ascii)
		if strings.ContainsAny(got, "\x1b\x07\r\n\u009b") {
			t.Errorf("SanitizeText(ascii=%v) leaked control chars: %q", ascii, got)
		}
	}
}

func TestOSCLinkPreventsBreakoutAndUnsafeSchemes(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "iTerm.app")
	evil := OSCLink("file:///tmp/a\x1b\\]52;c;abc\x07", "log\x1b[31m", ModeColor)
	if strings.Contains(evil, "]52;") || strings.Contains(evil, "\x07") {
		t.Fatalf("OSCLink allowed OSC breakout: %q", evil)
	}
	js := OSCLink("javascript:alert(1)", "click", ModeColor)
	if strings.Contains(js, "\x1b]8;") {
		t.Fatalf("OSCLink allowed unsafe scheme: %q", js)
	}
}

func TestEscapeMarkdownNeutralizesInjection(t *testing.T) {
	evil := "2.0 | [click](https://evil.example) |\n![](https://track.example/x)<script>"
	cell := EscapeMarkdownCell(evil)
	if strings.Contains(cell, "\n") || strings.Contains(cell, "<script>") || strings.Contains(cell, " | ") {
		t.Fatalf("EscapeMarkdownCell failed to neutralize payload: %q", cell)
	}
}

func TestIsSafeExternalHTTPSURL(t *testing.T) {
	for _, bad := range []string{"file:///Applications/Calc.app", "http://example.com/a.dmg", "smb://host/share", "-a", "https://user:pass@example.com/a.dmg"} {
		if _, ok := isSafeExternalHTTPSURL(bad); ok {
			t.Errorf("isSafeExternalHTTPSURL(%q) must be rejected", bad)
		}
	}
	if _, ok := isSafeExternalHTTPSURL("https://releases.example.com/app.dmg"); !ok {
		t.Errorf("expected valid https URL to pass")
	}
}

func TestBoundaryNilAndZeroWidthNoPanics(t *testing.T) {
	theme := NewThemeWithIcons(ModeASCII, IconASCII)
	_ = RenderReport(nil, ReportOptions{Width: 0, Mode: ModeASCII})
	_ = RenderReport(nil, ReportOptions{Width: 80, Mode: ModeMD})
	_ = RenderHeroAndKPI(nil, DigestRun(nil), 0, theme)
	_ = RenderProgressBar(1, 2, -5, theme)
	_ = RenderAttentionCardEx(&state.RunRecord{}, DigestRun(nil), 60, 0, 0, false, theme)

	var emptySettings SettingsModel
	_ = emptySettings.RenderOverlay(80, 24)
	emptySettings.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})

	ag := NewArcadeGame()
	narrow := ag.Render(28, 20, theme)
	if !strings.Contains(narrow, "narrow") {
		t.Fatalf("expected narrow guard message in ArcadeGame.Render(28), got %q", narrow)
	}
}
