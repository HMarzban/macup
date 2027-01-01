package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/HMarzban/macup/internal/ui"
)

type v61CLIRunner struct{}

func (v61CLIRunner) Run(_ context.Context, _ runner.CmdSpec) runner.Result { return runner.Result{} }
func (v61CLIRunner) LookPath(file string) (string, error)                  { return "/usr/bin/" + file, nil }
func (v61CLIRunner) BaseEnv() []string                                     { return nil }

func TestV61StatusJSONSchemaV2AndExitCodeCheck(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.LogDir = tmp
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	store := state.NewStore(tmp, tmp, 10, 10)

	// Seed a pending snapshot so status --json populates counts, items, severity & schema_version=2.
	_ = store.SavePending(&state.PendingStatus{
		CheckedAt:        time.Now(),
		Mode:             "check",
		TotalPending:     2,
		OutdatedFormulae: []string{"git"},
		OutdatedCasks:    []string{"docker"},
	})

	code, out := captureStdout(t, func() int {
		return cmdStatus(cfg, store, cliFlags{jsonOut: true})
	})
	if code != 0 {
		t.Fatalf("expected cmdStatus exit 0, got %d", code)
	}

	var payload map[string]any
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("cmdStatus --json produced invalid JSON: %v\n%s", err, out)
	}
	if v, ok := payload["schema_version"].(float64); !ok || int(v) != 2 {
		t.Fatalf("expected schema_version=2, got %v", payload["schema_version"])
	}
	if v, ok := payload["pending_count"].(float64); !ok || int(v) != 2 {
		t.Fatalf("expected pending_count=2, got %v", payload["pending_count"])
	}
	if payload["pending"] == nil || payload["counts"] == nil || payload["items"] == nil {
		t.Fatalf("expected backward-compatible pending + v2 counts/items fields, got %+v", payload)
	}

	// Verify check --exit-code helper detects pending vs clean dry-run records.
	cleanRec := &state.RunRecord{DryRun: true, Result: "ok"}
	if hasPendingDryRunUpdates(cleanRec) {
		t.Fatal("expected clean dry-run record to return hasPendingDryRunUpdates=false")
	}
	pendingRec := &state.RunRecord{
		DryRun: true,
		Result: "ok",
		Steps: []state.StepRecord{
			{
				ID:     "brew-upgrade",
				Status: state.StatusOK,
				Changes: []state.Change{
					{Group: "Formulae", Name: "git", Display: "git 2.48 -> 2.49"},
				},
			},
		},
	}
	if !hasPendingDryRunUpdates(pendingRec) {
		t.Fatal("expected dry-run record with pending changes to return hasPendingDryRunUpdates=true")
	}

	// Advisory regression #1: dry-run brew-upgrade Details must populate pending.json,
	// while MinMacOS/MDM/snoozed DeferredCasks must be excluded!
	dryBrewRec := &state.RunRecord{
		DryRun: true,
		Result: "ok",
		Steps: []state.StepRecord{
			{
				ID:      "brew-upgrade",
				Status:  state.StatusOK,
				Details: []string{"formula git: 2.48 -> 2.49", "cask docker: 4.38 -> 4.39"},
				DeferredCasks: []state.DeferredCask{
					{Cask: "futureapp", MinMacOS: "macOS 28+", Reason: "requires macOS 28+"},
					{Cask: "falcon", RiskTags: []state.RiskTag{state.TagMDMManaged}, Reason: "MDM"},
					{Cask: "snoozedapp", Reason: "snoozed by user rule"},
				},
			},
		},
	}
	snoozes := state.NewRuleSet()
	snoozes.SetSnooze(state.SnoozeRule{Key: state.RuleKey("cask", "snoozedapp"), Until: time.Now().Add(time.Hour)})
	dp := triage.FromRun(dryBrewRec, snoozes, time.Now()).ToPendingStatus(triage.PendingOpts{Mode: "check"})
	if dp.TotalPending != 2 || len(dp.OutdatedFormulae) != 1 || len(dp.OutdatedCasks) != 1 {
		t.Fatalf("expected dry-run buildPendingFromRun to keep 1 formula + 1 cask and drop blocked/snoozed, got %+v", dp)
	}
	blockedOnlyRec := &state.RunRecord{
		DryRun: true,
		Result: "ok",
		Steps: []state.StepRecord{
			{
				ID:     "brew-upgrade",
				Status: state.StatusOK,
				DeferredCasks: []state.DeferredCask{
					{Cask: "futureapp", MinMacOS: "macOS 28+", Reason: "requires macOS 28+"},
				},
			},
		},
	}
	if hasPendingDryRunUpdates(blockedOnlyRec) {
		t.Fatal("expected OS-blocked-only dry-run NOT to return exit 10")
	}

	// Advisory regression #2: 0 pending items must serialize `"items": []` (never `null`)!
	emptyStore := state.NewStore(t.TempDir(), t.TempDir(), 10, 10)
	_, emptyOut := captureStdout(t, func() int {
		return cmdStatus(cfg, emptyStore, cliFlags{jsonOut: true})
	})
	if strings.Contains(emptyOut, `"items": null`) || !strings.Contains(emptyOut, `"items": []`) {
		t.Fatalf("expected empty status --json to emit `\"items\": []`, got:\n%s", emptyOut)
	}

	if got := automate.BrewShortToken("supabase/tap/supabase"); got != "supabase" {
		t.Fatalf("expected BrewShortToken -> supabase, got %q", got)
	}
}

func TestV61DetectPathShadowsAndIsolatedSettingsSync(t *testing.T) {
	if !isPathShadowPair("/usr/local/bin/brew", "/opt/homebrew/bin/brew", "arm64") {
		t.Fatal("expected /usr/local/bin/brew preceding /opt/homebrew/bin/brew on arm64 to be flagged")
	}
	if !isPathShadowPair("/usr/bin/git", "/opt/homebrew/bin/git", "arm64") {
		t.Fatal("expected /usr/bin/git preceding /opt/homebrew/bin/git to be flagged")
	}
	if isPathShadowPair("/opt/homebrew/bin/git", "/usr/bin/git", "arm64") {
		t.Fatal("expected Homebrew preceding /usr/bin NOT to be flagged as a shadow")
	}
	tmp := t.TempDir()
	// Non-shadowing temp directories must NOT produce false positives.
	dirA := filepath.Join(tmp, "a")
	dirB := filepath.Join(tmp, "b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(dirA, "node"), filepath.Join(dirB, "node")} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if got := detectPathShadows(dirA+":"+dirB, []string{"node"}); len(got) != 0 {
		t.Fatalf("expected non-system temp dirs not to emit false shadow warnings, got %v", got)
	}

	// Isolated settings save + LaunchAgent sync (strictly inside TempDir, zero real HOME mutations!).
	agentsDir := filepath.Join(tmp, "LaunchAgents")
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", agentsDir)
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")

	s := ui.AppSettingsFromConfig(cfg)
	s.DeferMajorCasks = true
	s.GreedyCasks = "all"
	s.ScheduleMode = "off"
	notice, err := saveAppSettingsAndSync(context.Background(), v61CLIRunner{}, cfg, s)
	if err != nil {
		t.Fatalf("saveAppSettingsAndSync failed: %v", err)
	}
	if notice == "" {
		t.Fatal("expected non-empty sync notice")
	}
	raw, err := os.ReadFile(cfg.ConfigPath)
	if err != nil {
		t.Fatalf("read saved config.toml: %v", err)
	}
	if !strings.Contains(string(raw), "defer_major_casks = true") || !strings.Contains(string(raw), `greedy_casks = "all"`) {
		t.Fatalf("expected defer_major_casks & greedy_casks in config.toml:\n%s", string(raw))
	}

	// Corporate-env wipe regression: changing schedule mode/interval in Settings when a non-stale
	// LaunchAgent plist already exists must NOT overwrite existing corporate env vars in the plist!
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The agent's binary must exist on any machine: a broken agent is reinstalled.
	agentBin := filepath.Join(dirA, "macup")
	if err := os.WriteFile(agentBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	existingPlist := automate.BuildLaunchdPlist(agentBin, cfg.LogDir, map[string]string{
		"HOMEBREW_API_DOMAIN": "https://mirror.corp.example/api",
		"SSL_CERT_FILE":       filepath.Join(tmp, "corp-ca.pem"),
	})
	if err := os.WriteFile(automate.PlistPath(), []byte(existingPlist), 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := ui.AppSettingsFromConfig(cfg)
	s2.ScheduleMode = "smart-apply"
	s2.ScheduleIntervalHours = 4
	if _, err := saveAppSettingsAndSync(context.Background(), v61CLIRunner{}, cfg, s2); err != nil {
		t.Fatalf("saveAppSettingsAndSync (preserve plist) failed: %v", err)
	}
	afterPlist, err := os.ReadFile(automate.PlistPath())
	if err != nil {
		t.Fatalf("read preserved plist: %v", err)
	}
	if !strings.Contains(string(afterPlist), "https://mirror.corp.example/api") || !strings.Contains(string(afterPlist), "corp-ca.pem") {
		t.Fatalf("saveAppSettingsAndSync wiped corporate env from existing LaunchAgent plist:\n%s", string(afterPlist))
	}
}

func TestV61UnifiedPinListAndTargets(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	cfg.StateDir = tmp
	cfg.LogDir = tmp
	store := state.NewStore(tmp, tmp, 10, 10)
	ctx := context.Background()

	// Pin an app, a Go tool, and a MAS app into isolated TempDir config.toml!
	if code := cmdPin(ctx, cfg, store, v61CLIRunner{}, nil, cliFlags{subArgs: []string{"--app", "MyCustomApp"}, plain: true}, false); code != 0 {
		t.Fatalf("cmdPin --app failed with code %d", code)
	}
	if code := cmdPin(ctx, cfg, store, v61CLIRunner{}, nil, cliFlags{subArgs: []string{"--go", "gopls"}, plain: true}, false); code != 0 {
		t.Fatalf("cmdPin --go failed with code %d", code)
	}
	if code := cmdPin(ctx, cfg, store, v61CLIRunner{}, nil, cliFlags{subArgs: []string{"--mas", "497799835"}, plain: true}, false); code != 0 {
		t.Fatalf("cmdPin --mas failed with code %d", code)
	}

	// Reload config via isolated MACUP_CONFIG and verify `macup pin --list --plain` outputs pure 7-bit ASCII containing all 3 pins!
	t.Setenv("MACUP_CONFIG", cfg.ConfigPath)
	reloaded, err := config.Load()
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	reloaded.StateDir = tmp
	reloaded.LogDir = tmp
	code, listOut := captureStdout(t, func() int {
		return cmdPin(ctx, reloaded, store, v61CLIRunner{}, nil, cliFlags{list: true, plain: true}, false)
	})
	if code != 0 {
		t.Fatalf("cmdPin --list failed with code %d", code)
	}
	for _, want := range []string{"MyCustomApp", "gopls", "497799835"} {
		if !strings.Contains(listOut, want) {
			t.Errorf("expected pin --list output to contain %q, got:\n%s", want, listOut)
		}
	}
	for i := 0; i < len(listOut); i++ {
		if listOut[i] > 0x7f {
			t.Fatalf("pin --list --plain output contains non-7-bit byte 0x%02x", listOut[i])
		}
	}
}
