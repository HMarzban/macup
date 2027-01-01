package engine

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

type orderLog struct {
	mu    sync.Mutex
	order []string
}

func (l *orderLog) step(id string, autonomy Autonomy, d time.Duration, deps ...string) *Step {
	return &Step{
		ID: id, Name: id, ShortName: id, Lane: state.LaneBrew,
		Autonomy: autonomy, DependsOn: deps,
		Run: func(_ context.Context, sc *StepContext) {
			l.add("start " + id)
			time.Sleep(d)
			l.add("end " + id)
			sc.OK("done")
		},
	}
}

func (l *orderLog) add(s string) {
	l.mu.Lock()
	l.order = append(l.order, s)
	l.mu.Unlock()
}

func (l *orderLog) before(t *testing.T, first, second string) {
	t.Helper()
	i, j := slices.Index(l.order, first), slices.Index(l.order, second)
	if i < 0 || j < 0 || i >= j {
		t.Errorf("want %q before %q, got %v", first, second, l.order)
	}
}

// A smart-apply pass skips Housekeeping (interactive-only). The step behind it
// must still wait for everything Housekeeping would have waited for.
func TestSkippedStepKeepsDependencyOrderInSmartApply(t *testing.T) {
	var l orderLog
	steps := []*Step{
		l.step("brew-update", AutonomySafe, 20*time.Millisecond),
		l.step("brew-upgrade", AutonomySafe, 60*time.Millisecond, "brew-update"),
		l.step("nvm", AutonomyIdleOnly, 0),
		l.step("housekeeping", AutonomyInteractiveOnly, 0, "brew-update", "brew-upgrade", "nvm"),
		l.step("final-check", AutonomySafe, 0, "housekeeping"),
	}
	rec := Execute(context.Background(), Options{
		Steps: steps, Parallel: true, MaxWorkers: 4, SafeMode: true,
		Config: config.Default(), Runner: &stubRunner{},
	})
	l.before(t, "end brew-upgrade", "start final-check")
	for _, sr := range rec.Steps {
		if sr.ID == "housekeeping" && sr.Status != state.StatusSkip {
			t.Errorf("housekeeping status = %v, want skip", sr.Status)
		}
		if sr.ID == "final-check" && sr.Status != state.StatusOK {
			t.Errorf("final-check status = %v (%s), want ok", sr.Status, sr.Summary)
		}
	}
}

func TestDeselectedStepKeepsDependencyOrder(t *testing.T) {
	var l orderLog
	steps := []*Step{
		l.step("brew-update", AutonomySafe, 0),
		l.step("brew-upgrade", AutonomySafe, 40*time.Millisecond, "brew-update"),
		l.step("housekeeping", AutonomySafe, 0, "brew-upgrade"),
		l.step("final-check", AutonomySafe, 0, "housekeeping"),
	}
	Execute(context.Background(), Options{
		Steps: steps, Parallel: true, MaxWorkers: 4,
		Selected: map[string]bool{"brew-upgrade": true, "final-check": true},
		Config:   config.Default(), Runner: &stubRunner{},
	})
	l.before(t, "end brew-upgrade", "start final-check")
}

// A custom step can close a loop through a skipped step; the run must finish and
// say so instead of silently leaving steps pending.
func TestCycleThroughSkippedStepFailsActiveStep(t *testing.T) {
	var l orderLog
	steps := []*Step{
		l.step("a", AutonomySafe, 0, "skipped"),
		l.step("skipped", AutonomySafe, 0, "a"),
		l.step("after", AutonomySafe, 0, "skipped"),
	}
	rec := Execute(context.Background(), Options{
		Steps: steps, Parallel: true, MaxWorkers: 2,
		Selected: map[string]bool{"a": true, "after": true},
		Config:   config.Default(), Runner: &stubRunner{},
	})
	for _, sr := range rec.Steps {
		switch sr.ID {
		case "a":
			if sr.Status != state.StatusFail || sr.Summary != "dependency cycle detected" {
				t.Errorf("a = %v %q, want cycle failure", sr.Status, sr.Summary)
			}
		case "after":
			if sr.Status != state.StatusOK {
				t.Errorf("after = %v %q, want ok", sr.Status, sr.Summary)
			}
		}
	}
}
