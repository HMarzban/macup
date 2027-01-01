package providers

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func runSteps(t *testing.T, cfg *config.Config, r runner.Runner, steps ...*engine.Step) *state.RunRecord {
	t.Helper()
	return engine.Execute(t.Context(), engine.Options{
		Steps: steps, Config: cfg, Runner: r, DaemonState: state.NewDaemonState(),
		CheckRoute: func(context.Context) (bool, string) { return true, "online" },
	})
}

func wantFailure(t *testing.T, rec *state.RunRecord, needle string) {
	t.Helper()
	if rec.Result != "failed" || len(rec.Failures) != 1 || !strings.Contains(rec.Failures[0], needle) {
		t.Fatalf("result=%q failures=%q warnings=%q, want one failure naming %q", rec.Result, rec.Failures, rec.Warnings, needle)
	}
}

func TestFailedFormulaUpgradeIsRecorded(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testFetchCfg(t, 1)
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	r := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
		switch {
		case len(spec.Args) == 0:
		case spec.Args[0] == "outdated":
			return runner.Result{Output: `{"formulae":[{"name":"alpha","installed_versions":["1.0"],"current_version":"1.1"}],"casks":[]}`}
		case spec.Args[0] == "upgrade":
			return runner.Result{ExitCode: 1, Output: "Error: alpha build failed"}
		case spec.Args[0] == "vulns":
			return runner.Result{ExitCode: 2, Stderr: "boom"}
		}
		return runner.Result{}
	}}
	rec := runSteps(t, cfg, r, brewUpgradeStep(brew))
	wantFailure(t, rec, "alpha")

	st := rec.Steps[0]
	if len(st.FailedPackages) != 1 || st.FailedPackages[0].Name != "alpha" || st.FailedPackages[0].Kind != "formula" ||
		st.FailedPackages[0].NewVer != "1.1" || st.FailedPackages[0].Reason == "" {
		t.Fatalf("failed packages = %+v", st.FailedPackages)
	}
	// The listing worked even though the upgrade and the CVE lookup did not.
	if st.Scan == nil || st.Scan.State != state.SourceOK {
		t.Fatalf("scan = %+v, want ok", st.Scan)
	}
	if st.Advisory == nil || st.Advisory.State != state.SourceFailed || st.Advisory.Reason == "" {
		t.Fatalf("advisory = %+v, want failed with a reason", st.Advisory)
	}
}

func TestFailedCommandsCountAsRunFailures(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testFetchCfg(t, 1)
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	fail := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "Error: nope"}
	}}
	t.Run("custom step", func(t *testing.T) {
		rec := runSteps(t, cfg, fail, buildCustomStep(config.CustomStep{ID: "dotfiles", Name: "Dotfiles", UpdateCmd: "false"}))
		wantFailure(t, rec, "Dotfiles")
		if f := rec.Steps[0].FailedPackages; len(f) != 1 || f[0].Kind != "other" || f[0].Name != "Dotfiles" {
			t.Fatalf("failed = %+v", f)
		}
	})
	t.Run("brew update", func(t *testing.T) {
		rec := runSteps(t, cfg, fail, brewUpdateStep(brew))
		wantFailure(t, rec, "brew update")
	})
	t.Run("brew outdated", func(t *testing.T) {
		rec := runSteps(t, cfg, fail, brewUpgradeStep(brew))
		wantFailure(t, rec, "brew outdated")
		if st := rec.Steps[0]; st.Scan == nil || st.Scan.State != state.SourceFailed {
			t.Fatalf("scan = %+v, want failed", st.Scan)
		}
	})
}

func TestPrefetchReportsEachSource(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testFetchCfg(t, 1)
	cfg.AuditUnmanagedApps, cfg.ReportMacOS, cfg.CheckSecurityAdvisories = false, false, false
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	for _, tc := range []struct {
		name     string
		outdated runner.Result
		want     state.SourceState
	}{
		{"listing works", runner.Result{Output: `{"formulae":[],"casks":[]}`}, state.SourceOK},
		{"listing fails", runner.Result{ExitCode: 1, Output: "Error: nope"}, state.SourceFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
				if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
					return tc.outdated
				}
				return runner.Result{}
			}}
			p, _ := RunPrefetchPlan(t.Context(), cfg, r, brew, nil)
			if got := p.Sources[state.SourceHomebrew]; got.State != tc.want {
				t.Fatalf("homebrew = %+v, want %s", got, tc.want)
			}
			for _, src := range []string{state.SourceApps, state.SourceMacOS} {
				if got := p.Sources[src].State; got != state.SourceNotChecked {
					t.Fatalf("%s = %q, want not_checked", src, got)
				}
			}
		})
	}
}

func TestMacOSStepReportsAFailedCheck(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testFetchCfg(t, 1)
	cfg.CheckSecurityAdvisories = false
	r := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "softwareupdate: failed"}
	}}
	rec := runSteps(t, cfg, r, macOSStep(cfg, false))
	if st := rec.Steps[0]; st.Scan == nil || st.Scan.State != state.SourceFailed || st.Scan.Reason == "" {
		t.Fatalf("scan = %+v, want failed with a reason", st.Scan)
	}
	if rec.Result == "failed" {
		t.Fatalf("a failed check is not a failed operation: %q", rec.Failures)
	}
}
