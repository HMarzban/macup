package providers

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// toolRun executes one step against a fake CLI. replies maps "arg arg" prefixes
// to results; every other call succeeds with no output.
func toolRun(t *testing.T, st *engine.Step, bin string, safe bool, feeds map[string]string, replies map[string]runner.Result) (state.StepRecord, []string) {
	t.Helper()
	isolateEcosystemEnv(t)
	return toolRunWithConfig(t, testIsolatedConfig(t), st, bin, safe, feeds, replies)
}

func toolRunWithConfig(t *testing.T, cfg *config.Config, st *engine.Step, bin string, safe bool, feeds map[string]string, replies map[string]runner.Result) (state.StepRecord, []string) {
	t.Helper()
	cfg.AutoRetryTransient = false
	var calls []string
	r := fnRunner(bin, "/opt/fake/bin/"+bin, func(spec runner.CmdSpec) runner.Result {
		line := strings.Join(spec.Args, " ")
		calls = append(calls, line)
		return longestPrefixReply(replies, line)
	})
	rec := engine.Execute(t.Context(), engine.Options{
		Steps: []*engine.Step{st}, Runner: r, Config: cfg, Feeds: jsonFeeds(feeds),
		SafeMode: safe, MinAutonomy: engine.AutonomyIdleOnly,
	})
	return rec.Steps[0], calls
}

func ecosystemStep(t *testing.T, id string) *engine.Step {
	t.Helper()
	for _, st := range autoDiscoveredEcosystemSteps(&BrewEnv{}) {
		if st.ID == id {
			return st
		}
	}
	t.Fatalf("no step %q", id)
	return nil
}

func wantCalls(t *testing.T, rec state.StepRecord, calls, want, never []string, held ...string) {
	t.Helper()
	for _, c := range want {
		if !slices.Contains(calls, c) {
			t.Errorf("missing command %q, ran %q", c, calls)
		}
	}
	for _, c := range never {
		if slices.Contains(calls, c) {
			t.Errorf("must not run %q, ran %q", c, calls)
		}
	}
	text := recordText(rec)
	for _, h := range held {
		if !strings.Contains(text, h) {
			t.Errorf("held package %q is not reported:\n%s", h, text)
		}
	}
}

var uvReplies = map[string]runner.Result{
	// `uv tool list --outdated` as printed by uv 0.14 (list.rs).
	"tool list --outdated": {Output: "black v24.1.0 [latest: 25.1.0]\n- black\nruff v0.5.0 [latest: 0.5.7]\n- ruff\n"},
	"tool list":            {Output: "black v24.1.0\n- black\nnano-pdf v0.2.1\n- nano-pdf\nruff v0.5.0\n- ruff\n"},
}

func TestUVHoldsMajorUpgradesUnattended(t *testing.T) {
	rec, calls := toolRun(t, uvStep(), "uv", true, nil, uvReplies)
	wantCalls(t, rec, calls, []string{"tool upgrade nano-pdf ruff"}, []string{"tool upgrade --all"}, "black 24.1.0 -> 25.1.0")

	rec, calls = toolRun(t, uvStep(), "uv", false, nil, uvReplies)
	wantCalls(t, rec, calls, []string{"tool upgrade --all"}, []string{"tool list --outdated"})
}

func TestUVHoldsEverythingWhenMajorsCannotBeChecked(t *testing.T) {
	rec, calls := toolRun(t, uvStep(), "uv", true, nil, map[string]runner.Result{
		"tool list --outdated": {Output: "error: unexpected argument '--outdated' found", ExitCode: 2},
	})
	wantCalls(t, rec, calls, nil, []string{"tool upgrade --all"}, "could not check")
}

// Shape of `pipx list --outdated --json` from pipx 1.22.
const pipxOutdatedJSON = `{"command":["list"],"data":{"packages":[
{"environment":"ansible","package":"ansible","version":"9.1.0","latest_version":"10.0.0","injected":false,"pinned":false},
{"environment":"fb-idb","package":"fb-idb","version":"1.7.6","latest_version":"1.7.7","injected":false,"pinned":false}],
"packages_checked":2,"skipped":[{"environment":"from-git","package":"from-git","reason":"not from an index"}]},
"errors":[],"exit_code":0,"pipx_result_version":"1","status":"success"}`

const pipxListJSON = `{"venvs":{"ansible":{"metadata":{"main_package":{"package_version":"9.1.0"}}},
"fb-idb":{"metadata":{"main_package":{"package_version":"1.7.6"}}},
"from-git":{"metadata":{"main_package":{"package_version":"0.1.0"}}}}}`

func TestPipxHoldsMajorUpgradesUnattended(t *testing.T) {
	replies := map[string]runner.Result{
		"list --outdated --json": {Output: pipxOutdatedJSON, Stdout: pipxOutdatedJSON},
		"list --json":            {Output: pipxListJSON, Stdout: pipxListJSON},
	}
	rec, calls := toolRun(t, pipxStep(), "pipx", true, nil, replies)
	wantCalls(t, rec, calls, []string{"upgrade fb-idb"},
		[]string{"upgrade-all", "upgrade ansible", "upgrade from-git"}, "ansible 9.1.0 -> 10.0.0", "from-git")

	rec, calls = toolRun(t, pipxStep(), "pipx", false, nil, replies)
	wantCalls(t, rec, calls, []string{"upgrade-all"}, nil)

	rec, calls = toolRun(t, pipxStep(), "pipx", true, nil, map[string]runner.Result{
		"list --outdated": {Output: "pipx: error: unrecognized arguments: --outdated", ExitCode: 2},
		"list --json":     {Output: pipxListJSON, Stdout: pipxListJSON},
	})
	wantCalls(t, rec, calls, nil, []string{"upgrade-all"}, "could not check")
}

func TestMiseHoldsMajorUpgradesUnattended(t *testing.T) {
	const outdated = `{"node":{"name":"node","requested":"latest","current":"20.1.0","bump":null,"latest":"22.0.0"},
"java":{"name":"java","requested":"temurin","current":"temurin-21.0.2","bump":null,"latest":"temurin-23.0.1"},
"npm:prettier":{"name":"npm:prettier","requested":"3","current":"3.1.0","bump":null,"latest":"3.2.0"}}`
	replies := map[string]runner.Result{"outdated --json": {Output: outdated, Stdout: outdated}}
	rec, calls := toolRun(t, ecosystemStep(t, "mise"), "mise", true, nil, replies)
	wantCalls(t, rec, calls, []string{"upgrade npm:prettier"}, []string{"upgrade"},
		"node 20.1.0 -> 22.0.0", "java temurin-21.0.2 -> temurin-23.0.1")

	rec, calls = toolRun(t, ecosystemStep(t, "mise"), "mise", true, nil, map[string]runner.Result{
		"outdated --json": {Output: "mise ERROR failed", ExitCode: 1},
	})
	wantCalls(t, rec, calls, nil, []string{"upgrade"}, "could not check")
}

func TestGHExtensionsHoldMajorUpgradesUnattended(t *testing.T) {
	// Lines printed by `gh extension upgrade --all --dry-run` (cli/cli manager.go).
	const dry = "[  dash]: would have upgraded from v3.0.0 to v4.0.0\n" +
		"[  poi]: would have upgraded from v0.9.0 to v0.9.1\n" +
		"[ grep]: would have upgraded from 1a2b3c4d to 9f8e7d6c\n" +
		"[local]: local extensions can not be upgraded\n"
	replies := map[string]runner.Result{"extension upgrade --all --dry-run": {Output: dry}}
	rec, calls := toolRun(t, ecosystemStep(t, "gh-extensions"), "gh", true, nil, replies)
	wantCalls(t, rec, calls, []string{"extension upgrade poi", "extension upgrade grep"},
		[]string{"extension upgrade --all", "extension upgrade dash"}, "dash v3.0.0 -> v4.0.0")
}

// A hint after a failed unattended upgrade must not apply the held major.
func TestFailedUpgradeHintsKeepHeldMajors(t *testing.T) {
	failed := runner.Result{Output: "error: boom", ExitCode: 1}
	miseJSON := `{"node":{"name":"node","current":"20.1.0","latest":"22.0.0"},"ruff":{"name":"ruff","current":"0.5.0","latest":"0.5.7"}}`
	ghDry := "[  dash]: would have upgraded from v3.0.0 to v4.0.0\n" +
		"[  poi]: would have upgraded from v0.9.0 to v0.9.1\n" +
		"[ grep]: would have upgraded from v1.0.0 to v1.0.1\n"
	for _, tc := range []struct {
		name    string
		step    *engine.Step
		bin     string
		replies map[string]runner.Result
		want    []string
	}{
		{"uv", uvStep(), "uv", map[string]runner.Result{
			"tool list --outdated": uvReplies["tool list --outdated"], "tool list": uvReplies["tool list"],
			"tool upgrade": failed,
		}, []string{"uv tool upgrade nano-pdf ruff"}},
		{"mise", ecosystemStep(t, "mise"), "mise", map[string]runner.Result{
			"outdated --json": {Output: miseJSON, Stdout: miseJSON}, "upgrade": failed,
		}, []string{"mise upgrade ruff"}},
		{"gh upgrade", ecosystemStep(t, "gh-extensions"), "gh", map[string]runner.Result{
			"extension upgrade --all --dry-run": {Output: ghDry}, "extension upgrade poi": failed,
		}, []string{"gh extension upgrade poi", "gh extension upgrade grep"}},
		{"gh dry run", ecosystemStep(t, "gh-extensions"), "gh", map[string]runner.Result{
			"extension upgrade --all --dry-run": failed,
		}, []string{"gh extension upgrade --all --dry-run"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := toolRun(t, tc.step, tc.bin, true, nil, tc.replies)
			if !slices.Equal(rec.FixHints, tc.want) {
				t.Errorf("hints = %q, want %q\n%s", rec.FixHints, tc.want, recordText(rec))
			}
		})
	}
}

func TestGcloudIsNotUpdatedUnattendedWhileMajorsAreHeld(t *testing.T) {
	rec, calls := toolRun(t, ecosystemStep(t, "gcloud"), "gcloud", true, nil, nil)
	wantCalls(t, rec, calls, nil, []string{"components update --quiet"}, "gcloud components update")

	_, calls = toolRun(t, ecosystemStep(t, "gcloud"), "gcloud", false, nil, nil)
	if !slices.Contains(calls, "components update --quiet") {
		t.Errorf("attended run must still update, ran %q", calls)
	}
}

func TestBrewNPMHoldsAMajorUnattended(t *testing.T) {
	home := isolateEcosystemEnv(t)
	brew := &BrewEnv{Prefix: home, NPM: home + "/bin/npm"}
	mkExec(t, brew.NPM)
	replies := map[string]runner.Result{"-v": {Stdout: "11.4.0\n", Output: "11.4.0\n"}}
	rec, calls := toolRunWithConfig(t, testIsolatedConfig(t), brewNPMStep(brew), "npm", true,
		map[string]string{"/npm/latest": `{"version":"12.0.0"}`}, replies)
	wantCalls(t, rec, calls, nil, []string{"install -g npm@latest"}, "11.4.0 -> 12.0.0")
}

func TestNVMHoldsAnNPMMajorUnattended(t *testing.T) {
	for _, safe := range []bool{true, false} {
		f := newFakeNVM(t, "node", map[string][]string{"v24.1.0": nil})
		feeds := jsonFeeds(map[string]string{
			"/index.json": `[{"version":"v24.1.0","lts":"Krypton"}]`,
			"/npm/latest": `{"version":"12.0.0"}`,
		})
		engine.Execute(t.Context(), engine.Options{
			Steps: []*engine.Step{nvmStep()}, Runner: f.r, Feeds: feeds, Config: f.cfg,
			SafeMode: safe, MinAutonomy: engine.AutonomyIdleOnly,
		})
		if f.did("npm ") == safe {
			t.Errorf("safe=%v: install-latest-npm ran=%v, calls %q", safe, f.did("npm "), f.calls)
		}
	}
}

func TestCrossesMajor(t *testing.T) {
	for _, c := range []struct {
		old, new string
		want     bool
	}{
		{"1.2.3", "1.3.0", false}, {"v1.9.0", "v2.0.0", true}, {"20", "22", true},
		{"v2", "v2", false}, {"temurin-21.0.2", "temurin-21.0.5", false},
		{"temurin-21.0.2", "zulu-21.0.2", true}, {"", "1.0", true}, {"abc", "def", true},
	} {
		if got := crossesMajor(c.old, c.new); got != c.want {
			t.Errorf("crossesMajor(%q, %q) = %v, want %v", c.old, c.new, got, c.want)
		}
	}
}

func toolRunDry(t *testing.T, st *engine.Step, bin string, replies map[string]runner.Result) (state.StepRecord, []string) {
	t.Helper()
	isolateEcosystemEnv(t)
	var calls []string
	r := fnRunner(bin, "/opt/fake/bin/"+bin, func(spec runner.CmdSpec) runner.Result {
		line := strings.Join(spec.Args, " ")
		calls = append(calls, line)
		return longestPrefixReply(replies, line)
	})
	return execStep(t, st, r, true), calls
}

func longestPrefixReply(replies map[string]runner.Result, line string) runner.Result {
	best, out := -1, runner.Result{}
	for prefix, res := range replies {
		if len(prefix) > best && strings.HasPrefix(line, prefix) {
			best, out = len(prefix), res
		}
	}
	return out
}

// executeSteps runs one step with a given runner and feeds.
func executeSteps(t *testing.T, st *engine.Step, cfg *config.Config, r runner.Runner, feeds *runner.FeedClient) (state.StepRecord, *state.RunRecord) {
	t.Helper()
	run := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{st}, Runner: r, Config: cfg, Feeds: feeds})
	return run.Steps[0], run
}
