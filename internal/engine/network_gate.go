package engine

import (
	"context"
	"math/rand/v2"
	"strings"
	"sync"
	"time"
)

// RouteProbeFunc checks whether macOS currently has a usable network route and DNS.
type RouteProbeFunc func(ctx context.Context) (online bool, detail string)

// CaptiveProbeFunc checks whether an apparently-online route is intercepted by a captive portal.
type CaptiveProbeFunc func(ctx context.Context) (captive bool, detail string)

// NetworkStatus represents the shared run-wide connectivity state of a NetworkGate.
type NetworkStatus uint8

const (
	NetworkOnline NetworkStatus = iota
	NetworkReconnecting
	NetworkOffline
	NetworkCaptive
)

// GateOutcome describes the result of consulting a NetworkGate.
type GateOutcome uint8

const (
	GateRouteUp GateOutcome = iota
	GateRecovered
	GateStillOffline
	GateCaptivePortal
	GateCancelled
)

// NetworkState is a snapshot emitted on run-wide connectivity state changes.
type NetworkState struct {
	Status       NetworkStatus
	WaitingCount int
	Elapsed      time.Duration
	MaxWait      time.Duration
	Detail       string
	OutageCount  int
	RecoveredAt  time.Time
}

// NetworkGateConfig configures a shared single-flight NetworkGate.
type NetworkGateConfig struct {
	Probe            RouteProbeFunc
	CheckCaptive     CaptiveProbeFunc
	OnRecovered      func()
	PollInterval     time.Duration
	MaxWait          time.Duration
	ProbeFreshWindow time.Duration
	OfflineCooldown  time.Duration
	ReleaseJitterMax time.Duration
	Now              func() time.Time
	Sleep            func(context.Context, time.Duration) error
	RandFloat        func() float64
	OnStateChange    func(NetworkState)
}

const defaultCaptiveCheckTTL = 5 * time.Second

type boolFlight struct {
	done   chan struct{}
	val    bool
	detail string
	ok     bool
}

type probeCache struct {
	inFlight *boolFlight
	at       time.Time
	val      bool
	detail   string
}

type recoverySession struct {
	done      chan struct{}
	cancel    context.CancelFunc
	startedAt time.Time
	elapsed   time.Duration
	waiters   int
	outcome   GateOutcome
}

// NetworkGate coordinates run-wide offline detection, single-flight route recovery
// polling, captive-portal breaking, and staggered release across parallel DAG workers.
type NetworkGate struct {
	baseCtx context.Context
	cancel  context.CancelFunc
	cfg     NetworkGateConfig

	mu                 sync.Mutex
	routeCache         probeCache
	captiveCache       probeCache
	status             NetworkStatus
	detail             string
	session            *recoverySession
	totalWaited        time.Duration
	outageCount        int
	recoveredAt        time.Time
	offlineExhaustedAt time.Time
	outageFailed       bool // network work is blocked until a probe succeeds again
	hadOutage          bool // sticky for the run record
	closed             bool

	loopWg sync.WaitGroup
}

func defaultDur(v, def time.Duration) time.Duration {
	if v == 0 {
		return def
	}
	return max(v, 0)
}

// NewNetworkGate constructs a run-scoped NetworkGate rooted at baseCtx.
func NewNetworkGate(baseCtx context.Context, cfg NetworkGateConfig) *NetworkGate {
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	gateCtx, cancel := context.WithCancel(baseCtx)
	if cfg.Probe == nil {
		cfg.Probe = func(context.Context) (bool, string) { return true, "online" }
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 2 * time.Second
	}
	cfg.MaxWait = max(cfg.MaxWait, 0)
	cfg.ProbeFreshWindow = defaultDur(cfg.ProbeFreshWindow, 750*time.Millisecond)
	cfg.OfflineCooldown = defaultDur(cfg.OfflineCooldown, 15*time.Second)
	cfg.ReleaseJitterMax = defaultDur(cfg.ReleaseJitterMax, 1200*time.Millisecond)
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Sleep == nil {
		cfg.Sleep = sleepWithContext
	}
	if cfg.RandFloat == nil {
		cfg.RandFloat = rand.Float64
	}
	return &NetworkGate{baseCtx: gateCtx, cancel: cancel, cfg: cfg, status: NetworkOnline, detail: "online"}
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// WaitIfOffline checks whether a network error was caused by a dropped route or captive
// portal and, if offline with remaining budget, pauses on a shared recovery loop.
func (g *NetworkGate) WaitIfOffline(ctx context.Context) GateOutcome { return g.wait(ctx, true, nil) }

// WaitWhileOffline is a zero-probe fast path when online, joining an active recovery wait
// or failing fast on captive portal / offline cooldown without forking scutil.
func (g *NetworkGate) WaitWhileOffline(ctx context.Context) GateOutcome {
	return g.wait(ctx, false, nil)
}

func (g *NetworkGate) wait(ctx context.Context, probeOnMiss bool, onWait func()) GateOutcome {
	if g == nil {
		return GateRouteUp
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return GateCancelled
	}

	g.mu.Lock()
	out, sess, st, hit := g.checkFastLocked(!probeOnMiss)
	g.mu.Unlock()
	if hit {
		if sess != nil {
			return g.joinSession(ctx, sess, st, onWait)
		}
		return out
	}
	if !probeOnMiss {
		return GateRouteUp
	}

	online, detail, cancelled := g.runCoalescedProbe(ctx, &g.routeCache, g.cfg.ProbeFreshWindow, false, g.cfg.Probe)
	if cancelled {
		return GateCancelled
	}
	if !online {
		return g.enterRecovery(ctx, detail, onWait)
	}
	if g.cfg.CheckCaptive != nil {
		captive, _, cCancelled := g.runCoalescedProbe(ctx, &g.captiveCache, defaultCaptiveCheckTTL, true, g.cfg.CheckCaptive)
		if cCancelled {
			return GateCancelled
		}
		if captive {
			return GateCaptivePortal
		}
	}
	g.mu.Lock()
	if g.status == NetworkOffline {
		g.status, g.detail, g.offlineExhaustedAt = NetworkOnline, nonEmptyDetail(detail, "online"), time.Time{}
	}
	g.mu.Unlock()
	return GateRouteUp
}

func (g *NetworkGate) checkFastLocked(checkCooldown bool) (GateOutcome, *recoverySession, NetworkState, bool) {
	switch {
	case g.closed:
		return GateCancelled, nil, NetworkState{}, true
	case g.captiveCache.val:
		return GateCaptivePortal, nil, NetworkState{}, true
	case g.session != nil:
		g.session.waiters++
		return GateRouteUp, g.session, g.snapshotLocked(g.cfg.Now()), true
	case checkCooldown && g.inOfflineCooldownLocked(g.cfg.Now()):
		return GateStillOffline, nil, NetworkState{}, true
	default:
		return GateRouteUp, nil, NetworkState{}, false
	}
}

func (g *NetworkGate) enterRecovery(ctx context.Context, detail string, onWait func()) GateOutcome {
	g.mu.Lock()
	if out, sess, st, hit := g.checkFastLocked(false); hit {
		g.mu.Unlock()
		if sess != nil {
			return g.joinSession(ctx, sess, st, onWait)
		}
		return out
	}
	now := g.cfg.Now()
	remaining := g.cfg.MaxWait - g.totalWaited
	if remaining <= 0 || g.inOfflineCooldownLocked(now) {
		prevStatus := g.status
		g.markOutageLocked()
		g.status, g.detail = NetworkOffline, nonEmptyDetail(detail, "no active network route")
		if !g.inOfflineCooldownLocked(now) {
			g.offlineExhaustedAt = now
		}
		st := g.snapshotLocked(now)
		g.mu.Unlock()
		if prevStatus != NetworkOffline {
			g.notifyState(st)
		}
		return GateStillOffline
	}

	loopCtx, loopCancel := context.WithCancel(g.baseCtx)
	sess := &recoverySession{
		done: make(chan struct{}), cancel: loopCancel,
		startedAt: now, waiters: 1, outcome: GateStillOffline,
	}
	g.session = sess
	g.outageCount++
	g.status, g.detail = NetworkReconnecting, nonEmptyDetail(detail, "no active network route")
	st := g.snapshotLocked(now)
	g.loopWg.Add(1)
	go g.runRecoveryLoop(sess, loopCtx, remaining)
	g.mu.Unlock()

	return g.joinSession(ctx, sess, st, onWait)
}

func (g *NetworkGate) joinSession(ctx context.Context, sess *recoverySession, st NetworkState, onWait func()) GateOutcome {
	if onWait != nil {
		onWait()
	}
	g.notifyState(st)
	select {
	case <-sess.done:
		g.mu.Lock()
		sess.waiters = max(sess.waiters-1, 0)
		g.mu.Unlock()
		if sess.outcome == GateRecovered && !g.staggerSleep(ctx) {
			return GateCancelled
		}
		return sess.outcome

	case <-ctx.Done():
		var cancelLoop context.CancelFunc
		g.mu.Lock()
		sess.waiters = max(sess.waiters-1, 0)
		if sess.waiters == 0 && g.session == sess {
			g.cancelSessionLocked(sess, max(g.cfg.Now().Sub(sess.startedAt), sess.elapsed))
			cancelLoop = sess.cancel
		}
		g.mu.Unlock()
		if cancelLoop != nil {
			cancelLoop()
		}
		return GateCancelled
	}
}

func (g *NetworkGate) runRecoveryLoop(sess *recoverySession, loopCtx context.Context, budget time.Duration) {
	var simElapsed time.Duration
	defer func() {
		g.mu.Lock()
		if g.session == sess {
			g.cancelSessionLocked(sess, max(g.cfg.Now().Sub(sess.startedAt), simElapsed))
		}
		g.mu.Unlock()
		sess.cancel()
		g.loopWg.Done()
	}()

	for {
		if rem := budget - max(g.cfg.Now().Sub(sess.startedAt), simElapsed); rem > 0 {
			step := min(g.cfg.PollInterval, rem)
			if err := g.cfg.Sleep(loopCtx, step); err != nil {
				return
			}
			simElapsed += step
		}

		online, detail := g.cfg.Probe(loopCtx)
		if loopCtx.Err() != nil {
			return
		}
		now := g.cfg.Now()
		elapsed := max(now.Sub(sess.startedAt), simElapsed)

		g.mu.Lock()
		g.routeCache.at, g.routeCache.val, g.routeCache.detail = now, online, detail
		if g.session != sess {
			g.mu.Unlock()
			return
		}
		sess.elapsed = elapsed
		if !online {
			g.detail = nonEmptyDetail(detail, "no active network route")
			exhausted := elapsed >= budget
			if exhausted {
				g.totalWaited, g.offlineExhaustedAt = g.cfg.MaxWait, now
				g.markOutageLocked()
				g.status, g.session, sess.outcome = NetworkOffline, nil, GateStillOffline
			}
			st := g.snapshotLocked(now)
			g.mu.Unlock()
			g.notifyState(st)
			if exhausted {
				close(sess.done)
				return
			}
			continue
		}
		g.mu.Unlock()

		if g.cfg.CheckCaptive != nil {
			captive, cdet := g.cfg.CheckCaptive(loopCtx)
			if loopCtx.Err() != nil {
				return
			}
			cnow := g.cfg.Now()
			if captive {
				g.finishSession(sess, cnow, GateCaptivePortal, nil, func() {
					g.captiveCache.at = cnow
					g.setCaptiveLocked(cdet)
				})
				return
			}
			g.mu.Lock()
			g.captiveCache.at = cnow
			g.mu.Unlock()
		}

		rnow := g.cfg.Now()
		waited := min(max(rnow.Sub(sess.startedAt), simElapsed), budget)
		g.finishSession(sess, rnow, GateRecovered, g.cfg.OnRecovered, func() {
			g.totalWaited += max(waited, 0)
			g.offlineExhaustedAt, g.recoveredAt = time.Time{}, rnow
			g.status, g.detail = NetworkOnline, nonEmptyDetail(detail, "online")
		})
		return
	}
}

func (g *NetworkGate) finishSession(sess *recoverySession, now time.Time, outcome GateOutcome, beforeClose func(), mutate func()) {
	g.mu.Lock()
	if g.session != sess {
		g.mu.Unlock()
		return
	}
	mutate()
	g.session, sess.outcome = nil, outcome
	st := g.snapshotLocked(now)
	g.mu.Unlock()
	// Publish the transition before workers can emit their next step events.
	// Callbacks may query the gate, so never run them under g.mu.
	if beforeClose != nil {
		beforeClose()
	}
	g.notifyState(st)
	close(sess.done)
}

func (g *NetworkGate) setCaptiveLocked(det string) {
	msg := nonEmptyDetail(det, "captive portal detected")
	g.captiveCache.val, g.captiveCache.detail = true, msg
	g.markOutageLocked()
	g.status, g.detail = NetworkCaptive, msg
}

func (g *NetworkGate) markOutageLocked() { g.outageFailed, g.hadOutage = true, true }

func (g *NetworkGate) cancelSessionLocked(sess *recoverySession, waited time.Duration) {
	g.totalWaited += max(waited, 0)
	if g.status == NetworkReconnecting {
		g.status = NetworkOnline
	}
	g.session, sess.outcome = nil, GateCancelled
	close(sess.done)
}

func (g *NetworkGate) runCoalescedProbe(ctx context.Context, pc *probeCache, ttl time.Duration, stickyCaptive bool, run func(context.Context) (bool, string)) (bool, string, bool) {
	for {
		g.mu.Lock()
		now := g.cfg.Now()
		if (stickyCaptive && pc.val) || (!pc.at.IsZero() && ttl > 0 && now.Sub(pc.at) < ttl) {
			v, det := pc.val, pc.detail
			g.mu.Unlock()
			return v, det, false
		}
		if fl := pc.inFlight; fl != nil {
			g.mu.Unlock()
			select {
			case <-fl.done:
				if fl.ok {
					return fl.val, fl.detail, false
				}
				if ctx.Err() != nil {
					return false, "cancelled", true
				}
				continue
			case <-ctx.Done():
				return false, "cancelled", true
			}
		}
		fl := &boolFlight{done: make(chan struct{})}
		pc.inFlight = fl
		g.mu.Unlock()

		v, det := run(ctx)
		cancelled := ctx.Err() != nil
		var emitState *NetworkState
		g.mu.Lock()
		if pc.inFlight == fl {
			pc.inFlight = nil
		}
		if !cancelled {
			fl.val, fl.detail, fl.ok = v, det, true
			cnow := g.cfg.Now()
			pc.at = cnow
			if !stickyCaptive {
				pc.val, pc.detail = v, det
			} else if v && !pc.val {
				g.setCaptiveLocked(det)
				st := g.snapshotLocked(cnow)
				emitState = &st
			}
		}
		g.mu.Unlock()
		close(fl.done)
		if cancelled {
			return false, "cancelled", true
		}
		if emitState != nil {
			g.notifyState(*emitState)
		}
		return v, det, false
	}
}

func (g *NetworkGate) staggerSleep(ctx context.Context) bool {
	if g.cfg.ReleaseJitterMax > 0 {
		if d := time.Duration(float64(g.cfg.ReleaseJitterMax) * min(max(g.cfg.RandFloat(), 0), 1)); d > 0 {
			return g.cfg.Sleep(ctx, d) == nil
		}
	}
	return ctx.Err() == nil
}

func (g *NetworkGate) inOfflineCooldownLocked(now time.Time) bool {
	return !g.offlineExhaustedAt.IsZero() && g.cfg.OfflineCooldown > 0 && now.Sub(g.offlineExhaustedAt) < g.cfg.OfflineCooldown
}

func (g *NetworkGate) snapshotLocked(now time.Time) NetworkState {
	waiters := 0
	var elapsed time.Duration
	if g.session != nil {
		waiters = g.session.waiters
		elapsed = g.totalWaited + max(now.Sub(g.session.startedAt), g.session.elapsed, 0)
	} else if g.status == NetworkOffline {
		elapsed = g.totalWaited
	}
	return NetworkState{
		Status: g.status, WaitingCount: waiters, Elapsed: elapsed,
		MaxWait: g.cfg.MaxWait, Detail: g.detail,
		OutageCount: g.outageCount, RecoveredAt: g.recoveredAt,
	}
}

func (g *NetworkGate) notifyState(st NetworkState) {
	if g.cfg.OnStateChange != nil {
		g.cfg.OnStateChange(st)
	}
}

// HasOutageFailure reports whether network work is still blocked by an outage or
// captive portal. After an exhausted wait it probes once more, so a link that came
// back unblocks the steps that are still to run.
func (g *NetworkGate) HasOutageFailure() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	captive, failed := g.captiveCache.val, g.outageFailed
	g.mu.Unlock()
	if captive {
		return true
	}
	return failed && !g.tryRestore()
}

// HadOutage reports whether this run lost the network at any point, even if it
// has come back since.
func (g *NetworkGate) HadOutage() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.captiveCache.val || g.hadOutage
}

func (g *NetworkGate) tryRestore() bool {
	online, detail, cancelled := g.runCoalescedProbe(g.baseCtx, &g.routeCache, g.cfg.ProbeFreshWindow, false, g.cfg.Probe)
	if cancelled || !online {
		return false
	}
	if g.cfg.CheckCaptive != nil {
		captive, _, cancelled := g.runCoalescedProbe(g.baseCtx, &g.captiveCache, defaultCaptiveCheckTTL, true, g.cfg.CheckCaptive)
		if cancelled || captive {
			return false
		}
	}
	g.mu.Lock()
	now := g.cfg.Now()
	restored := g.outageFailed
	if restored {
		g.outageFailed, g.offlineExhaustedAt, g.recoveredAt = false, time.Time{}, now
		g.status, g.detail = NetworkOnline, nonEmptyDetail(detail, "online")
	}
	st := g.snapshotLocked(now)
	g.mu.Unlock()
	if restored {
		if g.cfg.OnRecovered != nil {
			g.cfg.OnRecovered()
		}
		g.notifyState(st)
	}
	return true
}

// CaptivePortal reports whether a captive portal tripped the gate during this run.
func (g *NetworkGate) CaptivePortal() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.captiveCache.val
}

// State returns a thread-safe snapshot of the current NetworkState.
func (g *NetworkGate) State() NetworkState {
	if g == nil {
		return NetworkState{Status: NetworkOnline}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapshotLocked(g.cfg.Now())
}

// Close stops any active recovery loop and waits for its goroutine to exit.
func (g *NetworkGate) Close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.closed = true
	sess := g.session
	if sess != nil {
		g.session, sess.outcome = nil, GateCancelled
		close(sess.done)
	}
	g.mu.Unlock()
	if sess != nil {
		sess.cancel()
	}
	g.cancel()
	g.loopWg.Wait()
}

func nonEmptyDetail(detail, fallback string) string {
	if s := strings.TrimSpace(detail); s != "" {
		return s
	}
	return fallback
}
