package providers

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const outdatedSupabase = `{"formulae":[{"name":"supabase","installed_versions":["1.0.0"],"current_version":"1.1.0","pinned":false}],"casks":[]}`

// supabaseRun runs the Supabase step with `brew upgrade` failing as a dropped
// connection would, and returns the upgrade commands issued.
func supabaseRun(t *testing.T, rules *state.RuleSet) (state.StepRecord, []string) {
	t.Helper()
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AutoRetryTransient = true
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	var upgrades []string
	r := fnRunner("supabase", "/fake/supabase", func(spec runner.CmdSpec) runner.Result {
		line := strings.Join(spec.Args, " ")
		switch {
		case spec.Name == "supabase":
			return runner.Result{Output: "1.0.0\n"}
		case strings.HasPrefix(line, "outdated"):
			return runner.Result{Output: outdatedSupabase, Stdout: outdatedSupabase}
		case strings.HasPrefix(line, "upgrade"):
			upgrades = append(upgrades, line)
			return runner.Result{Output: "curl: (56) Recv failure: Connection reset by peer", ExitCode: 1}
		}
		return runner.Result{}
	})
	run := engine.Execute(t.Context(), engine.Options{
		Steps: []*engine.Step{supabaseCLIStep(brew)}, Runner: r, Config: cfg, Feeds: jsonFeeds(nil), Rules: rules,
	})
	return run.Steps[0], upgrades
}

func TestSupabaseUpgradeIsNeverReplayed(t *testing.T) {
	rec, upgrades := supabaseRun(t, nil)
	if len(upgrades) != 1 {
		t.Errorf("upgrade ran %d times: %q", len(upgrades), upgrades)
	}
	if rec.Status == state.StatusOK {
		t.Errorf("a failed upgrade must be reported:\n%s", recordText(rec))
	}
}

func TestSupabaseUpgradeHonoursSnooze(t *testing.T) {
	rules := state.NewRuleSet()
	key := state.RuleKey("formula", "supabase")
	rules.SetSnooze(state.SnoozeRule{Key: key, Until: time.Now().Add(24 * time.Hour)})
	rec, upgrades := supabaseRun(t, rules)
	if len(upgrades) != 0 {
		t.Errorf("a snoozed formula was upgraded: %q", upgrades)
	}
	if !strings.Contains(recordText(rec), "snoozed") {
		t.Errorf("the hold is not reported:\n%s", recordText(rec))
	}
}

func TestBrewNPMInstallIsNeverReplayed(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	brew := &BrewEnv{Prefix: t.TempDir()}
	brew.NPM = brew.Prefix + "/bin/npm"
	mkExec(t, brew.NPM)
	var installs []string
	r := fnRunner("npm", brew.NPM, func(spec runner.CmdSpec) runner.Result {
		if slices.Contains(spec.Args, "install") {
			installs = append(installs, strings.Join(spec.Args, " "))
			return runner.Result{Output: "npm error code ECONNRESET\nnpm error network aborted", ExitCode: 1}
		}
		return runner.Result{Stdout: "11.0.0\n", Output: "11.0.0\n"}
	})
	cfg.AutoRetryTransient = true
	executeSteps(t, brewNPMStep(brew), cfg, r, jsonFeeds(map[string]string{"/npm/latest": `{"version":"11.1.0"}`}))
	if len(installs) != 1 {
		t.Errorf("npm install ran %d times", len(installs))
	}
}
