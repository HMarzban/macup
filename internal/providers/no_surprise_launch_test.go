package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

func launched(r *ecoMockRunner) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.specs {
		if s.Name == "/usr/bin/open" || (s.Name == "orb" && len(s.Args) > 0 && s.Args[0] == "start") {
			out = append(out, s.Name+" "+strings.Join(s.Args, " "))
		}
	}
	return out
}

func installedRaycast(t *testing.T) {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Raycast.app")
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	orig := raycastAppPath
	raycastAppPath = app
	t.Cleanup(func() { raycastAppPath = orig })
}

// closedByUpgrade stands in for brew-upgrade having quit the cask's app.
func closedByUpgrade(cask string) *engine.Step {
	return &engine.Step{
		ID: "mark", Name: "mark", Autonomy: engine.AutonomySafe,
		Run: func(_ context.Context, sc *engine.StepContext) {
			sc.Shared.MarkAppClosing(cask)
			sc.OK("marked")
		},
	}
}

func after(step *engine.Step) *engine.Step {
	cp := *step
	cp.DependsOn = []string{"mark"}
	return &cp
}

func TestRaycastIsOnlyReopenedWhenThisRunClosedIt(t *testing.T) {
	isolateEcosystemEnv(t)
	installedRaycast(t)
	notRunning := func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/usr/bin/pgrep" {
			return runner.Result{ExitCode: 1}
		}
		return runner.Result{}
	}

	r := fnRunner("", "", notRunning)
	rec := runSteps(t, testIsolatedConfig(t), r, raycastStep())
	if got := launched(r); len(got) != 0 {
		t.Fatalf("opened an app the user had closed: %v", got)
	}
	if len(rec.Warnings) != 0 || rec.Result == "failed" {
		t.Fatalf("a closed Raycast is not a problem: result=%q warnings=%v", rec.Result, rec.Warnings)
	}

	r = fnRunner("", "", notRunning)
	runSteps(t, testIsolatedConfig(t), r, closedByUpgrade("raycast"), after(raycastStep()))
	if got := launched(r); len(got) != 1 {
		t.Fatalf("Raycast quit by the upgrade should be reopened, launched: %v", got)
	}
}

func TestContainerEngineIsNotStartedUnlessThisRunStoppedIt(t *testing.T) {
	isolateEcosystemEnv(t)
	t.Setenv("DOCKER_CONTEXT", "orbstack")
	started := false
	engineDown := func(spec runner.CmdSpec) runner.Result {
		switch {
		case spec.Name == "orb":
			started = true
		case len(spec.Args) > 1 && spec.Args[0] == "context":
			return runner.Result{Stdout: "unix:///tmp/docker.sock"}
		case len(spec.Args) == 1 && spec.Args[0] == "info":
			if !started {
				return runner.Result{ExitCode: 1}
			}
		}
		return runner.Result{}
	}
	newRunner := func() *ecoMockRunner {
		r := fnRunner("orb", "/fake/orb", engineDown)
		r.paths["docker"] = "/fake/docker"
		return r
	}

	r := newRunner()
	rec := runSteps(t, testIsolatedConfig(t), r, dockerEngineStep(r))
	if got := launched(r); len(got) != 0 {
		t.Fatalf("started an engine the user had stopped: %v", got)
	}
	if len(rec.Warnings) != 0 || rec.Result == "failed" {
		t.Fatalf("a stopped engine is not a problem: result=%q warnings=%v", rec.Result, rec.Warnings)
	}

	r = newRunner()
	runSteps(t, testIsolatedConfig(t), r, closedByUpgrade("orbstack"), after(dockerEngineStep(r)))
	if got := launched(r); len(got) != 1 {
		t.Fatalf("an engine quit by the upgrade should be started again, launched: %v", got)
	}
}

func TestBrokenClaudeWarnsInsteadOfFailingTheRun(t *testing.T) {
	isolateEcosystemEnv(t)
	claude := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(claude, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := fnRunner("", "", func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1} })
	step := *finalCheckStep(&BrewEnv{Claude: claude})
	step.DependsOn = nil

	rec := runSteps(t, testIsolatedConfig(t), r, &step)

	if rec.Result == "failed" || len(rec.Failures) != 0 {
		t.Fatalf("result=%q failures=%v, a broken claude must not fail the update run", rec.Result, rec.Failures)
	}
	if len(rec.Warnings) == 0 || !strings.Contains(rec.Warnings[0], "Claude Code doesn't run") {
		t.Fatalf("warnings=%v, want the claude problem reported", rec.Warnings)
	}
}

func TestCaskUpgradeRecordsTheRunningAppItQuits(t *testing.T) {
	for _, running := range []bool{true, false} {
		isolateEcosystemEnv(t)
		cfg := testFetchCfg(t, 1)
		cfg.DeferRunningApps = false
		brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
		if err := os.MkdirAll(filepath.Join(brew.Prefix, "Caskroom", "raycast", "1.0", "Raycast.app"), 0o755); err != nil {
			t.Fatal(err)
		}
		r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
			switch {
			case spec.Name == "/bin/ps" && running:
				return runner.Result{Output: "/Applications/Raycast.app/Contents/MacOS/Raycast"}
			case len(spec.Args) > 0 && spec.Args[0] == "outdated":
				return runner.Result{Output: `{"formulae":[],"casks":[{"name":"raycast","installed_versions":["1.0"],"current_version":"1.1"}]}`}
			case len(spec.Args) > 0 && spec.Args[0] == "vulns":
				return runner.Result{ExitCode: 2}
			}
			return runner.Result{}
		})
		marked := false
		check := &engine.Step{
			ID: "check", Name: "check", DependsOn: []string{"brew-upgrade"}, Autonomy: engine.AutonomySafe,
			Run: func(_ context.Context, sc *engine.StepContext) { marked = sc.Shared.WasAppClosing("raycast") },
		}

		runSteps(t, cfg, r, brewUpgradeStep(brew), check)

		if marked != running {
			t.Fatalf("running=%v: marked=%v", running, marked)
		}
	}
}
