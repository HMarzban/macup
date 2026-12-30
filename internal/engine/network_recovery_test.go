package engine

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// One exhausted wait must not block later package changes once the link is back,
// and the run still has to remember that it went offline.
func TestLaterStepRunsAfterLinkReturns(t *testing.T) {
	var online atomic.Bool
	gate := NewNetworkGate(context.Background(), NetworkGateConfig{
		Probe:            func(context.Context) (bool, string) { return online.Load(), "probe" },
		ProbeFreshWindow: -1,
	})
	defer gate.Close()

	r := &stubRunner{}
	var offlineRes, onlineRes runner.Result
	steps := []*Step{
		{ID: "first", ShortName: "first", Lane: state.LaneBrew, Run: func(ctx context.Context, sc *StepContext) {
			if got := sc.WaitForNetwork(ctx); got != GateStillOffline {
				t.Errorf("wait = %v, want still offline", got)
			}
			offlineRes = sc.RunMutation(ctx, runner.CmdSpec{Name: "brew", Args: []string{"upgrade"}})
			online.Store(true) // Wi-Fi is back
		}},
		{ID: "second", ShortName: "second", Lane: state.LaneBrew, DependsOn: []string{"first"}, Run: func(ctx context.Context, sc *StepContext) {
			if aborted, _ := sc.NetworkAborted(); aborted {
				t.Error("still reported offline after the link returned")
			}
			onlineRes = sc.RunMutation(ctx, runner.CmdSpec{Name: "brew", Args: []string{"upgrade"}})
			sc.OK("done")
		}},
	}
	shared := NewSharedState()
	Execute(context.Background(), Options{
		Steps: steps, Config: config.Default(), Runner: r, NetworkGate: gate, Shared: shared,
	})

	if offlineRes.ExitCode == 0 || !strings.Contains(offlineRes.Output, "not attempted: network offline") {
		t.Errorf("offline mutation = %d %q, want a not-attempted result", offlineRes.ExitCode, offlineRes.Output)
	}
	if onlineRes.ExitCode != 0 || r.calls != 1 {
		t.Errorf("after recovery: exit = %d, commands run = %d, want the upgrade to run once", onlineRes.ExitCode, r.calls)
	}
	if aborted, _ := shared.NetworkAborted(); !aborted {
		t.Error("the run must still record that it lost the network")
	}
}
