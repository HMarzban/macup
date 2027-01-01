package providers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// A pin left by macup 6.4.0 must not hide the fixed release behind "1 pinned".
func TestBrewUpgradeStepNamesAPinAnOldRollbackLeft(t *testing.T) {
	for name, tc := range map[string]struct {
		offered string
		warns   bool
	}{
		"a newer release is held back": {"1.2", true},
		"only the failed version":      {"1.1", false},
	} {
		for _, dryRun := range []bool{false, true} {
			isolateEcosystemEnv(t)
			tmp := t.TempDir()
			prefix := filepath.Join(tmp, "brew")
			pinned := filepath.Join(prefix, "var", "homebrew", "pinned")
			if err := os.MkdirAll(pinned, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("../../../Cellar/toylib/1.0", filepath.Join(pinned, "toylib")); err != nil {
				t.Fatal(err)
			}
			store := state.NewStore(tmp, tmp, 5, 5)
			if err := store.UpdateDaemonState(func(ds *state.DaemonState) {
				ds.Quarantine = map[string]state.QuarantineEntry{
					"formula:toylib": {Key: "formula:toylib", BadVersion: "1.1", FailCount: 1, Quarantined: true},
				}
			}); err != nil {
				t.Fatal(err)
			}
			cfg := testIsolatedConfig(t)
			cfg.CheckSecurityAdvisories = false
			outdated := `{"formulae":[{"name":"toylib","installed_versions":["1.0"],"current_version":"` + tc.offered +
				`","pinned":true,"pinned_version":"1.0"}],"casks":[]}`
			rec := engine.Execute(t.Context(), engine.Options{
				Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix})},
				Config: cfg,
				Store:  store,
				DryRun: dryRun,
				Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
					if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
						return runner.Result{Output: outdated, Stdout: outdated}
					}
					return runner.Result{}
				}},
			})
			step := rec.Steps[0]
			said := step.Details
			for _, p := range step.Problems {
				said = append(said, p.Message)
			}
			text := strings.Join(said, "\n") + "\n" + strings.Join(step.FixHints, "\n")
			if tc.warns {
				if step.Status != state.StatusWarn || !slices.Contains(step.FixHints, "brew unpin toylib") {
					t.Errorf("%s (dry run %v): status %s, fixes %v, problems %+v", name, dryRun, step.Status, step.FixHints, step.Problems)
				}
			} else if step.Status != state.StatusOK {
				t.Errorf("%s (dry run %v): status %s, %s", name, dryRun, step.Status, text)
			}
		}
	}
}

func TestExplainBrewPolicyNamesAPinAnOldRollbackLeft(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	ds := state.NewDaemonState()
	ds.Quarantine["formula:toylib"] = state.QuarantineEntry{Key: "formula:toylib", BadVersion: "1.1", FailCount: 1, Quarantined: true}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	outdated := `{"formulae":[{"name":"toylib","installed_versions":["1.0"],"current_version":"1.2","pinned":true,"pinned_version":"1.0"},
		{"name":"mine","installed_versions":["1.0"],"current_version":"2.0","pinned":true,"pinned_version":"1.0"}],"casks":[]}`
	decisions, err := ExplainBrewPolicy(t.Context(), testIsolatedConfig(t), store,
		&ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
				return runner.Result{Output: outdated, Stdout: outdated}
			}
			return runner.Result{}
		}},
		&BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(tmp, "brew")}, state.NewRuleSet(), ds, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) != 1 || decisions[0].Name != "toylib" || decisions[0].Action != automate.ActionDefer ||
		!strings.Contains(decisions[0].Explanation, "brew unpin toylib") {
		t.Fatalf("decisions = %+v", decisions)
	}
}
