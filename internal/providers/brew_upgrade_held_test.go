package providers

import (
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// brewPlanMock answers `brew outdated` and `brew upgrade`, listing for each
// requested formula everything Homebrew would change along with it.
type brewPlanMock struct {
	outdated string
	alsoMove map[string][]string

	mu       sync.Mutex
	upgraded []string
}

func (m *brewPlanMock) run(spec runner.CmdSpec) runner.Result {
	if len(spec.Args) == 0 || spec.Args[0] != "upgrade" && spec.Args[0] != "outdated" {
		return runner.Result{}
	}
	if spec.Args[0] == "outdated" {
		return runner.Result{Output: m.outdated, Stdout: m.outdated}
	}
	if res, ok := dryRunPlanReply(spec, m.alsoMove); ok {
		return res
	}
	m.mu.Lock()
	m.upgraded = append(m.upgraded, spec.Args[slices.Index(spec.Args, "--")+1:]...)
	m.mu.Unlock()
	return runner.Result{}
}

// dryRunPlanReply answers `brew upgrade --dry-run` with the requested formulae
// plus whatever alsoMove says each one would change.
func dryRunPlanReply(spec runner.CmdSpec, alsoMove map[string][]string) (runner.Result, bool) {
	if len(spec.Args) == 0 || spec.Args[0] != "upgrade" || !slices.Contains(spec.Args, "--dry-run") {
		return runner.Result{}, false
	}
	out := "==> Would upgrade requested outdated packages\n"
	for _, n := range spec.Args[slices.Index(spec.Args, "--")+1:] {
		out += n + "  1.0.0 -> 1.0.1\n"
		for _, extra := range alsoMove[n] {
			out += extra + "  1.0.0 -> 2.0.0\n"
		}
	}
	return runner.Result{Output: out, Stdout: out}, true
}

func TestBrewUpgradeStepNeverMovesHeldFormulae(t *testing.T) {
	outdated := `{"formulae":[
		{"name":"libfoo","installed_versions":["1.0.0"],"current_version":"1.0.1"},
		{"name":"libbar","installed_versions":["1.0.0"],"current_version":"1.0.1"},
		{"name":"libbaz","installed_versions":["1.0.0"],"current_version":"1.0.1"},
		{"name":"jq","installed_versions":["1.0.0"],"current_version":"1.0.1"},
		{"name":"node","installed_versions":["22.0.0"],"current_version":"24.0.0"},
		{"name":"pinme","installed_versions":["1.0.0"],"current_version":"1.0.1","pinned":true,"pinned_version":"1.0.0"},
		{"name":"sleepy","installed_versions":["1.0.0"],"current_version":"1.0.1"}],"casks":[]}`
	alsoMove := map[string][]string{"libfoo": {"node"}, "libbar": {"pinme"}, "libbaz": {"sleepy"}}

	for _, safeMode := range []bool{true, false} {
		for _, batch := range []bool{true, false} {
			t.Run(map[bool]string{true: "safe", false: "interactive"}[safeMode]+map[bool]string{true: "-batch", false: "-single"}[batch], func(t *testing.T) {
				isolateEcosystemEnv(t)
				cfg := testIsolatedConfig(t)
				cfg.BatchBrewFormulae = batch
				cfg.CheckSecurityAdvisories = false
				rules := state.NewRuleSet()
				rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "sleepy"), IgnoreVersion: "1.0.1"})
				m := &brewPlanMock{outdated: outdated, alsoMove: alsoMove}
				rec := engine.Execute(t.Context(), engine.Options{
					Steps:    []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")})},
					SafeMode: safeMode,
					Config:   cfg,
					Rules:    rules,
					Runner:   &ecoMockRunner{allFound: true, runFn: m.run},
				})

				// node's major bump is held only in safe mode; pinned and snoozed always.
				want := []string{"jq"}
				wantHeld := map[string]string{"libbar": "pinme", "libbaz": "sleepy"}
				if safeMode {
					wantHeld["libfoo"] = "node"
				} else {
					want = []string{"jq", "libfoo", "node"}
				}
				slices.Sort(m.upgraded)
				if !slices.Equal(m.upgraded, want) {
					t.Fatalf("brew upgrade ran for %v, want %v", m.upgraded, want)
				}
				got := map[string]string{}
				for _, d := range rec.Steps[0].DeferredCasks {
					got[d.Cask] = d.Reason
				}
				for name, blocker := range wantHeld {
					if !strings.Contains(got[name], "would also change "+blocker) {
						t.Fatalf("%s deferred reason = %q, want it to name %s (all: %v)", name, got[name], blocker, got)
					}
				}
				// plan must still list it, and not as an ordinary update.
				advice := map[string]string{}
				for _, r := range triage.FromRun(rec, rules, time.Now()).Recommendations(nil) {
					advice[r.Name] = r.Advice
				}
				for name := range wantHeld {
					if advice[name] != "Update it with the held package; automatic runs skip it" {
						t.Errorf("plan advice for %s = %q", name, advice[name])
					}
				}
			})
		}
	}
}

// A rule saved under the short name covers the tap formula it names, which
// Homebrew lists by its full name.
func TestBrewUpgradeHonoursShortNameSnoozeOfTapFormula(t *testing.T) {
	const outdated = `{"formulae":[
		{"name":"acme/tap/sleepy","installed_versions":["1.0.0"],"current_version":"1.0.1"},
		{"name":"jq","installed_versions":["1.0.0"],"current_version":"1.0.1"}],"casks":[]}`
	for _, safeMode := range []bool{true, false} {
		isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		cfg.CheckSecurityAdvisories = false
		rules := state.NewRuleSet()
		rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "sleepy"), Until: time.Now().Add(time.Hour)})
		m := &brewPlanMock{outdated: outdated}
		engine.Execute(t.Context(), engine.Options{
			Steps:    []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")})},
			SafeMode: safeMode,
			Config:   cfg,
			Rules:    rules,
			Runner:   &ecoMockRunner{allFound: true, runFn: m.run},
		})
		if !slices.Equal(m.upgraded, []string{"jq"}) {
			t.Errorf("safe=%v: brew upgrade ran for %v, want only jq", safeMode, m.upgraded)
		}
	}
}
