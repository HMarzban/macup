package providers

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	wantFailedItem(t, runSteps(t, cfg, r, st), "Keynote")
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
