package providers

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const testCurlResetErr = "curl: (56) Recv failure: Connection reset by peer"

func fetchPkgName(args []string) string {
	for i := len(args) - 1; i >= 0; i-- {
		if args[i] == "--" {
			break
		}
		if !strings.HasPrefix(args[i], "-") {
			return args[i]
		}
	}
	return ""
}

type brewFetchSpy struct {
	mu         sync.Mutex
	calls      map[string]int
	total      int
	allNoStall bool
	runner     *ecoMockRunner
}

func newBrewFetchSpy(handle func(pkg string, attempt int) runner.Result) *brewFetchSpy {
	s := &brewFetchSpy{calls: make(map[string]int), allNoStall: true}
	s.runner = &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) == 0 || spec.Args[0] != "fetch" {
			return runner.Result{ExitCode: 0}
		}
		pkg := fetchPkgName(spec.Args)
		s.mu.Lock()
		s.total++
		if !spec.DisableStall {
			s.allNoStall = false
		}
		s.calls[pkg]++
		attempt := s.calls[pkg]
		s.mu.Unlock()
		return handle(pkg, attempt)
	}}
	return s
}

func testFetchCfg(t *testing.T, jobs int) *config.Config {
	t.Helper()
	cfg := testIsolatedConfig(t)
	cfg.FetchJobs = jobs
	cfg.FetchTimeoutSec = 300
	cfg.AutoRetryTransient = true
	return cfg
}

func newTestGate(t *testing.T, cfg engine.NetworkGateConfig) *engine.NetworkGate {
	t.Helper()
	if cfg.ReleaseJitterMax == 0 {
		cfg.ReleaseJitterMax = -1
	}
	gate := engine.NewNetworkGate(context.Background(), cfg)
	t.Cleanup(gate.Close)
	return gate
}

func formulaPkgs(names ...string) []brewPkg {
	out := make([]brewPkg, len(names))
	for i, n := range names {
		out[i] = brewPkg{Kind: "formula", Name: n}
	}
	return out
}

func assertNoRetryingProgress(t *testing.T, events []engine.Event) {
	t.Helper()
	for _, ev := range events {
		if ev.Kind == engine.EventStepProgress && ev.Progress != nil && ev.Progress.Retrying > 0 {
			t.Fatalf("unexpected Retrying progress emitted: %+v", ev.Progress)
		}
	}
}

func assertNetworkProblem(t *testing.T, rec *state.RunRecord) {
	t.Helper()
	if len(rec.Steps) != 1 || len(rec.Steps[0].Problems) == 0 || rec.Steps[0].Problems[0].Category != "network" {
		t.Fatalf("expected network-categorized problem, got %+v", rec.Steps)
	}
}

func runFetchPoolHarness(
	t *testing.T,
	cfg *config.Config,
	safeMode bool,
	gate *engine.NetworkGate,
	r runner.Runner,
	pkgs []brewPkg,
) (timedOut, failed []string, events []engine.Event, rec *state.RunRecord) {
	t.Helper()
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")}
	evCh := make(chan engine.Event, 256)
	var collected []engine.Event
	var evWg sync.WaitGroup
	evWg.Add(1)
	go func() {
		defer evWg.Done()
		for ev := range evCh {
			collected = append(collected, ev)
		}
	}()

	step := &engine.Step{
		ID:        "brew-upgrade",
		Name:      "Homebrew upgrade",
		ShortName: "Homebrew upgrade",
		Lane:      state.LaneBrew,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			sc.RetrySleep = func(context.Context, time.Duration) error { return nil }
			sc.RetryJitter = func() float64 { return 0.5 }
			timedOut, failed = fetchPool(ctx, sc, brew, pkgs)
			if len(failed) > 0 {
				sc.Warn("Download failed for " + strings.Join(failed, ", "))
			}
		},
	}

	rec = engine.Execute(context.Background(), engine.Options{
		Steps:       []*engine.Step{step},
		SafeMode:    safeMode,
		Config:      cfg,
		Runner:      r,
		NetworkGate: gate,
		Events:      evCh,
	})
	close(evCh)
	evWg.Wait()
	return timedOut, failed, collected, rec
}

func TestBrewFetchRetryPass1TransientSucceedsOnPass2(t *testing.T) {
	spy := newBrewFetchSpy(func(pkg string, attempt int) runner.Result {
		if attempt == 1 && pkg == "ripgrep" {
			return runner.Result{ExitCode: 1, Output: testCurlResetErr}
		}
		if attempt == 1 && pkg == "bat" {
			return runner.Result{ExitCode: 1, Output: "curl: (28) Operation timed out after 30001 milliseconds"}
		}
		return runner.Result{ExitCode: 0}
	})
	gate := newTestGate(t, engine.NetworkGateConfig{
		Probe:   func(context.Context) (bool, string) { return true, "online" },
		MaxWait: 5 * time.Second,
	})
	pkgs := []brewPkg{
		{Kind: "formula", Name: "jq"},
		{Kind: "formula", Name: "ripgrep"},
		{Kind: "cask", Name: "bat"},
	}

	timedOut, failed, events, _ := runFetchPoolHarness(t, testFetchCfg(t, 3), false, gate, spy.runner, pkgs)
	if len(timedOut) != 0 || len(failed) != 0 {
		t.Fatalf("expected clean Pass-2 recovery, got timedOut=%v failed=%v", timedOut, failed)
	}
	if !spy.allNoStall || spy.total != 5 {
		t.Fatalf("expected DisableStall=true on all 5 fetch calls; allNoStall=%v total=%d", spy.allNoStall, spy.total)
	}
	if spy.calls["jq"] != 1 || spy.calls["ripgrep"] != 2 || spy.calls["bat"] != 2 {
		t.Fatalf("unexpected call counts: %+v", spy.calls)
	}

	var sawRetryingProgress, sawRetryingActivity bool
	for _, ev := range events {
		if ev.Kind == engine.EventStepProgress && ev.Progress != nil && ev.Progress.Retrying == 2 && ev.Progress.Label == "Retrying downloads" {
			sawRetryingProgress = true
		}
		if ev.Kind == engine.EventStepActivity && strings.Contains(ev.Activity, "retrying 2 dropped") {
			sawRetryingActivity = true
		}
	}
	if !sawRetryingProgress {
		t.Fatalf("expected Progress.Retrying==2 with label %q to be emitted", "Retrying downloads")
	}
	if !sawRetryingActivity {
		t.Fatalf("expected retry activity containing %q to be emitted", "retrying 2 dropped")
	}
}

func TestBrewFetchPermanentErrorsNeverRequeued(t *testing.T) {
	errOutputs := map[string]string{
		"cdn-blocked": "curl: (22) The requested URL returned error: 403 Forbidden",
		"proxy-auth":  "curl: (22) The requested URL returned error: 407 Proxy Authentication Required",
		"bad-sha":     "Error: SHA256 mismatch\nExpected: aaa\nActual: bbb",
	}
	spy := newBrewFetchSpy(func(pkg string, _ int) runner.Result {
		if out, ok := errOutputs[pkg]; ok {
			return runner.Result{ExitCode: 1, Output: out}
		}
		return runner.Result{ExitCode: 0}
	})
	pkgs := []brewPkg{
		{Kind: "cask", Name: "cdn-blocked"},
		{Kind: "formula", Name: "proxy-auth"},
		{Kind: "cask", Name: "bad-sha"},
	}

	timedOut, failed, events, _ := runFetchPoolHarness(t, testFetchCfg(t, 3), false, nil, spy.runner, pkgs)
	if len(timedOut) != 0 {
		t.Fatalf("expected no timedOut, got %v", timedOut)
	}
	wantFailed := []string{"bad-sha", "cdn-blocked", "proxy-auth"}
	if !slices.Equal(failed, wantFailed) {
		t.Fatalf("failed = %v, want %v", failed, wantFailed)
	}
	for _, p := range pkgs {
		if spy.calls[p.Name] != 1 {
			t.Errorf("permanent error pkg %q called %d times, want strictly 1", p.Name, spy.calls[p.Name])
		}
	}
	if !spy.allNoStall {
		t.Errorf("expected DisableStall=true on every brew fetch call")
	}
	assertNoRetryingProgress(t, events)
}

func TestBrewFetchMidPass1OfflinePausesAndAbortsCleanly(t *testing.T) {
	t.Run("GateStillOfflineAbortsWithoutDrainingQueue", func(t *testing.T) {
		var online atomic.Bool
		online.Store(true)
		spy := newBrewFetchSpy(func(string, int) runner.Result {
			online.Store(false)
			return runner.Result{ExitCode: 1, Output: testCurlResetErr}
		})
		gate := newTestGate(t, engine.NetworkGateConfig{
			Probe: func(context.Context) (bool, string) {
				if online.Load() {
					return true, "online"
				}
				return false, "no active network route"
			},
			MaxWait: 0,
		})

		_, failed, _, rec := runFetchPoolHarness(t, testFetchCfg(t, 1), false, gate, spy.runner, formulaPkgs("pkg-a", "pkg-b", "pkg-c", "pkg-d"))
		if spy.total != 1 {
			t.Fatalf("expected pool to abort after 1 fetch on GateStillOffline, got %d fetch calls", spy.total)
		}
		if len(failed) != 4 {
			t.Fatalf("expected all 4 unfetched packages reported in failed, got %v", failed)
		}
		if !gate.HasOutageFailure() {
			t.Fatalf("expected gate.HasOutageFailure() == true")
		}
		assertNetworkProblem(t, rec)
	})

	t.Run("MidPass1RecoveryPausesConcurrentWorkerThenResumes", func(t *testing.T) {
		var online, bDone, startedWhileOffline atomic.Bool
		online.Store(true)
		offlineEntered := make(chan struct{})
		releaseOnline := make(chan struct{})
		var enteredOnce sync.Once

		spy := newBrewFetchSpy(func(pkg string, attempt int) runner.Result {
			switch pkg {
			case "pkg-a":
				if attempt == 1 {
					online.Store(false)
					return runner.Result{ExitCode: 1, Output: testCurlResetErr}
				}
				return runner.Result{ExitCode: 0}
			case "pkg-b":
				// Hold until worker 1 enters offline recovery so worker 2 must pause before pkg-c.
				<-offlineEntered
				bDone.Store(true)
				return runner.Result{ExitCode: 0}
			default:
				if !online.Load() {
					startedWhileOffline.Store(true)
				}
				return runner.Result{ExitCode: 0}
			}
		})
		gate := newTestGate(t, engine.NetworkGateConfig{
			Probe: func(context.Context) (bool, string) {
				if online.Load() {
					return true, "online"
				}
				enteredOnce.Do(func() { close(offlineEntered) })
				return false, "no active network route"
			},
			PollInterval:     10 * time.Millisecond,
			MaxWait:          5 * time.Second,
			ProbeFreshWindow: -1,
			Sleep: func(ctx context.Context, _ time.Duration) error {
				select {
				case <-releaseOnline:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		})

		go func() {
			<-offlineEntered
			for !bDone.Load() {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(15 * time.Millisecond)
			online.Store(true)
			close(releaseOnline)
		}()

		timedOut, failed, _, _ := runFetchPoolHarness(t, testFetchCfg(t, 2), false, gate, spy.runner, formulaPkgs("pkg-a", "pkg-b", "pkg-c", "pkg-d"))
		if startedWhileOffline.Load() {
			t.Fatalf("remaining queue items started while NetworkGate was offline")
		}
		if len(timedOut) != 0 || len(failed) != 0 {
			t.Fatalf("expected all downloads to recover after reconnect, got timedOut=%v failed=%v", timedOut, failed)
		}
		if spy.calls["pkg-a"] != 2 || spy.calls["pkg-b"] != 1 || spy.calls["pkg-c"] != 1 || spy.calls["pkg-d"] != 1 {
			t.Fatalf("unexpected call counts after recovery: %+v", spy.calls)
		}
	})
}

func TestBrewFetchSafeModeTimeoutWithoutNetworkErrorNotRequeued(t *testing.T) {
	spy := newBrewFetchSpy(func(string, int) runner.Result {
		return runner.Result{
			ExitCode: 124,
			TimedOut: true,
			Output:   "==> Downloading https://example.com/huge-installer.dmg",
		}
	})

	timedOut, failed, events, _ := runFetchPoolHarness(t, testFetchCfg(t, 2), true, nil, spy.runner, []brewPkg{{Kind: "cask", Name: "huge-app"}})
	if spy.total != 1 {
		t.Fatalf("SafeMode pure FetchTimeoutSec timeout must NOT re-queue; got %d calls, want 1", spy.total)
	}
	if !slices.Equal(timedOut, []string{"huge-app"}) || len(failed) != 0 {
		t.Fatalf("expected timedOut=[huge-app] failed=[], got timedOut=%v failed=%v", timedOut, failed)
	}
	if !spy.allNoStall {
		t.Fatalf("expected DisableStall=true on brew fetch")
	}
	assertNoRetryingProgress(t, events)
}

func TestBrewFetchPass2BoundedToSingleRetry(t *testing.T) {
	spy := newBrewFetchSpy(func(string, int) runner.Result {
		return runner.Result{ExitCode: 1, Output: testCurlResetErr}
	})

	_, failed, _, rec := runFetchPoolHarness(t, testFetchCfg(t, 2), false, nil, spy.runner, formulaPkgs("flaky-pkg"))
	if spy.total != 2 {
		t.Fatalf("expected strictly 2 calls (Pass 1 + Pass 2), got %d", spy.total)
	}
	if !slices.Equal(failed, []string{"flaky-pkg"}) {
		t.Fatalf("expected failed=[flaky-pkg], got %v", failed)
	}
	assertNetworkProblem(t, rec)
}

func TestClassifyBrewErrorNetTagAndPriority(t *testing.T) {
	cases := []struct {
		name, pkg, kind, output, wantTag, wantFix string
	}{
		{"generic curl 56 network drop", "jq", "formula", testCurlResetErr, "net", "brew upgrade --formula jq"},
		{"cask dns failure", "raycast", "cask", "curl: (6) Could not resolve host: releases.raycast.com", "net", "brew upgrade --cask raycast"},
		{"sha256 beats net", "docker", "cask", "Error: SHA256 mismatch\ncurl: (56) Recv failure", "sha256!", "brew update && brew upgrade --cask docker"},
		{"github-403 beats net", "gh", "formula", "API rate limit exceeded — HTTP 403 bad credentials for api.github.com", "github-403", "unset HOMEBREW_GITHUB_API_TOKEN && gh auth refresh"},
		{"http 403 beats net", "figma", "cask", "curl: (22) The requested URL returned error: 403 Forbidden (cf-ray: abc)", "http 403", "brew upgrade --cask figma"},
		{"ghcr-timeout beats net", "node", "formula", "curl: (28) Operation timed out connecting to ghcr.io", "ghcr-timeout", "brew fetch --retry node"},
		{"407 proxy auth is never tagged net", "jq", "formula", "curl: (22) The requested URL returned error: 407 Proxy Authentication Required", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tri := ClassifyBrewError(tc.pkg, tc.kind, tc.output, 1)
			if tri.Tag != tc.wantTag {
				t.Fatalf("ClassifyBrewError Tag = %q, want %q (summary=%q)", tri.Tag, tc.wantTag, tri.Summary)
			}
			if tc.wantFix != "" && tri.FixHint != tc.wantFix {
				t.Fatalf("ClassifyBrewError FixHint = %q, want %q", tri.FixHint, tc.wantFix)
			}
			if tc.wantTag == "net" && !strings.Contains(tri.Summary, "network interrupted downloading "+tc.pkg) {
				t.Fatalf("unexpected net summary: %q", tri.Summary)
			}
		})
	}
}

func TestRunPrefetchPlanNetworkAbortedOnMidPrefetchDrop(t *testing.T) {
	isolateEcosystemEnv(t)
	resetBrew7CatalogCache()
	t.Cleanup(resetBrew7CatalogCache)
	origMaxWait, origPoll, origBackoff := prefetchGateMaxWait, prefetchGatePollInterval, prefetchRetryBackoff
	prefetchGateMaxWait, prefetchGatePollInterval, prefetchRetryBackoff = 0, 5*time.Millisecond, 0
	t.Cleanup(func() {
		prefetchGateMaxWait, prefetchGatePollInterval, prefetchRetryBackoff = origMaxWait, origPoll, origBackoff
	})

	const (
		scutilOnline  = "IPv4 network interface information\n   en0 : flags      : 0x5 (IPv4,DNS)\n   REACH : 0x00000002 (Reachable)\n"
		scutilOffline = "No network configuration\n"
		outdatedThree = `{"formulae":[{"name":"jq","installed_versions":["1.7.1"],"current_version":"1.7.2","pinned":false},{"name":"bat","installed_versions":["0.24.0"],"current_version":"0.25.0","pinned":false},{"name":"fd","installed_versions":["9.0.0"],"current_version":"10.0.0","pinned":false}],"casks":[]}`
		outdatedOne   = `{"formulae":[{"name":"jq","installed_versions":["1.7.1"],"current_version":"1.7.2","pinned":false}],"casks":[]}`
	)

	newEnv := func(t *testing.T, jobs int) (*config.Config, *BrewEnv) {
		t.Helper()
		cfg := testFetchCfg(t, jobs)
		cfg.AuditUnmanagedApps = false
		cfg.ReportMacOS = false
		return cfg, &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")}
	}

	mockPrefetchRunner := func(isOnline func() bool, onCmd func(cmd string, spec runner.CmdSpec) runner.Result) *ecoMockRunner {
		return &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/sbin/scutil" {
				if isOnline() {
					return runner.Result{ExitCode: 0, Output: scutilOnline}
				}
				return runner.Result{ExitCode: 0, Output: scutilOffline}
			}
			if len(spec.Args) == 0 {
				return runner.Result{ExitCode: 0}
			}
			return onCmd(spec.Args[0], spec)
		}}
	}

	t.Run("RouteDropsMidFetch", func(t *testing.T) {
		cfg, brew := newEnv(t, 1)
		var online, allNoStall atomic.Bool
		online.Store(true)
		allNoStall.Store(true)
		var fetchCalls atomic.Int32

		r := mockPrefetchRunner(online.Load, func(cmd string, spec runner.CmdSpec) runner.Result {
			switch cmd {
			case "outdated":
				return runner.Result{ExitCode: 0, Output: outdatedThree}
			case "fetch":
				if !spec.DisableStall {
					allNoStall.Store(false)
				}
				fetchCalls.Add(1)
				online.Store(false)
				return runner.Result{ExitCode: 1, Output: testCurlResetErr}
			default:
				return runner.Result{ExitCode: 0}
			}
		})

		_, plan := RunPrefetchPlan(context.Background(), cfg, r, brew, nil)
		if plan == nil || !plan.NetworkAborted {
			t.Fatalf("expected plan.NetworkAborted == true on mid-prefetch route drop, got %+v", plan)
		}
		if got := fetchCalls.Load(); got != 1 {
			t.Fatalf("expected prefetch pool to abort after 1 fetch when route dropped, got %d calls", got)
		}
		if !allNoStall.Load() {
			t.Fatalf("expected DisableStall=true on every prefetch brew fetch call")
		}
	})

	t.Run("RouteDropsDuringBrewUpdate", func(t *testing.T) {
		cfg, brew := newEnv(t, 1)
		var outdatedCalls atomic.Int32
		r := mockPrefetchRunner(func() bool { return false }, func(cmd string, _ runner.CmdSpec) runner.Result {
			switch cmd {
			case "update":
				return runner.Result{ExitCode: 1, Output: "curl: (6) Could not resolve host: github.com"}
			case "outdated":
				outdatedCalls.Add(1)
			}
			return runner.Result{ExitCode: 0}
		})

		_, plan := RunPrefetchPlan(context.Background(), cfg, r, brew, nil)
		if plan == nil || !plan.NetworkAborted {
			t.Fatalf("expected plan.NetworkAborted == true when brew update fails offline, got %+v", plan)
		}
		if outdatedCalls.Load() != 0 {
			t.Fatalf("expected brew outdated skipped after offline brew update abort")
		}
	})

	t.Run("TransientBlipRecoveredOnPass2WhileOnline", func(t *testing.T) {
		cfg, brew := newEnv(t, 2)
		var mu sync.Mutex
		calls := make(map[string]int)

		r := mockPrefetchRunner(func() bool { return true }, func(cmd string, spec runner.CmdSpec) runner.Result {
			switch cmd {
			case "outdated":
				return runner.Result{ExitCode: 0, Output: outdatedOne}
			case "fetch":
				pkg := fetchPkgName(spec.Args)
				mu.Lock()
				calls[pkg]++
				attempt := calls[pkg]
				mu.Unlock()
				if attempt == 1 {
					return runner.Result{ExitCode: 1, Output: testCurlResetErr}
				}
			}
			return runner.Result{ExitCode: 0}
		})

		_, plan := RunPrefetchPlan(context.Background(), cfg, r, brew, nil)
		if plan == nil || plan.NetworkAborted {
			t.Fatalf("expected plan.NetworkAborted == false after Pass-2 recovery, got %+v", plan)
		}
		if !plan.Fetched["formula:jq"] || calls["jq"] != 2 {
			t.Fatalf("expected formula:jq fetched on Pass 2; fetched=%v calls=%v", plan.Fetched, calls)
		}
	})
}

func TestBrewUpgradeQuarantineProtectionTransientVsRealFailure(t *testing.T) {
	home := isolateEcosystemEnv(t)
	seedTempBrew7Catalog(t, home, []map[string]any{{
		"token":     "iterm2",
		"version":   "3.7.9",
		"artifacts": []any{map[string]any{"app": []any{"iTerm.app"}}},
	}})

	runCase := func(t *testing.T, kind, name, outdatedJSON, errOutput string, offlineGate bool) bool {
		t.Helper()
		cfg := testIsolatedConfig(t)
		cfg.BatchBrewFormulae = false
		cfg.DeferRunningApps = false
		cfg.AutoRetryTransient = offlineGate
		brew := &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")}

		r := &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 0 {
				return runner.Result{ExitCode: 0}
			}
			switch spec.Args[0] {
			case "outdated":
				return runner.Result{ExitCode: 0, Output: outdatedJSON}
			case "upgrade":
				return runner.Result{ExitCode: 1, Output: errOutput}
			default:
				return runner.Result{ExitCode: 0}
			}
		}}

		var gate *engine.NetworkGate
		if offlineGate {
			gate = newTestGate(t, engine.NetworkGateConfig{
				Probe:   func(context.Context) (bool, string) { return false, "no active network route" },
				MaxWait: 0,
			})
		}

		var afterCalled, gotTransient bool
		engine.Execute(context.Background(), engine.Options{
			Steps:       []*engine.Step{brewUpgradeStep(brew)},
			Config:      cfg,
			Runner:      r,
			NetworkGate: gate,
			AfterPkgUpgrade: func(ctx context.Context, k, n, _, _ string, upgradeOK bool) (bool, string) {
				if k == kind && n == name && !upgradeOK {
					afterCalled = true
					gotTransient = engine.IsTransientFailure(ctx)
				}
				return false, ""
			},
		})
		if !afterCalled {
			t.Fatalf("expected AfterPkgUpgrade called with upgradeOK=false for %s:%s", kind, name)
		}
		return gotTransient
	}

	const (
		formulaJSON = `{"formulae":[{"name":"jq","installed_versions":["1.7.1"],"current_version":"1.7.2","pinned":false}],"casks":[]}`
		caskJSON    = `{"formulae":[],"casks":[{"name":"iterm2","installed_versions":["3.7.8"],"current_version":"3.7.9"}]}`
	)
	cases := []struct {
		label, kind, name, outdated, errOut string
		offlineGate, wantTransient          bool
	}{
		{"formula curl 56", "formula", "jq", formulaJSON, testCurlResetErr, false, true},
		{"formula offline gate", "formula", "jq", formulaJSON, testCurlResetErr, true, true},
		{"formula real build failure", "formula", "jq", formulaJSON, "Error: jq: failed to build from source", false, false},
		{"cask curl 56", "cask", "iterm2", caskJSON, testCurlResetErr, false, true},
		{"cask SHA256 mismatch", "cask", "iterm2", caskJSON, "Error: SHA256 mismatch\nExpected: aaa\nActual: bbb", false, false},
	}
	for _, tc := range cases {
		if got := runCase(t, tc.kind, tc.name, tc.outdated, tc.errOut, tc.offlineGate); got != tc.wantTransient {
			t.Errorf("%s: engine.IsTransientFailure(ctx) = %v, want %v", tc.label, got, tc.wantTransient)
		}
	}
}

func TestLocalOnlyStepsAndResetFastHTTPIdleConnections(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.ContainerFilter = "supabase"
	brew := &BrewEnv{Bin: filepath.Join(home, "brew", "bin", "brew"), Prefix: filepath.Join(home, "brew")}

	steps, _ := BuildStepsForMode(context.Background(), cfg, &ecoMockRunner{allFound: true}, brew, false)
	byID := make(map[string]*engine.Step, len(steps))
	for _, st := range steps {
		byID[st.ID] = st
	}

	for _, id := range []string{"brew-cleanup", "docker", "containers", "housekeeping", "final-check"} {
		st, ok := byID[id]
		if !ok {
			t.Fatalf("expected step %q to be registered", id)
		}
		if !st.LocalOnly {
			t.Errorf("step %q LocalOnly = false, want true", id)
		}
	}
	for _, id := range []string{"brew-update", "brew-upgrade", "brew-npm", "claude-code"} {
		if st, ok := byID[id]; ok && st.LocalOnly {
			t.Errorf("network step %q must have LocalOnly = false", id)
		}
	}
	feeds := runner.NewFeedClient(runner.FeedClientOptions{ReadOnly: true})
	feeds.CloseIdleConnections()
}
