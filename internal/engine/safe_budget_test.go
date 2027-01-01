package engine

import (
	"context"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestSafeModeCeilingGrowsWithTheWorkFound(t *testing.T) {
	remaining := func(budget func(*SharedState) time.Duration) time.Duration {
		var left time.Duration
		find := &Step{
			ID: "find", ShortName: "find", Lane: state.LaneBrew, Autonomy: AutonomySafe,
			Run: func(_ context.Context, sc *StepContext) {
				sc.Shared.SetOutdated([]string{"a", "b"}, []string{"c"})
				sc.OK("ok")
			},
		}
		work := &Step{
			ID: "work", ShortName: "work", Lane: state.LaneBrew, Autonomy: AutonomySafe,
			DependsOn: []string{"find"}, SafeBudget: budget,
			Run: func(ctx context.Context, sc *StepContext) {
				if d, ok := ctx.Deadline(); ok {
					left = time.Until(d)
				}
				sc.OK("ok")
			},
		}
		Execute(context.Background(), Options{
			Steps: []*Step{find, work}, SafeMode: true, Config: config.Default(), Runner: &stubRunner{},
		})
		return left
	}

	got := remaining(func(s *SharedState) time.Duration { return time.Duration(s.OutdatedCount()) * time.Hour })
	if got < 3*time.Hour-10*time.Second || got > 3*time.Hour {
		t.Errorf("three outdated packages: budget = %v, want about 3h", got)
	}
	// Little work never lowers the default ceiling.
	got = remaining(func(*SharedState) time.Duration { return time.Second })
	if got < defaultSafeModeStepTimeout-10*time.Second || got > defaultSafeModeStepTimeout {
		t.Errorf("small budget: %v, want the default %v", got, defaultSafeModeStepTimeout)
	}
}
