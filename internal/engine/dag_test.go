package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestExecuteParallelDAGAndDynamicCaskDeps(t *testing.T) {
	var (
		mu    sync.Mutex
		order []string
	)
	record := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}

	shared := NewSharedState()
	steps := []*Step{
		{
			ID: "brew-update", ShortName: "brew-update", Lane: state.LaneBrew,
			Run: func(ctx context.Context, sc *StepContext) {
				time.Sleep(30 * time.Millisecond)
				// Only raycast is outdated; orbstack is NOT outdated.
				sc.Shared.SetOutdated(nil, []string{"raycast"})
				record("brew-update")
				sc.OK("updated")
			},
		},
		{
			ID: "brew-upgrade", ShortName: "brew-upgrade", Lane: state.LaneBrew,
			DependsOn: []string{"brew-update"},
			Run: func(ctx context.Context, sc *StepContext) {
				time.Sleep(150 * time.Millisecond)
				record("brew-upgrade")
				sc.OK("upgraded")
			},
		},
		{
			ID: "rust", ShortName: "rust", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				time.Sleep(80 * time.Millisecond)
				record("rust")
				sc.OK("rust ok")
			},
		},
		{
			ID: "orbstack", ShortName: "orbstack", Lane: state.LaneServices,
			WaitForCask: "orbstack", // NOT outdated -> should run right after brew-update, BEFORE brew-upgrade finishes!
			Run: func(ctx context.Context, sc *StepContext) {
				time.Sleep(20 * time.Millisecond)
				record("orbstack")
				sc.OK("up")
			},
		},
		{
			ID: "raycast", ShortName: "raycast", Lane: state.LaneServices,
			WaitForCask: "raycast", // IS outdated -> must wait for brew-upgrade!
			Run: func(ctx context.Context, sc *StepContext) {
				record("raycast")
				sc.OK("running")
			},
		},
		{
			ID: "housekeeping", ShortName: "housekeeping", Lane: state.LaneWrapup,
			DependsOn: []string{"brew-upgrade", "rust", "orbstack", "raycast"},
			Run: func(ctx context.Context, sc *StepContext) {
				record("housekeeping")
				sc.OK("cleaned")
			},
		},
	}

	t0 := time.Now()
	rec := Execute(context.Background(), Options{
		Steps:      steps,
		Parallel:   true,
		MaxWorkers: 6,
		Shared:     shared,
		Config:     config.Default(),
	})
	elapsed := time.Since(t0)

	if rec.Result != "ok" {
		t.Fatalf("expected ok, got %s (fails=%v)", rec.Result, rec.Failures)
	}
	// Serial sum would be 30+150+80+20 = 280ms; parallel critical path is ~180ms.
	if elapsed > 260*time.Millisecond {
		t.Fatalf("expected parallel execution <260ms, took %v", elapsed)
	}

	pos := make(map[string]int)
	for i, id := range order {
		pos[id] = i
	}
	if pos["orbstack"] > pos["brew-upgrade"] {
		t.Errorf("expected orbstack to finish before brew-upgrade when not outdated; order=%v", order)
	}
	if pos["raycast"] < pos["brew-upgrade"] {
		t.Errorf("expected raycast to wait for brew-upgrade when outdated; order=%v", order)
	}
	if pos["housekeeping"] != len(order)-1 {
		t.Errorf("expected housekeeping last; order=%v", order)
	}
}

func TestExecuteCancelPreservesFinishedAndInterruptedSteps(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	steps := []*Step{
		{
			ID: "fast", ShortName: "Fast", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				sc.OK("fast done")
				sc.SetHeadline("fast done")
			},
		},
		{
			ID: "slow", ShortName: "Slow", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				select {
				case <-ctx.Done():
				case <-time.After(5 * time.Second):
				}
			},
		},
		{
			ID: "after", ShortName: "After", Lane: state.LaneWrapup,
			DependsOn: []string{"fast", "slow"},
			Run: func(ctx context.Context, sc *StepContext) {
				sc.OK("should not run")
			},
		},
	}

	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()

	rec := Execute(ctx, Options{
		Steps:      steps,
		Parallel:   true,
		MaxWorkers: 4,
		Config:     config.Default(),
	})

	if rec.Result != "interrupted" {
		t.Fatalf("expected interrupted, got %s", rec.Result)
	}
	if len(rec.Steps) != 3 {
		t.Fatalf("expected all 3 step records preserved, got %d", len(rec.Steps))
	}
	if rec.Steps[0].Status != state.StatusOK {
		t.Errorf("expected fast step to be preserved as ok, got %s", rec.Steps[0].Status)
	}
	if rec.Steps[1].Status != state.StatusFail || rec.Steps[1].Summary != "interrupted" {
		t.Errorf("expected slow step interrupted/fail, got %s/%q", rec.Steps[1].Status, rec.Steps[1].Summary)
	}
	if rec.Steps[2].Status != state.StatusSkip {
		t.Errorf("expected downstream step skipped, got %s", rec.Steps[2].Status)
	}
}

func TestExecuteRecoversFromStepPanic(t *testing.T) {
	steps := []*Step{
		{
			ID: "boom", ShortName: "Boom", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				panic("unexpected nil")
			},
		},
		{
			ID: "sibling", ShortName: "Sibling", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				sc.OK("survived")
			},
		},
	}
	rec := Execute(context.Background(), Options{
		Steps: steps, Parallel: true, MaxWorkers: 2, Config: config.Default(),
	})
	if rec.Result != "failed" {
		t.Fatalf("expected failed, got %s", rec.Result)
	}
	if rec.Steps[0].Status != state.StatusFail || rec.Steps[1].Status != state.StatusOK {
		t.Fatalf("unexpected statuses: %s, %s", rec.Steps[0].Status, rec.Steps[1].Status)
	}
}
