package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// Literal v6.2.0 file shapes protect against renames that would be invisible
// if the fixtures were serialized using the current Go types.
func TestUpgradeFromV620(t *testing.T) {
	isolatedCLIHome(t)
	defaults := config.Default()
	store := state.NewStore(defaults.StateDir, defaults.LogDir, 20, 15)
	fixtures := map[string]string{
		defaults.ConfigPath: `# Keep this user's existing choices.
theme = "gruvbox"
icons = "ascii"
ui_density = "compact"
prefer_touchid = false
ignore_casks = ["browser"]

[schedule]
mode = "safe-apply"
hour = 9
minute = 15
notify_on_updates = false
min_battery_pct = 65
quiet_start = "21:15"
quiet_end = "07:30"
`,
		automate.PlistPath(): `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>dev.macup.agent</string>
<key>ProgramArguments</key><array><string>/opt/homebrew/bin/macup</string><string>daemon</string></array>
<key>StartInterval</key><integer>900</integer>
<key>ThrottleInterval</key><integer>120</integer>
</dict></plist>`,
		store.PendingPath(): `{
  "checked_at":"2026-12-06T09:15:00Z","mode":"smart-apply",
  "outdated_formulae":["jq","node"],"outdated_casks":["editor","chat"],
  "major_bumps":["node"],"deferred_running":["chat"],"staged_ready":["chat"],
  "prefetched_count":2,"sparkle_updates":1,"macos_updates":1,
  "total_pending":5,"snoozed_count":1,"est_apply_sec":120
}`,
		store.RulesPath(): `{
  "schema_version":1,
  "snoozes":{"formula:jq":{"key":"formula:jq","ignore_version":"1.8.0","created_at":"2026-12-06T08:00:00Z"}},
  "policies":{"formula:node":"manual-only","formula:gh":"always-auto"}
}`,
		store.DaemonStatePath(): `{
  "schema_version":1,"last_scan_at":"2026-12-06T09:15:00Z","preferred_terminal":"iTerm.app",
  "last_notify_hash":"previous","last_notify_at":"2026-12-06T09:15:00Z",
  "custom_step_last_run":{"sdk":"2026-12-06T09:15:00Z"},
  "staged_casks":{"chat":{"token":"chat","app_name":"Chat.app","old_ver":"2.0","new_ver":"2.1","safe_auto":true,"staged_at":"2026-12-06T09:15:00Z"}},
  "quarantine":{"cask:editor":{"key":"cask:editor","bad_version":"5.1","fail_count":3,"quarantined":true,"updated_at":"2026-12-06T09:15:00Z"}}
}`,
		store.PlanPath(): `{
  "schema_version":1,"generated_at":"2026-12-06T09:15:00Z",
  "fingerprint":{"brew_prefix":"/opt/homebrew","config_hash":"legacy","greedy_casks":"auto-updates"},
  "brew_outdated":{"formulae":[],"casks":[]},"fetched":{"cask:chat":true},"macos_checked":true
}`,
		store.LastJSONPath(): `{
  "version":"6.2.0","trigger":"daemon","start":"2026-12-06T09:15:00Z","end":"2026-12-06T09:15:05Z","result":"ok",
  "steps":[{"n":1,"id":"brew-upgrade","name":"Homebrew","lane":"brew","status":"ok","result":"updated gh",
    "changes":[{"group":"Formulae","name":"gh","old":"2.105.0","new":"2.106.0","display":"gh 2.105.0 -> 2.106.0","auto_applied":true}]}]
}`,
		store.RollbackPath("gh-20261206"): `{
  "id":"gh-20261206","timestamp":"2026-12-06T09:15:04Z","kind":"formula","name":"gh",
  "old_ver":"2.105.0","new_ver":"2.106.0","was_linked":true,"status":"active","expires_at":"2026-12-13T09:15:04Z"
}`,
	}
	for path, body := range fixtures {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o600)
		if path == store.PendingPath() || path == store.RulesPath() || path == store.PlanPath() {
			mode = 0o644
		}
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Theme != "gruvbox" || cfg.Icons != "ascii" || cfg.UIDensity != "compact" || cfg.PreferTouchID ||
		!slices.Equal(cfg.IgnoreCasks, []string{"browser"}) || cfg.Schedule.NotifyPolicy != "off" ||
		cfg.Schedule.NotifyOnUpdates || cfg.Schedule.MinBatteryPct != 65 || cfg.Schedule.QuietStart != "21:15" || cfg.Schedule.QuietEnd != "07:30" {
		t.Fatal("existing preferences or legacy notification opt-out changed")
	}
	if cfg.Team.PrefetchOnly || cfg.Team.MaxCheckAgeHours != 24 || !cfg.SecurityChecksEnabled() {
		t.Fatal("new options did not receive their compatible defaults")
	}
	agent := automate.InspectAgent(t.Context(), nil, cfg.LogDir, cfg.Schedule)
	if !agent.Installed || agent.Mode != "smart-apply" || agent.Schedule != "daily at 09:15" ||
		agent.BinaryPath != "/opt/homebrew/bin/macup" || agent.StalePath {
		t.Fatalf("old schedule misread: %+v", agent)
	}
	if code, out := captureStdout(t, func() int { return quickSetup(cfg, cliFlags{}) }); code != 0 || !strings.Contains(out, "kept") {
		t.Fatalf("quick setup: %d, %q", code, out)
	}
	now := time.Date(2026, 12, 6, 9, 25, 0, 0, time.UTC)
	plan, err := store.LoadPlan()
	if err != nil || !plan.IsBrewFresh(now, plan.Fingerprint, time.Hour) || !plan.Fetched["cask:chat"] || !plan.IsMacOSFresh(now, time.Hour) {
		t.Fatalf("old plan missing or invalid: %+v %v", plan, err)
	}
	changed := plan.Fingerprint
	changed.ConfigHash = "changed"
	if plan.IsBrewFresh(now, changed, time.Hour) || plan.IsBrewFresh(now.Add(time.Hour), plan.Fingerprint, time.Hour) {
		t.Fatal("old plan reused after config drift or expiry")
	}
	history, err := store.LoadRun(1)
	if err != nil || history.Version != "6.2.0" || len(history.Steps) != 1 || len(history.Steps[0].Changes) != 1 ||
		!history.Steps[0].Changes[0].AutoApplied || !store.ProtectedRollbackFormulae(now)["gh"] {
		t.Fatalf("run or rollback lost: %+v %v", history, err)
	}
	code, out := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{jsonOut: true}) })
	var status struct {
		Schema          int                     `json:"schema_version"`
		Pending         int                     `json:"pending_count"`
		Snoozed         int                     `json:"snoozed_count"`
		Counts          map[string]int          `json:"counts"`
		Items           []map[string]any        `json:"items"`
		Recommendations []triage.Recommendation `json:"recommendations"`
	}
	if err := json.Unmarshal([]byte(out), &status); err != nil || code != 0 || status.Schema != 2 || status.Pending != 5 || status.Snoozed != 1 ||
		status.Counts["staged"] != 1 || status.Counts["prefetched"] != 2 || len(status.Items) != 5 || len(status.Recommendations) != 5 {
		t.Fatalf("legacy status contract: %d %s %v", code, out, err)
	}
	for _, item := range status.Items {
		if _, ok := item["Kind"]; !ok || item["Name"] == "jq" {
			t.Fatalf("invalid legacy item: %+v", item)
		}
	}
	var editor, manual bool
	for _, rec := range status.Recommendations {
		switch rec.Name {
		case "editor":
			editor = rec.Risk == "high" && strings.Contains(rec.Impact, "quarantined")
		case "node":
			manual = strings.Contains(rec.Impact, "manual approval")
		}
	}
	if !editor || !manual {
		t.Fatalf("protections missing from plan: %+v", status.Recommendations)
	}
	p, proj, err := cachedFindings(store, now)
	if err != nil {
		t.Fatal(err)
	}
	fleet := localFleetReport("lab", cfg, p, proj)
	fleet.evaluate(cfg.Team, now)
	if fleet.ChecksEnabled || len(fleet.Review) != 1 || !strings.Contains(fleet.Review[0], "unconfirmed") {
		t.Fatalf("old scan must not claim advisory coverage: %+v", fleet)
	}
	for path, body := range fixtures {
		if got, err := os.ReadFile(path); err != nil || string(got) != body {
			t.Fatalf("read-only upgrade changed %s: %v", filepath.Base(path), err)
		}
	}
	// A real 6.3 read-modify-write must preserve operational state.
	origTTY := greetingOnTerminal
	greetingOnTerminal = func() bool { return true }
	t.Cleanup(func() { greetingOnTerminal = origTTY })
	for i := range 2 {
		code, out := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{greeting: true, plain: true}) })
		if code != 0 || (out != "") != (i == 0) {
			t.Fatalf("greeting %d: %d %q", i, code, out)
		}
	}
	ds, err := store.LoadDaemonState()
	if err != nil || ds.LastNotifyHash != "previous" || ds.PreferredTerminal != "iTerm.app" || ds.StagedCasks["chat"].NewVer != "2.1" ||
		!ds.IsQuarantined("cask:editor", "5.1") || ds.IsQuarantined("cask:editor", "5.2") || ds.CustomStepLastRun["sdk"].IsZero() {
		t.Fatalf("state lost after first greeting: %+v %v", ds, err)
	}
	rules, err := store.LoadRules()
	if err != nil || !rules.IsSnoozed("formula:jq", "1.8.0", now) || rules.IsSnoozed("formula:jq", "1.8.1", now) ||
		rules.PolicyFor("formula:gh") != state.PolicyAlwaysAuto {
		t.Fatalf("legacy rules: %+v %v", rules, err)
	}
}

func TestUpgradeFromV620PartialState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 20, 15)
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		body    string
		pending int
		badge   string
	}{
		{`{"checked_at":"0001-01-01T00:00:00Z","mode":"prefetch","skipped_reason":"offline","total_pending":0}`, 0, "?"},
		{`{"mode":"prefetch","total_pending":2}`, 2, "↑2"},
	} {
		if err := os.WriteFile(store.PendingPath(), []byte(tt.body), 0o600); err != nil {
			t.Fatal(err)
		}
		at := time.Date(2026, 12, 6, 9, 25, 0, 0, time.UTC)
		p, proj, err := cachedFindings(store, at)
		if err != nil {
			t.Fatal(err)
		}
		report := localFleetReport("lab", cfg, p, proj)
		report.evaluate(cfg.Team, at)
		if report.Pending != tt.pending || report.ChecksEnabled || !slices.Contains(report.Review, "never checked") {
			t.Fatalf("partial cache treated as current: %+v", report)
		}
		view, err := menuStatus(cfg, store, at)
		if err != nil || view.Badge != tt.badge || view.Headline != "No check recorded" || view.ChecksEnabled {
			t.Fatalf("partial cache menu: %+v %v", view, err)
		}
	}
	if contents, err := os.ReadDir(cfg.StateDir); err != nil || len(contents) != 1 {
		t.Fatalf("legacy reads created state: %v %v", contents, err)
	}
}
