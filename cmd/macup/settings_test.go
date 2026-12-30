package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

func TestSettingsCLIAndSaveAppSettings(t *testing.T) {
	origPrefs := ui.ActiveUIPrefs()
	t.Cleanup(func() { ui.SetUIPrefs(origPrefs) })

	dir := isolatedCLIHome(t)
	cfgPath := filepath.Join(dir, "config.toml")
	t.Setenv("MACUP_CONFIG", cfgPath)

	cfg := config.Default()
	cfg.ConfigPath = cfgPath

	// Verify parseFlags recognizes `settings` and its sub-arguments.
	fl, err := parseFlags([]string{"settings", "theme", "tokyo"})
	if err != nil || fl.subcmd != "settings" || len(fl.subArgs) != 2 || fl.subArgs[0] != "theme" || fl.subArgs[1] != "tokyo" {
		t.Fatalf("parseFlags settings failed: fl=%+v err=%v", fl, err)
	}

	// Run CLI setters in TempDir and verify persistence to config.toml.
	if code := cmdSettings(cfg, fl); code != 0 {
		t.Fatalf("cmdSettings theme tokyo returned %d", code)
	}
	flBrand, _ := parseFlags([]string{"settings", "brand", "rocket"})
	if code := cmdSettings(cfg, flBrand); code != 0 {
		t.Fatalf("cmdSettings brand rocket returned %d", code)
	}
	flWidth, _ := parseFlags([]string{"settings", "width", "120"})
	if code := cmdSettings(cfg, flWidth); code != 0 {
		t.Fatalf("cmdSettings width 120 returned %d", code)
	}
	flBad, _ := parseFlags([]string{"settings", "theme", "nonexistent"})
	if code := cmdSettings(cfg, flBad); code != 2 {
		t.Fatalf("expected exit 2 for unknown theme, got %d", code)
	}

	// Reload from disk and verify values persisted intact.
	reloaded, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	if reloaded.Theme != "tokyo" || reloaded.BrandIcon != "rocket" || reloaded.MaxWidth != 120 {
		t.Fatalf("reloaded settings mismatch: theme=%q brand=%q width=%d", reloaded.Theme, reloaded.BrandIcon, reloaded.MaxWidth)
	}

	// Exercise saveAppSettings batch updater (string + bool + int fields).
	next := ui.AppSettingsFromConfig(reloaded)
	next.Theme = "gruvbox"
	next.UIDensity = "compact"
	next.BrandIcon = "bolt"
	next.MaxParallelSteps = 6
	next.AutoRemoveOrphans = false
	if err := saveAppSettings(reloaded, next); err != nil {
		t.Fatalf("saveAppSettings failed: %v", err)
	}

	reloaded2, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load 2 failed: %v", err)
	}
	if reloaded2.Theme != "gruvbox" || reloaded2.UIDensity != "compact" || reloaded2.BrandIcon != "bolt" || reloaded2.MaxParallelSteps != 6 || reloaded2.AutoRemoveOrphans {
		t.Fatalf("saveAppSettings reload mismatch: %+v", reloaded2)
	}

	// Verify [schedule] 5-knob Autopilot persistence inside [schedule] section without disturbing root keys.
	next2 := ui.AppSettingsFromConfig(reloaded2)
	next2.ScheduleMode = "smart-apply"
	next2.ScheduleIntervalHours = 4
	next2.NotifyPolicy = "critical"
	next2.QuietStart = "23:00"
	next2.QuietEnd = "07:00"
	next2.MinBatteryPct = 50
	if err := saveAppSettings(reloaded2, next2); err != nil {
		t.Fatalf("saveAppSettings schedule knobs failed: %v", err)
	}

	reloaded3, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load 3 failed: %v", err)
	}
	if reloaded3.Schedule.Mode != "smart-apply" || reloaded3.Schedule.IntervalHours != 4 ||
		reloaded3.Schedule.NotifyPolicy != "critical" || reloaded3.Schedule.QuietStart != "23:00" ||
		reloaded3.Schedule.QuietEnd != "07:00" || reloaded3.Schedule.MinBatteryPct != 50 {
		t.Fatalf("schedule reload mismatch: %+v", reloaded3.Schedule)
	}
	// Root theme key must still be intact!
	if reloaded3.Theme != "gruvbox" {
		t.Fatalf("root theme clobbered after [schedule] write: %q", reloaded3.Theme)
	}
}

func TestReportRuleEditsAcrossSessions(t *testing.T) {
	store := state.NewStore(t.TempDir(), t.TempDir(), 5, 5)
	var actions ui.ReportActions
	wireAutopilotReportActions(&actions, nil, store, nil, nil, nil)
	openReport := func() tea.Model {
		rec := &state.RunRecord{Steps: []state.StepRecord{{
			ID: "brew-upgrade", Status: state.StatusWarn,
			DeferredCasks: []state.DeferredCask{{Cask: "slack", Kind: "cask", Old: "1", New: "2"}},
		}}}
		m := ui.NewReportModel(rec, ui.NewThemeWithIcons(ui.ModeASCII, ui.IconASCII), 120, 36, actions)
		report, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'3'}})
		return report
	}
	first, second := openReport(), openReport()
	// [t] opens the policy chooser; the digit picks 1 auto, 2 manual, 3 default.
	choose := func(m tea.Model, digit rune) (tea.Model, tea.Cmd) {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}})
		return m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{digit}})
	}
	lock, err := store.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	first, _ = choose(first, '1')
	lock.Release()
	if _, err := os.Stat(store.RulesPath()); !os.IsNotExist(err) {
		t.Fatalf("report wrote through active run lock: %v", err)
	}

	// A rollback and another policy edit landed while both reports were open.
	other := state.NewRuleSet()
	other.SetSnooze(state.SnoozeRule{Key: "cask:broken", IgnoreVersion: "2"})
	other.SetPolicy("formula:jq", state.PolicyManualOnly)
	if err := store.SaveRules(other); err != nil {
		t.Fatal(err)
	}
	first, _ = choose(first, '1')
	got := actions.LoadRules()
	if got.PolicyFor("cask:slack") != state.PolicyAlwaysAuto || got.PolicyFor("formula:jq") != state.PolicyManualOnly ||
		!got.IsSnoozed("cask:broken", "2", time.Now()) {
		t.Fatalf("retry lost the choice or lost an unrelated rule: %+v", got)
	}
	// A stale choice from default must not overwrite the first report's manual-only one.
	_, _ = choose(first, '2')
	second, _ = choose(second, '1')
	if got := actions.LoadRules().PolicyFor("cask:slack"); got != state.PolicyManualOnly {
		t.Fatalf("stale policy edit won: %s", got)
	}
	_, _ = choose(second, '3')
	if got := actions.LoadRules().PolicyFor("cask:slack"); got != state.PolicyDefault {
		t.Fatalf("conflicting report did not reload current policy: %s", got)
	}
}

func TestAutopilotReportActionsPersistence(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	stateDir := filepath.Join(dir, "state")
	logDir := filepath.Join(dir, "logs")
	laDir := filepath.Join(dir, "LaunchAgents")
	_ = os.MkdirAll(laDir, 0o755)
	t.Setenv("MACUP_CONFIG", cfgPath)
	t.Setenv("MACUP_STATE_DIR", stateDir)
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", laDir)

	cfg := config.Default()
	cfg.ConfigPath = cfgPath
	cfg.StateDir = stateDir
	cfg.LogDir = logDir
	store := state.NewStore(stateDir, logDir, 5, 5)

	// Seed pending + quarantine + plan + staged cask.
	now := time.Now()
	_ = store.SavePending(&state.PendingStatus{
		CheckedAt:        now,
		Mode:             "prefetch",
		OutdatedFormulae: []string{"jq", "gh"},
		TotalPending:     2,
	})
	ds, _ := store.LoadDaemonState()
	ds.Quarantine["formula:gh"] = state.QuarantineEntry{Key: "formula:gh", BadVersion: "2.50", FailCount: 3, Quarantined: true}
	ds.StagedCasks["slack"] = state.StagedCask{Token: "slack", AppName: "Slack", NewVer: "4.2"}
	_ = store.SaveDaemonState(ds)

	var actions ui.ReportActions
	wireAutopilotReportActions(&actions, cfg, store, nil, nil, nil)

	// PinItem("app", ...) writes ignore_apps; PinItem("cask", ...) writes ignore_casks.
	if msg, err := actions.PinItem("app", "Notion"); err != nil || !strings.Contains(msg, "ignore_apps") {
		t.Fatalf("PinItem app failed: msg=%q err=%v", msg, err)
	}
	if msg, err := actions.PinItem("cask", "docker"); err != nil || !strings.Contains(msg, "ignore_casks") {
		t.Fatalf("PinItem cask failed: msg=%q err=%v", msg, err)
	}
	reloaded, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	if len(reloaded.IgnoreApps) != 1 || reloaded.IgnoreApps[0] != "Notion" {
		t.Fatalf("expected Notion in ignore_apps, got %v", reloaded.IgnoreApps)
	}
	if len(reloaded.IgnoreCasks) != 1 || reloaded.IgnoreCasks[0] != "docker" {
		t.Fatalf("expected docker in ignore_casks, got %v", reloaded.IgnoreCasks)
	}

	// Rule edits also sync the pending status.
	if err := actions.UpdateRules(func(rs *state.RuleSet) error {
		rs.SetSnooze(state.SnoozeRule{Key: "formula:jq", Until: now.Add(7 * 24 * time.Hour)})
		return nil
	}); err != nil {
		t.Fatalf("UpdateRules failed: %v", err)
	}
	if p, _ := store.LoadPending(); p == nil || p.SnoozedCount != 1 {
		t.Fatalf("expected pending.json SnoozedCount=1 after UpdateRules, got %+v", p)
	}

	// ClearQuarantine normalizes keys (e.g. mixed case) and removes formula:gh from daemon state.
	_, quars := actions.LoadRollbacks()
	if len(quars) != 1 || quars[0].Key != "formula:gh" {
		t.Fatalf("expected 1 quarantined entry before clear, got %+v", quars)
	}
	if err := actions.ClearQuarantine("  FORMULA:GH  "); err != nil {
		t.Fatalf("ClearQuarantine failed: %v", err)
	}
	_, quarsAfter := actions.LoadRollbacks()
	if len(quarsAfter) != 0 {
		t.Fatalf("expected 0 quarantined entries after clear, got %+v", quarsAfter)
	}

	// collectCachedTargetsFromStore deduplicates plan.json + staged casks, and
	// leaves out jq, which was snoozed above.
	_ = store.SavePlan(&state.PrefetchPlan{
		Fetched: map[string]bool{
			"formula:jq": true,
			"cask:slack": true,
		},
	})
	targets := collectCachedTargetsFromStore(store, nil)
	if len(targets) != 1 {
		t.Fatalf("expected only slack (jq is snoozed), got %+v", targets)
	}
	if targets[0].Kind != "cask" || targets[0].Name != "slack" || targets[0].AppName != "Slack" {
		t.Fatalf("expected slack cask with AppName preserved from StagedCasks, got %+v", targets[0])
	}
}
