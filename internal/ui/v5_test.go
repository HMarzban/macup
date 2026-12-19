package ui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

var testANSIRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripANSI(s string) string { return testANSIRe.ReplaceAllString(s, "") }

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

func TestV52AllNineUXUpgrades(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconUnicode)
	rec := &state.RunRecord{
		Version:      "5.1.0",
		Host:         "MacBook Pro",
		MacOS:        "27.2.1",
		Result:       "warnings",
		DurationSec:  42,
		Parallel:     true,
		DiskAfterKiB: 601 * 1024 * 1024,
		TotalChanges: 2,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
				Status: state.StatusWarn, Summary: "1 upgraded · 1 deferred", DurationSec: 25,
				Changes: []state.Change{
					{Group: "Formulae", Name: "gh", Old: "2.67.0", New: "3.0.0", Display: "gh 2.67.0 -> 3.0.0", MajorBump: true},
					{Group: "Rust", Name: "rustc", Old: "1.86.0", New: "1.87.0", Display: "rustc 1.86.0 -> 1.87.0"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Old: "4.41.97", New: "4.42.110", Reason: "Slack.app is running", Cached: true},
				},
				Problems: []state.Problem{{Severity: state.StatusWarn, StepID: "brew-upgrade", Message: "Deferred 1 running GUI cask (Slack)"}},
				LogLines: []string{"==> Pre-fetching", "✓ CHANGED: gh 2.67.0 -> 3.0.0", "WARN: Deferred slack"},
			},
			{
				Index: 2, ID: "apps-audit", ShortName: "Apps audit", Lane: state.LaneSystem,
				Status: state.StatusWarn, Summary: "1 app outdated", DurationSec: 4,
				SparkleUpdates: []state.SparkleUpdate{
					{AppName: "iTerm", Current: "3.5.10", Latest: "3.5.12", HomebrewCask: "iterm2"},
				},
			},
		},
	}
	apps := []state.UnmanagedApp{
		{Name: "iTerm", Version: "3.5.10", Latest: "3.5.12", Outdated: true, HasSparkle: true, HomebrewCask: "iterm2"},
		{Name: "Raycast", Version: "1.92.0", Latest: "1.94.2", Outdated: true, HasSparkle: true, HomebrewCask: "raycast"},
	}

	rm := NewReportModel(rec, theme, 122, 42, ReportActions{
		PreloadedApps: apps,
		ScheduleHint:  "background prefetch · every 6h",
	})

	// Item 6: Overview footer advertises 'u' upgrade when a deferred cask is unresolved.
	ov := stripANSI(rm.View())
	if !strings.Contains(ov, "u") || !strings.Contains(ov, "upgrade") {
		t.Fatalf("expected Overview footer to show 'u upgrade' shortcut for deferred cask")
	}

	// Item 3: Click-to-focus on Tab 3 Attention (row 1 = iTerm Sparkle update).
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
	// Top bar(3) + breathing(1) + card header(3) = Y=7 is item 0, Y=8 is item 1.
	mod, _ = mod.Update(tea.MouseMsg{X: 10, Y: 8, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if rm.attnCursor != 1 {
		t.Fatalf("expected Attention click at Y=8 to focus item 1, got %d", rm.attnCursor)
	}

	// Item 3: Click-to-toggle checkbox on Tab 6 Apps (Y=7 + 4 toolbar/header rows = Y=11 is app 0).
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'6'}})
	mod, _ = mod.Update(tea.MouseMsg{X: 6, Y: 11, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if !rm.appsSelected["iterm2"] {
		t.Fatalf("expected clicking Apps row 0 checkbox at X=6,Y=11 to toggle selection on")
	}

	// Item 3: Overlay mouse wheel scrolls Help overlay smoothly when content exceeds viewport.
	rm.height = 24
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	mod, _ = mod.Update(tea.MouseMsg{X: 20, Y: 15, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	rm = mod.(ReportModel)
	if rm.overlay != overlayHelp || rm.helpScroll != 1 {
		t.Fatalf("expected mouse wheel down in Help overlay to increment helpScroll to 1, got overlay=%v scroll=%d", rm.overlay, rm.helpScroll)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	rm.height = 42

	// Item 4: Glowing in-header '/' search bar on Tab 2 Changes shows live match count + Esc clear.
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	for _, r := range "rust" {
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	rm = mod.(ReportModel)
	chgView := stripANSI(rm.View())
	if !strings.Contains(chgView, "Filter:") || !strings.Contains(chgView, "1 match") || !strings.Contains(chgView, "Esc") {
		t.Fatalf("expected in-header search bar with match count and Esc clear, got:\n%s", chgView)
	}
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)

	// Item 1: Live verdict sync when all unresolved Attention items are resolved interactively!
	rm.markPackageResolved("cask", "slack", "")
	rm.markCaskAdopted("iterm2")
	if rm.digest.UnresolvedAttn != 0 || rm.digest.VerdictPillText != "ALL GOOD" || rm.digest.VerdictStatus != state.StatusOK {
		t.Fatalf("expected live verdict sync to ALL GOOD after resolving all items, got unresolved=%d pill=%q status=%s",
			rm.digest.UnresolvedAttn, rm.digest.VerdictPillText, rm.digest.VerdictStatus)
	}

	// Item 8: Clean "All Up To Date" empty state hides Needs attention AND empty What changed, showing ScheduleHint!
	cleanRec := &state.RunRecord{
		Version:      "5.1.0",
		Host:         "MacBook Pro",
		MacOS:        "27.2.1",
		Result:       "ok",
		DurationSec:  12,
		DiskAfterKiB: 601 * 1024 * 1024,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-update", ShortName: "Homebrew", Lane: state.LaneBrew,
				Status: state.StatusOK, Summary: "0 outdated", DurationSec: 6,
				Current: []state.CurrentItem{{Name: "Homebrew", Version: "7.0.17"}},
				Health:  []state.HealthEntry{{Key: "Homebrew", Value: "0 outdated"}},
			},
		},
	}
	cleanM := NewReportModel(cleanRec, theme, 122, 42, ReportActions{
		ScheduleHint: "background prefetch · every 6h",
	})
	cleanView := stripANSI(cleanM.View())
	if !strings.Contains(cleanView, "All systems current") || !strings.Contains(cleanView, "background prefetch") {
		t.Fatalf("expected All-Clean banner with ScheduleHint, got:\n%s", cleanView)
	}
	if strings.Contains(cleanView, "What changed") || strings.Contains(cleanView, "Needs attention") {
		t.Fatalf("expected All-Clean Overview to hide empty What changed & Needs attention cards")
	}

	// Item 5: Exit Scrollback Receipt renders clean rounded card with hairline before More!
	receipt := stripANSI(RenderScrollbackReceipt(cleanRec, DigestRun(cleanRec), 96, theme))
	if !strings.Contains(receipt, "ALL GOOD") || !strings.Contains(receipt, "macup report") {
		t.Fatalf("expected upgraded Scrollback Receipt, got:\n%s", receipt)
	}

	// Item 3 & 9: Step Picker click-to-toggle checkbox + active preset label!
	steps := []*engine.Step{
		{ID: "brew-update", Name: "Homebrew update", ShortName: "Brew update", Lane: state.LaneBrew},
		{ID: "brew-upgrade", Name: "Homebrew upgrade", ShortName: "Brew upgrade", Lane: state.LaneBrew, NeedsSudo: true},
		{ID: "rust", Name: "Rust toolchain", ShortName: "Rust", Lane: state.LaneToolchains},
	}
	pm := NewPickerModel(PickerConfig{Theme: theme, Steps: steps, Width: 122, Height: 34})
	// Row 4 = card top border, Row 5 = inner header, Row 6 = hairline, Row 7 = first step ("brew-update").
	var pmod tea.Model = pm
	pmod, _ = pmod.Update(tea.MouseMsg{X: 10, Y: 7, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	pm = pmod.(PickerModel)
	if pm.Selected()["brew-update"] {
		t.Fatalf("expected clicking Picker step 0 at X=10,Y=7 to toggle brew-update OFF")
	}
	pmod, _ = pm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	pm = pmod.(PickerModel)
	if pm.activePresetName() != "Brew only" || !strings.Contains(stripANSI(pm.View()), "Brew only") {
		t.Fatalf("expected Picker 'b' preset badge 'Brew only', got %q", pm.activePresetName())
	}

	// Item 3: Live DAG click-to-focus step row!
	evCh := make(chan engine.Event)
	close(evCh)
	tm := NewTUIModel(TUIConfig{Theme: theme, Steps: steps, Events: evCh})
	var tmod tea.Model = tm
	tmod, _ = tmod.Update(tea.WindowSizeMsg{Width: 144, Height: 36})
	// Top chrome(3) + breathing(1) + card header(3) = Y=7 is lane header "HOMEBREW", Y=8 is step 0, Y=9 is step 1!
	tmod, _ = tmod.Update(tea.MouseMsg{X: 15, Y: 9, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	tm = tmod.(TUIModel)
	if tm.cursor != 1 || !tm.userMovedCursor {
		t.Fatalf("expected clicking Live DAG row at Y=9 to focus step 1, got cursor=%d userMoved=%v", tm.cursor, tm.userMovedCursor)
	}
}

func TestAdaptiveWarmNeonContrastAndAppsEnterApprove(t *testing.T) {
	defer SetTerminalBgOverride("")
	for _, tc := range []struct {
		name string
		hex  string
		dark bool
	}{
		{"pitch-black", "#000000", true},
		{"midnight", "#0B1120", true},
		{"iterm-slate", "#262A33", true},
		{"nord-slate", "#2E3440", true},
		{"light", "#F8FAFC", false},
	} {
		SetTerminalBgOverride(tc.hex)
		bg := DetectTerminalBgRGB(nil)
		pal := buildAdaptivePalette(bg)
		bdr, _ := parseHexRGB(string(pal.borderSubtle))
		hair, _ := parseHexRGB(string(pal.hairline))
		foc, _ := parseHexRGB(string(pal.borderFocus))
		row, _ := parseHexRGB(string(pal.surfaceRow))

		if cr := contrastRatio(bdr, bg); cr < 2.1 {
			t.Errorf("%s: borderSubtle %s vs bg %s contrast %.2f < 2.1", tc.name, bdr.hex(), bg.hex(), cr)
		}
		if cr := contrastRatio(hair, bg); cr < 1.48 {
			t.Errorf("%s: hairline %s vs bg %s contrast %.2f < 1.48", tc.name, hair.hex(), bg.hex(), cr)
		}
		if cr := contrastRatio(foc, bg); cr < 4.0 {
			t.Errorf("%s: borderFocus %s vs bg %s contrast %.2f < 4.0", tc.name, foc.hex(), bg.hex(), cr)
		}
		if tc.dark && row.relLuminance() <= bg.relLuminance() {
			t.Errorf("%s: dark surfaceRow %s must be lighter than bg %s", tc.name, row.hex(), bg.hex())
		}
	}

	// Verify Tab 6 Apps: Space selects apps, then Enter immediately triggers Approve & Update!
	SetTerminalBgOverride("#262A33")
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{Version: "5.1.0", Result: "ok", DurationSec: 6}
	apps := []state.UnmanagedApp{
		{Name: "Muse", Version: "8.0", Latest: "14.1", Outdated: true, HasSparkle: true, HomebrewCask: "muse"},
		{Name: "Antigravity", Version: "2.36.0", Latest: "2.36.0", Outdated: false, HomebrewCask: "antigravity"},
	}
	rm := NewReportModel(rec, theme, 122, 36, ReportActions{PreloadedApps: apps})
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'6'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyDown})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmBatchAdopt || len(rm.confirm.targets) != 2 {
		t.Fatalf("expected Enter with 2 selected apps to open confirmBatchAdopt with 2 targets, got kind=%d targets=%d", rm.confirm.kind, len(rm.confirm.targets))
	}
	if !rm.confirm.targets[0].Outdated || rm.confirm.targets[1].Outdated {
		t.Fatalf("expected target Outdated flags [true, false], got %+v", rm.confirm.targets)
	}
}

func TestAllSixAdaptiveThemesAndBrandIcons(t *testing.T) {
	origPrefs := ActiveUIPrefs()
	t.Cleanup(func() {
		SetTerminalBgOverride("")
		SetUIPrefs(origPrefs)
	})

	bgs := []struct {
		name string
		hex  string
		bg   rgbColor
	}{
		{"slate", "#262A33", rgbColor{0x26, 0x2A, 0x33}},
		{"midnight", "#0B1120", rgbColor{0x0B, 0x11, 0x20}},
		{"light", "#F8FAFC", rgbColor{0xF8, 0xFA, 0xFC}},
	}
	for _, thName := range ThemeNames {
		for _, tc := range bgs {
			pal := buildAdaptivePaletteNamed(tc.bg, thName)
			bdr, ok1 := parseHexRGB(string(pal.borderSubtle))
			hair, ok2 := parseHexRGB(string(pal.hairline))
			foc, ok3 := parseHexRGB(string(pal.borderFocus))
			if !ok1 || !ok2 || !ok3 {
				t.Fatalf("theme=%s bg=%s invalid hex colors", thName, tc.name)
			}
			if cr := contrastRatio(bdr, tc.bg); cr < 2.1 {
				t.Errorf("theme=%s bg=%s borderSubtle contrast %.2f < 2.1", thName, tc.name, cr)
			}
			if cr := contrastRatio(hair, tc.bg); cr < 1.48 {
				t.Errorf("theme=%s bg=%s hairline contrast %.2f < 1.48", thName, tc.name, cr)
			}
			if cr := contrastRatio(foc, tc.bg); cr < 4.0 {
				t.Errorf("theme=%s bg=%s borderFocus contrast %.2f < 4.0", thName, tc.name, cr)
			}
		}
	}

	// Verify all 6 custom brand icons have display width == 1 across all icon tiers.
	for _, name := range BrandIconNames {
		for _, im := range []IconMode{IconNerd, IconUnicode, IconASCII} {
			g := BrandGlyphFor(name, im)
			if g == "" || lipgloss.Width(g) != 1 {
				t.Errorf("brand icon %q in mode %s got %q (width=%d), want width 1", name, im, g, lipgloss.Width(g))
			}
		}
	}

	// Verify Layout Density & MaxWidth wiring.
	SetUIPrefs(UIPrefs{Theme: "cyberwarm", Density: "compact", MaxWidth: 100, BrandIcon: "rocket"})
	thCompact := NewThemeWithIcons(ModeColor, IconNerd)
	if got := CardPadX(100, thCompact); got != 1 {
		t.Fatalf("compact density CardPadX=%d, want 1", got)
	}
	if got := ShellWidth(160); got != 100 {
		t.Fatalf("MaxWidth=100 ShellWidth(160)=%d, want 100", got)
	}
	SetUIPrefs(UIPrefs{Theme: "cyberwarm", Density: "spacious", MaxWidth: 0, BrandIcon: "bolt"})
	thSpacious := NewThemeWithIcons(ModeColor, IconNerd)
	if got := CardPadX(100, thSpacious); got != 3 {
		t.Fatalf("spacious density CardPadX=%d, want 3", got)
	}
	if thSpacious.Icons.Brand != "\uF0E7" {
		t.Fatalf("expected bolt glyph \\uF0E7, got %q", thSpacious.Icons.Brand)
	}
}

func TestSettingsStudioAndFiveClickBrandArcade(t *testing.T) {
	origPrefs := ActiveUIPrefs()
	t.Cleanup(func() {
		SetTerminalBgOverride("")
		SetUIPrefs(origPrefs)
	})
	SetTerminalBgOverride("#262A33")
	SetUIPrefs(UIPrefs{Theme: "cyberwarm", Density: "comfortable", MaxWidth: 0, BrandIcon: "sparkle"})

	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{Version: "5.1.0", Result: "ok", DurationSec: 6}

	var saved AppSettings
	saveCalled := false
	initial := AppSettingsFromConfig(nil)
	rm := NewReportModel(rec, theme, 122, 38, ReportActions{
		LoadSettings: func() AppSettings { return initial },
		SaveSettings: func(s AppSettings) (string, error) {
			saveCalled = true
			saved = s
			return "", nil
		},
	})

	// 1. Open Settings Studio via 'S', cycle theme live, press Esc -> must revert cleanly!
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	rm = mod.(ReportModel)
	if rm.overlay != overlaySettings {
		t.Fatal("expected 'S' to open Settings Studio overlay")
	}
	if !strings.Contains(stripANSI(rm.View()), "Preferences & Theme Studio") {
		t.Fatal("expected Settings Studio view title")
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRight})
	rm = mod.(ReportModel)
	if rm.settingsMod.Current().Theme != "midnight" || ActiveUIPrefs().Theme != "midnight" {
		t.Fatalf("expected live preview theme 'midnight', got cur=%q prefs=%q", rm.settingsMod.Current().Theme, ActiveUIPrefs().Theme)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	if rm.overlay == overlaySettings || ActiveUIPrefs().Theme != "cyberwarm" {
		t.Fatalf("expected Esc to close settings and revert theme to cyberwarm, overlay=%v theme=%q", rm.overlay, ActiveUIPrefs().Theme)
	}

	// 2. Re-open Settings, change theme + brand icon, press 's' -> invokes SaveSettings callback!
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRight}) // theme -> midnight
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyDown})  // brand_icon row
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRight}) // brand -> bolt
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	rm = mod.(ReportModel)
	if !saveCalled || saved.Theme != "midnight" || saved.BrandIcon != "bolt" {
		t.Fatalf("expected SaveSettings with midnight+bolt, called=%v saved=%+v", saveCalled, saved)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)

	// 3. Static --plain summary card MUST be pure 7-bit ASCII.
	plainCard := RenderSettingsSummaryCard(saved, NewTheme(ModeASCII), 96)
	for _, r := range plainCard {
		if r > 127 {
			t.Fatalf("RenderSettingsSummaryCard in ModeASCII contains non-ASCII rune %U (%q)", r, string(r))
		}
	}

	// 4. Secret command stays hidden in unfiltered palette, appears when typing "arcade"!
	unfiltered := rm.filteredPaletteCmds()
	for _, c := range unfiltered {
		if c.id == "arcade" {
			t.Fatal("secret arcade command should NOT appear in unfiltered command palette")
		}
	}
	rm.paletteIn.SetValue("arcade")
	foundSecret := false
	for _, c := range rm.filteredPaletteCmds() {
		if c.id == "arcade" {
			foundSecret = true
		}
	}
	if !foundSecret {
		t.Fatal("expected secret arcade command when searching 'arcade' in command palette")
	}
	rm.paletteIn.SetValue("")

	// 5. Clicking top-left Brand Icon 5 times unlocks NEON DAG // SECRET ARCADE!
	clickX := ShellMarginCols(122) + 2
	click := tea.MouseMsg{X: clickX, Y: 0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
	mod = rm
	for i := 1; i <= 4; i++ {
		mod, _ = mod.Update(click)
		rm = mod.(ReportModel)
		if rm.overlay == overlayArcade {
			t.Fatalf("arcade opened early on click %d", i)
		}
		if !strings.Contains(rm.toastText, fmt.Sprintf("(%d/5)", i)) {
			t.Fatalf("click %d expected escalating toast with (%d/5), got %q", i, i, rm.toastText)
		}
	}
	var tickCmd tea.Cmd
	mod, tickCmd = mod.Update(click)
	rm = mod.(ReportModel)
	if rm.overlay != overlayArcade || tickCmd == nil {
		t.Fatalf("5th brand icon click must unlock NEON DAG arcade and schedule tickCmd (overlay=%v cmd=%v)", rm.overlay, tickCmd != nil)
	}
	// Point arcade savePath at TempDir so test never writes ~/.local/share/macup/arcade.json.
	rm.arcade.savePath = t.TempDir() + "/arcade.json"
	startX := rm.arcade.shipX
	mod = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRight})
	mod, _ = mod.Update(arcadeTickMsg{seq: rm.arcade.seq})
	rm = mod.(ReportModel)
	if rm.arcade.shipX <= startX {
		t.Fatalf("expected right key to move ship right (%d -> %d)", startX, rm.arcade.shipX)
	}
	view := stripANSI(rm.View())
	if !strings.Contains(view, "NEON DAG // SECRET ARCADE") || !strings.Contains(view, "SCORE") {
		t.Fatalf("expected NEON DAG arcade HUD in View(), got:\n%s", view)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	if rm.overlay == overlayArcade {
		t.Fatal("expected Esc to exit NEON DAG arcade back to report")
	}

	// 6. Arcade 2.0: Plasma blasters blast hazards & boss spawns on Wave 3!
	g := NewArcadeGame()
	g.savePath = t.TempDir() + "/arcade2.json"
	g.items = []arcadeItem{{x: g.shipX, y: g.arenaH - 5, kind: itemBroken}}
	g.Fire()
	if len(g.lasers) != 1 {
		t.Fatalf("expected 1 plasma laser after Fire(), got %d", len(g.lasers))
	}
	g.Step()
	g.Step()
	if g.score <= 0 || len(g.items) != 0 {
		t.Fatalf("expected plasma beam to blast broken dep and score points (score=%d items=%d)", g.score, len(g.items))
	}
	// Reach Wave 3 -> Boss spawns!
	g.score = 320
	g.Step()
	if !g.boss.active || g.boss.hp <= 0 {
		t.Fatalf("expected Boss Wave to spawn on wave 3 (wave=%d boss=%+v)", g.wave(), g.boss)
	}
	renderedBoss := stripANSI(g.Render(110, 26, theme))
	if !strings.Contains(renderedBoss, "BOSS:") {
		t.Fatalf("expected BOSS HP header in Arcade 2.0 render, got:\n%s", renderedBoss)
	}

	// 7. Standalone Settings & Autopilot 5x brand emblem click unlocks Arcade 2.0 too!
	sm := NewSettingsModel(initial, theme, true, nil)
	sm.width, sm.height = 118, 36
	var smMod tea.Model = sm
	smClick := tea.MouseMsg{X: ShellMarginCols(118) + 2, Y: 0, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}
	for i := 0; i < 5; i++ {
		smMod, _ = smMod.Update(smClick)
	}
	sm = smMod.(SettingsModel)
	if !sm.showArcade {
		t.Fatal("expected 5x brand emblem click in standalone SettingsModel to unlock Arcade 2.0")
	}

	am := NewAutopilotModel(AutopilotSnapshot{Mode: "smart-apply", Installed: true}, theme, true, AutopilotActions{})
	am.width, am.height = 118, 36
	var amMod tea.Model = am
	for i := 0; i < 5; i++ {
		amMod, _ = amMod.Update(smClick)
	}
	am = amMod.(AutopilotModel)
	if !am.showArcade {
		t.Fatal("expected 5x brand emblem click in standalone AutopilotModel to unlock Arcade 2.0")
	}

	// 8. Smooth 30fps glide steering, brake, auto-fire, mouse glide, responsive taller board, and spacious legend!
	sg := NewArcadeGame()
	sg.savePath = t.TempDir() + "/arcade_smooth.json"
	sg.Resize(126, 33)
	if sg.arenaH < 22 || sg.arenaW < 84 {
		t.Fatalf("expected taller & wider responsive board on 126x33 viewport, got %dx%d", sg.arenaW, sg.arenaH)
	}
	x0 := sg.shipX
	sg.Steer(1, false)
	xTap := sg.shipX
	sg.Step()
	sg.Step()
	if xTap <= x0 || sg.shipX <= xTap {
		t.Fatalf("expected immediate nudge + smooth glide momentum (%d -> %d -> %d)", x0, xTap, sg.shipX)
	}
	// Instant reversal & brake
	sg.Steer(-1, false)
	if sg.shipVel >= 0 {
		t.Fatalf("expected instant reversal to negative velocity, got %.2f", sg.shipVel)
	}
	sg.Brake()
	if sg.shipVel != 0 {
		t.Fatalf("expected Brake() to zero shipVel, got %.2f", sg.shipVel)
	}
	// Auto-fire toggle + fires automatically on Step
	sg.fireCooldown = 0
	sg.lasers = nil
	sg.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	sg.Step()
	if !sg.autoFire || len(sg.lasers) == 0 {
		t.Fatalf("expected [f] auto-fire to toggle on and fire on Step (auto=%v lasers=%d)", sg.autoFire, len(sg.lasers))
	}
	// Mouse click glides toward target column + fires
	sg.lasers = nil
	sg.fireCooldown = 0
	sg.HandleMouse(tea.MouseMsg{X: 24, Y: 12, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}, 126, 33, 2)
	if sg.mouseTarget < 0 || len(sg.lasers) == 0 {
		t.Fatalf("expected mouse click to set glide target and fire (target=%.2f lasers=%d)", sg.mouseTarget, len(sg.lasers))
	}
	// Spacious legend bar (no jammed +10/+25, AUTO-FIRE ON pill, no duplicated rank)
	renderedSmooth := stripANSI(sg.Render(126, 33, theme))
	if !strings.Contains(renderedSmooth, "+10   ·   ") || !strings.Contains(renderedSmooth, "AUTO-FIRE ON") {
		t.Fatalf("expected spacious bottom legend with AUTO-FIRE ON pill, got:\n%s", renderedSmooth)
	}
	// Game over footer hides dead gameplay keys
	sg.gameOver = true
	goFoot := stripANSI(sg.RenderFooter(theme, "back to report", 120))
	if !strings.Contains(goFoot, "play again") || strings.Contains(goFoot, "glide") || strings.Contains(goFoot, "pause") {
		t.Fatalf("expected gameOver footer to hide gameplay keys and show play again, got: %s", goFoot)
	}
}

func TestSmartContextAwareFooters(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	// 1. Tab 2 Changes with 0 updates must NOT show dead pin/policy/filter/toggle hints!
	cleanRec := &state.RunRecord{
		Version: "6.0.0",
		Result:  "ok",
		Steps: []state.StepRecord{
			{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK, Current: []state.CurrentItem{{Name: "Homebrew", Version: "7.0.17"}}},
		},
	}
	rmClean := NewReportModel(cleanRec, theme, 122, 36, ReportActions{Standalone: true})
	rmClean.activeTab = tabChanges
	footCleanChg := stripANSI(rmClean.renderBottomBar(118))
	for _, dead := range []string{"pin", "policy", "filter", "toggle", "logs"} {
		if strings.Contains(footCleanChg, dead) {
			t.Errorf("Tab 2 (0 updates) footer should NOT advertise dead key %q: %s", dead, footCleanChg)
		}
	}

	// 2. Tab 3 Attention with 0 items must NOT advertise upgrade/adopt/snooze/pin!
	rmClean.activeTab = tabAttention
	footEmptyAttn := stripANSI(rmClean.renderBottomBar(118))
	for _, dead := range []string{"upgrade", "adopt", "snooze", "pin", "policy"} {
		if strings.Contains(footEmptyAttn, dead) {
			t.Errorf("Tab 3 (empty) footer should NOT advertise dead key %q: %s", dead, footEmptyAttn)
		}
	}

	// 3. Tab 6 Apps: non-adoptable focused row with 0 selected must NOT show Space select or approve!
	apps := []state.UnmanagedApp{
		{Name: "Google Docs", Path: "/Applications/Google Docs.app", Version: "134.0"},
		{Name: "AppCleaner", Path: "/Applications/AppCleaner.app", Version: "3.6.8", Latest: "3.7.0", Outdated: true, HomebrewCask: "appcleaner"},
	}
	rmApps := NewReportModel(cleanRec, theme, 122, 36, ReportActions{PreloadedApps: apps})
	rmApps.activeTab = tabApps
	rmApps.appsCursor = 0 // focused on non-adoptable "Google Docs"
	footNonAdopt := stripANSI(rmApps.renderBottomBar(118))
	if strings.Contains(footNonAdopt, "select") || strings.Contains(footNonAdopt, "approve") {
		t.Errorf("Tab 6 non-adoptable focused row (0 selected) should NOT show select/approve: %s", footNonAdopt)
	}
	if !strings.Contains(footNonAdopt, "reveal") || !strings.Contains(footNonAdopt, "rescan") {
		t.Errorf("Tab 6 non-adoptable row should show reveal & rescan: %s", footNonAdopt)
	}
	// Focus adoptable row -> Space select & a approve appear; check it -> Enter/a approve 1 appears!
	rmApps.appsCursor = 1
	footAdopt := stripANSI(rmApps.renderBottomBar(118))
	if !strings.Contains(footAdopt, "select") || !strings.Contains(footAdopt, "approve") {
		t.Errorf("Tab 6 adoptable focused row should show select & approve: %s", footAdopt)
	}
	rmApps.appsSelected["appcleaner"] = true
	footSelected := stripANSI(rmApps.renderBottomBar(118))
	if !strings.Contains(footSelected, "approve 1") {
		t.Errorf("Tab 6 with 1 selected app should show 'approve 1': %s", footSelected)
	}
	// Disabled outcome on focused row hides select, approve, and policy!
	delete(rmApps.appsSelected, "appcleaner")
	rmApps.setAppOutcome(AdoptOutcome{Cask: "appcleaner", AppName: "AppCleaner", Status: AdoptStatusDisabled, Reason: "disabled"})
	footDisabled := stripANSI(rmApps.renderBottomBar(118))
	for _, dead := range []string{"select", "approve", "policy"} {
		if strings.Contains(footDisabled, dead) {
			t.Errorf("Tab 6 disabled row should NOT advertise %q: %s", dead, footDisabled)
		}
	}

	// 4. Tab 5 Logs with no search matches must NOT show n/N match!
	rmClean.activeTab = tabLogs
	footLogs := stripANSI(rmClean.renderBottomBar(118))
	if strings.Contains(footLogs, "match") {
		t.Errorf("Tab 5 Logs with no search matches should NOT show 'n/N match': %s", footLogs)
	}

	// 5. Tab 7 History in diff mode must NOT show 'load run'!
	rmClean.activeTab = tabHistory
	rmClean.histDiffMode = true
	footHistDiff := stripANSI(rmClean.renderBottomBar(118))
	if strings.Contains(footHistDiff, "load run") || !strings.Contains(footHistDiff, "runs list") {
		t.Errorf("Tab 7 History diff mode should show 'runs list' and hide 'load run': %s", footHistDiff)
	}

	// 6. v6.1 Tab 3 Attention: macOS XX+ and MDM deferred items MUST hide dead [u] upgrade;
	//    auto-rolled-back team-id! items MUST advertise [b] rollback!
	v61Rec := &state.RunRecord{
		Version: "6.1.0",
		Result:  "failed",
		Steps: []state.StepRecord{
			{
				ID:        "brew-upgrade",
				ShortName: "Brew upgrade",
				Status:    state.StatusFail,
				Problems: []state.Problem{
					{Severity: state.StatusFail, Message: "cursor: TeamID changed (OLD1 -> NEW2) — rolled back to previous version"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "futureapp", Old: "1.0", New: "2.0", MinMacOS: "macOS 28+", Reason: "Requires macOS 28+"},
					{Cask: "zoom", Old: "6.0", New: "6.1", RiskTags: []state.RiskTag{state.TagMDMManaged}, Reason: "Managed by MDM"},
				},
			},
		},
	}
	rmV61 := NewReportModel(v61Rec, theme, 122, 36, ReportActions{
		LoadRollbacks:  func() ([]*state.RollbackRecord, []state.QuarantineEntry) { return nil, nil },
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) { return nil, nil },
	})
	rmV61.activeTab = tabAttention
	rmV61.attnCursor = 0 // team-id! auto-rolled-back item pinned at index 0
	footSec := stripANSI(rmV61.renderBottomBar(118))
	if !strings.Contains(footSec, "rollback") {
		t.Errorf("Tab 3 team-id! auto-rolled-back footer should advertise [b] rollback: %s", footSec)
	}
	if strings.Contains(footSec, "upgrade") {
		t.Errorf("Tab 3 team-id! footer should NOT advertise upgrade: %s", footSec)
	}
	rmV61.attnCursor = 1 // macOS 28+ item
	footMinOS := stripANSI(rmV61.renderBottomBar(118))
	if strings.Contains(footMinOS, "upgrade") {
		t.Errorf("Tab 3 macOS XX+ deferred item MUST NOT advertise dead [u] upgrade: %s", footMinOS)
	}
	rmV61.attnCursor = 2 // MDM item
	footMDM := stripANSI(rmV61.renderBottomBar(118))
	if strings.Contains(footMDM, "upgrade") || strings.Contains(footMDM, "pin") || strings.Contains(footMDM, "policy") {
		t.Errorf("Tab 3 MDM item MUST hide upgrade/pin/policy: %s", footMDM)
	}

	// 7. v6.1 Tab 6 Apps: MDM-locked app MUST hide Space select, a approve, t policy, and p ignore!
	mdmApps := []state.UnmanagedApp{
		{Name: "CrowdStrike", Path: "/Applications/Falcon.app", Version: "7.0", HomebrewCask: "falcon", UpdateSource: "mdm", MDMManaged: true},
	}
	rmMDM := NewReportModel(cleanRec, theme, 122, 36, ReportActions{PreloadedApps: mdmApps})
	rmMDM.activeTab = tabApps
	rmMDM.appsCursor = 0
	footMDMApp := stripANSI(rmMDM.renderBottomBar(118))
	for _, dead := range []string{"select", "approve", "policy", "ignore"} {
		if strings.Contains(footMDMApp, dead) {
			t.Errorf("Tab 6 MDM-locked row MUST hide %q: %s", dead, footMDMApp)
		}
	}

	// 8. Overview relaunch hint: only appears on Overview when CanRelaunch == true ('x run' on live, 'x update' on dry-run).
	rmNoRelaunch := NewReportModel(cleanRec, theme, 122, 36, ReportActions{Standalone: true, CanRelaunch: false})
	rmNoRelaunch.activeTab = tabOverview
	footNoRelaunch := stripANSI(rmNoRelaunch.renderBottomBar(118))
	if strings.Contains(footNoRelaunch, "x  run") || strings.Contains(footNoRelaunch, "x run") || strings.Contains(footNoRelaunch, "x  update") || strings.Contains(footNoRelaunch, "x update") {
		t.Errorf("Overview with CanRelaunch=false must NOT advertise x run/update: %s", footNoRelaunch)
	}
	rmRelaunchLive := NewReportModel(cleanRec, theme, 122, 36, ReportActions{Standalone: true, CanRelaunch: true})
	rmRelaunchLive.activeTab = tabOverview
	footRelaunchLive := stripANSI(rmRelaunchLive.renderBottomBar(118))
	if !strings.Contains(footRelaunchLive, "x") || !strings.Contains(footRelaunchLive, "run") {
		t.Errorf("Overview with CanRelaunch=true (live) must advertise 'x run': %s", footRelaunchLive)
	}
	rmRelaunchLive.activeTab = tabChanges
	footRelaunchChg := stripANSI(rmRelaunchLive.renderBottomBar(118))
	if strings.Contains(footRelaunchChg, "run") || strings.Contains(footRelaunchChg, "update") {
		t.Errorf("Tab 2 Changes footer must NOT show Overview's x run/update hint: %s", footRelaunchChg)
	}
	dryRec := &state.RunRecord{
		Version: "6.2.0",
		Result:  "ok",
		DryRun:  true,
		Steps:   cleanRec.Steps,
	}
	rmRelaunchDry := NewReportModel(dryRec, theme, 122, 36, ReportActions{Standalone: true, CanRelaunch: true})
	rmRelaunchDry.activeTab = tabOverview
	footRelaunchDry := stripANSI(rmRelaunchDry.renderBottomBar(118))
	if !strings.Contains(footRelaunchDry, "x") || !strings.Contains(footRelaunchDry, "update") {
		t.Errorf("Overview with CanRelaunch=true (dry-run) must advertise 'x update': %s", footRelaunchDry)
	}
}
