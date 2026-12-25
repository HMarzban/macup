package providers

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// fetchRetryBackoff is the base backoff before Pass-2 download retries when the
// route is up. Kept package-scoped so unit tests can scale latency cleanly.
var fetchRetryBackoff = 1500 * time.Millisecond

type retryFetchItem struct {
	pkg  brewPkg
	kind state.TransientKind
	res  runner.Result
}

type brewFetchPoolOpts struct {
	runner       runner.Runner
	brewBin      string
	workDir      string
	pkgs         []brewPkg
	workers      int
	timeout      time.Duration
	autoRetry    bool
	skipPureTO   bool
	backoff      time.Duration
	sleepFn      func(context.Context, time.Duration) error
	jitterFn     func() float64
	gate         *engine.NetworkGate
	waitDrop     func(context.Context) engine.GateOutcome
	onGateWait   func()
	onGateFailed func()
	probeFinal   bool

	// onPop and onDone run serialized under the pool mutex.
	onLine  func(p brewPkg, line string)
	onPop   func(pass int, p brewPkg, passTotal int)
	onDone  func(pass int, p brewPkg, res runner.Result, elapsed time.Duration, queued bool, kind state.TransientKind)
	onAbort func(queued []retryFetchItem, unstarted []brewPkg)
}

func isGateOffline(o engine.GateOutcome) bool {
	return o == engine.GateStillOffline || o == engine.GateCaptivePortal
}

func resolveSudoCasks(ctx context.Context, r runner.Runner, brewBin string, casks []brewPkg, cat *Brew7Catalog) map[string]bool {
	sudoCasks := make(map[string]bool, len(casks))
	var unknown []string
	for _, c := range casks {
		if meta, ok := caskMeta(cat, c.Name); ok {
			if meta.NeedsSudo {
				sudoCasks[c.Name] = true
			}
			continue
		}
		unknown = append(unknown, c.Name)
	}
	if len(unknown) > 0 {
		for k, v := range DetectSudoCasks(ctx, r, brewBin, unknown) {
			if v {
				sudoCasks[k] = true
			}
		}
	}
	return sudoCasks
}

func buildBrewFetchSpec(brewBin, workDir string, p brewPkg, timeoutD time.Duration, onLine func(brewPkg, string)) runner.CmdSpec {
	flag := "--formula"
	if p.Kind == "cask" {
		flag = "--cask"
	}
	spec := runner.CmdSpec{
		Name:         brewBin,
		Args:         []string{"fetch", "--retry", flag, "--", p.Name},
		Env:          []string{"SUDO_ASKPASS=/usr/bin/false"},
		Dir:          workDir,
		Timeout:      timeoutD,
		DisableStall: true,
	}
	if onLine != nil {
		spec.OnLine = func(line string) { onLine(p, line) }
	}
	return spec
}

func sleepWithJitter(ctx context.Context, base time.Duration, sleepFn func(context.Context, time.Duration) error, jitterFn func() float64) error {
	if base <= 0 {
		return ctx.Err()
	}
	f := rand.Float64()
	if jitterFn != nil {
		f = min(max(jitterFn(), 0), 1)
	}
	wait := time.Duration(float64(base) * (0.75 + 0.50*f))
	if sleepFn != nil {
		return sleepFn(ctx, wait)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// runBrewFetchPool executes a two-pass resilient sliding-window Homebrew fetch pool
// with mid-pass NetworkGate coordination and a bounded Pass-2 retry pass (<=2 workers).
// Returns true if the run aborted due to an offline route or captive portal.
func runBrewFetchPool(ctx context.Context, opts brewFetchPoolOpts) bool {
	if len(opts.pkgs) == 0 || ctx.Err() != nil {
		return opts.gate != nil && opts.gate.HasOutageFailure()
	}
	workers := max(min(opts.workers, len(opts.pkgs)), 1)

	var (
		mu             sync.Mutex
		retryQueue     []retryFetchItem
		abortedOffline atomic.Bool
	)

	checkGateBeforePop := func() bool {
		if opts.gate == nil {
			return ctx.Err() == nil
		}
		if opts.onGateWait != nil && opts.gate.State().Status == engine.NetworkReconnecting {
			opts.onGateWait()
		}
		switch out := opts.gate.WaitWhileOffline(ctx); {
		case isGateOffline(out):
			if opts.onGateFailed != nil {
				opts.onGateFailed()
			}
			abortedOffline.Store(true)
			return false
		case out == engine.GateCancelled:
			return false
		}
		return !abortedOffline.Load()
	}

	waitOnDrop := func() engine.GateOutcome {
		if opts.waitDrop != nil {
			return opts.waitDrop(ctx)
		}
		return opts.gate.WaitIfOffline(ctx)
	}

	handleMidDrop := func() bool {
		switch out := waitOnDrop(); {
		case isGateOffline(out):
			abortedOffline.Store(true)
			return false
		case out == engine.GateCancelled:
			return false
		}
		return true
	}

	runPass := func(pass, nWorkers, total int, pkgAt func(int) brewPkg) int {
		idx := 0
		var wg sync.WaitGroup
		for range nWorkers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					if ctx.Err() != nil || abortedOffline.Load() || !checkGateBeforePop() {
						return
					}
					mu.Lock()
					if idx >= total {
						mu.Unlock()
						return
					}
					p := pkgAt(idx)
					idx++
					if opts.onPop != nil {
						opts.onPop(pass, p, total)
					}
					mu.Unlock()

					started := time.Now()
					res := opts.runner.Run(ctx, buildBrewFetchSpec(opts.brewBin, opts.workDir, p, opts.timeout, opts.onLine))
					elapsed := time.Since(started)

					needDropCheck := false
					mu.Lock()
					var (
						queued bool
						kind   state.TransientKind
					)
					if (res.ExitCode != 0 || res.TimedOut || res.Stalled) && ctx.Err() == nil {
						if pass == 1 {
							kind = state.ClassifyTransientError(res.Output, res.TimedOut)
							pureTO := res.TimedOut && state.ClassifyTransientError(res.Output, false) == state.TransientNone
							queued = opts.autoRetry && kind != state.TransientNone && !(opts.skipPureTO && pureTO)
							if queued {
								retryQueue = append(retryQueue, retryFetchItem{pkg: p, kind: kind, res: res})
							}
							needDropCheck = opts.gate != nil && kind == state.TransientNetwork && !(opts.skipPureTO && pureTO)
						} else if state.IsNetworkError(res.Output, res.TimedOut) {
							kind = state.TransientNetwork
							needDropCheck = opts.gate != nil && (idx < total || opts.probeFinal)
						}
					}
					if opts.onDone != nil {
						opts.onDone(pass, p, res, elapsed, queued, kind)
					}
					mu.Unlock()

					if needDropCheck && !handleMidDrop() {
						return
					}
				}
			}()
		}
		wg.Wait()
		return idx
	}

	// Pass 1: sliding-window downloads with mid-pass NetworkGate checks on network drops.
	nextIdx := runPass(1, workers, len(opts.pkgs), func(i int) brewPkg { return opts.pkgs[i] })

	if ctx.Err() != nil {
		return abortedOffline.Load() || (opts.gate != nil && opts.gate.HasOutageFailure())
	}
	if abortedOffline.Load() {
		if opts.onAbort != nil {
			opts.onAbort(retryQueue, opts.pkgs[nextIdx:])
		}
		return true
	}
	if len(retryQueue) == 0 {
		return opts.gate != nil && opts.gate.HasOutageFailure()
	}

	// Pass 2: bounded single retry pass (<=2 workers) for transient download failures.
	gateOutcome := engine.GateRouteUp
	if opts.gate != nil && slices.ContainsFunc(retryQueue, func(it retryFetchItem) bool { return it.kind == state.TransientNetwork }) {
		gateOutcome = waitOnDrop()
		if isGateOffline(gateOutcome) {
			abortedOffline.Store(true)
			if opts.onAbort != nil {
				opts.onAbort(retryQueue, nil)
			}
			return true
		}
		if gateOutcome == engine.GateCancelled {
			return false
		}
	}
	if gateOutcome != engine.GateRecovered {
		if err := sleepWithJitter(ctx, opts.backoff, opts.sleepFn, opts.jitterFn); err != nil {
			return opts.gate != nil && opts.gate.HasOutageFailure()
		}
	}

	retryWorkers := max(min(workers, len(retryQueue), 2), 1)
	retryNext := runPass(2, retryWorkers, len(retryQueue), func(i int) brewPkg { return retryQueue[i].pkg })

	if abortedOffline.Load() && ctx.Err() == nil && retryNext < len(retryQueue) && opts.onAbort != nil {
		opts.onAbort(retryQueue[retryNext:], nil)
	}
	return abortedOffline.Load() || (opts.gate != nil && opts.gate.HasOutageFailure())
}

// fetchPool downloads all Homebrew formulae/casks with a two-pass resilient sliding-window
// worker pool, mid-pass NetworkGate coordination, and a bounded single retry pass.
func fetchPool(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, pkgs []brewPkg) (timedOut, failed []string) {
	if len(pkgs) == 0 {
		return nil, nil
	}
	workers, fetchTimeoutSec, stallSec, autoRetry := 4, 300, 0, true
	if sc.Config != nil {
		workers = sc.Config.FetchJobs
		fetchTimeoutSec = sc.Config.FetchTimeoutSec
		stallSec = sc.Config.StallSec
		autoRetry = sc.Config.AutoRetryTransient
	}
	if sc.SafeMode {
		workers = min(workers, 3)
	}

	var (
		active     = make(map[string]struct{})
		done       int
		retryDone  int
		retryTotal int
	)

	updateProg := func(pass int) {
		names := slices.Sorted(maps.Keys(active))
		if pass == 1 {
			sc.SetProgress(engine.Progress{
				Current: done,
				Total:   len(pkgs),
				Label:   "Downloading",
				Active:  names,
			})
			if len(names) > 0 {
				sc.SetActivity(fmt.Sprintf("Downloading %d/%d (%d active)", done, len(pkgs), len(names)))
			}
			return
		}
		sc.SetProgress(engine.Progress{
			Current:  retryDone,
			Total:    retryTotal,
			Retrying: retryTotal,
			Label:    "Retrying downloads",
			Active:   names,
		})
		if len(names) > 0 || retryDone < retryTotal {
			sc.SetActivity(fmt.Sprintf("Downloading %d/%d (retrying %d dropped)", done, len(pkgs), retryTotal))
		}
	}

	recordFailure := func(p brewPkg, res runner.Result, markNet bool) {
		switch {
		case res.Stalled:
			timedOut = append(timedOut, p.Name)
			sc.Logf("==> STALLED downloading %s after %ds", p.Name, stallSec)
		case res.TimedOut:
			timedOut = append(timedOut, p.Name)
			sc.Logf("==> TIMEOUT downloading %s after %ds", p.Name, fetchTimeoutSec)
		default:
			failed = append(failed, p.Name)
			tri := automate.ClassifyBrewError(p.Name, p.Kind, res.Output, res.ExitCode)
			sc.Logf("==> download failed for %s (exit %d): %s", p.Name, res.ExitCode, tri.Summary)
		}
		if markNet {
			sc.MarkNetworkError()
		}
	}

	runBrewFetchPool(ctx, brewFetchPoolOpts{
		runner:       sc.Runner,
		brewBin:      brew.Bin,
		workDir:      sc.NeutralWorkDir(),
		pkgs:         pkgs,
		workers:      workers,
		timeout:      time.Duration(fetchTimeoutSec) * time.Second,
		autoRetry:    autoRetry,
		skipPureTO:   sc.SafeMode,
		backoff:      fetchRetryBackoff,
		sleepFn:      sc.RetrySleep,
		jitterFn:     sc.RetryJitter,
		gate:         sc.NetworkGate,
		waitDrop:     sc.WaitForNetwork,
		onGateWait:   func() { sc.SetActivity("offline — waiting for network…") },
		onGateFailed: sc.MarkNetworkError,
		onLine: func(p brewPkg, line string) {
			sc.Log("[" + p.Name + "] " + line)
		},
		onPop: func(pass int, p brewPkg, passTotal int) {
			active[p.Name] = struct{}{}
			if pass == 1 {
				updateProg(1)
				sc.Logf("==> downloading %s (%s)", p.Name, p.Kind)
				return
			}
			retryTotal = passTotal
			updateProg(2)
			sc.Logf("==> retrying download %s (%s)", p.Name, p.Kind)
		},
		onDone: func(pass int, p brewPkg, res runner.Result, elapsed time.Duration, queued bool, kind state.TransientKind) {
			delete(active, p.Name)
			failedRes := res.ExitCode != 0 || res.TimedOut || res.Stalled
			if pass == 2 {
				retryDone++
			}
			switch {
			case failedRes && ctx.Err() == nil && queued:
				sc.Logf("==> transient download error for %s; queued for retry pass", p.Name)
			case failedRes && ctx.Err() == nil:
				done++
				recordFailure(p, res, kind == state.TransientNetwork)
			default:
				done++
				if ctx.Err() == nil {
					if elapsed >= 30*time.Second {
						suffix := ""
						if pass == 2 {
							suffix = " on retry"
						}
						sc.Logf("==> slow download: %s completed%s in %ds", p.Name, suffix, int(elapsed.Seconds()))
					} else if pass == 2 {
						sc.Logf("==> retry succeeded for %s", p.Name)
					}
				}
			}
			updateProg(pass)
		},
		onAbort: func(items []retryFetchItem, unstarted []brewPkg) {
			for _, item := range items {
				recordFailure(item.pkg, item.res, true)
			}
			for _, p := range unstarted {
				failed = append(failed, p.Name)
			}
			if len(unstarted) > 0 {
				sc.Logf("==> network offline; aborted %d remaining download(s)", len(unstarted))
				sc.MarkNetworkError()
			}
		},
	})

	slices.Sort(timedOut)
	slices.Sort(failed)
	return timedOut, failed
}

func runSudoCask(ctx context.Context, sc *engine.StepContext, brewBin, name string, args []string) runner.Result {
	if sc.Sudo != nil && (sc.Sudo.IsTTY() || sc.Sudo.InTUIMode()) {
		sc.Sudo.RefreshIfNeeded(ctx, os.Stdout)
	}
	if sc.Sudo != nil && sc.Sudo.ValidCtx(ctx) {
		var env []string
		if sc.Config == nil || !sc.Config.BrewSudoReset {
			env = append(env, "HOMEBREW_SUDO_CHECKED=1")
		}
		res := sc.RunCmd(ctx, runner.CmdSpec{
			Name: brewBin,
			Args: args,
			Env:  env,
		})
		if !sc.Sudo.ValidCtx(ctx) {
			sc.Sudo.RecordMaybeReasked(name)
		}
		return res
	}
	fixCmd := "brew " + strings.Join(args, " ")
	if len(args) == 0 {
		fixCmd = "brew install --cask " + name
	}
	if sc.Sudo != nil && sc.Sudo.InTUIMode() {
		sc.Warn(fmt.Sprintf("%s needs sudo (authentication cancelled or unavailable in TUI)", name))
		sc.AddFix(fixCmd)
		return runner.Result{ExitCode: 1, Output: "sudo authentication cancelled or unavailable in TUI"}
	}
	if sc.Sudo == nil || !sc.Sudo.IsTTY() {
		sc.Warn(fmt.Sprintf("%s needs sudo (no terminal available)", name))
		sc.AddFix(fixCmd)
		return runner.Result{ExitCode: 1, Output: "no terminal for sudo"}
	}
	var res runner.Result
	sc.Sudo.WithTTY(func() {
		tty, _ := os.Open("/dev/tty")
		if tty != nil {
			defer tty.Close()
		}
		res = sc.RunCmd(ctx, runner.CmdSpec{
			Name:      brewBin,
			Args:      args,
			Stdin:     tty,
			AttachTTY: true,
			RemoveEnv: []string{"SUDO_ASKPASS"},
		})
	})
	return res
}
