package providers

import (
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

// heldDepMock is a brew where dee needs a newer held, which has a major bump.
func heldDepMock() *ecoMockRunner {
	outdated := `{"formulae":[{"name":"dee","installed_versions":["1.0"],"current_version":"1.1"},
		{"name":"held","installed_versions":["1.0"],"current_version":"2.0"},
		{"name":"tee","installed_versions":["1.0"],"current_version":"1.1"}],"casks":[]}`
	return &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		switch {
		case len(spec.Args) > 0 && spec.Args[0] == "outdated":
			return runner.Result{Output: outdated, Stdout: outdated}
		case slices.Contains(spec.Args, "--dry-run"):
			plan := "==> Would upgrade 1 outdated package:\ntee 1.0 -> 1.1\n"
			if slices.Contains(spec.Args, "dee") {
				plan = "==> Would upgrade 3 outdated packages:\ndee 1.0 -> 1.1\nheld 1.0 -> 2.0\ntee 1.0 -> 1.1\n"
			}
			return runner.Result{Output: plan, Stdout: plan}
		}
		return runner.Result{}
	}}
}

func TestExplainDefersWhatAHeldDependencyWillSkip(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	cfg := testIsolatedConfig(t)
	cfg.Schedule.Mode = "smart-apply"
	decisions, err := ExplainBrewPolicy(t.Context(), cfg, state.NewStore(tmp, tmp, 5, 5), heldDepMock(),
		&BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(tmp, "brew")}, state.NewRuleSet(), state.NewDaemonState(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]automate.PolicyDecision{}
	for _, d := range decisions {
		got[d.Name] = d
	}
	if got["tee"].Action != automate.ActionAutoApply {
		t.Fatalf("tee = %+v", got["tee"])
	}
	if got["dee"].Action != automate.ActionDefer || !strings.Contains(got["dee"].Explanation, "held") {
		t.Fatalf("dee = %+v", got["dee"])
	}
}

func TestCheckRecordsAHeldDependency(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false
	rec := engine.Execute(t.Context(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(tmp, "brew")})},
		Config: cfg,
		Store:  state.NewStore(tmp, tmp, 5, 5),
		DryRun: true,
		Runner: heldDepMock(),
	})
	for name, want := range map[string]bool{"dee": true, "tee": false, "held": false} {
		impact := rec.Steps[0].BrewImpact[state.RuleKey("formula", name)]
		if got := slices.Contains(impact.RiskTags, state.TagHeldDependency); got != want {
			t.Errorf("%s: held dependency = %v, tags %v", name, got, impact.RiskTags)
		}
	}
}
