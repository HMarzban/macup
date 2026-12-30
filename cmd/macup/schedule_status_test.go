package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/HMarzban/macup/internal/ui"
)

func captureStdout(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	code := fn()
	_ = w.Close()
	os.Stdout = orig
	<-done
	_ = r.Close()
	return code, buf.String()
}

func assertPure7BitASCII(t *testing.T, label, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == 0x1b {
			t.Fatalf("%s contains ANSI escape byte at offset %d:\n%s", label, i, s)
		}
		if b >= 0x80 {
			t.Fatalf("%s contains non-ASCII byte 0x%x at offset %d:\n%s", label, b, i, s)
		}
	}
}

func TestCmdStatusPromptGreetingAndPlainASCII(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.Schedule.Mode = "smart-apply"

	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Now()
	pending := &state.PendingStatus{
		CheckedAt:        now.Add(-10 * time.Minute),
		Mode:             "smart-apply",
		OutdatedFormulae: []string{"node", "gh"},
		OutdatedCasks:    []string{"slack"},
		MajorBumps:       []string{"node"},
		PrefetchedCount:  2,
		EstApplySec:      11,
		TotalPending:     3,
		LastAutonomousAt: now.Add(-10 * time.Minute),
		AutoAppliedRecent: []state.Change{
			{Group: "Formulae", Name: "jq", Old: "1.7", New: "1.7.1", AutoApplied: true},
		},
	}
	if err := store.SavePending(pending); err != nil {
		t.Fatal(err)
	}

	// Snooze gh so prompt & status count ONLY unsnoozed (node + slack = 2, with ! for node major).
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "gh"), Until: now.Add(24 * time.Hour)})
	if err := store.SaveRules(rules); err != nil {
		t.Fatal(err)
	}

	code, out := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{subcmd: "status", prompt: true})
	})
	if code != 0 || out != "↑2!" {
		t.Fatalf("status --prompt = (code=%d, %q), want (0, \"↑2!\")", code, out)
	}

	code, out = captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{subcmd: "status", prompt: true, plain: true})
	})
	if code != 0 || out != "^2!" {
		t.Fatalf("status --prompt --plain = (code=%d, %q), want (0, \"^2!\")", code, out)
	}

	// A preview must not consume the next real greeting.
	code, preview := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{subcmd: "status", greeting: true, plain: true, dryRun: true})
	})
	if code != 0 || preview == "" {
		t.Fatalf("greeting preview: code=%d out=%q", code, preview)
	}

	// A shell with no terminal shows nothing to anyone, so it records nothing.
	for range 2 {
		if _, hidden := captureStdout(t, func() int {
			return cmdStatus(cfg, store, cliFlags{subcmd: "status", greeting: true, plain: true})
		}); hidden != preview {
			t.Fatalf("a hidden shell used up the greeting: %q", hidden)
		}
	}
	origTTY := greetingOnTerminal
	greetingOnTerminal = func() bool { return true }
	t.Cleanup(func() { greetingOnTerminal = origTTY })

	// --greeting emits 1 line <= 90 chars and suppresses identical second call via LastGreetingHash.
	code, g1 := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{subcmd: "status", greeting: true, plain: true})
	})
	g1Trim := strings.TrimSpace(g1)
	if code != 0 || g1 != preview || len(g1Trim) > 90 {
		t.Fatalf("unexpected --greeting: code=%d len=%d out=%q", code, len(g1Trim), g1Trim)
	}
	assertPure7BitASCII(t, "status --greeting --plain", g1)

	code, g2 := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{subcmd: "status", greeting: true, plain: true})
	})
	if code != 0 || g2 != "" {
		t.Fatalf("expected deduplicated empty second --greeting, got code=%d out=%q", code, g2)
	}

	// --plain Bento card MUST be 100% 7-bit ASCII and split While You Worked / Needs Your Call.
	code, card := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{subcmd: "status", plain: true})
	})
	if code != 0 || !strings.Contains(card, "WHILE YOU WORKED") || !strings.Contains(card, "NEEDS YOUR CALL") {
		t.Fatalf("status --plain missing split sections (code=%d):\n%s", code, card)
	}
	assertPure7BitASCII(t, "status --plain", card)
}

func TestCmdRollbackListPruneUnquarantineAndPlainASCII(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Now()

	activeRec := &state.RollbackRecord{
		ID: "20261128-100000-gh", Timestamp: now.Add(-time.Hour),
		Kind: "formula", Name: "gh", OldVer: "2.60.0", NewVer: "2.61.0",
		WasLinked: true, Status: "active", ExpiresAt: now.Add(6 * 24 * time.Hour),
	}
	expiredRec := &state.RollbackRecord{
		ID: "20261101-100000-jq", Timestamp: now.Add(-10 * 24 * time.Hour),
		Kind: "formula", Name: "jq", OldVer: "1.7.0", NewVer: "1.7.1",
		WasLinked: true, Status: "active", ExpiresAt: now.Add(-24 * time.Hour),
	}
	if err := store.SaveRollback(activeRec); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRollback(expiredRec); err != nil {
		t.Fatal(err)
	}
	ds := state.NewDaemonState()
	ds.RecordStrike(state.RuleKey("formula", "ripgrep"), "15.0.0", "dyld error", true, now)
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}

	// List in --plain -> pure 7-bit ASCII containing gh and ripgrep quarantine.
	code, out := captureStdout(t, func() int {
		return cmdRollback(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "rollback", list: true, plain: true})
	})
	if code != 0 || !strings.Contains(out, "gh") || !strings.Contains(out, "ripgrep") {
		t.Fatalf("rollback --list --plain unexpected (code=%d):\n%s", code, out)
	}
	assertPure7BitASCII(t, "rollback --list --plain", out)

	// --prune removes only expired jq record.
	code, out = captureStdout(t, func() int {
		return cmdRollback(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "rollback", prune: true, jsonOut: true})
	})
	if code != 0 {
		t.Fatalf("rollback --prune failed: code=%d out=%s", code, out)
	}
	var pruned map[string]int
	if err := json.Unmarshal([]byte(out), &pruned); err != nil || pruned["pruned"] != 1 {
		t.Fatalf("expected pruned=1, got %q err=%v", out, err)
	}

	// A preview and a concurrent tick both leave the active quarantine intact.
	before, err := os.ReadFile(store.DaemonStatePath())
	if err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{true, false} {
		want := 0
		var lock *state.Lock
		if !preview {
			lock, err = store.AcquireLock()
			if err != nil {
				t.Fatal(err)
			}
			want = 1
		}
		code, _ = captureStdout(t, func() int {
			return cmdRollback(t.Context(), cfg, store, nil, nil, cliFlags{unquarantine: "ripgrep", dryRun: preview})
		})
		lock.Release()
		if got, err := os.ReadFile(store.DaemonStatePath()); code != want || err != nil || !bytes.Equal(got, before) {
			t.Fatalf("preview=%t code=%d state=%q err=%v", preview, code, got, err)
		}
	}

	// --unquarantine clears ripgrep.
	code, _ = captureStdout(t, func() int {
		return cmdRollback(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "rollback", unquarantine: "ripgrep"})
	})
	if code != 0 {
		t.Fatalf("rollback --unquarantine failed: code=%d", code)
	}
	ds2, _ := store.LoadDaemonState()
	if ds2.IsQuarantined(state.RuleKey("formula", "ripgrep"), "15.0.0") {
		t.Errorf("expected ripgrep quarantine cleared")
	}

	// --dry-run rollback target works offline without mutating.
	code, dryOut := captureStdout(t, func() int {
		return cmdRollback(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "rollback", dryRun: true, subArgs: []string{"gh"}})
	})
	if code != 0 || !strings.Contains(dryOut, "2.61.0 -> 2.60.0") {
		t.Fatalf("rollback dry-run unexpected: code=%d out=%q", code, dryOut)
	}
}

func TestPersistScheduleConfigAndApplyModeIsolated(t *testing.T) {
	tmp := isolatedCLIHome(t)

	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")

	sc := cfg.Schedule
	sc.Mode = "smart-apply"
	sc.Hour = 8
	sc.Minute = 30
	if err := persistScheduleConfig(cfg.ConfigPath, sc); err != nil {
		t.Fatalf("persistScheduleConfig: %v", err)
	}
	t.Setenv("MACUP_CONFIG", cfg.ConfigPath)
	loaded, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load after persist: %v", err)
	}
	if loaded.Schedule.Mode != "smart-apply" || loaded.Schedule.Hour != 8 || loaded.Schedule.Minute != 30 {
		t.Errorf("persisted schedule mismatch: %+v", loaded.Schedule)
	}

	if err := applyScheduleMode(context.Background(), cfg, nil, "prefetch"); err != nil {
		t.Fatalf("applyScheduleMode: %v", err)
	}
	if cfg.Schedule.Mode != "prefetch" {
		t.Errorf("expected mode prefetch, got %q", cfg.Schedule.Mode)
	}

	// Verify Bug #3 fix in buildPendingFromRun: deferred formulae go to OutdatedFormulae, casks to OutdatedCasks.
	rec := &state.RunRecord{
		Steps: []state.StepRecord{
			{
				ID: "brew-upgrade",
				DeferredCasks: []state.DeferredCask{
					{Cask: "node", Kind: "formula", Old: "22.0.0", New: "24.0.0", Reason: "major bump", Cached: true},
					{Cask: "slack", Kind: "cask", Old: "4.40", New: "4.41", Reason: "Slack.app is running", Cached: true},
				},
			},
		},
	}
	p := triage.FromRun(rec, nil, time.Now()).ToPendingStatus(triage.PendingOpts{Mode: "smart-apply"})
	if len(p.OutdatedFormulae) != 1 || p.OutdatedFormulae[0] != "node" {
		t.Errorf("expected formula node in OutdatedFormulae, got %v", p.OutdatedFormulae)
	}
	if len(p.OutdatedCasks) != 1 || p.OutdatedCasks[0] != "slack" {
		t.Errorf("expected cask slack in OutdatedCasks, got %v", p.OutdatedCasks)
	}
}

func TestScheduleStalePlistAndPausedStatusCardPlainASCII(t *testing.T) {
	tmp := isolatedCLIHome(t)
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)

	// Write a stale Cellar LaunchAgent plist in isolated $HOME so cmdSchedule status hits the StalePath warning.
	plistPath := automate.PlistPath()
	if err := os.MkdirAll(filepath.Dir(plistPath), 0o700); err != nil {
		t.Fatal(err)
	}
	stalePlist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>dev.macup.agent</string>
<key>ProgramArguments</key><array><string>/opt/homebrew/Cellar/macup/6.2.0/bin/macup</string><string>daemon</string></array>
</dict></plist>`
	if err := os.WriteFile(plistPath, []byte(stalePlist), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := captureStdout(t, func() int {
		return cmdSchedule(context.Background(), cfg, store, nil, cliFlags{subcmd: "schedule", plain: true})
	})
	if code != 0 || !strings.Contains(out, "Homebrew Cellar") {
		t.Fatalf("schedule status --plain failed (code=%d):\n%s", code, out)
	}
	assertPure7BitASCII(t, "schedule status --plain (stale plist)", out)

	// RenderStatusCard with AgentPaused=true in ModeASCII must stay pure 7-bit ASCII.
	card := ui.RenderStatusCard(ui.StatusCardInput{
		Pending:     &state.PendingStatus{CheckedAt: time.Now().Add(-5 * time.Minute), Mode: "prefetch"},
		Mode:        "prefetch",
		AgentPaused: true,
		Now:         time.Now(),
	}, ui.NewTheme(ui.ModeASCII), 96)
	if !strings.Contains(card, "Autopilot paused") {
		t.Fatalf("expected Autopilot paused in status card:\n%s", card)
	}
	assertPure7BitASCII(t, "RenderStatusCard paused ModeASCII", card)
}
