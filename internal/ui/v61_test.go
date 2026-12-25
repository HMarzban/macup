package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestV61GlobalDoctorAndSettingsSyncNotice(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{Version: "6.1.0", Result: "ok", DurationSec: 4}
	doctorCalls := 0
	autopilotLoads := 0
	initial := AppSettingsFromConfig(nil)

	rm := NewReportModel(rec, theme, 120, 36, ReportActions{
		RunDoctor: func() DoctorReport {
			doctorCalls++
			return DoctorReport{
				Checks: []DoctorCheck{
					{Name: "PATH shadowing", Status: state.StatusWarn, Detail: "node shadowed by /usr/local/bin/node", Fix: "check PATH order"},
				},
				Warnings:   1,
				DurationMs: 120,
			}
		},
		LoadSettings: func() AppSettings { return initial },
		SaveSettings: func(s AppSettings) (string, error) {
			return "✔ Saved config.toml & synced LaunchAgent (smart-apply)", nil
		},
		Autopilot: AutopilotActions{
			Refresh: func() AutopilotSnapshot {
				autopilotLoads++
				return AutopilotSnapshot{Mode: "smart-apply", Installed: true}
			},
		},
	})

	// 1. Global 'D' opens Doctor overlay and dispatches RunDoctor!
	var mod tea.Model = rm
	var cmd tea.Cmd
	mod, cmd = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}})
	rm = mod.(ReportModel)
	if rm.overlay != overlayDoctor || cmd == nil {
		t.Fatalf("expected 'D' to open Doctor overlay and return async cmd (overlay=%v cmd=%v)", rm.overlay, cmd != nil)
	}
	msg := cmd()
	mod, _ = mod.Update(msg)
	rm = mod.(ReportModel)
	if doctorCalls != 1 || !strings.Contains(stripANSI(rm.View()), "PATH shadowing") {
		t.Fatalf("expected Doctor overlay to render check output (calls=%d)", doctorCalls)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	if rm.overlay == overlayDoctor {
		t.Fatal("expected Esc to close Doctor overlay")
	}

	// 2. Settings Studio save surfaces custom LaunchAgent sync notice & refreshes AutopilotSnapshot!
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'S'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	rm = mod.(ReportModel)
	if !strings.Contains(rm.toastText, "synced LaunchAgent") {
		t.Fatalf("expected Settings save toast to include LaunchAgent sync notice, got %q", rm.toastText)
	}
	if autopilotLoads == 0 || rm.autopilotSnap == nil || rm.autopilotSnap.Mode != "smart-apply" {
		t.Fatalf("expected Settings save to refresh autopilotSnap (loads=%d snap=%+v)", autopilotLoads, rm.autopilotSnap)
	}
}

func TestV61AttentionSecurityRollbackTagsAndGuards(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{
		Version: "6.1.0",
		Result:  "failed",
		Steps: []state.StepRecord{
			{
				ID:        "brew-upgrade",
				ShortName: "Brew upgrade",
				Status:    state.StatusFail,
				Problems: []state.Problem{
					{Severity: state.StatusFail, Message: "sha256 checksum mismatch downloading docker"},
					{Severity: state.StatusFail, Message: "cursor: TeamID changed (TEAM1 -> TEAM2) — rolled back automatically"},
					{Severity: state.StatusWarn, Message: "HTTP 403 Cloudflare challenge fetching figma"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "futureapp", Old: "1.0", New: "2.0", MinMacOS: "28", Reason: "Requires macOS 28+", Cached: true},
				},
			},
			{
				ID:        "macos-updates",
				ShortName: "macOS updates",
				Status:    state.StatusWarn,
				MacOSUpdates: []state.MacOSUpdate{
					{Name: "macOS Background Security Improvement", Label: "macOS_BSI_27.2", IsBSI: true},
					{Name: "Command Line Tools for Xcode", Version: "16.4", Label: "Command Line Tools for Xcode-16.4", IsCLT: true},
				},
			},
		},
	}

	rbRecs := []*state.RollbackRecord{
		{ID: "rb-1", Kind: "cask", Name: "cursor", OldVer: "1.0", NewVer: "2.0", Status: "rolled_back", Timestamp: time.Now()},
	}
	rm := NewReportModel(rec, theme, 122, 36, ReportActions{
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) { return rbRecs, nil },
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) {
			return nil, &RetryExecResult{StepIDs: stepIDs}
		},
		BuildDeferredItemUpgradeExec: func(appName, pkg, kind string) (tea.ExecCommand, *DeferredUpgradeExecResult) {
			return nil, &DeferredUpgradeExecResult{Cask: pkg, Kind: kind}
		},
	})
	rm.activeTab = tabAttention

	items := rm.visibleAttentionItems()
	if len(items) < 6 {
		t.Fatalf("expected 6 attention items, got %d", len(items))
	}
	// TeamID security rollback MUST be pinned at index 0!
	if !items[0].TeamIDMismatch || !items[0].AutoRolledBack || items[0].PackageName != "cursor" {
		t.Fatalf("expected team-id! auto-rollback pinned first for cursor, got %+v", items[0])
	}
	// CachedReadyCount MUST exclude macOS XX+ incompatible items!
	if rm.digest.CachedReadyCount != 0 {
		t.Fatalf("expected CachedReadyCount=0 when only cached item requires newer macOS, got %d", rm.digest.CachedReadyCount)
	}

	// Render Tab 3 view and verify security rollback banner & tags.
	view := stripANSI(rm.View())
	for _, want := range []string{"team-id!", "SECURITY ROLLBACK", "sha256!", "http 403", "macOS 28+", "BSI", "CLT"} {
		if !strings.Contains(view, want) {
			t.Errorf("expected Tab 3 Attention view to contain %q", want)
		}
	}

	// Pressing 'r' on team-id! item MUST show danger confirmation!
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmRetry || !strings.Contains(rm.confirm.prompt, "Signing identity changed!") {
		t.Fatalf("expected danger confirmation prompt on team-id! retry, got kind=%v prompt=%q", rm.confirm.kind, rm.confirm.prompt)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)

	// Pressing Enter on team-id! auto-rolled-back item opens Rollback Inspector filtered to cursor!
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rm = mod.(ReportModel)
	if rm.overlay != overlayRollback || rm.rollbackFilter != "cursor" {
		t.Fatalf("expected Enter on team-id! item to open Rollback Inspector for cursor (overlay=%v filter=%q)", rm.overlay, rm.rollbackFilter)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)

	// Pressing 'u' on macOS 28+ item MUST NOT trigger confirmDeferredUpgrade!
	for i, it := range items {
		if it.MinMacOS != "" {
			rm.attnCursor = i
			break
		}
	}
	mod = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmNone {
		t.Fatalf("expected 'u' on macOS XX+ item to be blocked, got confirm=%v", rm.confirm.kind)
	}

	// macOS CLT/BSI items MUST carry copyable `sudo softwareupdate -i "<label>"` fix command!
	foundSWU := false
	for _, it := range items {
		if it.IsCLT && len(it.FixCommands) > 0 && strings.Contains(it.FixCommands[0], `sudo softwareupdate -i "Command Line Tools for Xcode-16.4"`) {
			foundSWU = true
		}
	}
	if !foundSWU {
		t.Fatalf("expected copyable sudo softwareupdate -i command on CLT AttentionItem")
	}

	// Tab 1 Overview MUST render normalized "macOS 28+" pill and NEVER dead "u upgrade" for OS-gated items!
	rm.activeTab = tabOverview
	ov := stripANSI(rm.View())
	if !strings.Contains(ov, "macOS 28+") || strings.Contains(ov, "u upgrade") {
		t.Fatalf("expected Overview to render normalized macOS 28+ and hide dead u upgrade:\n%s", ov)
	}
}

func TestV61AppsTabMDMRosettaResponsiveAndASCII(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "CrowdStrike", Path: "/Applications/Falcon.app", Version: "7.0", HomebrewCask: "falcon", UpdateSource: "mdm", MDMManaged: true},
		{Name: "OldIntelApp", Path: "/Applications/Utilities/OldIntelApp.app", Version: "2.1", HomebrewCask: "old-intel", UpdateSource: "sparkle", RosettaOnly: true, ARM64CaskAvailable: true},
		{Name: "ScratchPad", Path: "/Users/test/Applications/ScratchPad.app", Version: "1.0", UpdateSource: "untracked"},
	}
	rec := &state.RunRecord{Version: "6.1.0", Result: "ok"}

	// 1. Standard 118-col (5 cols): APPLICATION | INSTALLED | SOURCE | UPDATE | HOMEBREW CASK + bottom inspector strip!
	rm := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 118, 36, ReportActions{PreloadedApps: apps})
	rm.activeTab = tabApps
	v5 := stripANSI(rm.View())
	for _, want := range []string{"APPLICATION", "INSTALLED", "SOURCE", "UPDATE", "HOMEBREW CASK", "arm64", "untracked", "Managed by MDM/IT"} {
		if !strings.Contains(v5, want) {
			t.Errorf("expected 118-col Tab 6 view to contain %q", want)
		}
	}

	// 2. Pressing Space or 'a' on MDM row shows MDM toast and NEVER selects it!
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	rm = mod.(ReportModel)
	if len(rm.appsSelected) != 0 || !strings.Contains(rm.toastText, "MDM/IT") {
		t.Fatalf("MDM row must never be selectable; selected=%v toast=%q", rm.appsSelected, rm.toastText)
	}
	// Pressing 'A' (select all) selects ONLY adoptable non-MDM rows (old-intel), never falcon!
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'A'}})
	rm = mod.(ReportModel)
	if rm.appsSelected["falcon"] || !rm.appsSelected["old-intel"] {
		t.Fatalf("expected 'A' to select only old-intel and skip MDM falcon, got %v", rm.appsSelected)
	}

	// 3. Narrow 84-col (4 cols): drops INSTALLED, keeps SOURCE!
	rm84 := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconNerd), 84, 30, ReportActions{PreloadedApps: apps})
	rm84.activeTab = tabApps
	v4 := stripANSI(rm84.View())
	if strings.Contains(v4, "INSTALLED") || !strings.Contains(v4, "SOURCE") {
		t.Errorf("expected 84-col Tab 6 to hide INSTALLED and show SOURCE")
	}

	// 4. Compact 62-col (3 cols) in ModeASCII (--plain): drops INSTALLED & SOURCE and contains ZERO non-7-bit bytes!
	rm62 := NewReportModel(rec, NewTheme(ModeASCII), 62, 26, ReportActions{PreloadedApps: apps})
	rm62.activeTab = tabApps
	rm62.appsCursor = 1 // Rosetta app inspector
	v3 := rm62.View()
	if strings.Contains(v3, "INSTALLED") || strings.Contains(v3, "SOURCE") {
		t.Errorf("expected 62-col Tab 6 to render 3-column compact layout")
	}
	for i := 0; i < len(v3); i++ {
		if v3[i] > 0x7f {
			t.Fatalf("ModeASCII Tab 6 output contains non-7-bit byte 0x%02x near %q", v3[i], v3[maxInt(0, i-12):minInt(len(v3), i+12)])
		}
	}
}

func TestV61LiveDAGFetchElapsedTimer(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	now := time.Now()
	since := map[string]time.Time{
		"fastpkg": now.Add(-4 * time.Second),
		"medpkg":  now.Add(-15 * time.Second),
		"slowpkg": now.Add(-42 * time.Second),
	}
	out := formatActiveProgressItems([]string{"fastpkg", "medpkg", "slowpkg"}, since, now, 80, theme)
	plain := stripANSI(out)
	if strings.Contains(plain, "fastpkg (") {
		t.Errorf("items <=10s should not show elapsed timer: %q", plain)
	}
	if !strings.Contains(plain, "medpkg (15s)") {
		t.Errorf("expected medpkg (15s) in %q", plain)
	}
	if !strings.Contains(plain, "slowpkg (42s)") {
		t.Errorf("expected slowpkg (42s) in %q", plain)
	}

	// Verify TUIModel preserves start times across EventStepProgress updates.
	steps := []*engine.Step{{ID: "brew-upgrade", ShortName: "Brew upgrade", Lane: state.LaneBrew}}
	m := NewTUIModel(TUIConfig{Theme: theme, Steps: steps})
	var mod tea.Model = m
	mod, _ = mod.Update(engineEventMsg(engine.Event{
		Kind:     engine.EventStepProgress,
		StepID:   "brew-upgrade",
		Progress: &engine.Progress{Current: 1, Total: 4, Label: "Downloading", Active: []string{"docker"}},
	}))
	m = mod.(TUIModel)
	firstTS := m.rowByID["brew-upgrade"].ActiveSince["docker"]
	if firstTS.IsZero() {
		t.Fatal("expected ActiveSince to record start timestamp for docker")
	}
	time.Sleep(15 * time.Millisecond)
	mod, _ = mod.Update(engineEventMsg(engine.Event{
		Kind:     engine.EventStepProgress,
		StepID:   "brew-upgrade",
		Progress: &engine.Progress{Current: 2, Total: 4, Label: "Downloading", Active: []string{"docker", "node"}},
	}))
	m = mod.(TUIModel)
	if !m.rowByID["brew-upgrade"].ActiveSince["docker"].Equal(firstTS) {
		t.Fatal("expected existing active item timestamp to be preserved across progress events")
	}
	if m.rowByID["brew-upgrade"].ActiveSince["node"].IsZero() {
		t.Fatal("expected newly active item to receive start timestamp")
	}

	// Verify ModeASCII Live DAG footers emit pure 7-bit ASCII (zero UTF-8 ellipses) and hide Enter drawer on >=BPWide.
	mASCII := NewTUIModel(TUIConfig{Theme: NewTheme(ModeASCII), Steps: steps})
	mASCII.cancelling = true
	for i, b := range []byte(mASCII.footerBar(100)) {
		if b > 0x7f {
			t.Fatalf("ModeASCII cancelling footer contains non-7-bit byte 0x%02x at %d", b, i)
		}
	}
	mASCII.cancelling = false
	mASCII.finalizing = true
	for i, b := range []byte(mASCII.footerBar(100)) {
		if b > 0x7f {
			t.Fatalf("ModeASCII finalizing footer contains non-7-bit byte 0x%02x at %d", b, i)
		}
	}
	mASCII.finalizing = false
	if strings.Contains(mASCII.footerBar(BPWide+10), "drawer") {
		t.Fatal("wide Live DAG footer (>=BPWide) must hide dead Enter drawer hint")
	}

	// Verify Doctor overlay keeps top title pinned when scrolled inside a short viewport!
	var checks []DoctorCheck
	for i := 0; i < 14; i++ {
		checks = append(checks, DoctorCheck{Name: "Check", Status: state.StatusOK, Detail: "Healthy line"})
	}
	rmDoc := NewReportModel(&state.RunRecord{Version: "6.1.0", Result: "ok"}, theme, 100, 18, ReportActions{})
	rmDoc.setOverlay(overlayDoctor)
	rmDoc.doctorRep = DoctorReport{Checks: checks, Healthy: 14}
	rmDoc.docScroll = 4
	docView := stripANSI(rmDoc.renderDoctorOverlay(96, 12))
	if !strings.Contains(docView, "macup doctor") {
		t.Fatalf("expected Doctor overlay title to remain pinned while scrolled:\n%s", docView)
	}
}

func TestStepsLogsScrollAndScopeCopy(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	// 1. Tab 4 expanded-row scroll math keeps selected step visible without bottom-pinning jitter.
	manySteps := make([]state.StepRecord, 25)
	for i := range manySteps {
		manySteps[i] = state.StepRecord{
			Index: i + 1, ID: fmt.Sprintf("step-%02d", i+1), ShortName: fmt.Sprintf("Step %02d", i+1),
			Lane: state.LaneToolchains, Status: state.StatusOK, DurationSec: 1,
			Details:  []string{"d1", "d2", "d3", "d4", "d5"},
			LogLines: []string{"l1", "l2", "l3", "l4", "l5", "l6", "l7", "l8", "l9", "l10", "l11", "l12", "l13", "l14", "l15", "l16", "l17", "l18", "l19", "l20"},
		}
	}
	rmBig := NewReportModel(&state.RunRecord{Version: "6.1.1", Result: "ok", DurationSec: 25, Steps: manySteps}, theme, 120, 26, ReportActions{})
	rmBig.activeTab = tabSteps
	var rmod tea.Model = rmBig
	rmod, _ = rmod.Update(tea.KeyMsg{Type: tea.KeyEnter}) // expand step 0 (+5 detail lines)
	for i := 0; i < 6; i++ {
		rmod, _ = rmod.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	rmBig = rmod.(ReportModel)
	if rmBig.stepScroll == 0 {
		t.Fatal("expected Tab 4 stepScroll > 0 after moving past expanded step 0 with waterfall visible")
	}
	prevStepScroll := rmBig.stepScroll
	rmod, _ = rmBig.Update(tea.KeyMsg{Type: tea.KeyUp})
	rmBig = rmod.(ReportModel)
	if rmBig.stepScroll != prevStepScroll {
		t.Fatalf("Tab 4 upward step nav jittered stepScroll: got %d, want %d", rmBig.stepScroll, prevStepScroll)
	}
	// Expanding the selected step near viewport bottom advances stepScroll to reveal its drawer cleanly.
	rmod, _ = rmBig.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rmBig = rmod.(ReportModel)
	if rmBig.stepScroll <= prevStepScroll {
		t.Fatalf("expected expanding bottom-area Tab 4 row to advance stepScroll (%d -> %d)", prevStepScroll, rmBig.stepScroll)
	}

	// 2. Tab 5 Logs: sidebar overflow scroll cue + independent left/right mouse-wheel routing.
	rmBig.activeTab = tabLogs
	logsView := stripANSI(rmBig.View())
	if !strings.Contains(logsView, "/26") {
		t.Fatalf("expected Tab 5 Logs sidebar scroll range cue (/26) in overflowing sidebar")
	}
	leftX := ShellMarginCols(120) + 10
	rightX := ShellMarginCols(120) + 60
	rmod, _ = rmBig.Update(tea.MouseMsg{X: leftX, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	rmBig = rmod.(ReportModel)
	if rmBig.logSideScroll != 1 || rmBig.logScroll != 0 {
		t.Fatalf("wheel over Tab 5 left sidebar: logSideScroll=%d logScroll=%d, want 1 / 0", rmBig.logSideScroll, rmBig.logScroll)
	}
	rmod, _ = rmBig.Update(tea.MouseMsg{X: rightX, Y: 10, Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	rmBig = rmod.(ReportModel)
	if rmBig.logSideScroll != 1 || rmBig.logScroll != 1 {
		t.Fatalf("wheel over Tab 5 right pane: logSideScroll=%d logScroll=%d, want 1 / 1", rmBig.logSideScroll, rmBig.logScroll)
	}

	// 3. Status cache scope & mas/other pending count (no empty "()") + Rollback & Autopilot scope copy.
	stPlain := RenderStatusCard(StatusCardInput{
		Pending: &state.PendingStatus{CheckedAt: time.Now().Add(-5 * time.Minute), Mode: "prefetch", TotalPending: 2},
		Mode:    "prefetch",
	}, NewTheme(ModeASCII), 78)
	if strings.Contains(stPlain, "()") || !strings.Contains(stPlain, "2 App Store/other") || !strings.Contains(stPlain, "Cached: Brew") {
		t.Fatalf("unexpected mas-only StatusCard output:\n%s", stPlain)
	}
	rbPlain := RenderRollbackCard(nil, nil, NewTheme(ModeASCII), 78)
	if !strings.Contains(rbPlain, "Homebrew formulae") || !strings.Contains(rbPlain, "self-manage") {
		t.Fatalf("expected rollback scope copy in empty RollbackCard:\n%s", rbPlain)
	}
	apPlain := RenderAutopilotCard(AutopilotSnapshot{Installed: true, Mode: "smart-apply"}, NewTheme(ModeASCII), 78)
	if !strings.Contains(apPlain, "Homebrew formulae") {
		t.Fatalf("expected rollback scope copy in AutopilotCard:\n%s", apPlain)
	}
	am := NewAutopilotModel(AutopilotSnapshot{Installed: true, Mode: "smart-apply"}, theme, false, AutopilotActions{})
	if apOv := stripANSI(am.RenderOverlay(100, 28)); !strings.Contains(apOv, "Homebrew formulae") || !strings.Contains(apOv, "self-manage") {
		t.Fatalf("expected rollback scope copy in Autopilot overlay:\n%s", apOv)
	}
}

func TestIconsDagAndRollbackToast(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	// 1. IconSet.Group precedence: Cargo crates -> Rust (not Go), pnpm before npm, VSCodium/Kiro/Positron -> editor,
	//    and word-bounded Go matching never hijacks Django / Google Cloud / Hugo.
	ic := NerdIcons()
	goIc := ic.Step("go-tools", state.LaneToolchains)
	if got, rust := ic.Group("Cargo crates"), ic.Step("rust", state.LaneToolchains); got != rust || got == goIc {
		t.Fatalf("IconSet.Group(\"Cargo crates\") = %q, want rust %q (not go %q)", got, rust, goIc)
	}
	for _, nonGo := range []string{"Django", "Google Cloud", "Hugo", "MongoDB"} {
		if got := ic.Group(nonGo); got == goIc {
			t.Errorf("IconSet.Group(%q) hijacked by go-tools icon %q", nonGo, goIc)
		}
	}
	for _, isGo := range []string{"Go", "Go tools", "go-tools", "Golang"} {
		if got := ic.Group(isGo); got != goIc {
			t.Errorf("IconSet.Group(%q) = %q, want go-tools icon %q", isGo, got, goIc)
		}
	}
	icCopy := NerdIcons()
	icCopy.steps = map[string]string{"pnpm-global": "P", "brew-npm": "N"}
	if got := icCopy.Group("pnpm global"); got != "P" {
		t.Fatalf("IconSet.Group(\"pnpm global\") matched %q, want pnpm-global before npm", got)
	}
	for _, ed := range []string{"VSCodium extensions", "Kiro extensions", "Positron extensions", "Windsurf extensions", "Antigravity extensions"} {
		if got, want := ic.Group(ed), ic.Step("editor-extensions", state.LaneToolchains); got != want {
			t.Errorf("IconSet.Group(%q) = %q, want editor icon %q", ed, got, want)
		}
	}
	prefSet := make(map[string]bool, len(preferredGroupOrder))
	for _, g := range preferredGroupOrder {
		prefSet[g] = true
	}
	if prefSet["Yarn (global)"] {
		t.Fatal("preferredGroupOrder still contains typo \"Yarn (global)\"")
	}
	for _, want := range []string{"Yarn global", "Deno", "pnpm global", "macOS CLT", "Windsurf extensions", "Antigravity extensions", "VSCodium extensions", "VS Code Insiders extensions", "Kiro extensions", "Positron extensions"} {
		if !prefSet[want] {
			t.Errorf("preferredGroupOrder missing %q", want)
		}
	}

	// 2. Live DAG persistent dagScroll upward nav, first-running auto-follow (preferring brew-upgrade), wide Enter -> fullLog.
	dagSteps := make([]*engine.Step, 22)
	dagSteps[0] = &engine.Step{ID: "brew-update", ShortName: "Brew update", Name: "Brew update", Lane: state.LaneBrew}
	dagSteps[1] = &engine.Step{ID: "brew-upgrade", ShortName: "Brew upgrade", Name: "Brew upgrade", Lane: state.LaneBrew}
	for i := 2; i < len(dagSteps); i++ {
		dagSteps[i] = &engine.Step{ID: fmt.Sprintf("tool-%02d", i), ShortName: fmt.Sprintf("Tool %02d", i), Name: fmt.Sprintf("Tool %02d", i), Lane: state.LaneToolchains}
	}
	evCh := make(chan engine.Event)
	close(evCh)
	tm := NewTUIModel(TUIConfig{Theme: theme, Steps: dagSteps, Events: evCh})
	var tmod tea.Model = tm
	tmod, _ = tmod.Update(tea.WindowSizeMsg{Width: 140, Height: 22})
	tmod, _ = tmod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "brew-upgrade"}))
	tmod, _ = tmod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "tool-15"}))
	tm = tmod.(TUIModel)
	if tm.cursor != 1 {
		t.Fatalf("auto-follow must prefer running brew-upgrade (idx 1), got cursor=%d", tm.cursor)
	}
	tmod, _ = tmod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepDone, StepID: "brew-upgrade", Record: &state.StepRecord{Status: state.StatusOK}}))
	tmod, _ = tmod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "tool-05"}))
	tm = tmod.(TUIModel)
	if tm.cursor != 5 {
		t.Fatalf("auto-follow must track first running step (idx 5) instead of last (15), got cursor=%d", tm.cursor)
	}
	tmod, _ = tmod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	tm = tmod.(TUIModel)
	bottomScroll := tm.dagScroll
	if bottomScroll == 0 {
		t.Fatal("expected dagScroll > 0 at bottom of 22-step list in 22-row viewport")
	}
	tmod, _ = tmod.Update(tea.KeyMsg{Type: tea.KeyUp})
	tm = tmod.(TUIModel)
	if tm.dagScroll != bottomScroll {
		t.Fatalf("scrolling upward 1 row should NOT bottom-pin/jitter dagScroll: got %d, want %d", tm.dagScroll, bottomScroll)
	}
	wideFoot := stripANSI(tm.footerBar(BPWide + 10))
	if !strings.Contains(wideFoot, "Enter") || !strings.Contains(wideFoot, "full-log") || strings.Contains(wideFoot, "drawer") {
		t.Fatalf("wide Live DAG footer mismatch: %q", wideFoot)
	}
	tmod, _ = tmod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	tm = tmod.(TUIModel)
	if !tm.fullLog {
		t.Fatal("expected Enter in splitWide Live DAG mode to open fullLog")
	}

	// 3. Tab 2 non-Brew 'b' shows explicit offline rollback scope toast; Brew formula opens Rollback Inspector.
	chgRec := &state.RunRecord{
		Version: "6.1.1", Result: "ok", TotalChanges: 2, DurationSec: 12,
		Steps: []state.StepRecord{
			{Index: 1, ID: "brew-upgrade", ShortName: "Brew upgrade", Lane: state.LaneBrew, Status: state.StatusOK, DurationSec: 8,
				Changes: []state.Change{{Group: "Formulae", Name: "ripgrep", Display: "ripgrep 14.0 -> 14.1"}}},
			{Index: 2, ID: "rust", ShortName: "Rust", Lane: state.LaneToolchains, Status: state.StatusOK, DurationSec: 4,
				Changes: []state.Change{{Group: "Cargo crates", Name: "bat", Display: "bat 0.24 -> 0.25"}}},
		},
	}
	rmChg := NewReportModel(chgRec, theme, 120, 32, ReportActions{
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) { return nil, nil },
	})
	rmChg.activeTab = tabChanges
	for i, r := range rmChg.chgRows {
		if !r.isGroup && r.group == "Cargo crates" {
			rmChg.chgCursor = i
			break
		}
	}
	var rmod tea.Model = rmChg
	rmod, _ = rmod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	rmChg = rmod.(ReportModel)
	wantToast := "Offline rollback covers Homebrew formulae & pure-.app casks only"
	if rmChg.overlay == overlayRollback || rmChg.toastText != wantToast {
		t.Fatalf("Tab 2 non-Brew 'b': overlay=%v toast=%q, want none / %q", rmChg.overlay, rmChg.toastText, wantToast)
	}
	for i, r := range rmChg.chgRows {
		if !r.isGroup && r.group == "Formulae" {
			rmChg.chgCursor = i
			break
		}
	}
	rmod, _ = rmChg.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'b'}})
	rmChg = rmod.(ReportModel)
	if rmChg.overlay != overlayRollback {
		t.Fatal("expected Tab 2 Brew formula 'b' to open Rollback Inspector")
	}
}

func TestHistoryDiffModeKeyboardScrollAndHumanAge(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	runs := make([]*state.RunRecord, 10)
	for i := range runs {
		runs[i] = &state.RunRecord{
			Version:      "6.1.1",
			Start:        now.Add(-time.Duration(i*6) * time.Hour),
			DurationSec:  12,
			Result:       "ok",
			TotalChanges: 3,
			Steps: []state.StepRecord{
				{
					Index: 1, ID: "brew-upgrade", ShortName: "Brew upgrade", Lane: state.LaneBrew, Status: state.StatusOK,
					Changes: []state.Change{
						{Group: "Formulae", Name: fmt.Sprintf("pkg-a-%d", i), Display: fmt.Sprintf("pkg-a-%d 1.0 -> 1.1", i)},
						{Group: "Casks", Name: fmt.Sprintf("app-b-%d", i), Display: fmt.Sprintf("app-b-%d 2.0 -> 2.1", i)},
						{Group: "Rust", Name: fmt.Sprintf("crate-c-%d", i), Display: fmt.Sprintf("crate-c-%d 3.0 -> 3.1", i)},
					},
				},
			},
		}
	}

	rm := NewReportModel(runs[0], theme, 100, 26, ReportActions{})
	rm.activeTab = tabHistory
	rm.histLoaded = true
	rm.histRuns = runs

	// Toggle histDiffMode ON: tall diff bottom card shrinks listRows well below bodyHeight()-10.
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	rm = mod.(ReportModel)
	if !rm.histDiffMode {
		t.Fatal("expected 'd' to enable histDiffMode")
	}
	listRows := maxInt(1, rm.historyListInnerHeight(ShellWidth(rm.width), rm.bodyHeight())-2)
	if listRows >= maxInt(4, rm.bodyHeight()-10) {
		t.Fatalf("test setup expected diff card to shrink listRows (%d) below legacy bodyHeight()-10 (%d)", listRows, maxInt(4, rm.bodyHeight()-10))
	}

	// Stepping down past listRows must advance histScroll immediately instead of lagging at 0.
	for i := 0; i < listRows+1; i++ {
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	rm = mod.(ReportModel)
	if rm.histScroll == 0 {
		t.Fatalf("expected histDiffMode Down navigation to advance histScroll (cursor=%d, listRows=%d, scroll=%d)", rm.histCursor, listRows, rm.histScroll)
	}
	if rm.histCursor < rm.histScroll || rm.histCursor >= rm.histScroll+maxInt(1, rm.historyListInnerHeight(ShellWidth(rm.width), rm.bodyHeight())-2) {
		t.Fatalf("histCursor %d out of visible window starting at histScroll %d", rm.histCursor, rm.histScroll)
	}

	cases := []struct {
		d    time.Duration
		want string
	}{
		{-5 * time.Second, "0s"},
		{42 * time.Second, "42s"},
		{15 * time.Minute, "15m"},
		{7 * time.Hour, "7h"},
		{50 * time.Hour, "2d"},
	}
	for _, tc := range cases {
		if got := HumanAge(tc.d); got != tc.want {
			t.Errorf("HumanAge(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestRelaunchConfirmKeysAndTUIModel(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	liveRec := &state.RunRecord{
		Version: "6.2.0",
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK}},
	}
	dryRec := &state.RunRecord{
		Version: "6.2.0",
		Result:  "ok",
		DryRun:  true,
		Steps:   liveRec.Steps,
	}

	// 1. CanRelaunch=false ignores 'x'.
	rmOff := NewReportModel(liveRec, theme, 120, 34, ReportActions{CanRelaunch: false})
	mod, _ := rmOff.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	rmOff = mod.(ReportModel)
	if rmOff.confirm.kind != confirmNone || rmOff.RelaunchMode() != RelaunchNone {
		t.Fatalf("expected x to be ignored when CanRelaunch=false, got confirm=%v relaunch=%v", rmOff.confirm.kind, rmOff.RelaunchMode())
	}

	// 2. Live run: 'x' opens confirmRelaunch; bare Enter is ignored; Esc & n cancel cleanly.
	rmLive := NewReportModel(liveRec, theme, 120, 34, ReportActions{CanRelaunch: true})
	mod, _ = rmLive.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	rmLive = mod.(ReportModel)
	if rmLive.confirm.kind != confirmRelaunch || !strings.Contains(rmLive.confirm.prompt, "Run macup again?") {
		t.Fatalf("expected live confirmRelaunch prompt, got kind=%v prompt=%q", rmLive.confirm.kind, rmLive.confirm.prompt)
	}
	mod, cmd := rmLive.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rmLive = mod.(ReportModel)
	if cmd != nil || rmLive.confirm.kind != confirmRelaunch || rmLive.RelaunchMode() != RelaunchNone || rmLive.quitting {
		t.Fatalf("bare Enter on live relaunch confirm must be a no-op, got kind=%v relaunch=%v quitting=%v", rmLive.confirm.kind, rmLive.RelaunchMode(), rmLive.quitting)
	}
	for _, cancelKey := range []tea.KeyMsg{{Type: tea.KeyEsc}, {Type: tea.KeyRunes, Runes: []rune{'n'}}} {
		rmLive.openRelaunchConfirm()
		mod, _ = rmLive.Update(cancelKey)
		rmLive = mod.(ReportModel)
		if rmLive.confirm.kind != confirmNone || rmLive.RelaunchMode() != RelaunchNone {
			t.Fatalf("expected %v to cancel relaunch confirm cleanly", cancelKey)
		}
	}

	// 3. [u] -> RelaunchUpdate, [c] -> RelaunchCheck, [i] -> RelaunchPicker; ctrl+c quits with RelaunchNone.
	keyCases := []struct {
		key  rune
		want RelaunchMode
	}{
		{'u', RelaunchUpdate},
		{'c', RelaunchCheck},
		{'i', RelaunchPicker},
	}
	for _, tc := range keyCases {
		rm := NewReportModel(liveRec, theme, 120, 34, ReportActions{CanRelaunch: true})
		mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
		mod, cmd = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{tc.key}})
		got := mod.(ReportModel)
		if got.RelaunchMode() != tc.want || !got.quitting || cmd == nil {
			t.Fatalf("key %q: relaunch=%v quitting=%v cmdNil=%v, want %v", tc.key, got.RelaunchMode(), got.quitting, cmd == nil, tc.want)
		}
		if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
			t.Fatalf("key %q: expected tea.QuitMsg command", tc.key)
		}
	}
	rmCtrlC := NewReportModel(liveRec, theme, 120, 34, ReportActions{CanRelaunch: true})
	mod, _ = rmCtrlC.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	mod, cmd = mod.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	rmCtrlC = mod.(ReportModel)
	if !rmCtrlC.quitting || rmCtrlC.RelaunchMode() != RelaunchNone || cmd == nil {
		t.Fatalf("ctrl+c in relaunch confirm must quit with RelaunchNone, got quitting=%v relaunch=%v", rmCtrlC.quitting, rmCtrlC.RelaunchMode())
	}

	// 4. Dry-run check: 'x' shows "Run macup now?" and Enter triggers RelaunchUpdate.
	rmDry := NewReportModel(dryRec, theme, 120, 34, ReportActions{CanRelaunch: true})
	mod, _ = rmDry.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	rmDry = mod.(ReportModel)
	if rmDry.confirm.kind != confirmRelaunch || !strings.Contains(rmDry.confirm.prompt, "Run macup now?") {
		t.Fatalf("expected dry-run confirmRelaunch prompt, got kind=%v prompt=%q", rmDry.confirm.kind, rmDry.confirm.prompt)
	}
	mod, cmd = rmDry.Update(tea.KeyMsg{Type: tea.KeyEnter})
	rmDry = mod.(ReportModel)
	if rmDry.RelaunchMode() != RelaunchUpdate || !rmDry.quitting || cmd == nil {
		t.Fatalf("Enter on dry-run confirm must trigger RelaunchUpdate, got relaunch=%v quitting=%v", rmDry.RelaunchMode(), rmDry.quitting)
	}

	// 5. TUIModel.RelaunchMode() returns RelaunchNone in phaseLive and delegates in phaseReport (when StartRun == nil).
	tm := NewTUIModel(TUIConfig{Theme: theme, Actions: ReportActions{CanRelaunch: true}})
	if tm.RelaunchMode() != RelaunchNone {
		t.Fatalf("expected phaseLive TUIModel.RelaunchMode() == RelaunchNone, got %v", tm.RelaunchMode())
	}
	tm.finishToReport(dryRec)
	var tmod tea.Model = tm
	tmod, _ = tmod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	tmod, _ = tmod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	tm = tmod.(TUIModel)
	if tm.RelaunchMode() != RelaunchUpdate {
		t.Fatalf("expected phaseReport TUIModel.RelaunchMode() == RelaunchUpdate, got %v", tm.RelaunchMode())
	}

	// 6. When StartRun != nil, TUIModel intercepts 'x' in-place (zero tea.Quit) and tracks LastLiveResult separately.
	started := false
	evCh := make(chan engine.Event, 1)
	readyCh := make(chan *state.RunRecord, 1)
	tmUnified := NewTUIModel(TUIConfig{
		Theme:         theme,
		InitialReport: dryRec,
		Actions:       ReportActions{CanRelaunch: true},
		StartRun: func(_ context.Context, req LiveRunRequest) (*LiveRunSession, error) {
			started = true
			return &LiveRunSession{
				Steps:    []*engine.Step{{ID: "brew-update", ShortName: "Homebrew", Name: "Homebrew", Lane: state.LaneBrew}},
				Selected: map[string]bool{"brew-update": true},
				Events:   evCh,
				ReadyCh:  readyCh,
				DryRun:   req.DryRun,
				Actions:  ReportActions{CanRelaunch: true},
			}, nil
		},
	})
	if tmUnified.LastLiveResult() != nil || !tmUnified.InReportPhase() {
		t.Fatalf("standalone InitialReport must start in phaseReport with nil LastLiveResult")
	}
	var umod tea.Model = tmUnified
	umod, _ = umod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	umod, ucmd := umod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	tmUnified = umod.(TUIModel)
	if !started || !tmUnified.InLivePhase() || tmUnified.quitting || tmUnified.RelaunchMode() != RelaunchNone || ucmd == nil {
		t.Fatalf("expected in-place relaunch to enter phaseLive without quitting (started=%v live=%v quit=%v)", started, tmUnified.InLivePhase(), tmUnified.quitting)
	}
	umod, _ = umod.Update(RunReadyMsg{Run: liveRec, Seq: tmUnified.RunSeq()})
	tmUnified = umod.(TUIModel)
	if !tmUnified.InReportPhase() || tmUnified.LastLiveResult() != liveRec {
		t.Fatalf("expected RunReadyMsg to return to phaseReport and record LastLiveResult")
	}
}

func TestRelaunchTabBarPillClickAndASCII(t *testing.T) {
	colorTheme := NewThemeWithIcons(ModeColor, IconNerd)
	asciiTheme := NewTheme(ModeASCII)
	liveRec := &state.RunRecord{
		Version: "6.2.0",
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK}},
	}
	dryRec := &state.RunRecord{Version: "6.2.0", Result: "ok", DryRun: true, Steps: liveRec.Steps}

	// Color live run: top-right 'x run' pill renders and clicking it opens confirmRelaunch.
	rm := NewReportModel(liveRec, colorTheme, 126, 36, ReportActions{CanRelaunch: true})
	w := ShellWidth(rm.width)
	tb := rm.computeTabBar(w)
	plainTab := stripANSI(tb.tabLine)
	if !strings.Contains(plainTab, "x run") || tb.relaunchStart < 0 || tb.relaunchEnd != w {
		t.Fatalf("expected clickable 'x run' pill at right edge of width %d, got start=%d end=%d line=%q", w, tb.relaunchStart, tb.relaunchEnd, plainTab)
	}
	clickX := ShellMarginCols(rm.width) + tb.relaunchStart + 1
	mod, _ := rm.Update(tea.MouseMsg{X: clickX, Y: 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmRelaunch {
		t.Fatalf("clicking top-right x run pill (X=%d, Y=1) should open confirmRelaunch, got %v", clickX, rm.confirm.kind)
	}

	// Dry-run renders 'x update' pill.
	rmDry := NewReportModel(dryRec, colorTheme, 126, 36, ReportActions{CanRelaunch: true})
	tbDry := rmDry.computeTabBar(ShellWidth(rmDry.width))
	if !strings.Contains(stripANSI(tbDry.tabLine), "x update") || tbDry.relaunchStart < 0 {
		t.Fatalf("expected dry-run 'x update' pill, got %q", stripANSI(tbDry.tabLine))
	}

	// Hidden when CanRelaunch=false, !viewingLatest, or query != "" (and not searching).
	rmDisabled := NewReportModel(liveRec, colorTheme, 126, 36, ReportActions{CanRelaunch: false})
	if tbOff := rmDisabled.computeTabBar(w); tbOff.relaunchStart != -1 || tbOff.relaunchEnd != -1 || strings.Contains(stripANSI(tbOff.tabLine), "x run") {
		t.Fatalf("pill must stay hidden when CanRelaunch=false: start=%d end=%d line=%q", tbOff.relaunchStart, tbOff.relaunchEnd, stripANSI(tbOff.tabLine))
	}
	rmHist := NewReportModel(liveRec, colorTheme, 126, 36, ReportActions{CanRelaunch: true})
	rmHist.viewingLatest = false
	rmHist.viewingRunNum = 2
	if tbHist := rmHist.computeTabBar(w); tbHist.relaunchStart != -1 || strings.Contains(stripANSI(tbHist.tabLine), "x run") {
		t.Fatalf("pill must stay hidden when !viewingLatest: %q", stripANSI(tbHist.tabLine))
	}
	rmQuery := NewReportModel(liveRec, colorTheme, 126, 36, ReportActions{CanRelaunch: true})
	rmQuery.query = "brew"
	if tbQ := rmQuery.computeTabBar(w); tbQ.relaunchStart != -1 || strings.Contains(stripANSI(tbQ.tabLine), "x run") {
		t.Fatalf("pill must stay hidden when query != \"\": %q", stripANSI(tbQ.tabLine))
	}

	// ASCII mode renders pure 7-bit ASCII [x run] / [x update] with zero non-ASCII bytes.
	rmASCII := NewReportModel(liveRec, asciiTheme, 126, 36, ReportActions{CanRelaunch: true})
	tbASCII := rmASCII.computeTabBar(ShellWidth(rmASCII.width))
	if !strings.Contains(tbASCII.tabLine, "[x run]") {
		t.Fatalf("expected [x run] in ASCII mode, got %q", tbASCII.tabLine)
	}
	for i := 0; i < len(tbASCII.tabLine); i++ {
		if tbASCII.tabLine[i] > 0x7F || tbASCII.tabLine[i] == 0x1b {
			t.Fatalf("ASCII tab bar contains non-7-bit or ANSI byte 0x%02x at %d: %q", tbASCII.tabLine[i], i, tbASCII.tabLine)
		}
	}
	rmASCIIDry := NewReportModel(dryRec, asciiTheme, 126, 36, ReportActions{CanRelaunch: true})
	if got := rmASCIIDry.computeTabBar(ShellWidth(rmASCIIDry.width)).tabLine; !strings.Contains(got, "[x update]") {
		t.Fatalf("expected [x update] in ASCII dry-run mode, got %q", got)
	}

	// Help overlay documents x shortcut.
	helpText := strings.Join(rm.helpOverlayLines(), "\n")
	if !strings.Contains(helpText, "Run macup again") {
		t.Fatalf("help overlay missing x relaunch shortcut:\n%s", helpText)
	}
}

func TestRelaunchPaletteCommands(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{
		Version: "6.2.0",
		Result:  "ok",
		Steps:   []state.StepRecord{{ID: "brew-update", ShortName: "Homebrew", Status: state.StatusOK}},
	}
	wantIDs := map[string]RelaunchMode{
		"run-update": RelaunchUpdate,
		"run-check":  RelaunchCheck,
		"run-picker": RelaunchPicker,
	}

	// Hidden and inert when CanRelaunch=false.
	rmOff := NewReportModel(rec, theme, 120, 34, ReportActions{CanRelaunch: false})
	for _, c := range rmOff.filteredPaletteCmds() {
		if _, forbidden := wantIDs[c.id]; forbidden {
			t.Fatalf("palette command %q must NOT appear when CanRelaunch=false", c.id)
		}
	}
	modOff, _ := rmOff.executePaletteCmd("run-update")
	if modOff.(ReportModel).RelaunchMode() != RelaunchNone {
		t.Fatal("executePaletteCmd must not relaunch when CanRelaunch=false")
	}

	// Present and wired when CanRelaunch=true.
	rmOn := NewReportModel(rec, theme, 120, 34, ReportActions{CanRelaunch: true})
	seen := make(map[string]bool)
	for _, c := range rmOn.filteredPaletteCmds() {
		seen[c.id] = true
	}
	for id, wantMode := range wantIDs {
		if !seen[id] {
			t.Fatalf("expected palette command %q when CanRelaunch=true", id)
		}
		rm := NewReportModel(rec, theme, 120, 34, ReportActions{CanRelaunch: true})
		mod, cmd := rm.executePaletteCmd(id)
		got := mod.(ReportModel)
		if got.RelaunchMode() != wantMode || !got.quitting || cmd == nil {
			t.Fatalf("palette %q: relaunch=%v quitting=%v cmdNil=%v, want %v", id, got.RelaunchMode(), got.quitting, cmd == nil, wantMode)
		}
	}
}

func TestAttentionBundleIDMismatchUXBlocksUpgradeAndShowsUnlink(t *testing.T) {
	theme := NewTheme(ModeASCII)
	rec := &state.RunRecord{
		Version:     "6.2.0",
		Result:      "warnings",
		DurationSec: 4,
		Steps: []state.StepRecord{
			{
				Index:     1,
				ID:        "brew-upgrade",
				ShortName: "Homebrew upgrade",
				Status:    state.StatusOK,
				DeferredCasks: []state.DeferredCask{
					{
						Cask:     "telegram",
						Kind:     "cask",
						AppName:  "Telegram",
						Old:      "13.3.0",
						New:      "13.4.0",
						Reason:   `Telegram.app (com.tdesktop.Telegram) does not match Homebrew cask "telegram" (ru.keepcoder.Telegram); unlink first with 'brew uninstall --cask telegram'`,
						Cached:   true, // even if previously cached, must NOT count as CachedReady or offer [u]
						RiskTier: state.RiskHigh,
						RiskTags: []state.RiskTag{state.TagBundleIDMismatch},
					},
				},
			},
		},
	}

	rm := NewReportModel(rec, theme, 120, 32, ReportActions{
		BuildDeferredItemUpgradeExec: func(appName, pkg, kind string) (tea.ExecCommand, *DeferredUpgradeExecResult) {
			return nil, &DeferredUpgradeExecResult{Cask: pkg, Kind: kind}
		},
	})
	items := rm.visibleAttentionItems()
	if len(items) != 1 {
		t.Fatalf("expected 1 attention item, got %d", len(items))
	}
	it := items[0]
	if !it.BundleIDMismatch || it.canDirectUpgrade() || rm.digest.CachedReadyCount != 0 {
		t.Fatalf("expected BundleIDMismatch=true, canDirectUpgrade=false, CachedReadyCount=0; got %+v (cachedReady=%d)", it, rm.digest.CachedReadyCount)
	}
	if len(it.FixCommands) != 1 || it.FixCommands[0] != "brew uninstall --cask telegram" {
		t.Fatalf("expected safe unlink fix command, got %+v", it.FixCommands)
	}

	// Overview must show bundle-id! pill and NEVER u upgrade.
	ov := stripANSI(rm.View())
	if !strings.Contains(ov, "bundle-id!") || strings.Contains(ov, "u upgrade") {
		t.Fatalf("expected Overview to render bundle-id! without u upgrade:\n%s", ov)
	}

	// Tab 3 Attention must render UPGRADE BLOCKED, bundle-id!, unlink command, and no [u] upgrade.
	rm.activeTab = tabAttention
	att := stripANSI(rm.View())
	for _, want := range []string{"bundle-id!", "UPGRADE BLOCKED", "brew uninstall --cask telegram", "copy unlink"} {
		if !strings.Contains(att, want) {
			t.Errorf("expected Tab 3 Attention to contain %q:\n%s", want, att)
		}
	}
	if strings.Contains(att, "upgrade cached") || strings.Contains(att, "u upgrade") {
		t.Errorf("Tab 3 Attention must NOT offer [u] upgrade on bundle-id mismatch:\n%s", att)
	}

	// Pressing 'u' on Tab 3 Attention must NOT trigger an upgrade confirmation modal.
	mod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'u'}})
	if mod.(ReportModel).confirm.kind != confirmNone {
		t.Fatalf("pressing 'u' on bundle-id mismatch must not open upgrade confirm, got %+v", mod.(ReportModel).confirm)
	}
}
