package automate

import (
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type mockRunner struct {
	mu      sync.Mutex
	calls   []string
	handler func(spec runner.CmdSpec) runner.Result
	paths   map[string]string
}

func (m *mockRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	m.mu.Lock()
	m.calls = append(m.calls, spec.Name+" "+strings.Join(spec.Args, " "))
	h := m.handler
	m.mu.Unlock()
	if h != nil {
		return h(spec)
	}
	return runner.Result{ExitCode: 0}
}

func (m *mockRunner) LookPath(file string) (string, error) {
	if m.paths != nil {
		if p, ok := m.paths[file]; ok {
			return p, nil
		}
	}
	return "/usr/bin/" + file, nil
}

func (m *mockRunner) BaseEnv() []string { return nil }

func (m *mockRunner) recordedCalls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

func TestBuildLaunchdPlistFastTickAndNoWatchPaths(t *testing.T) {
	plist := BuildLaunchdPlist("/opt/homebrew/bin/macup", "/Users/test/Library/Logs/macup", nil)
	var parsed any
	if err := xml.Unmarshal([]byte(plist), &parsed); err != nil {
		t.Fatalf("generated plist is not valid XML: %v\n%s", err, plist)
	}
	for _, want := range []string{
		"<string>dev.macup.agent</string>",
		"<string>/opt/homebrew/bin/macup</string>",
		"<string>daemon</string>",
		"<key>StartInterval</key>",
		"<integer>900</integer>",
		"<key>ThrottleInterval</key>",
		"<integer>120</integer>",
		"<key>LowPriorityIO</key>",
		"<key>LowPriorityBackgroundIO</key>",
		"<string>Background</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist missing %q", want)
		}
	}
	for _, forbid := range []string{"WatchPaths", "--mode", "safe-apply", "smart-apply", "/Cellar/"} {
		if strings.Contains(plist, forbid) {
			t.Errorf("plist must not contain %q", forbid)
		}
	}
}

func TestPlistPathEnvOverrideAndInspectStaleCellar(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", dir)
	wantPath := filepath.Join(dir, AgentLabel+".plist")
	if got := PlistPath(); got != wantPath {
		t.Fatalf("PlistPath() = %q, want %q", got, wantPath)
	}

	legacy := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>ProgramArguments</key><array><string>/opt/homebrew/Cellar/macup/5.1.0/bin/macup</string><string>daemon</string></array>
<key>StartInterval</key><integer>21600</integer>
</dict></plist>`
	if err := os.WriteFile(wantPath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	mr := &mockRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			if filepath.Base(spec.Name) == "launchctl" && len(spec.Args) > 0 && spec.Args[0] == "print" {
				return runner.Result{ExitCode: 0, Output: "  pid = 4242\n  last exit code = 0\n"}
			}
			if filepath.Base(spec.Name) == "launchctl" && len(spec.Args) > 0 && spec.Args[0] == "print-disabled" {
				return runner.Result{ExitCode: 0, Output: `  "dev.macup.agent" => enabled`}
			}
			return runner.Result{ExitCode: 0}
		},
	}

	sc := config.ScheduleConfig{Mode: "smart-apply", Hour: 8, Minute: 30}
	info := InspectAgent(context.Background(), mr, dir, sc)
	if !info.Installed || !info.Loaded || info.Paused {
		t.Fatalf("unexpected inspect flags: %+v", info)
	}
	if !info.StalePath {
		t.Errorf("expected StalePath=true for Cellar plist binary %q", info.BinaryPath)
	}
	if info.Mode != "smart-apply" || info.Schedule != "daily at 08:30" || info.PID != 4242 {
		t.Errorf("unexpected inspect values: %+v", info)
	}
}

func TestResolveStableBinaryPath(t *testing.T) {
	if got := ResolveStableBinaryPath("/opt/homebrew/bin/macup"); got != "/opt/homebrew/bin/macup" {
		t.Errorf("stable brew path changed: %q", got)
	}
	tmp := filepath.Join(t.TempDir(), "custom-macup")
	if got := ResolveStableBinaryPath(tmp); got != tmp {
		t.Errorf("custom path changed: %q", got)
	}
}

func TestRotateDaemonLog(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "daemon.log")
	small := strings.Repeat("a", 100)
	if err := os.WriteFile(logPath, []byte(small), 0o644); err != nil {
		t.Fatal(err)
	}
	rotated, err := RotateDaemonLog(logPath, 200)
	if err != nil || rotated {
		t.Fatalf("small log should not rotate: rotated=%v err=%v", rotated, err)
	}

	big := strings.Repeat("log line\n", 50)
	if err := os.WriteFile(logPath, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	rotated, err = RotateDaemonLog(logPath, 200)
	if err != nil || !rotated {
		t.Fatalf("big log should rotate: rotated=%v err=%v", rotated, err)
	}
	if st, err := os.Stat(logPath); err != nil || st.Size() != 0 {
		t.Fatalf("expected truncated daemon.log size=0, got %v err=%v", st, err)
	}
	arch, err := os.ReadFile(logPath + ".1")
	if err != nil || string(arch) != big {
		t.Fatalf("expected rotated archive to match original content")
	}
}

func TestNotificationEngine(t *testing.T) {
	// Overnight quiet hours 22:00..08:00.
	t23 := time.Date(2026, 11, 28, 23, 30, 0, 0, time.Local)
	t07 := time.Date(2026, 11, 29, 7, 15, 0, 0, time.Local)
	t14 := time.Date(2026, 11, 28, 14, 0, 0, 0, time.Local)
	if !InQuietHours(t23, "22:00", "08:00") || !InQuietHours(t07, "22:00", "08:00") {
		t.Errorf("expected 23:30 and 07:15 inside 22:00..08:00")
	}
	if InQuietHours(t14, "22:00", "08:00") {
		t.Errorf("expected 14:00 outside quiet hours")
	}
	if InQuietHours(t23, "22:00", "22:00") {
		t.Errorf("equal start/end should disable quiet hours")
	}

	items := []ActionableItem{
		{Kind: "formula", Name: "node", Version: "24.0.0", Reason: "major bump", Critical: true},
		{Kind: "cask", Name: "slack", Version: "4.42", Reason: "outdated cask"},
	}

	// Quiet hours blocks background notification.
	d := DecideNotification(NotifyInput{
		Policy: "actionable", QuietStart: "22:00", QuietEnd: "08:00", Now: t23, ActionableItems: items,
	})
	if d.Send || d.Reason != "quiet hours" {
		t.Errorf("expected quiet hours suppression, got %+v", d)
	}

	// Daytime actionable sends with stable SHA-256 hash; duplicate hash suppresses repeat.
	d1 := DecideNotification(NotifyInput{
		Policy: "actionable", QuietStart: "22:00", QuietEnd: "08:00", Now: t14, ActionableItems: items, AutoAppliedCount: 3,
	})
	if !d1.Send || d1.Hash == "" || !strings.Contains(d1.Subtitle, "3 auto-updated") || d1.DeepLink != "macup://attention" {
		t.Fatalf("expected send on first actionable pass, got %+v", d1)
	}
	d2 := DecideNotification(NotifyInput{
		Policy: "actionable", QuietStart: "22:00", QuietEnd: "08:00", Now: t14.Add(time.Hour), LastHash: d1.Hash, ActionableItems: items,
	})
	if d2.Send || d2.Reason != "duplicate fingerprint" {
		t.Errorf("expected dedup on identical fingerprint, got %+v", d2)
	}

	// Critical-only skips non-critical items.
	dCrit := DecideNotification(NotifyInput{
		Policy: "critical", Now: t14, ActionableItems: []ActionableItem{{Kind: "cask", Name: "slack", Reason: "minor"}},
	})
	if dCrit.Send {
		t.Errorf("critical policy should suppress non-critical items: %+v", dCrit)
	}

	// Weekly cooldown enforces 7d gap unless rollback alert.
	dWeek := DecideNotification(NotifyInput{
		Policy: "weekly", Now: t14, LastNotifyAt: t14.Add(-24 * time.Hour), ActionableItems: items,
	})
	if dWeek.Send {
		t.Errorf("weekly policy should suppress within 7d: %+v", dWeek)
	}

	// Weekly auto-only hash must use ISO week (not month "01"!).
	tJan15 := time.Date(2026, 1, 15, 14, 0, 0, 0, time.Local) // 2026-W03 (month 01 != week 03)
	dWeekISO := DecideNotification(NotifyInput{
		Policy: "weekly", Now: tJan15, AutoAppliedCount: 4,
	})
	if !dWeekISO.Send || dWeekISO.Hash != "weekly-auto-4-2026-W03" {
		t.Errorf("expected ISO week hash weekly-auto-4-2026-W03, got %+v", dWeekISO)
	}
	tISOYearWrap := time.Date(2024, 12, 30, 14, 0, 0, 0, time.Local) // ISO 2025-W01
	dWeekWrap := DecideNotification(NotifyInput{
		Policy: "weekly", Now: tISOYearWrap, AutoAppliedCount: 2,
	})
	if !dWeekWrap.Send || dWeekWrap.Hash != "weekly-auto-2-2025-W01" {
		t.Errorf("expected ISO year-boundary hash weekly-auto-2-2025-W01, got %+v", dWeekWrap)
	}

	// Synchronous SendRichNotification fallback runs /usr/bin/osascript with safe argv.
	mr := &mockRunner{}
	if usedApp, err := SendRichNotification(context.Background(), mr, Notification{Title: "macup", Body: "2 ready"}, NotifierConfig{}); err != nil || usedApp {
		t.Fatalf("SendRichNotification fallback failed: usedApp=%v err=%v", usedApp, err)
	}
	if calls := mr.recordedCalls(); len(calls) != 1 || !strings.HasPrefix(calls[0], "/usr/bin/osascript ") {
		t.Errorf("expected synchronous /usr/bin/osascript call, got %v", calls)
	}
}

func TestNotificationCriticalFailuresAndNoSyntheticAppNames(t *testing.T) {
	t14 := time.Date(2026, 12, 7, 14, 0, 0, 0, time.Local)

	// 1. policy=critical + Failures + only non-critical items: must report failure, NOT "1 critical update ready" or non-critical item.
	dFailCrit := DecideNotification(NotifyInput{
		Policy:          "critical",
		Now:             t14,
		ActionableItems: []ActionableItem{{Kind: "cask", Name: "Slack", Reason: "minor"}},
		Failures:        []string{"brew-upgrade: timeout"},
	})
	if !dFailCrit.Send || dFailCrit.DeepLink != "macup://attention" {
		t.Fatalf("expected send for critical+failures, got %+v", dFailCrit)
	}
	if strings.Contains(dFailCrit.Subtitle, "critical update") || !strings.Contains(dFailCrit.Subtitle, "1 step failed") {
		t.Errorf("critical+failures subtitle must report failure cleanly, got %q", dFailCrit.Subtitle)
	}
	if strings.Contains(dFailCrit.Body, "Slack") || !strings.Contains(dFailCrit.Body, "brew-upgrade: timeout") {
		t.Errorf("critical+failures body must preview failure and exclude non-critical Slack, got %q", dFailCrit.Body)
	}

	// 2. policy=critical + critical item + non-critical item + failure: both critical update & failure shown, non-critical excluded.
	dBothCrit := DecideNotification(NotifyInput{
		Policy: "critical",
		Now:    t14,
		ActionableItems: []ActionableItem{
			{Kind: "formula", Name: "node", Reason: "major bump", Critical: true},
			{Kind: "cask", Name: "Slack", Reason: "minor"},
		},
		Failures: []string{"cargo: build failed"},
	})
	if !dBothCrit.Send || dBothCrit.Subtitle != "1 critical update ready · 1 failed" {
		t.Errorf("unexpected critical+update+failure subtitle: %+v", dBothCrit)
	}
	if !strings.Contains(dBothCrit.Body, "cargo: build failed") || !strings.Contains(dBothCrit.Body, "node (major)") || strings.Contains(dBothCrit.Body, "Slack") {
		t.Errorf("unexpected critical+update+failure body: %q", dBothCrit.Body)
	}

	// 3. policy=actionable + actionable items + failure: never drop failures!
	dBothAct := DecideNotification(NotifyInput{
		Policy:          "actionable",
		Now:             t14,
		ActionableItems: []ActionableItem{{Kind: "cask", Name: "Slack", Reason: "outdated cask"}},
		Failures:        []string{"brew-upgrade: network error"},
	})
	if !dBothAct.Send || !strings.Contains(dBothAct.Subtitle, "1 update ready for review") || !strings.Contains(dBothAct.Subtitle, "1 failed") {
		t.Errorf("actionable+failure must show both counts in subtitle, got %+v", dBothAct)
	}
	if !strings.Contains(dBothAct.Body, "brew-upgrade: network error") || !strings.Contains(dBothAct.Body, "Slack") {
		t.Errorf("actionable+failure must show both previews in body, got %q", dBothAct.Body)
	}

	// 4. FilterUnsnoozedActionable must never invent synthetic "app-1"/"app-2" names in banner previews.
	p1 := &state.PendingStatus{SparkleUpdates: 1}
	p2 := &state.PendingStatus{SparkleUpdates: 2}
	items1, _ := FilterUnsnoozedActionable(p1, state.NewRuleSet(), t14)
	items2, _ := FilterUnsnoozedActionable(p2, state.NewRuleSet(), t14)
	if len(items2) != 2 {
		t.Fatalf("expected 2 actionable items for 2 SparkleUpdates, got %d", len(items2))
	}
	if FingerprintActionable(items1, nil, nil) == FingerprintActionable(items2, nil, nil) {
		t.Errorf("expected distinct fingerprints for 1 vs 2 SparkleUpdates")
	}
	dApps := DecideNotification(NotifyInput{
		Policy:          "actionable",
		Now:             t14,
		ActionableItems: items2,
	})
	if !dApps.Send || dApps.Subtitle != "2 updates ready for review" {
		t.Fatalf("unexpected SparkleUpdates notification: %+v", dApps)
	}
	if strings.Contains(dApps.Body, "app-1") || strings.Contains(dApps.Body, "app-2") {
		t.Errorf("banner body must not contain synthetic placeholder names: %q", dApps.Body)
	}
	if dApps.Body != "Click to review pending updates" {
		t.Errorf("expected clean fallback body for unnamed app updates, got %q", dApps.Body)
	}
}

func TestPolicyEngineAndExplain(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.Local)
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "gh"), Until: now.Add(24 * time.Hour)})
	rules.SetPolicy(state.RuleKey("formula", "node"), state.PolicyAlwaysAuto)

	ds := state.NewDaemonState()
	ds.RecordStrike(state.RuleKey("formula", "jq"), "1.8.0", "dyld missing", true, now)

	smartSC := config.ScheduleConfig{Mode: "smart-apply", AppQuitGraceMin: 5}

	cases := []struct {
		name string
		in   PolicyInput
		want PolicyAction
	}{
		{
			name: "quarantined skipped",
			in:   PolicyInput{Name: "jq", Kind: "formula", OldVer: "1.7.1", NewVer: "1.8.0", Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionSkipQuarantined,
		},
		{
			name: "quarantine lifts on newer upstream version",
			in:   PolicyInput{Name: "jq", Kind: "formula", OldVer: "1.7.1", NewVer: "1.8.1", Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionAutoApply,
		},
		{
			name: "snoozed skipped",
			in:   PolicyInput{Name: "gh", Kind: "formula", OldVer: "2.60.0", NewVer: "2.61.0", Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionSkipSnoozed,
		},
		{
			name: "always-auto overrides major bump",
			in:   PolicyInput{Name: "node", Kind: "formula", OldVer: "22.1.0", NewVer: "24.0.0", Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionAutoApply,
		},
		{
			name: "major bump deferred by default",
			in:   PolicyInput{Name: "ripgrep", Kind: "formula", OldVer: "14.1.0", NewVer: "15.0.0", Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionDefer,
		},
		{
			name: "CalVer auto-applied",
			in:   PolicyInput{Name: "yt-dlp", Kind: "formula", OldVer: "2026.11.1", NewVer: "2027.01.1", Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionAutoApply,
		},
		{
			name: "running pure-app cask staged for quit",
			in:   PolicyInput{Name: "cursor", Kind: "cask", OldVer: "1.1.0", NewVer: "1.2.0", PureAppSafe: true, RunningApp: true, Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionStageForQuit,
		},
		{
			name: "closed pure-app cask auto-applied",
			in:   PolicyInput{Name: "cursor", Kind: "cask", OldVer: "1.1.0", NewVer: "1.2.0", PureAppSafe: true, RunningApp: false, Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionAutoApply,
		},
		{
			name: "unsafe pkg/launchctl cask always deferred",
			in:   PolicyInput{Name: "orbstack", Kind: "cask", OldVer: "1.9.0", NewVer: "1.9.1", PureAppSafe: false, RunningApp: false, Schedule: smartSC, Rules: rules, Daemon: ds, Now: now},
			want: ActionDefer,
		},
		{
			name: "prefetch mode defers everything",
			in:   PolicyInput{Name: "ripgrep", Kind: "formula", OldVer: "14.1.0", NewVer: "14.1.1", Schedule: config.ScheduleConfig{Mode: "prefetch"}, Rules: rules, Daemon: ds, Now: now},
			want: ActionDefer,
		},
	}

	var decisions []PolicyDecision
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluatePolicy(tc.in)
			decisions = append(decisions, got)
			if got.Action != tc.want {
				t.Errorf("EvaluatePolicy(%s) = %q (%s), want %q", tc.name, got.Action, got.Explanation, tc.want)
			}
		})
	}
	exp := FormatPolicyExplain(decisions)
	if !strings.Contains(exp, "stage-for-quit") || !strings.Contains(exp, "skip-quarantined") {
		t.Errorf("FormatPolicyExplain missing expected actions:\n%s", exp)
	}
}

func TestDaemonScheduleHysteresisAndGreeting(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.Local)
	ds := state.NewDaemonState()
	sc := config.ScheduleConfig{Mode: "smart-apply", IntervalHours: 6, Hour: -1, AppQuitGraceMin: 5}

	// Fresh state -> due immediately.
	if due, _, _ := ShouldRunScan(now, sc, ds, false); !due {
		t.Fatalf("expected scan due on zero LastScanAt")
	}
	ds.LastScanAt = now.Add(-2 * time.Hour)
	if due, _, _ := ShouldRunScan(now, sc, ds, false); due {
		t.Fatalf("expected scan not due after only 2h of 6h interval")
	}

	// Daily slot catch-up after wake.
	dailySC := config.ScheduleConfig{Mode: "smart-apply", Hour: 8, Minute: 30}
	ds.LastScanAt = time.Date(2026, 11, 27, 9, 0, 0, 0, time.Local)
	if due, _, _ := ShouldRunScan(now, dailySC, ds, false); !due {
		t.Fatalf("expected daily 08:30 slot to catch up at 10:00")
	}

	// Backoff defers until NextEligibleAt.
	ds.RecordBackoff(now, "offline", true)
	if due, _, _ := ShouldRunScan(now.Add(2*time.Minute), dailySC, ds, false); due {
		t.Fatalf("expected backoff to defer run")
	}
	ds.ResetBackoff()

	// App-quit 5m hysteresis + reopen reset + screen-lock immediate apply.
	SyncStagedFromDeferred(ds, []state.DeferredCask{
		{Cask: "cursor", Kind: "cask", AppName: "Cursor", Old: "1.0", New: "1.1", Cached: true, SafeAutoApply: true},
	}, now)
	// Running -> not ready, ClosedSince zero.
	if ready := UpdateStagedCasks(now, ds, map[string]bool{"cursor.app": true}, 5, false); len(ready) != 0 {
		t.Fatalf("running app must not be ready")
	}
	// First closed tick -> sets ClosedSince, not ready yet.
	if ready := UpdateStagedCasks(now.Add(time.Minute), ds, map[string]bool{}, 5, false); len(ready) != 0 {
		t.Fatalf("app closed 0m must wait for 5m grace")
	}
	// Reopened at +3m -> resets ClosedSince.
	if ready := UpdateStagedCasks(now.Add(3*time.Minute), ds, map[string]bool{"cursor.app": true}, 5, false); len(ready) != 0 {
		t.Fatalf("reopened app must reset timer")
	}
	if !ds.StagedCasks["cursor"].ClosedSince.IsZero() {
		t.Fatalf("ClosedSince should be cleared when app reopened")
	}
	// Closed again at +4m -> ready at +9m (5m elapsed).
	_ = UpdateStagedCasks(now.Add(4*time.Minute), ds, map[string]bool{}, 5, false)
	if ready := UpdateStagedCasks(now.Add(9*time.Minute), ds, map[string]bool{}, 5, false); len(ready) != 1 {
		t.Fatalf("expected app ready after 5m closed, got %d", len(ready))
	}
	// Screen locked applies immediately on first closed tick.
	ds.StagedCasks["cursor"] = state.StagedCask{Token: "cursor", AppName: "Cursor.app", SafeAuto: true}
	if ready := UpdateStagedCasks(now.Add(10*time.Minute), ds, map[string]bool{}, 5, true); len(ready) != 1 {
		t.Fatalf("expected immediate ready when screen locked")
	}

	// Greeting <=90 chars, 7-bit plain ASCII, deduped on repeat.
	p := &state.PendingStatus{
		CheckedAt:        now,
		OutdatedFormulae: []string{"node"},
		MajorBumps:       []string{"node"},
		PrefetchedCount:  1,
		TotalPending:     1,
		AutoAppliedRecent: []state.Change{
			{Group: "Formulae", Name: "gh", Old: "2.60", New: "2.61"},
		},
		LastAutonomousAt: now,
	}
	line, hash := BuildGreetingLine(p, state.NewRuleSet(), ds, now, true)
	if line == "" || len(line) > 90 {
		t.Fatalf("unexpected greeting line (len=%d): %q", len(line), line)
	}
	for i := 0; i < len(line); i++ {
		if line[i] >= 0x80 {
			t.Errorf("plain greeting contains non-ASCII byte 0x%x in %q", line[i], line)
		}
	}
	ds.LastGreetingHash = hash
	if dup, _ := BuildGreetingLine(p, state.NewRuleSet(), ds, now, true); dup != "" {
		t.Errorf("expected empty greeting when hash unchanged, got %q", dup)
	}
}
