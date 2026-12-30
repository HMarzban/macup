package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestPolishPaletteDisplayRowsMouseScrollAndCopy(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{Version: "6.4.0", Result: "ok"}
	rm := NewReportModel(rec, theme, 100, 24, ReportActions{
		CanRelaunch:  true,
		LoadSettings: func() AppSettings { return AppSettingsFromConfig(config.Default()) },
		RunDoctor: func() DoctorReport {
			return DoctorReport{Healthy: 1, Checks: []DoctorCheck{{Name: "brew", Status: state.StatusOK, Detail: "ok"}}}
		},
		LoadProviders: func() []ProviderRow { return nil },
	})

	// setOverlay clears active global / search and blurs searchIn.
	rm.activeTab = tabChanges
	rm.searching = true
	rm.searchIn.Focus()
	rm.setOverlay(overlayPalette)
	if rm.searching || rm.searchIn.Focused() {
		t.Fatalf("setOverlay must clear searching and blur searchIn (searching=%v focused=%v)", rm.searching, rm.searchIn.Focused())
	}

	// Render on short 24-row viewport -> scroll range prepended to meta, flush-left headers, trimmed copy.
	w := ShellWidth(rm.width)
	bodyH := rm.bodyHeight()
	palOut := stripANSI(rm.renderPaletteOverlay(w, bodyH))
	for _, want := range []string{"TABS 1–7", "commands", "1–"} {
		if !strings.Contains(palOut, want) {
			t.Errorf("palette overlay missing %q:\n%s", want, palOut)
		}
	}
	for _, noise := range []string{"Jump to Tab ", "Overview Bento", "Synchronized", ": · "} {
		if strings.Contains(palOut, noise) {
			t.Errorf("palette overlay still contains noisy string %q:\n%s", noise, palOut)
		}
	}
	// Check flush-left section header (no extra 2-space indent inside card padding).
	cmds := rm.filteredPaletteCmds()
	mw := paletteModalWidth(w)
	iw := CardInnerWidth(mw, theme)
	rows, _ := rm.paletteDisplayRows(cmds, iw)
	if len(rows) == 0 || rows[0].cmdIdx != -1 || strings.HasPrefix(stripANSI(rows[0].text), "  ") {
		t.Fatalf("expected flush-left section header at row 0 (cmdIdx=-1), got cmdIdx=%d text=%q", rows[0].cmdIdx, stripANSI(rows[0].text))
	}

	// pgdown / pgup navigate and update paletteScroll through shared paletteDisplayRows.
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyPgDown})
	rm = mod.(ReportModel)
	if rm.paletteCur == 0 || rm.paletteScroll == 0 {
		t.Fatalf("expected pgdown to advance paletteCur and paletteScroll, got cur=%d scroll=%d", rm.paletteCur, rm.paletteScroll)
	}
	curAfterDown := rm.paletteCur
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyPgUp})
	rm = mod.(ReportModel)
	if rm.paletteCur >= curAfterDown {
		t.Fatalf("expected pgup to move cursor up from %d, got %d", curAfterDown, rm.paletteCur)
	}

	// Clicking a section header row (cmdIdx == -1) is a safe no-op; clicking a command row executes exact cmd!
	rm.paletteCur = 0
	rm.paletteScroll = 0
	viewRows := rm.paletteViewRows(bodyH)
	rows, curLine := rm.paletteDisplayRows(cmds, iw)
	scroll := rm.paletteScrollForCursor(rows, curLine, viewRows)
	vis := rows[scroll:minInt(len(rows), scroll+viewRows)]
	cardH := CardChromeRows(theme) + 2 + len(vis)
	topPad := paletteTopPad(cardH, bodyH)
	firstItemY := 4 + topPad + CardHeaderRows(theme) + 2
	clickX := ShellMarginCols(rm.width) + (w-mw)/2 + 6

	// Row 0 is "TABS 1–7" header -> clicking it keeps palette open.
	mod, _ = rm.Update(tea.MouseMsg{X: clickX, Y: firstItemY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if rm.overlay != overlayPalette {
		t.Fatalf("clicking section header row must not close palette, got overlay=%v", rm.overlay)
	}

	// Scroll down past TABS 1–7 and CONTROL PLANES so multiple headers precede the clicked command!
	for i := 0; i < 12; i++ {
		mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyDown})
		rm = mod.(ReportModel)
	}
	rows, curLine = rm.paletteDisplayRows(cmds, iw)
	scroll = rm.paletteScrollForCursor(rows, curLine, viewRows)
	vis = rows[scroll:minInt(len(rows), scroll+viewRows)]
	cardH = CardChromeRows(theme) + 2 + len(vis)
	topPad = paletteTopPad(cardH, bodyH)
	firstItemY = 4 + topPad + CardHeaderRows(theme) + 2

	settingsOff := -1
	for i, vr := range vis {
		if vr.cmdIdx >= 0 && cmds[vr.cmdIdx].id == "settings" {
			settingsOff = i
			break
		}
	}
	if settingsOff < 0 {
		t.Fatalf("expected 'settings' visible after scrolling down (scroll=%d viewRows=%d)", scroll, viewRows)
	}
	mod, _ = rm.Update(tea.MouseMsg{X: clickX, Y: firstItemY + settingsOff, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if rm.overlay != overlaySettings {
		t.Fatalf("clicking scrolled 'settings' row at offset %d must open overlaySettings, got %v", settingsOff, rm.overlay)
	}

	// Single filtered match uses singular "1 command".
	rm.setOverlay(overlayPalette)
	rm.paletteIn.SetValue("open-pager")
	singleOut := stripANSI(rm.renderPaletteOverlay(w, bodyH))
	if !strings.Contains(singleOut, "1 command") || strings.Contains(singleOut, "1 commands") {
		t.Fatalf("expected singular '1 command' in palette meta:\n%s", singleOut)
	}

	// Ctrl+C in Palette closes Palette first (does not quit), 2nd Ctrl+C quits macup.
	mod, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm = mod.(ReportModel)
	if rm.overlay != overlayNone || rm.quitting || cmd != nil {
		t.Fatalf("1st Ctrl+C in Palette must close Palette without quitting (ov=%v quitting=%v cmd=%v)", rm.overlay, rm.quitting, cmd != nil)
	}
	mod, cmd = rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm = mod.(ReportModel)
	if !rm.quitting || cmd == nil {
		t.Fatalf("2nd Ctrl+C after Palette closes must quit macup (quitting=%v cmd=%v)", rm.quitting, cmd != nil)
	}
}

func TestPolishDoctorCenteredConstrainedWidth(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rm := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 150, 34, ReportActions{})
	rm.doctorRep = DoctorReport{
		Healthy: 2,
		Checks: []DoctorCheck{
			{Name: "Homebrew", Status: state.StatusOK, Detail: "Homebrew 4.5.0 OK"},
			{Name: "Shell", Status: state.StatusOK, Detail: "zsh 5.9 OK"},
		},
	}
	w := 140
	mw := autopilotModalWidth(w)
	if mw >= w {
		t.Fatalf("expected autopilotModalWidth(%d) < %d, got %d", w, w, mw)
	}
	out := stripANSI(rm.renderDoctorOverlay(w, 26))
	lines := strings.Split(out, "\n")
	wantPad := strings.Repeat(" ", (w-mw)/2)
	if !strings.HasPrefix(lines[0], wantPad+"╭") {
		t.Fatalf("expected doctor overlay centered with %d-space left pad, got line 0: %q", len(wantPad), lines[0])
	}
}

func TestPolishSettingsClickOutsideCtrlCAndFooterHeight(t *testing.T) {
	origPrefs := ActiveUIPrefs()
	t.Cleanup(func() { SetUIPrefs(origPrefs) })

	theme := NewThemeWithIcons(ModeColor, IconNerd)
	baseCfg := config.Default()
	baseCfg.Theme = "auto"
	rm := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 130, 32, ReportActions{
		LoadSettings: func() AppSettings { return AppSettingsFromConfig(baseCfg) },
	})

	// 1. footerLinesForCursor() returns 4/3 so crossing Appearance -> Autopilot never jumps 1 row.
	rm.openSettings()
	if got := rm.settingsMod.footerLinesForCursor(); got != 4 {
		t.Fatalf("expected Appearance row footerLinesForCursor=4, got %d", got)
	}
	appView := rm.settingsMod.RenderOverlay(ShellWidth(rm.width), rm.bodyHeight())
	_, _, _, _, appH := extractOverlayBox(appView)

	// Move down to first non-Appearance row.
	for rm.settingsMod.isAppearanceRow(rm.settingsMod.cursor) {
		rm.settingsMod.HandleKey(tea.KeyMsg{Type: tea.KeyDown})
	}
	if got := rm.settingsMod.footerLinesForCursor(); got != 3 {
		t.Fatalf("expected non-Appearance row footerLinesForCursor=3, got %d", got)
	}
	otherView := rm.settingsMod.RenderOverlay(ShellWidth(rm.width), rm.bodyHeight())
	_, _, _, _, otherH := extractOverlayBox(otherView)
	if appH != otherH {
		t.Fatalf("expected identical Settings card height across Appearance (%d) and non-Appearance (%d) rows", appH, otherH)
	}

	// 2. Click outside overlaySettings reverts dirty theme preview & restores m.theme + paletteIn.
	rm.openSettings()
	initTheme := rm.settingsMod.Current().Theme
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRight}) // change theme -> dirty live preview
	rm = mod.(ReportModel)
	if !rm.settingsMod.dirty || rm.settingsMod.Current().Theme == initTheme {
		t.Fatalf("expected dirty preview after changing theme (dirty=%v cur=%q)", rm.settingsMod.dirty, rm.settingsMod.Current().Theme)
	}
	// Click outside left margin of centered modal (X=0, Y=1 is in top masthead, outside overlay rect).
	mod, _ = rm.Update(tea.MouseMsg{X: 0, Y: 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if rm.overlay != overlayNone {
		t.Fatalf("expected click outside to close overlaySettings, got %v", rm.overlay)
	}
	if rm.settingsMod.dirty || rm.settingsMod.Current().Theme != initTheme || ActiveUIPrefs().Theme != initTheme {
		t.Fatalf("click outside overlaySettings must revert preview to %q (dirty=%v cur=%q active=%q)", initTheme, rm.settingsMod.dirty, rm.settingsMod.Current().Theme, ActiveUIPrefs().Theme)
	}

	// 3. Ctrl+C in overlaySettings reverts dirty preview and quits macup cleanly.
	rm.openSettings()
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRight})
	rm = mod.(ReportModel)
	if !rm.settingsMod.dirty {
		t.Fatal("expected dirty preview before Ctrl+C")
	}
	mod, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm = mod.(ReportModel)
	if !rm.quitting || cmd == nil || rm.overlay != overlayNone {
		t.Fatalf("Ctrl+C in overlaySettings must quit cleanly (quitting=%v cmd=%v ov=%v)", rm.quitting, cmd != nil, rm.overlay)
	}
	if rm.settingsMod.dirty || ActiveUIPrefs().Theme != initTheme {
		t.Fatalf("Ctrl+C in overlaySettings must revert dirty preview to %q (dirty=%v active=%q)", initTheme, rm.settingsMod.dirty, ActiveUIPrefs().Theme)
	}
}

func TestPolishProvidersOverlayListHeightNarrowEmptyAndCtrlC(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rows := make([]ProviderRow, 15)
	for i := range rows {
		rows[i] = ProviderRow{
			ID:       fmt.Sprintf("prov-%02d", i),
			Name:     fmt.Sprintf("Provider %02d", i),
			Lane:     state.LaneToolchains,
			Autonomy: engine.AutonomySafe,
			Active:   true,
		}
	}
	ov := NewProvidersOverlay(rows, false, theme)

	// Shared listHeight on short bodyH=14 -> viewH=10, showInspector=true -> listH=5 (not hardcoded 10!).
	if got := ov.listHeight(14, theme); got != 5 {
		t.Fatalf("expected listHeight(14)=5, got %d", got)
	}
	for i := 0; i < 6; i++ {
		ov.HandleKey(tea.KeyMsg{Type: tea.KeyDown}, 14)
	}
	if ov.scroll == 0 {
		t.Fatalf("expected HandleKey with bodyH=14 to advance scroll at cursor=%d (listH=5), got scroll=0", ov.cursor)
	}

	// Hide LANE when iw < 62 (w=60 -> iw=56), show LANE when iw >= 62 (w=100).
	narrowOut := stripANSI(ov.Render(60, 22, theme))
	if strings.Contains(narrowOut, "LANE") {
		t.Fatalf("expected LANE column hidden when iw < 62:\n%s", narrowOut)
	}
	wideOut := stripANSI(ov.Render(100, 22, theme))
	if !strings.Contains(wideOut, "LANE") {
		t.Fatalf("expected LANE column visible when iw >= 62:\n%s", wideOut)
	}
	if !strings.Contains(wideOut, "Read-only · close to pick steps or open Settings") || strings.Contains(wideOut, "Toggle ad-hoc") {
		t.Fatalf("expected updated read-only inspector hint:\n%s", wideOut)
	}

	// Empty state clear/filter hint + footer [Esc] clear when query != "".
	ov.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}}, 22)
	for _, r := range "zzzz-nomatch" {
		ov.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, 22)
	}
	ov.HandleKey(tea.KeyMsg{Type: tea.KeyEnter}, 22)
	emptyOut := stripANSI(ov.Render(100, 22, theme))
	if !strings.Contains(emptyOut, "Press [Esc] to clear search") {
		t.Fatalf("expected clear search hint in empty state:\n%s", emptyOut)
	}
	footQuery := stripANSI(ov.RenderFooter(theme, 100))
	if !strings.Contains(footQuery, "clear") {
		t.Fatalf("expected footer [Esc] clear when query != \"\", got:\n%s", footQuery)
	}

	// Ctrl+C in ReportModel overlayProviders: cancels search first when searching, quits when idle!
	rm := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 100, 24, ReportActions{})
	rm.providersOv = NewProvidersOverlay(rows, false, theme)
	rm.setOverlay(overlayProviders)
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	rm = mod.(ReportModel)
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'p'}})
	rm = mod.(ReportModel)
	if !rm.providersOv.Searching() || rm.providersOv.Query() != "p" {
		t.Fatalf("expected providers search active with query 'p'")
	}
	mod, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm = mod.(ReportModel)
	if rm.quitting || cmd != nil || rm.overlay != overlayProviders || rm.providersOv.Searching() || rm.providersOv.Query() != "" {
		t.Fatalf("Ctrl+C while searching providers must cancel search without quitting (quitting=%v ov=%v searching=%v q=%q)",
			rm.quitting, rm.overlay, rm.providersOv.Searching(), rm.providersOv.Query())
	}
	// Second Ctrl+C while idle quits macup.
	mod, cmd = rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm = mod.(ReportModel)
	if !rm.quitting || cmd == nil {
		t.Fatalf("Ctrl+C while idle in providers overlay must quit macup (quitting=%v cmd=%v)", rm.quitting, cmd != nil)
	}
}

func TestPolishAutopilotLayoutWarnToastRunNowApplyAndCopyFeedback(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	snap := AutopilotSnapshot{
		Installed:   true,
		Loaded:      true,
		Mode:        "smart-apply",
		Cadence:     "every 6h",
		GuardsClear: true,
		Guards: []GuardRow{
			{ID: "power", Label: "Power & LPM", Value: "AC 100%", OK: true},
			{ID: "thermal", Label: "Thermal", Value: "nominal", OK: true},
			{ID: "network", Label: "Network", Value: "online", OK: true},
			{ID: "calls", Label: "Active calls", Value: "none", OK: true},
		},
		Staged: []state.StagedCask{
			{Token: "cursor", AppName: "Cursor", OldVer: "0.45", NewVer: "0.46"},
			{Token: "slack", AppName: "Slack", OldVer: "4.1", NewVer: "4.2"},
			{Token: "raycast", AppName: "Raycast", OldVer: "1.80", NewVer: "1.81"},
		},
	}

	// 1. 2-col guard matrix at mw=78 (>=72) and staged capped to 1 row when bodyH <= 16 (80x24 fit).
	am := NewAutopilotModel(snap, theme, false, AutopilotActions{})
	ov80 := stripANSI(am.RenderOverlay(78, 16))
	if !strings.Contains(ov80, "Power & LPM") || !strings.Contains(ov80, "+2 more staged") {
		t.Fatalf("expected 2-col guards & 1 staged + '+2 more staged' at 78x16:\n%s", ov80)
	}
	// Verify Power & LPM and Thermal share the same line (2-col layout at mw=78).
	foundTwoCol := false
	for _, ln := range strings.Split(ov80, "\n") {
		if strings.Contains(ln, "Power & LPM") && strings.Contains(ln, "Thermal") {
			foundTwoCol = true
			break
		}
	}
	if !foundTwoCol {
		t.Fatalf("expected 2-col guard layout at mw=78 (>=72):\n%s", ov80)
	}
	// Rollback scope note intact when 0 snapshots.
	if !strings.Contains(ov80, "Homebrew formulae") {
		t.Fatalf("expected 0-snapshot rollback scope note preserved:\n%s", ov80)
	}
	// Zero "flush" labels.
	if strings.Contains(strings.ToLower(ov80), "flush") {
		t.Fatalf("unexpected 'flush' label in Autopilot overlay:\n%s", ov80)
	}
	// 80x24 regression (w=76, bodyH=16) with 6 guards & cadence: strictly <= 16 lines with intact bottom border.
	snap6 := snap
	snap6.NextRun = "14:30"
	snap6.LastRun = "12m ago"
	snap6.Staged = nil
	snap6.Guards = append(append([]GuardRow(nil), snap.Guards...),
		GuardRow{ID: "disk", Label: "Disk free", Value: "120 GB", OK: true},
		GuardRow{ID: "load", Label: "System load", Value: "1.2", OK: true},
	)
	for _, tc := range []struct {
		name  string
		theme Theme
		wantB string
	}{
		{"color", theme, "╰"},
		{"ascii", NewTheme(ModeASCII), "+"},
	} {
		ov76 := stripANSI(NewAutopilotModel(snap6, tc.theme, false, AutopilotActions{}).RenderOverlay(76, 16))
		rawLines := strings.Split(ov76, "\n")
		if len(rawLines) > 16 {
			t.Fatalf("[%s] Autopilot 80x24 overlay rendered %d lines (> 16):\n%s", tc.name, len(rawLines), ov76)
		}
		trimmedLines := strings.Split(strings.TrimRight(ov76, "\n"), "\n")
		last := trimmedLines[len(trimmedLines)-1]
		if !strings.Contains(last, tc.wantB) {
			t.Fatalf("[%s] Autopilot 80x24 overlay missing bottom border %q on final line %q:\n%s", tc.name, tc.wantB, last, ov76)
		}
		if !strings.Contains(ov76, "Rollback:") {
			t.Fatalf("[%s] Autopilot 80x24 overlay dropped Rollback scope note:\n%s", tc.name, ov76)
		}
	}
	// Even with 3 staged + rollback + standalone status at 76x16, bottom border and Rollback stay intact.
	snapFull := snap6
	snapFull.Staged = snap.Staged
	snapFull.Rollbacks = []*state.RollbackRecord{{Kind: "cask", Name: "cursor", Status: "rolled_back"}}
	amFull := NewAutopilotModel(snapFull, theme, true, AutopilotActions{})
	amFull.setStatus("Autopilot paused", false)
	ovFull := stripANSI(amFull.RenderOverlay(76, 16))
	fullLines := strings.Split(ovFull, "\n")
	if len(fullLines) > 16 || !strings.Contains(fullLines[len(fullLines)-1], "╰") || !strings.Contains(ovFull, "Rollback:") {
		t.Fatalf("full Autopilot 80x24 overlay clipped (lines=%d):\n%s", len(fullLines), ovFull)
	}

	// 2. Suppress duplicate in-card status when !standalone, propagate statusWarn to Report toast,
	//    gate [r] run now on RunNow != nil, and Ctrl+C quits cleanly.
	rm := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 100, 30, ReportActions{
		PreloadedAutopilot: &snap,
		StartTask:          noopStartTask,
		Autopilot: AutopilotActions{
			Refresh: func() AutopilotSnapshot { return snap },
			SetMode: func(string) (string, error) { return "", errors.New("launchd busy") },
		},
	})
	rm.openAutopilot()
	footNoRunNow, _ := rm.renderOverlayFooter(100)
	if strings.Contains(stripANSI(footNoRunNow), "run now") {
		t.Fatalf("footer must hide [r] run now when RunNow == nil:\n%s", stripANSI(footNoRunNow))
	}
	if strings.Contains(stripANSI(footNoRunNow), "flush") || !strings.Contains(stripANSI(footNoRunNow), "apply") {
		t.Fatalf("footer must label U action as 'apply' (not 'flush'):\n%s", stripANSI(footNoRunNow))
	}
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	rm = mod.(ReportModel)
	if !rm.toastWarn || !strings.Contains(rm.toastText, "launchd busy") {
		t.Fatalf("expected statusWarn=true propagated to Report toast, got warn=%v text=%q", rm.toastWarn, rm.toastText)
	}
	ovWithStatus := stripANSI(rm.autopilotMod.RenderOverlay(96, 22))
	if strings.Contains(ovWithStatus, "launchd busy") {
		t.Fatalf("in-report (!standalone) Autopilot must suppress duplicate in-card status:\n%s", ovWithStatus)
	}
	mod, cmd := rm.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rm = mod.(ReportModel)
	if !rm.quitting || cmd == nil || rm.overlay != overlayNone {
		t.Fatalf("Ctrl+C in overlayAutopilot must quit macup cleanly (quitting=%v cmd=%v ov=%v)", rm.quitting, cmd != nil, rm.overlay)
	}

	// 3. Standalone Autopilot: toastMsg updates taskModal copy feedback, pluralStr on 1 update, RunNow gate.
	evCh := make(chan TaskEvent, 2)
	doneCh := make(chan struct{})
	defer close(doneCh)
	sa := NewAutopilotModel(snap, theme, true, AutopilotActions{
		FlushCandidates: func() []CachedUpgradeTarget {
			return []CachedUpgradeTarget{{Kind: "cask", Name: "cursor"}}
		},
		StartFlushTask: func(context.Context, []CachedUpgradeTarget) (*TaskHandle, error) {
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
	})
	sa.width, sa.height = 100, 30
	if strings.Contains(stripANSI(sa.View()), "run now") {
		t.Fatalf("standalone Autopilot must hide [r] run now when RunNow == nil")
	}
	mod, _ = sa.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'U'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	sa = mod.(AutopilotModel)
	if sa.taskModal == nil || sa.taskModal.req.Title != "Apply Cached Updates" {
		t.Fatalf("expected task title 'Apply Cached Updates', got %#v", sa.taskModal)
	}
	mod, _ = sa.Update(toastMsg{text: "✔ Copied error details", warn: false})
	sa = mod.(AutopilotModel)
	if sa.taskModal.copyNotice != "Copied error details" || sa.taskModal.copyWarn {
		t.Fatalf("expected toastMsg routed to taskModal.setCopyFeedback without checkmark prefix, got notice=%q warn=%v", sa.taskModal.copyNotice, sa.taskModal.copyWarn)
	}
	mod, _ = sa.Update(taskEventMsg{
		taskID: sa.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done: &TaskOutcome{
				Kind:        TaskUpgrade,
				BatchCached: &BatchCachedExecResult{Upgraded: []CachedUpgradeTarget{{Name: "cursor", Kind: "cask"}}},
			},
		},
	})
	sa = mod.(AutopilotModel)
	if sa.statusMsg != "Applied 1 cached update" {
		t.Fatalf("expected singular 'Applied 1 cached update', got %q", sa.statusMsg)
	}
}

func TestPolishNotesModalLoadingFallbackAndCompactHeight(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rm := NewReportModel(&state.RunRecord{Version: "6.4.0", Result: "ok"}, theme, 110, 36, ReportActions{})
	rm.setOverlay(overlayNotes)
	rm.notes.req = state.ReleaseNoteRequest{Name: "ripgrep", DisplayName: "ripgrep", NewVersion: "14.1.0"}
	rm.notes.loading = true

	bodyH := rm.bodyHeight() // 28
	loadBody := stripANSI(rm.renderNotesOverlay(ShellWidth(rm.width), bodyH))
	loadFoot := stripANSI(rm.renderNotesFooter(ShellWidth(rm.width)))
	if strings.Contains(loadBody, "Esc") || strings.Contains(loadFoot, "cancel fetch") || strings.Contains(loadFoot, "close") {
		t.Fatalf("loading notes must have single [Esc] cancel on footer-right only:\nbody:\n%s\nfoot:\n%s", loadBody, loadFoot)
	}
	if !strings.Contains(loadFoot, "Esc") || !strings.Contains(loadFoot, "cancel") {
		t.Fatalf("loading notes footer missing [Esc] cancel:\n%s", loadFoot)
	}
	_, _, _, _, loadCardH := extractOverlayBox(loadBody)
	if loadCardH >= bodyH-6 {
		t.Fatalf("expected compact content-sized loading card (cardH=%d << bodyH=%d)", loadCardH, bodyH)
	}

	// Fallback with URL: no duplicate body sentence & compact card height.
	rm.notes.loading = false
	rm.notes.result = state.ReleaseNoteResult{
		Status:         state.NotesStatusFallback,
		ChangelogURL:   "https://github.com/BurntSushi/ripgrep/releases",
		FallbackReason: "No inline notes published.",
	}
	fbBody := stripANSI(rm.renderNotesOverlay(ShellWidth(rm.width), bodyH))
	if strings.Contains(fbBody, "Press [o] to open in browser") {
		t.Fatalf("fallback body must not duplicate [o]/[y] footer hint:\n%s", fbBody)
	}
	_, _, _, _, fbCardH := extractOverlayBox(fbBody)
	if fbCardH >= bodyH-6 {
		t.Fatalf("expected compact content-sized fallback card (cardH=%d << bodyH=%d)", fbCardH, bodyH)
	}
}

func TestPolishRulesSnoozeTerminologyAndSharedClearQuarantine(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rules := state.NewRuleSet()
	rec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "warnings",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusWarn,
			DeferredCasks: []state.DeferredCask{{
				Cask:     "cursor",
				AppName:  "Cursor",
				Kind:     "cask",
				Old:      "0.45",
				New:      "0.46",
				Reason:   "quarantined after failed upgrade",
				RiskTags: []state.RiskTag{state.TagQuarantined},
			}},
		}},
	}
	rbRec := &state.RollbackRecord{
		Kind:      "cask",
		Name:      "cursor",
		OldVer:    "0.45",
		NewVer:    "0.46",
		Status:    "rolled_back",
		Timestamp: time.Now().Add(-time.Hour),
	}
	qEntry := state.QuarantineEntry{Key: "cask:cursor", Quarantined: true}
	apSnap := AutopilotSnapshot{
		Installed:   true,
		Mode:        "prefetch",
		Rollbacks:   []*state.RollbackRecord{rbRec},
		Quarantined: []state.QuarantineEntry{qEntry},
	}

	var clearedKeys []string
	rm := NewReportModel(rec, theme, 110, 32, ReportActions{
		PreloadedAutopilot: &apSnap,
		LoadRules:          func() *state.RuleSet { return rules },
		UpdateRules:        func(edit func(*state.RuleSet) error) error { return edit(rules) },
		PinItem:            func(string, string) (string, error) { return "ok", nil },
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
			if len(clearedKeys) > 0 {
				return []*state.RollbackRecord{rbRec}, nil
			}
			return []*state.RollbackRecord{rbRec}, []state.QuarantineEntry{qEntry}
		},
		ClearQuarantine: func(key string) error {
			clearedKeys = append(clearedKeys, key)
			return nil
		},
	})

	// 1. Snooze toast formats actual duration (1 day / 7 days / 30 days) and omits [Z] hint on Tab 3.
	rm.activeTab = tabAttention
	rm.applySnoozeRule("cask:cursor", "Cursor", time.Now().Add(24*time.Hour), "")
	if rm.toastText != "Snoozed Cursor for 1 day" {
		t.Fatalf("expected 'Snoozed Cursor for 1 day' without [Z] hint on Tab 3, got %q", rm.toastText)
	}
	rm.applySnoozeRule("cask:cursor", "Cursor", time.Now().Add(30*24*time.Hour), "")
	if rm.toastText != "Snoozed Cursor for 30 days" {
		t.Fatalf("expected 'Snoozed Cursor for 30 days' on Tab 3, got %q", rm.toastText)
	}
	rm.activeTab = tabApps
	rm.applySnoozeRule("cask:cursor", "Cursor", time.Now().Add(7*24*time.Hour), "")
	if !strings.Contains(rm.toastText, "for 7 days") || !strings.Contains(rm.toastText, "press [Z] on Attention") {
		t.Fatalf("expected 7 days + [Z] hint when snoozing from Tab 6, got %q", rm.toastText)
	}
	rules.ClearSnooze("cask:cursor")
	rm.refreshDigestPreserveResolved()

	// 2. Plain-English pin prompts (no toggle ignore_casks / toggle ignore_apps).
	rm.startUnifiedPinPrompt("cask", "Casks", "cursor")
	if !strings.Contains(rm.confirm.prompt, "skip cask in future runs") || strings.Contains(rm.confirm.prompt, "ignore_casks") {
		t.Fatalf("expected plain-English cask pin prompt, got %q", rm.confirm.prompt)
	}
	rm.startUnifiedPinPrompt("app", "Apps", "Cursor")
	if !strings.Contains(rm.confirm.prompt, "ignore app in audits") || strings.Contains(rm.confirm.prompt, "ignore_apps") {
		t.Fatalf("expected plain-English app pin prompt, got %q", rm.confirm.prompt)
	}
	rm.confirm = confirmState{}

	// 3. Rollback overlay: APFS snapshot (not APFS CoW) + singular "1 snapshot" & "1 quarantined package".
	rm.openRollbackInspector("")
	rbOut := stripANSI(rm.renderRollbackOverlay(ShellWidth(rm.width), rm.bodyHeight()))
	if !strings.Contains(rbOut, "APFS snapshot") || strings.Contains(rbOut, "APFS CoW") {
		t.Fatalf("expected 'APFS snapshot' (not 'APFS CoW') in Rollback overlay:\n%s", rbOut)
	}
	if !strings.Contains(rbOut, "1 snapshot") || strings.Contains(rbOut, "1 snapshots") {
		t.Fatalf("expected singular '1 snapshot' via pluralStr:\n%s", rbOut)
	}
	if !strings.Contains(rbOut, "1 quarantined package") || strings.Contains(rbOut, "package(s)") {
		t.Fatalf("expected singular '1 quarantined package' via pluralStr:\n%s", rbOut)
	}

	// 4. Shared clearQuarantineInMemory via Rollback [u] strips TagQuarantined from DeferredCasks,
	//    autopilotSnap.Quarantined, and AttentionItems, and survives refreshDigestPreserveResolved!
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	rm = mod.(ReportModel)
	if len(clearedKeys) != 1 || clearedKeys[0] != "cask:cursor" {
		t.Fatalf("expected ClearQuarantine('cask:cursor'), got %v", clearedKeys)
	}
	if len(rm.autopilotSnap.Quarantined) != 0 {
		t.Fatalf("expected autopilotSnap.Quarantined cleared, got %+v", rm.autopilotSnap.Quarantined)
	}
	if slices.Contains(rm.rec.Steps[0].DeferredCasks[0].RiskTags, state.TagQuarantined) {
		t.Fatalf("expected TagQuarantined stripped from DeferredCasks, got %+v", rm.rec.Steps[0].DeferredCasks[0].RiskTags)
	}
	if rm.digest.AttentionItems[0].Quarantined {
		t.Fatal("expected AttentionItem.Quarantined cleared")
	}
	rm.refreshDigestPreserveResolved()
	if rm.digest.AttentionItems[0].Quarantined {
		t.Fatal("cleared quarantine must not reappear after refreshDigestPreserveResolved")
	}

	// 5. Same shared clearQuarantineInMemory path via Attention [f] quick-fix!
	rm.rec.Steps[0].DeferredCasks[0].RiskTags = []state.RiskTag{state.TagQuarantined}
	rm.autopilotSnap.Quarantined = []state.QuarantineEntry{qEntry}
	rm.refreshDigestPreserveResolved()
	if !rm.digest.AttentionItems[0].Quarantined {
		t.Fatal("expected re-quarantined AttentionItem before [f] test")
	}
	rm.closeOverlay()
	rm.activeTab = tabAttention
	rm.attnCursor = 0
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
	rm = mod.(ReportModel)
	if slices.Contains(rm.rec.Steps[0].DeferredCasks[0].RiskTags, state.TagQuarantined) || rm.digest.AttentionItems[0].Quarantined || len(rm.autopilotSnap.Quarantined) != 0 {
		t.Fatalf("Attention [f] must clear quarantine everywhere in memory (tags=%v itemQ=%v apQ=%d)",
			rm.rec.Steps[0].DeferredCasks[0].RiskTags, rm.digest.AttentionItems[0].Quarantined, len(rm.autopilotSnap.Quarantined))
	}
}
