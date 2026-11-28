package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

func TestMajorBumpAndDeferredCaskRendering(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{
		Version:     "5.0.0",
		Start:       now,
		End:         now.Add(12 * time.Second),
		DurationSec: 12,
		Result:      "ok",
		Parallel:    true,
		Host:        "MacBook Pro",
		MacOS:       "27.2.1",
		Steps: []state.StepRecord{
			{
				Index:     1,
				ID:        "brew-upgrade",
				ShortName: "Homebrew upgrade",
				Lane:      state.LaneBrew,
				Status:    state.StatusOK,
				Summary:   "1 upgraded · 1 deferred",
				Changes: []state.Change{
					{
						Group:     "Formulae",
						Name:      "gh",
						Old:       "2.105.0",
						New:       "3.0.0",
						Display:   "gh 2.105.0 -> 3.0.0",
						MajorBump: true,
					},
				},
				DeferredCasks: []state.DeferredCask{
					{
						Cask:    "cursor",
						AppName: "Cursor",
						Old:     "2.1.0",
						New:     "2.2.0",
						Reason:  "Cursor.app is running",
						Cached:  true,
					},
				},
			},
		},
		TotalChanges: 1,
	}

	d := DigestRun(rec)
	if d.UnresolvedAttn != 1 || len(d.AttentionItems) != 1 || d.AttentionItems[0].Kind != AttnDeferred {
		t.Fatalf("expected 1 AttnDeferred item, got %+v", d.AttentionItems)
	}

	// Verify ASCII report contains [MAJOR] and Deferred and stays pure 7-bit ASCII!
	asciiOut := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
	if !strings.Contains(asciiOut, "[MAJOR]") {
		t.Errorf("ASCII report missing [MAJOR] badge:\n%s", asciiOut)
	}
	if !strings.Contains(asciiOut, "Deferred") || !strings.Contains(asciiOut, "Cursor") {
		t.Errorf("ASCII report missing deferred cask callout:\n%s", asciiOut)
	}
	for i := 0; i < len(asciiOut); i++ {
		if asciiOut[i] >= 128 {
			t.Fatalf("ASCII report contains non-ASCII byte 0x%x at pos %d", asciiOut[i], i)
		}
	}

	// Verify Markdown includes `MAJOR` and Deferred cask.
	mdOut := RenderReport(rec, ReportOptions{Mode: ModeMD, Full: true})
	if !strings.Contains(mdOut, "`MAJOR`") || !strings.Contains(mdOut, "Deferred `cursor`") {
		t.Errorf("Markdown output missing MAJOR or Deferred:\n%s", mdOut)
	}

	// Verify Interactive Report Tab 2 (Changes) & Tab 3 (Attention) render cleanly!
	rm := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{})
	rm.activeTab = tabChanges
	chgView := rm.View()
	if !strings.Contains(chgView, "MAJOR") {
		t.Errorf("Tab 2 Changes missing MAJOR pill")
	}
	rm.activeTab = tabAttention
	attnView := rm.View()
	if !strings.Contains(attnView, "Quit Cursor, upgrade cached cask") {
		t.Errorf("Tab 3 Attention missing [u] deferred upgrade action")
	}
}

func TestV52AttentionDedupMouseTabsAndPickerPresets(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{
		Version:     "5.1.0",
		Start:       now,
		End:         now.Add(15 * time.Second),
		DurationSec: 15,
		Result:      "warnings",
		Warnings:    []string{"1 running GUI cask deferred"},
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
				Status: state.StatusWarn,
				Problems: []state.Problem{
					{Severity: state.StatusWarn, StepID: "brew-upgrade", StepName: "Homebrew upgrade", Message: "Deferred 1 running GUI cask (Slack — pre-fetched in cache)"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Old: "4.41.97", New: "4.42.110", Reason: "Slack.app is running", Cached: true},
				},
			},
		},
	}

	d := DigestRun(rec)
	if len(d.AttentionItems) != 1 || d.UnresolvedAttn != 1 {
		t.Fatalf("expected redundant deferred warning deduplicated to 1 item, got %d (%+v)", len(d.AttentionItems), d.AttentionItems)
	}
	if d.VerdictPillText != "1 ACTION" {
		t.Fatalf("expected aligned verdict pill '1 ACTION', got %q", d.VerdictPillText)
	}

	// Mouse click on Tab 3 in the connected underline tab bar should switch to tabAttention!
	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 120, 42, ReportActions{})
	tb := rm.computeTabBar(ShellWidth(120))
	var attnSpan tabSpan
	for _, sp := range tb.spans {
		if sp.id == tabAttention {
			attnSpan = sp
			break
		}
	}
	clickX := ShellMarginCols(120) + attnSpan.startCol + 1
	nm, _ := rm.Update(tea.MouseMsg{X: clickX, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = nm.(ReportModel)
	if rm.activeTab != tabAttention {
		t.Fatalf("expected mouse click at X=%d to activate tabAttention, got %v", clickX, rm.activeTab)
	}

	// Overview direct 'u' action opens Attention when BuildDeferredUpgradeExec is nil.
	rm.activeTab = tabOverview
	nm, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	rm = nm.(ReportModel)
	if rm.activeTab != tabAttention {
		t.Fatalf("expected Overview 'u' to jump to Attention / trigger deferred upgrade, got tab=%v", rm.activeTab)
	}

	// Picker quick presets 'b' (brew only) and 't' (toolchains only).
	pm := NewPickerModel(PickerConfig{
		Theme: NewThemeWithIcons(ModeColor, IconNerd),
		Steps: []*engine.Step{
			{ID: "brew-upgrade", Name: "Homebrew", Lane: state.LaneBrew},
			{ID: "rust", Name: "Rust", Lane: state.LaneToolchains},
			{ID: "docker", Name: "Docker", Lane: state.LaneServices},
		},
		Width: 120, Height: 34,
	})
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	pm = nm.(PickerModel)
	if !pm.Selected()["brew-upgrade"] || pm.Selected()["rust"] || pm.Selected()["docker"] {
		t.Fatalf("expected 'b' preset to select only Brew lane: %+v", pm.Selected())
	}
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
	pm = nm.(PickerModel)
	if pm.Selected()["brew-upgrade"] || !pm.Selected()["rust"] || pm.Selected()["docker"] {
		t.Fatalf("expected 't' preset to select only Toolchains lane: %+v", pm.Selected())
	}

	// KeyHint & ColorizeLogLine ASCII purity.
	ascTheme := NewTheme(ModeASCII)
	for _, s := range []string{
		ascTheme.RenderKeyHint("↑/↓", "scroll", true),
		ColorizeLogLine("==> WARN: ✓ foo → bar", 40, "foo", ascTheme),
	} {
		for i := 0; i < len(s); i++ {
			if s[i] >= 128 || s[i] == '\x1b' {
				t.Fatalf("ASCII helper leaked non-ASCII/ANSI byte 0x%x in %q", s[i], s)
			}
		}
	}
}
