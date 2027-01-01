package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestDaemonEngineOptionsKeepUnattendedSafeties(t *testing.T) {
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	rules, ds := state.NewRuleSet(), state.NewDaemonState()
	now := time.Now()
	ds.RecordStrike("formula:bad", "1.0.1", "crashed", true, now)

	opts := daemonEngineOptions(cfg, rules, ds, automate.GuardResult{}, now)
	if !opts.SafeMode || !opts.KeepRollbackKegs || opts.MinAutonomy != engine.AutonomySafe ||
		opts.Rules != rules || opts.DaemonState != ds || opts.Config != cfg || opts.CheckPolicy == nil {
		t.Fatalf("unattended safeties are missing: %+v", opts)
	}
	if idle := daemonEngineOptions(cfg, rules, ds, automate.GuardResult{IsIdleWindow: true}, now); idle.MinAutonomy != engine.AutonomyIdleOnly {
		t.Fatalf("idle window autonomy = %v", idle.MinAutonomy)
	}
	for _, tc := range []struct {
		name, newVer string
		sudo, auto   bool
	}{
		{"patch", "1.0.1", false, true},
		{"major", "2.0.0", false, false},
		{"sudo", "1.0.1", true, false},
		{"bad", "1.0.1", false, false},
	} {
		got := opts.CheckPolicy(engine.PolicyCheckInput{
			Name: tc.name, Kind: "formula", OldVer: "1.0.0", NewVer: tc.newVer, NeedsSudo: tc.sudo,
		})
		if got.SafeForAuto != tc.auto {
			t.Errorf("%s: SafeForAuto = %v (%s), want %v", tc.name, got.SafeForAuto, got.Reason, tc.auto)
		}
	}
}

// One background pass against a fake brew: the patch update installs, the
// major one is left for review.
func TestDaemonSmartApplyInstallsOnlyWhatPolicyAllows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = filepath.Join(home, "state"), filepath.Join(home, "logs")
	cfg.NVMDir, cfg.ZSHDir = filepath.Join(home, "nvm"), filepath.Join(home, "zsh")
	cfg.Schedule.Mode = "smart-apply"
	cfg.AutoDiscoverEcosystems, cfg.ReportMacOS, cfg.AuditUnmanagedApps = false, false, false
	cfg.UpdateMAS, cfg.UpdateGoTools, cfg.UpdateOMZ, cfg.UpdateEditorExtensions = false, false, false, false
	cfg.CheckSecurityAdvisories, cfg.SkipDocker = false, true
	cfg.DisableSteps = []string{"raycast"}

	brewBin, calls := writeFakeBrew(t, `case "$*" in
  *outdated*--json=v2*) printf '{"formulae":[{"name":"small","installed_versions":["1.0.0"],"current_version":"1.0.1"},{"name":"big","installed_versions":["1.0.0"],"current_version":"2.0.0"}],"casks":[]}\n' ;;
esac
exit 0`)
	brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	r := runner.NewExecRunner(os.Environ())
	res := runDaemonSmartApply(context.Background(), cfg, store, r, brew, state.NewRuleSet(), state.NewDaemonState(),
		automate.GuardResult{Allowed: true, ApplyAllowed: true, Online: true}, nil, map[string]bool{}, time.Now(),
		&daemonHooks{cfg: cfg, store: store, runner: r})

	var upgrades []string
	for _, line := range nonEmptyLines(readFileText(calls)) {
		if _, args, ok := strings.Cut(line, "ARGS="); ok && strings.HasPrefix(args, "upgrade") {
			upgrades = append(upgrades, args)
		}
	}
	all := strings.Join(upgrades, "\n")
	if !strings.Contains(all, "small") || strings.Contains(all, "big") {
		t.Fatalf("background upgrades = %q\nall calls:\n%s", upgrades, readFileText(calls))
	}
	if res.Pending == nil || res.Record == nil {
		t.Fatalf("result: %+v", res)
	}
}

// An interrupted background run scanned nothing to the end, so it must not log
// a finished run with nothing pending.
func TestInterruptedSmartApplyIsNotLoggedAsComplete(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = filepath.Join(home, "state"), filepath.Join(home, "logs")
	cfg.NVMDir, cfg.ZSHDir = filepath.Join(home, "nvm"), filepath.Join(home, "zsh")
	cfg.AutoDiscoverEcosystems, cfg.ReportMacOS, cfg.AuditUnmanagedApps = false, false, false
	cfg.UpdateMAS, cfg.UpdateGoTools, cfg.UpdateOMZ, cfg.UpdateEditorExtensions = false, false, false, false
	cfg.CheckSecurityAdvisories, cfg.SkipDocker = false, true
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	r := runner.NewExecRunner(os.Environ())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, out := captureStdout(t, func() int {
		runDaemonSmartApply(ctx, cfg, store, r, nil, state.NewRuleSet(), state.NewDaemonState(),
			automate.GuardResult{Allowed: true, ApplyAllowed: true, Online: true}, nil, map[string]bool{}, time.Now(),
			&daemonHooks{cfg: cfg, store: store, runner: r})
		return 0
	})
	if strings.Contains(out, "complete") || strings.Contains(out, "pending") || !strings.Contains(out, "smart-apply interrupted") {
		t.Fatalf("log = %q", out)
	}
}
