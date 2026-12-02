package engine

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func stepsByID(rec *state.RunRecord) map[string]state.StepRecord {
	byID := make(map[string]state.StepRecord, len(rec.Steps))
	for _, s := range rec.Steps {
		byID[s.ID] = s
	}
	return byID
}

func TestSharedStateHasOutdatedFormulaAndCoreLibs(t *testing.T) {
	var nilShared *SharedState
	if nilShared.HasOutdatedFormula("python") || nilShared.HasOutdatedCoreLib() || nilShared.HasOutdatedFormulaMatch([]string{"python"}, true) || nilShared.HasAnyOutdatedCask() || nilShared.OutdatedPublished() {
		t.Fatalf("nil SharedState must safely return false for all queries")
	}

	sh := NewSharedState()
	sh.SetOutdated([]string{"gh", "oven-sh/tap/bun", "python@3.13", "homebrew/core/node@22"}, nil)
	if !sh.OutdatedPublished() {
		t.Fatalf("expected OutdatedPublished() == true after SetOutdated")
	}

	cases := []struct {
		name, pattern string
		want          bool
	}{
		{"exact_match", "gh", true},
		{"exact_case_and_space", "  GH  ", true},
		{"tap_qualified_matches_short", "bun", true},
		{"tap_qualified_matches_full", "oven-sh/tap/bun", true},
		{"tap_pattern_matches_tap_entry", "other/tap/bun", true},
		{"versioned_matches_unversioned_base", "python", true},
		{"versioned_matches_trailing_at_prefix", "python@", true},
		{"versioned_matches_exact_version", "python@3.13", true},
		{"versioned_does_not_match_other_version", "python@3.12", false},
		{"tap_versioned_matches_base", "node", true},
		{"tap_versioned_matches_prefix", "node@", true},
		{"non_matching_formula", "ripgrep", false},
		{"empty_pattern", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sh.HasOutdatedFormula(tc.pattern); got != tc.want {
				t.Errorf("HasOutdatedFormula(%q) = %v, want %v", tc.pattern, got, tc.want)
			}
		})
	}
	if sh.HasOutdatedCoreLib() {
		t.Fatalf("expected HasOutdatedCoreLib() == false when only gh/bun/python/node are outdated")
	}
	if !sh.HasOutdatedFormulaMatch([]string{"ripgrep", "python"}, true) {
		t.Fatalf("expected HasOutdatedFormulaMatch to match python")
	}
	if sh.HasOutdatedFormulaMatch([]string{"ripgrep", "ruby"}, true) {
		t.Fatalf("expected HasOutdatedFormulaMatch == false when neither pattern nor core lib is outdated")
	}

	for _, lib := range []string{
		"openssl@3", "sqlite", "readline", "libyaml", "icu4c",
		"ca-certificates", "homebrew/core/openssl@3", "icu4c@76", "xz", "zlib",
	} {
		t.Run("core_lib_"+lib, func(t *testing.T) {
			s := NewSharedState()
			s.SetOutdated([]string{lib}, nil)
			if !s.HasOutdatedCoreLib() {
				t.Errorf("expected HasOutdatedCoreLib() == true for %q", lib)
			}
			if !s.HasOutdatedFormulaMatch([]string{"unrelated"}, true) {
				t.Errorf("expected HasOutdatedFormulaMatch(_, true) == true for core lib %q", lib)
			}
		})
	}
}

// assertRunsConcurrentlyWithBrewUpgrade uses a deterministic 2-way channel rendezvous:
// brew-upgrade signals upgradeStarted and waits on peerDone; the dynamic step waits on
// upgradeStarted and closes peerDone. Neither can complete unless they execute concurrently.
func assertRunsConcurrentlyWithBrewUpgrade(t *testing.T, formulae, casks []string, dynamicStep *Step) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	upgradeStarted := make(chan struct{})
	peerDone := make(chan struct{})
	var barrierFailed atomic.Bool

	dynamicStep.Run = func(ctx context.Context, sc *StepContext) {
		select {
		case <-upgradeStarted:
			close(peerDone)
			sc.OK("parallel ok")
		case <-ctx.Done():
			barrierFailed.Store(true)
			sc.Fail("timed out waiting for brew-upgrade to start")
		}
	}

	steps := []*Step{
		{
			ID: "brew-update", ShortName: "brew-update", Lane: state.LaneBrew,
			Run: func(_ context.Context, sc *StepContext) {
				sc.Shared.SetOutdated(formulae, casks)
				sc.OK("updated")
			},
		},
		{
			ID: "brew-upgrade", ShortName: "brew-upgrade", Lane: state.LaneBrew,
			DependsOn: []string{"brew-update"},
			Run: func(ctx context.Context, sc *StepContext) {
				close(upgradeStarted)
				select {
				case <-peerDone:
					sc.OK("upgraded")
				case <-ctx.Done():
					barrierFailed.Store(true)
					sc.Fail("timed out waiting for parallel dynamic step")
				}
			},
		},
		dynamicStep,
	}

	rec := Execute(ctx, Options{
		Steps:      steps,
		Parallel:   true,
		MaxWorkers: 4,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if barrierFailed.Load() || rec.Result != "ok" {
		t.Fatalf("expected %q to run concurrently with brew-upgrade; result=%s failures=%v",
			dynamicStep.ID, rec.Result, rec.Failures)
	}
}

// assertWaitsForBrewUpgrade verifies dynamicStep strictly waits until brew-upgrade finishes.
func assertWaitsForBrewUpgrade(t *testing.T, publish, skipUpd, warnUpd bool, formulae, casks []string, dynamicStep *Step) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var upgradeFinished, startedEarly atomic.Bool
	dynamicStep.Run = func(_ context.Context, sc *StepContext) {
		if !upgradeFinished.Load() {
			startedEarly.Store(true)
		}
		sc.OK("done")
	}

	steps := []*Step{
		{
			ID: "brew-update", ShortName: "brew-update", Lane: state.LaneBrew,
			Run: func(_ context.Context, sc *StepContext) {
				if publish {
					sc.Shared.SetOutdated(formulae, casks)
				}
				if warnUpd {
					sc.Warn("brew update partial")
					return
				}
				sc.OK("updated")
			},
		},
		{
			ID: "brew-upgrade", ShortName: "brew-upgrade", Lane: state.LaneBrew,
			DependsOn: []string{"brew-update"},
			Run: func(_ context.Context, sc *StepContext) {
				time.Sleep(25 * time.Millisecond)
				upgradeFinished.Store(true)
				sc.OK("upgraded")
			},
		},
		dynamicStep,
	}

	var selected map[string]bool
	if skipUpd {
		selected = map[string]bool{"brew-update": false, "brew-upgrade": true, dynamicStep.ID: true}
	}
	rec := Execute(ctx, Options{
		Steps:      steps,
		Selected:   selected,
		Parallel:   true,
		MaxWorkers: 4,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if rec.Result == "failed" {
		t.Fatalf("unexpected failure: %v", rec.Failures)
	}
	if startedEarly.Load() {
		t.Fatalf("step %q started before brew-upgrade finished", dynamicStep.ID)
	}
}

func TestDynamicWaitForFormulaeAndWaitForAnyOutdatedCask(t *testing.T) {
	t.Run("formulae_no_match_runs_parallel", func(t *testing.T) {
		assertRunsConcurrentlyWithBrewUpgrade(t, []string{"jq"}, nil, &Step{
			ID: "py-tools", ShortName: "py-tools", Lane: state.LaneToolchains,
			WaitForFormulae: []string{"python", "uv"},
		})
	})

	t.Run("formulae_versioned_match_waits", func(t *testing.T) {
		assertWaitsForBrewUpgrade(t, true, false, false, []string{"python@3.13"}, nil, &Step{
			ID: "py-tools", ShortName: "py-tools", Lane: state.LaneToolchains,
			WaitForFormulae: []string{"python"},
		})
	})

	t.Run("formulae_tap_qualified_match_waits", func(t *testing.T) {
		assertWaitsForBrewUpgrade(t, true, false, false, []string{"oven-sh/tap/bun"}, nil, &Step{
			ID: "bun-tools", ShortName: "bun-tools", Lane: state.LaneToolchains,
			WaitForFormulae: []string{"bun"},
		})
	})

	t.Run("formulae_core_shared_lib_waits", func(t *testing.T) {
		assertWaitsForBrewUpgrade(t, true, false, false, []string{"openssl@3"}, nil, &Step{
			ID: "ruby-gems", ShortName: "ruby-gems", Lane: state.LaneToolchains,
			WaitForFormulae: []string{"ruby"},
		})
	})

	t.Run("formulae_unpublished_failsafe_waits", func(t *testing.T) {
		assertWaitsForBrewUpgrade(t, false, false, true, nil, nil, &Step{
			ID: "go-tools", ShortName: "go-tools", Lane: state.LaneToolchains,
			WaitForFormulae: []string{"go"},
		})
	})

	t.Run("formulae_brew_update_unselected_failsafe_waits", func(t *testing.T) {
		assertWaitsForBrewUpgrade(t, false, true, false, nil, nil, &Step{
			ID: "go-tools", ShortName: "go-tools", Lane: state.LaneToolchains,
			WaitForFormulae: []string{"go"},
		})
	})

	t.Run("single_cask_brew_update_absent_failsafe_waits", func(t *testing.T) {
		var upgradeFinished, startedEarly atomic.Bool
		steps := []*Step{
			{
				ID: "brew-upgrade", ShortName: "brew-upgrade", Lane: state.LaneBrew,
				Run: func(_ context.Context, sc *StepContext) {
					time.Sleep(25 * time.Millisecond)
					upgradeFinished.Store(true)
					sc.OK("upgraded")
				},
			},
			{
				ID: "raycast", ShortName: "raycast", Lane: state.LaneServices,
				WaitForCask: "raycast",
				Run: func(_ context.Context, sc *StepContext) {
					if !upgradeFinished.Load() {
						startedEarly.Store(true)
					}
					sc.OK("done")
				},
			},
		}
		rec := Execute(context.Background(), Options{
			Steps: steps, Parallel: true, MaxWorkers: 4, Config: config.Default(), Runner: &stubRunner{},
		})
		if rec.Result != "ok" || startedEarly.Load() {
			t.Fatalf("WaitForCask must fail-safe wait when brew-update is absent; result=%s startedEarly=%v", rec.Result, startedEarly.Load())
		}
	})

	t.Run("any_cask_none_outdated_runs_parallel", func(t *testing.T) {
		assertRunsConcurrentlyWithBrewUpgrade(t, []string{"jq"}, nil, &Step{
			ID: "apps-audit", ShortName: "apps-audit", Lane: state.LaneSystem,
			WaitForAnyOutdatedCask: true,
		})
	})

	t.Run("any_cask_outdated_waits", func(t *testing.T) {
		assertWaitsForBrewUpgrade(t, true, false, false, nil, []string{"cursor"}, &Step{
			ID: "apps-audit", ShortName: "apps-audit", Lane: state.LaneSystem,
			WaitForAnyOutdatedCask: true,
		})
	})

	t.Run("any_cask_unpublished_failsafe_waits", func(t *testing.T) {
		assertWaitsForBrewUpgrade(t, false, false, false, nil, nil, &Step{
			ID: "apps-audit", ShortName: "apps-audit", Lane: state.LaneSystem,
			WaitForAnyOutdatedCask: true,
		})
	})
}

func TestComputeBLevelsWithDynamicBrewWaitEdgesAndSafeModeExclusion(t *testing.T) {
	steps := []*Step{
		nil,
		{ID: "brew-update", Lane: state.LaneBrew},
		{ID: "formula-waiter", Lane: state.LaneToolchains, WaitForFormulae: []string{"python"}},
		{ID: "any-cask-waiter", Lane: state.LaneSystem, WaitForAnyOutdatedCask: true},
		{ID: "single-cask-waiter", Lane: state.LaneServices, WaitForCask: "raycast"},
		{ID: "independent", Lane: state.LaneToolchains},
	}
	est := map[string]int{
		"brew-update": 5, "formula-waiter": 20, "any-cask-waiter": 30,
		"single-cask-waiter": 45, "independent": 12,
	}

	bAll := ComputeBLevels(steps, nil, est)
	if bAll["brew-update"] != 50 {
		t.Errorf("bAll[brew-update] = %d, want 50 (all=%+v)", bAll["brew-update"], bAll)
	}
	if bAll["formula-waiter"] != 20 || bAll["any-cask-waiter"] != 30 || bAll["single-cask-waiter"] != 45 {
		t.Errorf("unexpected leaf b-levels: %+v", bAll)
	}
	if got := ComputeBLevels(steps, map[string]bool{"brew-update": true, "formula-waiter": true}, est)["brew-update"]; got != 25 {
		t.Errorf("formula-only b-level[brew-update] = %d, want 25", got)
	}
	if got := ComputeBLevels(steps, map[string]bool{"brew-update": true, "any-cask-waiter": true}, est)["brew-update"]; got != 35 {
		t.Errorf("any-cask-only b-level[brew-update] = %d, want 35", got)
	}
	if got := ComputeBLevels(steps, map[string]bool{"brew-update": true, "single-cask-waiter": true}, est)["brew-update"]; got != 50 {
		t.Errorf("single-cask-only b-level[brew-update] = %d, want 50", got)
	}

	// SafeMode must compute b-levels over activeSet only so skipped interactive-only
	// children do not inflate their parent's priority ahead of a heavier active step.
	var order []string
	var mu sync.Mutex
	recStep := func(id string, aut Autonomy, deps ...string) *Step {
		return &Step{
			ID: id, ShortName: id, Lane: state.LaneToolchains, Autonomy: aut, DependsOn: deps,
			Run: func(_ context.Context, sc *StepContext) {
				mu.Lock()
				order = append(order, id)
				mu.Unlock()
				sc.OK("ok")
			},
		}
	}
	Execute(context.Background(), Options{
		Steps: []*Step{
			recStep("small-parent", AutonomySafe),
			recStep("heavy-interactive-child", AutonomyInteractiveOnly, "small-parent"),
			recStep("bigger-safe-step", AutonomySafe),
		},
		Estimates:  map[string]int{"small-parent": 2, "heavy-interactive-child": 100, "bigger-safe-step": 30},
		Parallel:   false,
		MaxWorkers: 1,
		SafeMode:   true,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if len(order) != 2 || order[0] != "bigger-safe-step" || order[1] != "small-parent" {
		t.Fatalf("SafeMode order = %v, want [bigger-safe-step small-parent] (skipped child must not inflate parent b-level)", order)
	}
}

func TestExecuteCycleDetectionFailsLoudlyAndRunsHealthySteps(t *testing.T) {
	t.Run("two_node_cycle_with_healthy_chain", func(t *testing.T) {
		var ranA, ranB, ranOK1, ranOK2 atomic.Bool
		steps := []*Step{
			{ID: "a", ShortName: "A", Lane: state.LaneToolchains, DependsOn: []string{"b"}, Run: func(_ context.Context, sc *StepContext) { ranA.Store(true); sc.OK("a") }},
			{ID: "b", ShortName: "B", Lane: state.LaneToolchains, DependsOn: []string{"a"}, Run: func(_ context.Context, sc *StepContext) { ranB.Store(true); sc.OK("b") }},
			{ID: "ok1", ShortName: "OK1", Lane: state.LaneToolchains, Run: func(_ context.Context, sc *StepContext) { ranOK1.Store(true); sc.OK("ok1") }},
			{ID: "ok2", ShortName: "OK2", Lane: state.LaneWrapup, DependsOn: []string{"ok1"}, Run: func(_ context.Context, sc *StepContext) { ranOK2.Store(true); sc.OK("ok2") }},
		}

		rec := Execute(context.Background(), Options{
			Steps: steps, Parallel: true, MaxWorkers: 4, Config: config.Default(), Runner: &stubRunner{},
		})
		if rec.Result != "failed" {
			t.Fatalf("expected run result 'failed' on 2-node cycle, got %q", rec.Result)
		}
		if ranA.Load() || ranB.Load() || !ranOK1.Load() || !ranOK2.Load() {
			t.Fatalf("unexpected execution flags: a=%v b=%v ok1=%v ok2=%v", ranA.Load(), ranB.Load(), ranOK1.Load(), ranOK2.Load())
		}
		byID := stepsByID(rec)
		for _, id := range []string{"a", "b"} {
			if byID[id].Status != state.StatusFail || !strings.Contains(byID[id].Summary, "cycle") || len(byID[id].Problems) == 0 || byID[id].Problems[0].Severity != state.StatusFail {
				t.Errorf("cyclic step %q did not fail loudly: %+v", id, byID[id])
			}
		}
		for _, id := range []string{"ok1", "ok2"} {
			if byID[id].Status != state.StatusOK {
				t.Errorf("healthy step %q status = %s, want ok", id, byID[id].Status)
			}
		}
	})

	t.Run("three_node_cycle_self_loop_and_implicit_brew_cycle", func(t *testing.T) {
		var ranHealthy atomic.Bool
		noop := func(_ context.Context, sc *StepContext) { sc.OK("ok") }
		steps := []*Step{
			{ID: "x", ShortName: "X", Lane: state.LaneToolchains, DependsOn: []string{"y"}, Run: noop},
			{ID: "y", ShortName: "Y", Lane: state.LaneToolchains, HardDependsOn: []string{"z"}, Run: noop},
			{ID: "z", ShortName: "Z", Lane: state.LaneToolchains, DependsOn: []string{"x"}, Run: noop},
			{ID: "self", ShortName: "Self", Lane: state.LaneToolchains, DependsOn: []string{"self"}, Run: noop},
			{ID: "brew-update", ShortName: "BrewUpd", Lane: state.LaneBrew, DependsOn: []string{"py-loop"}, Run: noop},
			{ID: "py-loop", ShortName: "PyLoop", Lane: state.LaneToolchains, WaitForFormulae: []string{"python"}, Run: noop},
			{ID: "healthy", ShortName: "Healthy", Lane: state.LaneToolchains, Run: func(_ context.Context, sc *StepContext) { ranHealthy.Store(true); sc.OK("healthy") }},
		}

		rec := Execute(context.Background(), Options{
			Steps: steps, Parallel: true, MaxWorkers: 4, Config: config.Default(), Runner: &stubRunner{},
		})
		if rec.Result != "failed" || !ranHealthy.Load() {
			t.Fatalf("expected failed result with healthy step completed; result=%q ranHealthy=%v", rec.Result, ranHealthy.Load())
		}
		byID := stepsByID(rec)
		for _, id := range []string{"x", "y", "z", "self", "brew-update", "py-loop"} {
			if byID[id].Status != state.StatusFail {
				t.Errorf("cyclic step %q status = %s, want fail", id, byID[id].Status)
			}
		}
		if byID["healthy"].Status != state.StatusOK {
			t.Errorf("healthy step status = %s, want ok", byID["healthy"].Status)
		}
	})

	t.Run("implicit_brew_upgrade_cycle", func(t *testing.T) {
		var ranUpgrade, ranPyLoop, ranBrewUpdate, ranHealthy atomic.Bool
		steps := []*Step{
			{ID: "brew-update", ShortName: "BrewUpd", Lane: state.LaneBrew, Run: func(_ context.Context, sc *StepContext) { ranBrewUpdate.Store(true); sc.OK("updated") }},
			{ID: "brew-upgrade", ShortName: "BrewUpg", Lane: state.LaneBrew, DependsOn: []string{"brew-update", "py-loop"}, Run: func(_ context.Context, sc *StepContext) { ranUpgrade.Store(true); sc.OK("upgraded") }},
			{ID: "py-loop", ShortName: "PyLoop", Lane: state.LaneToolchains, WaitForFormulae: []string{"python"}, Run: func(_ context.Context, sc *StepContext) { ranPyLoop.Store(true); sc.OK("py") }},
			{ID: "healthy", ShortName: "Healthy", Lane: state.LaneToolchains, Run: func(_ context.Context, sc *StepContext) { ranHealthy.Store(true); sc.OK("healthy") }},
		}

		rec := Execute(context.Background(), Options{
			Steps: steps, Parallel: true, MaxWorkers: 4, Config: config.Default(), Runner: &stubRunner{},
		})
		if rec.Result != "failed" {
			t.Fatalf("expected failed result on WaitForFormulae->brew-upgrade cycle, got %q", rec.Result)
		}
		if ranUpgrade.Load() || ranPyLoop.Load() || !ranBrewUpdate.Load() || !ranHealthy.Load() {
			t.Fatalf("unexpected run flags: upgrade=%v pyLoop=%v brewUpdate=%v healthy=%v",
				ranUpgrade.Load(), ranPyLoop.Load(), ranBrewUpdate.Load(), ranHealthy.Load())
		}
		byID := stepsByID(rec)
		for _, id := range []string{"brew-upgrade", "py-loop"} {
			if byID[id].Status != state.StatusFail || byID[id].Summary != "dependency cycle detected" || len(byID[id].Problems) == 0 || byID[id].Problems[0].Message != "dependency cycle detected" {
				t.Errorf("cyclic step %q did not fail loudly: %+v", id, byID[id])
			}
		}
		for _, id := range []string{"brew-update", "healthy"} {
			if byID[id].Status != state.StatusOK {
				t.Errorf("healthy step %q status = %s, want ok", id, byID[id].Status)
			}
		}

		// Also verify WaitForCask and WaitForAnyOutdatedCask bridge edges to brew-upgrade.
		for _, tc := range []struct {
			name string
			step *Step
		}{
			{"wait_for_cask", &Step{ID: "cask-loop", WaitForCask: "raycast"}},
			{"wait_for_any_cask", &Step{ID: "audit-loop", WaitForAnyOutdatedCask: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cyc := detectCycleSteps([]*Step{
					{ID: "brew-upgrade", DependsOn: []string{tc.step.ID}},
					tc.step,
				}, map[string]bool{"brew-upgrade": true, tc.step.ID: true})
				if !cyc["brew-upgrade"] || !cyc[tc.step.ID] {
					t.Errorf("expected cycle between brew-upgrade and %s, got %v", tc.step.ID, cyc)
				}
			})
		}
	})
}

func TestHardDepSkipEmitDoesNotDeadlockUnderUnbufferedEvents(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Unbuffered Events forces synchronous rendezvous on emit(). Unlocking mu before
	// emitting hard-dep skip events prevents deadlocks when concurrent siblings finish
	// or synchronize with the event consumer.
	events := make(chan Event)
	releaseSibling := make(chan struct{})
	var siblingReleased sync.Once

	steps := []*Step{
		{ID: "parent", ShortName: "Parent", Lane: state.LaneServices, Run: func(_ context.Context, sc *StepContext) { sc.Fail("daemon unavailable") }},
		{ID: "child-1", ShortName: "Child1", Lane: state.LaneServices, HardDependsOn: []string{"parent"}, Run: func(_ context.Context, sc *StepContext) { sc.OK("never") }},
		{ID: "child-2", ShortName: "Child2", Lane: state.LaneServices, HardDependsOn: []string{"parent"}, Run: func(_ context.Context, sc *StepContext) { sc.OK("never") }},
		{
			ID: "sibling", ShortName: "Sibling", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				select {
				case <-releaseSibling:
					sc.OK("sibling ok")
				case <-ctx.Done():
					sc.Fail("interrupted")
				}
			},
		},
	}

	var (
		seenSkipped []string
		seenRunDone bool
		consumerWG  sync.WaitGroup
	)
	consumerWG.Add(1)
	go func() {
		defer consumerWG.Done()
		for {
			select {
			case ev := <-events:
				if ev.Kind == EventStepDone && ev.Record != nil && ev.Record.Status == state.StatusSkip {
					seenSkipped = append(seenSkipped, ev.StepID)
					siblingReleased.Do(func() { close(releaseSibling) })
				}
				if ev.Kind == EventRunDone {
					seenRunDone = true
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	rec := Execute(ctx, Options{
		Steps: steps, Parallel: true, MaxWorkers: 4, Events: events, Config: config.Default(), Runner: &stubRunner{},
	})
	siblingReleased.Do(func() { close(releaseSibling) })
	consumerWG.Wait()

	if ctx.Err() != nil {
		t.Fatalf("Execute deadlocked or timed out: %v", ctx.Err())
	}
	if !seenRunDone || len(seenSkipped) != 2 || rec.Result != "failed" {
		t.Fatalf("unexpected completion: seenRunDone=%v seenSkipped=%v result=%s", seenRunDone, seenSkipped, rec.Result)
	}
}
