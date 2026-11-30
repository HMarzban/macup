package ui

import (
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
		SaveSettingsWithNotice: func(s AppSettings) (string, error) {
			return "✔ Saved config.toml & synced LaunchAgent (smart-apply)", nil
		},
		LoadAutopilot: func() AutopilotSnapshot {
			autopilotLoads++
			return AutopilotSnapshot{Mode: "smart-apply", Installed: true}
		},
	})

	// 1. Global 'D' opens Doctor overlay and dispatches RunDoctor!
	var mod tea.Model = rm
	var cmd tea.Cmd
	mod, cmd = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'D'}})
	rm = mod.(ReportModel)
	if !rm.showDoctor || cmd == nil {
		t.Fatalf("expected 'D' to open Doctor overlay and return async cmd (show=%v cmd=%v)", rm.showDoctor, cmd != nil)
	}
	msg := cmd()
	mod, _ = mod.Update(msg)
	rm = mod.(ReportModel)
	if doctorCalls != 1 || !strings.Contains(stripANSI(rm.View()), "PATH shadowing") {
		t.Fatalf("expected Doctor overlay to render check output (calls=%d)", doctorCalls)
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	rm = mod.(ReportModel)
	if rm.showDoctor {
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
		BuildRetryExec: func(stepIDs []string) (tea.ExecCommand, *RetryExecResult) {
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
	if !rm.showRollback || rm.rollbackFilter != "cursor" {
		t.Fatalf("expected Enter on team-id! item to open Rollback Inspector for cursor (show=%v filter=%q)", rm.showRollback, rm.rollbackFilter)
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
	rmDoc.showDoctor = true
	rmDoc.doctorRep = DoctorReport{Checks: checks, Healthy: 14}
	rmDoc.docScroll = 4
	docView := stripANSI(rmDoc.renderDoctorOverlay(96, 12))
	if !strings.Contains(docView, "macup doctor") {
		t.Fatalf("expected Doctor overlay title to remain pinned while scrolled:\n%s", docView)
	}
}
