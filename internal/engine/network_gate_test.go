package engine

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type fakeGateClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeGateClock() *fakeGateClock {
	return &fakeGateClock{now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeGateClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeGateClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func waitChan(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal(msg)
	}
}

func TestNetworkGateSixGoroutineSingleFlightCoalescing(t *testing.T) {
	var (
		probeCalls     atomic.Int32
		recoveredCalls atomic.Int32
		online         atomic.Bool
		peakWaiting    atomic.Int32
		allWaitingOnce sync.Once
	)
	probeStarted := make(chan struct{})
	releaseFirstProbe := make(chan struct{})
	allWaiting := make(chan struct{})

	gate := NewNetworkGate(context.Background(), NetworkGateConfig{
		Probe: func(context.Context) (bool, string) {
			if probeCalls.Add(1) == 1 {
				close(probeStarted)
				<-releaseFirstProbe
				return false, "no active network route"
			}
			if online.Load() {
				return true, "online"
			}
			return false, "no active network route"
		},
		OnRecovered:      func() { recoveredCalls.Add(1) },
		PollInterval:     2 * time.Millisecond,
		MaxWait:          2 * time.Second,
		ProbeFreshWindow: 750 * time.Millisecond,
		ReleaseJitterMax: -1,
		OnStateChange: func(ns NetworkState) {
			if ns.Status != NetworkReconnecting {
				return
			}
			for prev := peakWaiting.Load(); int32(ns.WaitingCount) > prev && !peakWaiting.CompareAndSwap(prev, int32(ns.WaitingCount)); prev = peakWaiting.Load() {
			}
			if ns.WaitingCount == 6 {
				allWaitingOnce.Do(func() { close(allWaiting) })
			}
		},
	})
	defer gate.Close()

	const workers = 6
	outcomes := make([]GateOutcome, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			outcomes[idx] = gate.WaitIfOffline(context.Background())
		}(i)
	}

	<-probeStarted
	time.Sleep(5 * time.Millisecond)
	close(releaseFirstProbe)
	waitChan(t, allWaiting, "timed out waiting for all 6 workers to attach")

	if probeCalls.Load() < 1 {
		t.Fatalf("expected at least 1 probe call, got %d", probeCalls.Load())
	}
	online.Store(true)
	wg.Wait()

	for i, o := range outcomes {
		if o != GateRecovered {
			t.Errorf("worker %d outcome = %v, want GateRecovered", i, o)
		}
	}
	if recoveredCalls.Load() != 1 {
		t.Errorf("OnRecovered called %d times, want 1", recoveredCalls.Load())
	}
	if peakWaiting.Load() != 6 {
		t.Errorf("peak WaitingCount = %d, want 6", peakWaiting.Load())
	}
	if st := gate.State(); st.Status != NetworkOnline || st.OutageCount != 1 || st.RecoveredAt.IsZero() {
		t.Errorf("unexpected recovered state: %+v", st)
	}
}

func TestNetworkGateRouteUpZeroCrossBlocking(t *testing.T) {
	var probeCalls atomic.Int32
	gate := NewNetworkGate(context.Background(), NetworkGateConfig{
		Probe:   func(context.Context) (bool, string) { probeCalls.Add(1); return true, "online" },
		MaxWait: 10 * time.Second,
	})
	defer gate.Close()

	if got := gate.WaitWhileOffline(context.Background()); got != GateRouteUp || probeCalls.Load() != 0 {
		t.Fatalf("WaitWhileOffline = (%v, probes=%d), want (GateRouteUp, 0)", got, probeCalls.Load())
	}
	if got := gate.WaitIfOffline(context.Background()); got != GateRouteUp || probeCalls.Load() != 1 {
		t.Fatalf("WaitIfOffline = (%v, probes=%d), want (GateRouteUp, 1)", got, probeCalls.Load())
	}
	if gate.HasOutageFailure() || gate.State().OutageCount != 0 {
		t.Errorf("route-up blip must not mark outage failure: HasOutage=%v state=%+v", gate.HasOutageFailure(), gate.State())
	}
}

func TestNetworkGateStaggeredReleaseAndOnRecoveredOrdering(t *testing.T) {
	var (
		mu             sync.Mutex
		events         []string
		staggerSleeps  []time.Duration
		probeN         atomic.Int32
		randIdx        atomic.Int32
		attachCount    atomic.Int32
		randSeq        = []float64{0.0, 0.25, 0.5, 1.0}
		allAttached    = make(chan struct{})
		releaseRecover = make(chan struct{})
	)

	gate := NewNetworkGate(context.Background(), NetworkGateConfig{
		Probe: func(context.Context) (bool, string) {
			if probeN.Add(1) == 1 {
				return false, "offline"
			}
			<-releaseRecover
			return true, "online"
		},
		OnRecovered: func() {
			mu.Lock()
			events = append(events, "onRecovered")
			mu.Unlock()
		},
		PollInterval:     time.Millisecond,
		MaxWait:          2 * time.Second,
		ProbeFreshWindow: time.Second,
		ReleaseJitterMax: 1200 * time.Millisecond,
		RandFloat:        func() float64 { return randSeq[int(randIdx.Add(1)-1)%len(randSeq)] },
		Sleep: func(ctx context.Context, d time.Duration) error {
			if d > time.Millisecond {
				mu.Lock()
				staggerSleeps = append(staggerSleeps, d)
				mu.Unlock()
			}
			return ctx.Err()
		},
		OnStateChange: func(ns NetworkState) {
			if ns.Status == NetworkReconnecting && ns.WaitingCount == 4 && attachCount.CompareAndSwap(0, 1) {
				close(allAttached)
			}
		},
	})
	defer gate.Close()

	var wg sync.WaitGroup
	wg.Add(4)
	for range 4 {
		go func() {
			defer wg.Done()
			if o := gate.WaitIfOffline(context.Background()); o != GateRecovered {
				t.Errorf("got %v, want GateRecovered", o)
			}
			mu.Lock()
			events = append(events, "workerResumed")
			mu.Unlock()
		}()
	}

	waitChan(t, allAttached, "timed out waiting for 4 workers to enter recovery wait")
	close(releaseRecover)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 5 || events[0] != "onRecovered" {
		t.Errorf("OnRecovered must run strictly before workers resume; events=%v", events)
	}
	if len(staggerSleeps) != 3 {
		t.Errorf("expected 3 non-zero stagger sleeps, got %v", staggerSleeps)
	}
}

func TestNetworkGateCaptivePortalImmediateBreaker(t *testing.T) {
	t.Run("route_up_single_flight_captive_breaker", func(t *testing.T) {
		var probeCalls, captiveCalls, captiveEvs atomic.Int32
		captiveStarted := make(chan struct{})
		releaseCaptive := make(chan struct{})

		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe: func(context.Context) (bool, string) { probeCalls.Add(1); return true, "online" },
			CheckCaptive: func(context.Context) (bool, string) {
				if captiveCalls.Add(1) == 1 {
					close(captiveStarted)
					<-releaseCaptive
				}
				return true, "hotel captive portal (HTTP 511)"
			},
			OnStateChange: func(ns NetworkState) {
				if ns.Status == NetworkCaptive {
					captiveEvs.Add(1)
				}
			},
		})
		defer gate.Close()

		var wg sync.WaitGroup
		outcomes := make([]GateOutcome, 4)
		wg.Add(4)
		for i := range 4 {
			go func(idx int) {
				defer wg.Done()
				outcomes[idx] = gate.WaitIfOffline(context.Background())
			}(i)
		}

		<-captiveStarted
		time.Sleep(5 * time.Millisecond)
		close(releaseCaptive)
		wg.Wait()

		for i, o := range outcomes {
			if o != GateCaptivePortal {
				t.Errorf("caller %d got %v, want GateCaptivePortal", i, o)
			}
		}
		if captiveCalls.Load() != 1 || captiveEvs.Load() != 1 {
			t.Errorf("captiveCalls=%d captiveEvs=%d, want 1/1", captiveCalls.Load(), captiveEvs.Load())
		}
		if !gate.CaptivePortal() || !gate.HasOutageFailure() || gate.State().Status != NetworkCaptive {
			t.Errorf("captive flags/state mismatch: captive=%v outage=%v state=%+v", gate.CaptivePortal(), gate.HasOutageFailure(), gate.State())
		}

		beforeProbes := probeCalls.Load()
		if got := gate.WaitIfOffline(context.Background()); got != GateCaptivePortal {
			t.Errorf("subsequent WaitIfOffline = %v, want GateCaptivePortal", got)
		}
		if got := gate.WaitWhileOffline(context.Background()); got != GateCaptivePortal {
			t.Errorf("subsequent WaitWhileOffline = %v, want GateCaptivePortal", got)
		}
		if probeCalls.Load() != beforeProbes || captiveCalls.Load() != 1 {
			t.Errorf("tripped captive breaker must not probe again")
		}
	})

	t.Run("route_recovers_into_captive_portal", func(t *testing.T) {
		var probeN, recovered atomic.Int32
		var captiveSeen atomic.Bool
		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe:        func(context.Context) (bool, string) { return probeN.Add(1) >= 2, "route" },
			CheckCaptive: func(context.Context) (bool, string) { return true, "airport Wi-Fi login required" },
			OnRecovered:  func() { recovered.Add(1) },
			OnStateChange: func(ns NetworkState) {
				if ns.Status == NetworkCaptive {
					captiveSeen.Store(true)
				}
			},
			PollInterval:     time.Millisecond,
			MaxWait:          time.Second,
			ReleaseJitterMax: -1,
			Sleep:            func(context.Context, time.Duration) error { return nil },
		})
		defer gate.Close()

		if got := gate.WaitIfOffline(context.Background()); got != GateCaptivePortal {
			t.Fatalf("got %v, want GateCaptivePortal", got)
		}
		if recovered.Load() != 0 || !captiveSeen.Load() || !gate.CaptivePortal() {
			t.Errorf("unexpected captive recovery state: recovered=%d seen=%v captive=%v", recovered.Load(), captiveSeen.Load(), gate.CaptivePortal())
		}
	})
}

func TestNetworkGatePublishesTerminalStateBeforeReleasingWaiters(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  NetworkStatus
		outcome GateOutcome
	}{
		{"recovered", NetworkOnline, GateRecovered},
		{"captive", NetworkCaptive, GateCaptivePortal},
		{"exhausted", NetworkOffline, GateStillOffline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gate *NetworkGate
			var probes, events int
			var released <-chan struct{}
			gate = NewNetworkGate(t.Context(), NetworkGateConfig{
				Probe: func(context.Context) (bool, string) {
					probes++
					return probes > 1 && tc.status != NetworkOffline, "route"
				},
				CheckCaptive: func(context.Context) (bool, string) {
					return tc.status == NetworkCaptive, "login"
				},
				MaxWait:          time.Second,
				PollInterval:     time.Second,
				ReleaseJitterMax: -1,
				Now:              newFakeGateClock().Now,
				Sleep: func(context.Context, time.Duration) error {
					// Capture the release signal in the poller itself. Checking this
					// signal avoids relying on which goroutine runs after a close.
					gate.mu.Lock()
					released = gate.session.done
					gate.mu.Unlock()
					return nil
				},
				OnStateChange: func(ns NetworkState) {
					if ns.Status == NetworkReconnecting {
						return
					}
					events++
					if ns.Status != tc.status || released == nil {
						t.Errorf("unexpected terminal state: %+v", ns)
					}
					select {
					case <-released:
						t.Error("released workers before publishing terminal state")
					default:
					}
				},
			})
			got := gate.WaitIfOffline(t.Context())
			gate.Close()
			if got != tc.outcome || events != 1 {
				t.Errorf("got outcome %v, %d terminal events, want %v, 1", got, events, tc.outcome)
			}
		})
	}
}

func TestNetworkGateBudgetExhaustionCooldownAndMultiDrop(t *testing.T) {
	t.Run("budget_exhaustion_and_cooldown", func(t *testing.T) {
		clk := newFakeGateClock()
		var probeCalls, offlineEvents atomic.Int32
		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe:            func(context.Context) (bool, string) { probeCalls.Add(1); return false, "no active network route" },
			PollInterval:     2 * time.Second,
			MaxWait:          6 * time.Second,
			ProbeFreshWindow: 500 * time.Millisecond,
			OfflineCooldown:  15 * time.Second,
			Now:              clk.Now,
			Sleep:            func(ctx context.Context, d time.Duration) error { clk.Advance(d); return ctx.Err() },
			OnStateChange: func(ns NetworkState) {
				if ns.Status == NetworkOffline {
					offlineEvents.Add(1)
				}
			},
		})
		defer gate.Close()

		if got := gate.WaitIfOffline(context.Background()); got != GateStillOffline {
			t.Fatalf("got %v, want GateStillOffline", got)
		}
		if !gate.HasOutageFailure() || gate.CaptivePortal() || offlineEvents.Load() != 1 {
			t.Errorf("unexpected exhaustion state: outage=%v captive=%v offlineEvs=%d", gate.HasOutageFailure(), gate.CaptivePortal(), offlineEvents.Load())
		}

		before := probeCalls.Load()
		clk.Advance(5 * time.Second)
		if got := gate.WaitWhileOffline(context.Background()); got != GateStillOffline || probeCalls.Load() != before {
			t.Errorf("WaitWhileOffline during cooldown = (%v, delta=%d), want (GateStillOffline, 0)", got, probeCalls.Load()-before)
		}

		clk.Advance(20 * time.Second)
		if got := gate.WaitIfOffline(context.Background()); got != GateStillOffline || probeCalls.Load() != before+1 {
			t.Errorf("WaitIfOffline after budget exhausted = (%v, delta=%d), want (GateStillOffline, 1)", got, probeCalls.Load()-before)
		}
	})

	t.Run("zero_max_wait_fails_fast", func(t *testing.T) {
		var offlineEvents atomic.Int32
		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe:   func(context.Context) (bool, string) { return false, "offline" },
			MaxWait: 0,
			OnStateChange: func(ns NetworkState) {
				if ns.Status == NetworkOffline {
					offlineEvents.Add(1)
				}
			},
		})
		defer gate.Close()

		if got := gate.WaitIfOffline(context.Background()); got != GateStillOffline {
			t.Fatalf("MaxWait=0 got %v, want GateStillOffline", got)
		}
		if !gate.HasOutageFailure() || offlineEvents.Load() != 1 {
			t.Errorf("expected immediate NetworkOffline on MaxWait=0")
		}
	})

	t.Run("multi_drop_mid_run_shares_run_wide_budget", func(t *testing.T) {
		clk := newFakeGateClock()
		var dropPhase, pollInDrop, recoveredN atomic.Int32
		var totalSlept time.Duration
		var sleptMu sync.Mutex

		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe: func(context.Context) (bool, string) {
				n := pollInDrop.Add(1)
				switch dropPhase.Load() {
				case 1:
					return n >= 3, "drop1"
				case 2:
					return n >= 4, "drop2"
				default:
					return false, "drop3"
				}
			},
			OnRecovered:      func() { recoveredN.Add(1) },
			PollInterval:     2 * time.Second,
			MaxWait:          15 * time.Second,
			ProbeFreshWindow: 500 * time.Millisecond,
			ReleaseJitterMax: -1,
			Now:              clk.Now,
			Sleep: func(ctx context.Context, d time.Duration) error {
				clk.Advance(d)
				sleptMu.Lock()
				totalSlept += d
				sleptMu.Unlock()
				return ctx.Err()
			},
		})
		defer gate.Close()

		for _, phase := range []struct {
			id      int32
			advance time.Duration
			want    GateOutcome
		}{
			{1, 0, GateRecovered},
			{2, 5 * time.Second, GateRecovered},
			{3, 5 * time.Second, GateStillOffline},
		} {
			if phase.advance > 0 {
				clk.Advance(phase.advance)
			}
			dropPhase.Store(phase.id)
			pollInDrop.Store(0)
			if got := gate.WaitIfOffline(context.Background()); got != phase.want {
				t.Fatalf("drop %d = %v, want %v", phase.id, got, phase.want)
			}
		}
		if st := gate.State(); st.OutageCount != 3 || recoveredN.Load() != 2 {
			t.Fatalf("final OutageCount=%d recovered=%d, want 3/2", st.OutageCount, recoveredN.Load())
		}
		sleptMu.Lock()
		slept := totalSlept
		sleptMu.Unlock()
		if slept != 15*time.Second {
			t.Errorf("cumulative offline wait across 3 drops = %v, want exact 15s cap", slept)
		}
	})
}

func TestNetworkGateFastCancelAndZeroGoroutineLeak(t *testing.T) {
	beforeG := runtime.NumGoroutine()
	enteredWait := make(chan struct{})
	var enteredOnce sync.Once
	gate := NewNetworkGate(context.Background(), NetworkGateConfig{
		Probe:        func(context.Context) (bool, string) { return false, "offline" },
		PollInterval: 10 * time.Second,
		MaxWait:      30 * time.Second,
		OnStateChange: func(ns NetworkState) {
			if ns.Status == NetworkReconnecting {
				enteredOnce.Do(func() { close(enteredWait) })
			}
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan GateOutcome, 1)
	go func() { done <- gate.WaitIfOffline(ctx) }()

	waitChan(t, enteredWait, "timed out waiting for gate to enter NetworkReconnecting")

	cancelAt := time.Now()
	cancel()
	select {
	case outcome := <-done:
		if outcome != GateCancelled {
			t.Fatalf("outcome = %v, want GateCancelled", outcome)
		}
		if wakeDur := time.Since(cancelAt); wakeDur >= 20*time.Millisecond {
			t.Errorf("Ctrl+C wake took %v, want <20ms", wakeDur)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitIfOffline hung on ctx cancel")
	}

	closeAt := time.Now()
	gate.Close()
	if d := time.Since(closeAt); d >= 20*time.Millisecond {
		t.Errorf("gate.Close took %v, want <20ms", d)
	}

	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) && runtime.NumGoroutine() > beforeG {
		runtime.Gosched()
		time.Sleep(time.Millisecond)
	}
	if afterG := runtime.NumGoroutine(); afterG > beforeG+1 {
		t.Errorf("possible goroutine leak: before=%d after=%d", beforeG, afterG)
	}
}

func TestExecuteNetworkGateWiringAndSharedAborted(t *testing.T) {
	t.Run("captive_portal_sets_shared_network_aborted_and_emits_event", func(t *testing.T) {
		events := make(chan Event, 64)
		sh := NewSharedState()
		r := constRunner(runner.Result{ExitCode: 1, Output: "curl: (56) connection reset"})
		steps := []*Step{{
			ID: "rust", ShortName: "Rust", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				sc.RetrySleep = func(context.Context, time.Duration) error { return nil }
				if res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "rustup"}); res.ExitCode != 0 {
					sc.Fail("rustup failed")
				}
			},
		}}

		rec := Execute(context.Background(), Options{
			Steps:        steps,
			Shared:       sh,
			Events:       events,
			Config:       config.Default(),
			Runner:       r,
			CheckRoute:   func(context.Context) (bool, string) { return true, "online" },
			CheckCaptive: func(context.Context) (bool, string) { return true, "hotel login" },
		})
		close(events)

		if aborted, captive := sh.NetworkAborted(); !aborted || !captive {
			t.Errorf("Shared.NetworkAborted() = (%v, %v), want (true, true)", aborted, captive)
		}
		if r.calls != 1 {
			t.Errorf("captive portal should abort retries after attempt 1; calls=%d", r.calls)
		}
		if len(rec.Steps[0].Problems) != 1 || rec.Steps[0].Problems[0].Category != "network" {
			t.Errorf("expected network problem category: %+v", rec.Steps[0].Problems)
		}
		sawCaptiveEv := false
		for ev := range events {
			if ev.Kind == EventNetworkState && ev.Network != nil && ev.Network.Status == NetworkCaptive {
				sawCaptiveEv = true
			}
		}
		if !sawCaptiveEv {
			t.Errorf("expected EventNetworkState(NetworkCaptive) on Events channel")
		}
	})

	t.Run("dry_run_and_negative_max_wait_fail_fast", func(t *testing.T) {
		sh := NewSharedState()
		steps := []*Step{{
			ID: "probe-step", ShortName: "Probe", Lane: state.LaneToolchains,
			Run: func(ctx context.Context, sc *StepContext) {
				if got := sc.WaitForNetwork(ctx); got != GateStillOffline {
					sc.Fail("expected GateStillOffline")
					return
				}
				sc.Warn("offline")
			},
		}}

		rec := Execute(context.Background(), Options{
			Steps:          steps,
			Shared:         sh,
			DryRun:         true,
			NetworkMaxWait: 10 * time.Second,
			Config:         config.Default(),
			Runner:         &stubRunner{},
			CheckRoute:     func(context.Context) (bool, string) { return false, "offline" },
		})
		if rec.Result != "warnings" {
			t.Fatalf("unexpected result %s: %+v", rec.Result, rec.Steps)
		}
		if aborted, captive := sh.NetworkAborted(); !aborted || captive {
			t.Errorf("Shared.NetworkAborted() = (%v, %v), want (true, false)", aborted, captive)
		}
		if rec.Steps[0].Problems[0].Category != "network" {
			t.Errorf("expected WaitForNetwork GateStillOffline to mark network category")
		}
	})

	t.Run("critical_event_classification", func(t *testing.T) {
		for _, status := range []NetworkStatus{NetworkOnline, NetworkOffline, NetworkCaptive} {
			if !isCriticalEvent(Event{Kind: EventNetworkState, Network: &NetworkState{Status: status}}) {
				t.Errorf("EventNetworkState(%v) must be non-droppable critical event", status)
			}
		}
		if isCriticalEvent(Event{Kind: EventNetworkState, Network: &NetworkState{Status: NetworkReconnecting}}) {
			t.Errorf("EventNetworkState(NetworkReconnecting) tick should remain non-blocking/droppable")
		}
	})
}
