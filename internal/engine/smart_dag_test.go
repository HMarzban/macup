package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type stubRunner struct {
	mu    sync.Mutex
	calls int
	fn    func(call int, spec runner.CmdSpec) runner.Result
}

func (s *stubRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	s.mu.Lock()
	s.calls++
	c := s.calls
	s.mu.Unlock()
	if s.fn != nil {
		return s.fn(c, spec)
	}
	return runner.Result{ExitCode: 0}
}

func (s *stubRunner) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (s *stubRunner) BaseEnv() []string                    { return nil }

func TestCriticalPathFirstOrdering(t *testing.T) {
	var order []string
	var mu sync.Mutex
	mkStep := func(id string) *Step {
		return &Step{
			ID:        id,
			Name:      id,
			ShortName: id,
			Lane:      state.LaneToolchains,
			Run: func(_ context.Context, sc *StepContext) {
				mu.Lock()
				order = append(order, id)
				mu.Unlock()
				sc.OK("done")
			},
		}
	}
	steps := []*Step{mkStep("tiny"), mkStep("heavy"), mkStep("medium")}
	Execute(context.Background(), Options{
		Steps:      steps,
		Estimates:  map[string]int{"tiny": 2, "heavy": 60, "medium": 15},
		Parallel:   false,
		MaxWorkers: 1,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	want := []string{"heavy", "medium", "tiny"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestBLevelCriticalPathPriorityAndEstimate(t *testing.T) {
	var order []string
	var mu sync.Mutex
	recStep := func(id string, deps ...string) *Step {
		return &Step{
			ID:        id,
			Name:      id,
			ShortName: id,
			Lane:      state.LaneBrew,
			DependsOn: deps,
			Run: func(_ context.Context, sc *StepContext) {
				mu.Lock()
				order = append(order, id)
				mu.Unlock()
				sc.OK("done")
			},
		}
	}
	// brew-update (4s) unlocks brew-upgrade (60s) -> b-level = 64s.
	// standalone (20s) has b-level = 20s. With MaxWorkers=1, brew-update MUST launch first!
	steps := []*Step{
		recStep("standalone"),
		recStep("brew-update"),
		recStep("brew-upgrade", "brew-update"),
	}
	est := map[string]int{"standalone": 20, "brew-update": 4, "brew-upgrade": 60}
	bLevels := ComputeBLevels(steps, nil, est)
	if bLevels["brew-update"] != 64 || bLevels["brew-upgrade"] != 60 || bLevels["standalone"] != 20 {
		t.Fatalf("unexpected b-levels: %+v", bLevels)
	}
	if got := EstimateCriticalPathSec(steps, nil, est, true); got != 64 {
		t.Errorf("parallel EstimateCriticalPathSec = %d, want 64", got)
	}
	if got := EstimateCriticalPathSec(steps, nil, est, false); got != 84 {
		t.Errorf("serial EstimateCriticalPathSec = %d, want 84", got)
	}

	Execute(context.Background(), Options{
		Steps:      steps,
		Estimates:  est,
		Parallel:   false,
		MaxWorkers: 1,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if len(order) != 3 || order[0] != "brew-update" || order[1] != "brew-upgrade" || order[2] != "standalone" {
		t.Fatalf("b-level order = %v, want [brew-update brew-upgrade standalone]", order)
	}
}

func TestSafeModeSkipsSudoSteps(t *testing.T) {
	ranSudo := false
	ranSafe := false
	steps := []*Step{
		{
			ID:        "sudo-step",
			Name:      "Sudo step",
			ShortName: "Sudo",
			Lane:      state.LaneSystem,
			NeedsSudo: true,
			Autonomy:  AutonomySafe, // even if marked Safe, NeedsSudo (except brew-upgrade) must be skipped!
			Run:       func(_ context.Context, _ *StepContext) { ranSudo = true },
		},
		{
			ID:        "safe-step",
			Name:      "Safe step",
			ShortName: "Safe",
			Lane:      state.LaneToolchains,
			Autonomy:  AutonomySafe,
			Run:       func(_ context.Context, sc *StepContext) { ranSafe = true; sc.OK("ok") },
		},
	}
	rec := Execute(context.Background(), Options{
		Steps:      steps,
		Parallel:   true,
		MaxWorkers: 2,
		SafeMode:   true,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if ranSudo {
		t.Fatalf("SafeMode must skip NeedsSudo steps")
	}
	if !ranSafe {
		t.Fatalf("SafeMode must run AutonomySafe non-sudo steps")
	}
	if rec.Steps[0].Status != state.StatusSkip {
		t.Errorf("sudo step status = %s, want skip", rec.Steps[0].Status)
	}
}

func TestSafeModeAutonomyFailClosedAndIdleOnly(t *testing.T) {
	var ran []string
	var mu sync.Mutex
	mk := func(id string, aut Autonomy) *Step {
		return &Step{
			ID: id, Name: id, ShortName: id, Lane: state.LaneToolchains, Autonomy: aut,
			Run: func(_ context.Context, sc *StepContext) {
				mu.Lock()
				ran = append(ran, id)
				mu.Unlock()
				sc.OK("ok")
			},
		}
	}
	// Default zero-value Autonomy is AutonomyInteractiveOnly -> MUST fail closed!
	steps := []*Step{
		mk("unset-custom", 0),
		mk("interactive-only", AutonomyInteractiveOnly),
		mk("idle-only", AutonomyIdleOnly),
		mk("safe-step", AutonomySafe),
	}

	// 1. Default SafeMode (MinAutonomy defaults to AutonomySafe): only safe-step runs.
	rec1 := Execute(context.Background(), Options{
		Steps:    steps,
		SafeMode: true,
		Config:   config.Default(),
		Runner:   &stubRunner{},
	})
	if len(ran) != 1 || ran[0] != "safe-step" {
		t.Fatalf("default SafeMode ran %v, want [safe-step]", ran)
	}
	if rec1.Steps[0].Status != state.StatusSkip || rec1.Steps[1].Status != state.StatusSkip || rec1.Steps[2].Status != state.StatusSkip {
		t.Errorf("expected interactive/idle steps skipped in default SafeMode: %+v", rec1.Steps)
	}

	// 2. Idle/locked SafeMode (MinAutonomy = AutonomyIdleOnly): idle-only + safe-step run, interactive stays skipped.
	ran = nil
	rec2 := Execute(context.Background(), Options{
		Steps:       steps,
		SafeMode:    true,
		MinAutonomy: AutonomyIdleOnly,
		Config:      config.Default(),
		Runner:      &stubRunner{},
	})
	if len(ran) != 2 {
		t.Fatalf("idle SafeMode ran %v, want [idle-only, safe-step]", ran)
	}
	if rec2.Steps[0].Status != state.StatusSkip || rec2.Steps[1].Status != state.StatusSkip {
		t.Errorf("interactive-only steps must NEVER run even when idle")
	}
}

func TestHardDependsOnSkipsWhenParentFails(t *testing.T) {
	childRan := false
	steps := []*Step{
		{
			ID: "docker", Name: "Docker", ShortName: "Docker", Lane: state.LaneServices,
			Run: func(_ context.Context, sc *StepContext) {
				sc.Fail("daemon failed to start")
			},
		},
		{
			ID: "containers", Name: "Containers", ShortName: "Containers", Lane: state.LaneServices,
			HardDependsOn: []string{"docker"},
			Run: func(_ context.Context, sc *StepContext) {
				childRan = true
				sc.OK("ok")
			},
		},
	}
	rec := Execute(context.Background(), Options{
		Steps:      steps,
		Parallel:   true,
		MaxWorkers: 2,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if childRan {
		t.Fatalf("child with HardDependsOn failed parent must not run")
	}
	if rec.Steps[1].Status != state.StatusSkip || rec.Steps[1].Summary != "skipped (docker failed)" {
		t.Errorf("unexpected child status/summary: %s / %q", rec.Steps[1].Status, rec.Steps[1].Summary)
	}
}

func TestSharedStateDeferredKindIsolation(t *testing.T) {
	sh := NewSharedState()
	sh.MarkDeferred("formula", "cursor")
	if !sh.IsDeferred("formula", "cursor") {
		t.Fatalf("expected formula cursor deferred")
	}
	if sh.IsDeferred("cask", "cursor") || sh.IsDeferredCask("cursor") {
		t.Fatalf("formula deferral must not collide with cask token of same name")
	}
	if sh.DeferredCount() != 1 {
		t.Fatalf("DeferredCount = %d, want 1", sh.DeferredCount())
	}
	sh.MarkDeferred("cask", "cursor")
	if sh.DeferredCount() != 2 {
		t.Fatalf("DeferredCount = %d, want 2", sh.DeferredCount())
	}
}

func TestSafeModeConcurrencyCap(t *testing.T) {
	var cur, peak atomic.Int32
	steps := make([]*Step, 6)
	for i := range steps {
		id := string(rune('a' + i))
		steps[i] = &Step{
			ID: id, Name: id, ShortName: id, Lane: state.LaneToolchains, Autonomy: AutonomySafe,
			Run: func(_ context.Context, sc *StepContext) {
				n := cur.Add(1)
				for {
					p := peak.Load()
					if n <= p || peak.CompareAndSwap(p, n) {
						break
					}
				}
				time.Sleep(25 * time.Millisecond)
				cur.Add(-1)
				sc.OK("ok")
			},
		}
	}
	Execute(context.Background(), Options{
		Steps:      steps,
		Parallel:   true,
		MaxWorkers: 8,
		SafeMode:   true,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if peak.Load() > 3 {
		t.Fatalf("SafeMode concurrency peak = %d, want <= 3", peak.Load())
	}
}

func TestRunCmdSmartTransientRetry(t *testing.T) {
	oldBackoff := retryBackoff
	retryBackoff = 5 * time.Millisecond
	defer func() { retryBackoff = oldBackoff }()

	if !IsTransientError("curl: (22) The requested URL returned error: 503 Service Unavailable", false) {
		t.Errorf("expected 503 to be transient")
	}
	if IsTransientError("Error: No available formula with the name 'nonexistent'", false) {
		t.Errorf("expected formula-not-found to be non-transient")
	}

	r := &stubRunner{
		fn: func(call int, _ runner.CmdSpec) runner.Result {
			if call == 1 {
				return runner.Result{ExitCode: 1, Output: "HTTP 503 Service Unavailable"}
			}
			return runner.Result{ExitCode: 0, Output: "ok"}
		},
	}
	sc := &StepContext{
		Config: config.Default(),
		Runner: r,
		rec:    &state.StepRecord{ID: "test"},
	}
	res := sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "brew"})
	if res.ExitCode != 0 || r.calls != 2 {
		t.Fatalf("expected 1 transient retry succeeding on call 2; got exit=%d calls=%d", res.ExitCode, r.calls)
	}
}
