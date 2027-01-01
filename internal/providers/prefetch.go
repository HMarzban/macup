package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

var (
	prefetchGateMaxWait      = 15 * time.Second
	prefetchGatePollInterval = 2 * time.Second
	prefetchRetryBackoff     = 1500 * time.Millisecond
)

// CurrentPlanFingerprint computes a deterministic <1ms machine & config fingerprint
// so interactive `macup` only reuses PrefetchPlan sections when no local state drifted.
func CurrentPlanFingerprint(cfg *config.Config, brew *BrewEnv) state.PlanFingerprint {
	fp := state.PlanFingerprint{}
	if cfg != nil {
		fp.GreedyCasks = cfg.GreedyCasks
		fp.ConfigHash = planConfigHash(cfg)
	}
	if brew != nil && brew.Prefix != "" {
		fp.BrewPrefix = brew.Prefix
		fp.CellarMtimeUnix = statMtimeUnixNano(filepath.Join(brew.Prefix, "Cellar"))
		fp.CaskroomMtimeUnix = maxDirMtimeUnixNano(filepath.Join(brew.Prefix, "Caskroom"))
		fp.PinnedMtimeUnix = statMtimeUnixNano(filepath.Join(brew.Prefix, "var", "homebrew", "pinned"))
	}
	_, fp.APICatalogMtime = brewAPICatalogPath()
	home, _ := os.UserHomeDir()
	fp.AppsMtimeUnix = statMtimeUnixNano("/Applications")
	if customDir := automate.ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS")); customDir != "" && !automate.IsProtectedUserPath(customDir, home) {
		if m := statMtimeUnixNano(customDir); m > fp.AppsMtimeUnix {
			fp.AppsMtimeUnix = m
		}
	}
	if home != "" {
		if userApps := filepath.Join(home, "Applications"); !automate.IsProtectedUserPath(userApps, home) {
			fp.UserAppsMtimeUnix = statMtimeUnixNano(userApps)
		}
	}
	return fp
}

func maxDirMtimeUnixNano(dir string) int64 {
	best := statMtimeUnixNano(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return best
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if info, err := e.Info(); err == nil {
			if m := info.ModTime().UnixNano(); m > best {
				best = m
			}
		}
	}
	return best
}

func statMtimeUnixNano(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.ModTime().UnixNano()
}

func planConfigHash(cfg *config.Config) string {
	var b strings.Builder
	writeList := func(label string, list []string) {
		cp := make([]string, 0, len(list))
		for _, item := range list {
			cp = append(cp, strings.ToLower(strings.TrimSpace(item)))
		}
		sort.Strings(cp)
		b.WriteString(label)
		b.WriteByte('=')
		b.WriteString(strings.Join(cp, ","))
		b.WriteByte('\n')
	}
	writeList("ignore_casks", cfg.IgnoreCasks)
	writeList("ignore_apps", cfg.IgnoreApps)
	if cfg.AuditUnmanagedApps {
		b.WriteString("audit=1\n")
	}
	if cfg.CheckSparkleUpdates {
		b.WriteString("sparkle=1\n")
	}
	if cfg.ReportMacOS {
		b.WriteString("macos=1\n")
	}
	if cfg.CheckSecurityAdvisories {
		b.WriteString("sec=1\n")
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// RunPrefetchScan performs a zero-disruption background check and pre-warms Homebrew's
// download cache, returning PendingStatus (thin wrapper around RunPrefetchPlan).
func RunPrefetchScan(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv) *state.PendingStatus {
	p, _ := RunPrefetchPlan(ctx, cfg, r, brew, nil)
	return p
}

// RunPrefetchPlan performs a zero-disruption background scan, pre-warms Homebrew's download cache,
// and returns BOTH the <1ms PendingStatus summary AND the fingerprinted PrefetchPlan for plan.json handoff.
func RunPrefetchPlan(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv, rules *state.RuleSet) (*state.PendingStatus, *state.PrefetchPlan) {
	now := time.Now()
	// Each worker owns one record. Project in a fixed order after joining so
	// checks and prefetch share exclusions, security merging, and snooze rules.
	brewStep := state.StepRecord{ID: "brew-upgrade", Status: state.StatusSkip}
	appsStep := state.StepRecord{ID: "apps-audit", Status: state.StatusSkip}
	osStep := state.StepRecord{ID: "macos-updates", Status: state.StatusSkip}
	var deprecatedCount int
	plan := &state.PrefetchPlan{
		SchemaVersion: 1,
		GeneratedAt:   now,
		Fetched:       make(map[string]bool),
	}

	var wg sync.WaitGroup

	feeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir:  resolveStateDir(nil, cfg),
		UserAgent: "macup/" + config.Version,
	})
	defer feeds.CloseIdleConnections()

	// Local SafeMode NetworkGate (15s budget) scoped to this prefetch run.
	gate := engine.NewNetworkGate(ctx, engine.NetworkGateConfig{
		Probe: func(c context.Context) (bool, string) {
			return runner.CheckNetworkRoute(c, r)
		},
		MaxWait:      prefetchGateMaxWait,
		PollInterval: prefetchGatePollInterval,
		OnRecovered:  feeds.CloseIdleConnections,
	})
	defer gate.Close()

	markAborted := func() {
		plan.NetworkAborted = true
		plan.CaptivePortal = gate.CaptivePortal()
	}

	// 1. Homebrew update + outdated + parallel brew fetch pre-warm (capped at <=3 workers in background).
	if brew != nil {
		wg.Go(func() {
			updated, aborted := prefetchBrewUpdate(ctx, r, brew.Bin, gate, cfg.AutoRetryTransient)
			brewStep.Status, brewStep.Incomplete = state.StatusOK, !updated
			brewStep.Scan = &state.SourceStatus{State: state.SourceFailed, Reason: "brew update failed"}
			if aborted {
				markAborted()
				return
			}
			if ctx.Err() != nil {
				return
			}

			out, err := queryBrewOutdated(ctx, r, brew.Bin, cfg.GreedyCasks)
			if err != nil || out == nil {
				brewStep.Incomplete = true
				brewStep.Scan.Reason = "could not list outdated Homebrew packages"
				if gate.HasOutageFailure() || (err != nil && ctx.Err() == nil && isGateOffline(gate.WaitIfOffline(ctx))) {
					markAborted()
				}
				return
			}
			if updated {
				plan.BrewOutdated, _ = json.Marshal(out)
				brewStep.Scan = &state.SourceStatus{State: state.SourceOK}
			}

			cat := LoadBrew7Catalog()
			running := automate.DetectRunningApps(ctx, r)
			depF, depC := CheckDeprecatedBrew(brew)
			deprecatedCount = len(depF) + len(depC)
			curMacOS := currentMacOSVersion(ctx, r)

			cls := ClassifyBrewOutdated(BrewClassifyInput{
				Outdated: out,
				Config:   cfg,
				Brew:     brew,
				Catalog:  cat,
				Graph:    LoadCellarGraph(brew.Prefix),
				Running:  running,
				Rules:    rules,
				CurMacOS: curMacOS,
				Now:      now,
			})

			var targets []brewPkg
			for _, group := range [][]ClassifiedBrewItem{cls.Formulae, cls.Casks} {
				for _, item := range group {
					if item.SkipReason != BrewSkipNone {
						continue
					}
					dc := state.DeferredCask{
						Kind: item.Kind, Cask: item.Name, Old: item.OldVer, New: item.NewVer,
						RiskTier: item.Policy.Assessment.Tier, RiskTags: item.Policy.Assessment.Tags,
						DependentsCount: item.DependentsCnt, NeedsSudo: item.CaskMeta.NeedsSudo,
					}
					brewStep.DeferredCasks = append(brewStep.DeferredCasks, dc)
					if blocked, _, _ := triage.IsBlockedDeferred(dc); !blocked && IsValidBrewToken(item.Name) {
						targets = append(targets, brewPkg{Kind: item.Kind, Name: item.Name})
					}
				}
			}

			var vulnsWg sync.WaitGroup
			var uncovered []string
			var unavailable bool
			var unconfirmed []string
			vulnsCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			if cfg.CheckSecurityAdvisories && len(out.Formulae) > 0 {
				vulnsWg.Go(func() {
					brewStep.FormulaVulns, uncovered, unavailable, unconfirmed = scanBrewFormulaVulns(vulnsCtx, r, brew, out.Formulae, cat, "/", newVulnsCache(resolveStateDir(nil, cfg), false))
				})
			}

			plan.Fetched, aborted = prefetchBrewTargets(ctx, cfg, r, brew, gate, targets)
			if aborted || gate.HasOutageFailure() {
				cancel()
				markAborted()
			}
			vulnsWg.Wait()
			if note := unverifiedFixNote(brewStep.FormulaVulns); note != "" {
				brewStep.Notes = append(brewStep.Notes, note)
			}
			if note := state.UncoveredCVENote(uncovered); note != "" {
				brewStep.Notes = append(brewStep.Notes, note)
			}
			brewStep.Incomplete = brewStep.Incomplete || unavailable
			if cfg.CheckSecurityAdvisories {
				advisory := state.SourceStatus{State: state.SourceOK, Skipped: unscannableFormulae(out.Formulae, cat), Uncovered: uncovered}
				if unavailable {
					advisory.State, advisory.Reason = state.SourceFailed, "brew vulns did not finish"
					switch {
					case brew.vulnsUnsupported.Load():
						advisory.Reason = vulnsUnsupportedReason
					case len(unconfirmed) > 0:
						advisory.Reason, advisory.Unconfirmed = unconfirmedFixReason(unconfirmed), unconfirmed
					}
				}
				brewStep.Advisory = &advisory
			}
			for i := range brewStep.DeferredCasks {
				dc := &brewStep.DeferredCasks[i]
				dc.Cached = plan.Fetched[dc.Kind+":"+dc.Cask]
			}
		})
	}

	// 2. Unmanaged /Applications 4-tier audit. With feed checks off it still
	// runs, as the live step does, so the apps source keeps getting newer.
	if cfg.AuditUnmanagedApps {
		wg.Go(func() {
			appsStep.Status = state.StatusOK
			plan.UnmanagedApps = scanUnmanagedAppsWithFeeds(ctx, r, cfg, brew, cfg.CheckSparkleUpdates, feeds)
			for _, a := range plan.UnmanagedApps {
				if a.Outdated {
					appsStep.SparkleUpdates = append(appsStep.SparkleUpdates, state.SparkleUpdate{
						AppName: a.Name, HomebrewCask: a.HomebrewCask, Current: a.Version, Latest: a.Latest,
					})
				}
			}
		})
	}

	// 3. macOS softwareupdate check (report-only, separating CLT vs OS updates).
	if cfg.ReportMacOS {
		wg.Go(func() {
			res := r.Run(ctx, runner.CmdSpec{
				Name:    "/usr/sbin/softwareupdate",
				Args:    []string{"-l", "--no-scan"},
				Timeout: 20 * time.Second,
			})
			plan.MacOSUpdates = ParseMacOSUpdates(res.Output)
			plan.MacOSChecked = usableMacOSCheck(res, plan.MacOSUpdates)
			osStep.Status, osStep.MacOSUpdates = state.StatusOK, plan.MacOSUpdates
			osStep.Incomplete = !plan.MacOSChecked
			osStep.Scan = macOSScanStatus(plan.MacOSChecked)
			if cfg.CheckSecurityAdvisories {
				var unavailable bool
				osStep.MacOSAdvisory, unavailable, _ = checkMacOSSecurityAdvisory(ctx, feeds, "", gate.HasOutageFailure())
				osStep.Incomplete = osStep.Incomplete || unavailable
				advisory := advisoryStatus(unavailable)
				osStep.Advisory = &advisory
			}
		})
	}

	wg.Wait()
	if gate.HadOutage() {
		markAborted()
	}

	// Capture fingerprint AFTER brew update & scans complete so APICatalogMtime reflects the updated catalog.
	plan.GeneratedAt = time.Now()
	plan.Fingerprint = CurrentPlanFingerprint(cfg, brew)

	proj := triage.FromRun(&state.RunRecord{
		SecurityChecksEnabled: cfg.SecurityChecksEnabled(),
		Steps:                 []state.StepRecord{brewStep, appsStep, osStep},
	}, rules, now)
	proj.Incomplete = proj.Incomplete || plan.NetworkAborted || ctx.Err() != nil
	proj.DeprecatedCount = deprecatedCount
	return proj.ToPendingStatus(triage.PendingOpts{Mode: "prefetch", CheckedAt: now}), plan
}

func prefetchBrewUpdate(ctx context.Context, r runner.Runner, brewBin string, gate *engine.NetworkGate, autoRetry bool) (updated, aborted bool) {
	spec := runner.CmdSpec{
		Name:         brewBin,
		Args:         []string{"update"},
		Env:          []string{"SUDO_ASKPASS=/usr/bin/false"},
		Timeout:      90 * time.Second,
		DisableStall: true,
	}
	res := r.Run(ctx, spec)
	if res.ExitCode == 0 && !res.TimedOut {
		return true, false
	}
	if ctx.Err() != nil || !state.IsNetworkError(res.Output, res.TimedOut) {
		return false, false
	}
	outcome := gate.WaitIfOffline(ctx)
	if isGateOffline(outcome) {
		return false, true
	}
	if outcome == engine.GateCancelled || !autoRetry {
		return false, false
	}
	if outcome != engine.GateRecovered {
		if err := sleepWithJitter(ctx, prefetchRetryBackoff, nil, nil); err != nil {
			return false, false
		}
	}
	res = r.Run(ctx, spec)
	if (res.ExitCode != 0 || res.TimedOut) && ctx.Err() == nil && state.IsNetworkError(res.Output, res.TimedOut) {
		if isGateOffline(gate.WaitIfOffline(ctx)) {
			return false, true
		}
	}
	return res.ExitCode == 0 && !res.TimedOut, false
}

func prefetchBrewTargets(
	ctx context.Context,
	cfg *config.Config,
	r runner.Runner,
	brew *BrewEnv,
	gate *engine.NetworkGate,
	targets []brewPkg,
) (map[string]bool, bool) {
	fetchedMap := make(map[string]bool, len(targets))
	if len(targets) == 0 || ctx.Err() != nil {
		return fetchedMap, gate.HasOutageFailure()
	}

	jobs := 3
	timeoutD := 300 * time.Second
	autoRetry := true
	if cfg != nil {
		if cfg.FetchJobs > 0 {
			jobs = min(cfg.FetchJobs, 3)
		}
		timeoutD = time.Duration(cfg.FetchTimeoutSec) * time.Second
		autoRetry = cfg.AutoRetryTransient
	}

	aborted := runBrewFetchPool(ctx, brewFetchPoolOpts{
		runner:     r,
		brewBin:    brew.Bin,
		pkgs:       targets,
		workers:    min(jobs, len(targets)),
		timeout:    timeoutD,
		autoRetry:  autoRetry,
		skipPureTO: true,
		backoff:    prefetchRetryBackoff,
		gate:       gate,
		probeFinal: true,
		onDone: func(_ int, p brewPkg, res runner.Result, _ time.Duration, _ bool, _ state.TransientKind) {
			if res.ExitCode == 0 && !res.TimedOut && !res.Stalled {
				fetchedMap[p.Kind+":"+p.Name] = true
			}
		},
	})
	return fetchedMap, aborted
}
