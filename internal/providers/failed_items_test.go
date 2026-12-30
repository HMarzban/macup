package providers

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

func wantFailedItem(t *testing.T, rec *state.RunRecord, name string) {
	t.Helper()
	if rec.Result != "failed" || len(rec.Failures) != 1 || !strings.Contains(rec.Failures[0], name) {
		t.Fatalf("result=%q failures=%q warnings=%q, want one failure naming %q", rec.Result, rec.Failures, rec.Warnings, name)
	}
	f := rec.Steps[0].FailedPackages
	if len(f) != 1 || f[0].Name != name || f[0].Kind == "" || f[0].Reason == "" {
		t.Fatalf("failed packages = %+v", f)
	}
	items := triage.FromRun(rec, nil, time.Now()).Actionable()
	if len(items) != 1 || items[0].Name != name || !items[0].Failed {
		t.Fatalf("the item vanished: %+v", items)
	}
}

func TestFailedAppStoreUpgradeIsAFailure(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	r := fnRunner("mas", "/fake/mas", func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
			return runner.Result{Stdout: "409183694 Keynote (14.0 -> 14.1)\n"}
		}
		return runner.Result{ExitCode: 1, Output: "Error: download failed"}
	})
	st := masStep()
	st.DependsOn = nil
	rec := runSteps(t, cfg, r, st)
	wantFailedItem(t, rec, "Keynote (14.0 -> 14.1)")

	// The next check must list the same item, still marked as failed.
	now := time.Now()
	prev := triage.Merge(nil, triage.FromRun(rec, nil, now).ToPendingStatus(triage.PendingOpts{CheckedAt: now}),
		triage.MergeOpts{Now: now, FullRun: true})
	check := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{st}, Config: cfg, Runner: r, DryRun: true})
	later := now.Add(time.Hour)
	merged := triage.Merge(prev, triage.FromRun(check, nil, later).ToPendingStatus(triage.PendingOpts{CheckedAt: later}),
		triage.MergeOpts{Now: later, FullRun: true})
	if len(merged.Entries) != 1 || !merged.Entries[0].Failed {
		t.Fatalf("the failure label was lost: %+v", merged.Entries)
	}
}

func TestFailedNPMGlobalUpdateIsAFailure(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.NVMDir = filepath.Join(home, "nvm")
	prefix := filepath.Join(home, "npm-prefix")
	t.Setenv("NPM_CONFIG_PREFIX", prefix)
	mkFile(t, filepath.Join(prefix, "lib", "node_modules", "typescript", "package.json"), `{"version":"5.7.2"}`, 0o644)
	npmBin := filepath.Join(prefix, "bin", "npm")
	mkExec(t, npmBin)
	r := fnRunner("npm", npmBin, func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "npm error: registry said no"}
	})
	st := npmGlobalStep(nil)
	st.DependsOn, st.WaitForFormulae = nil, nil
	wantFailedItem(t, runSteps(t, cfg, r, st), "npm global packages")
}
