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
	if customDir := automate.ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS")); customDir != "" {
		if m := statMtimeUnixNano(customDir); m > fp.AppsMtimeUnix {
			fp.AppsMtimeUnix = m
		}
	}
	if home != "" {
		fp.UserAppsMtimeUnix = statMtimeUnixNano(filepath.Join(home, "Applications"))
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
	p := &state.PendingStatus{
		CheckedAt: now,
		Mode:      "prefetch",
	}
	plan := &state.PrefetchPlan{
		SchemaVersion: 1,
		GeneratedAt:   now,
		Fetched:       make(map[string]bool),
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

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
		mu.Lock()
		plan.NetworkAborted = true
		plan.CaptivePortal = gate.CaptivePortal()
		mu.Unlock()
	}

	// 1. Homebrew update + outdated + parallel brew fetch pre-warm (capped at <=3 workers in background).
	if brew != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			autoRetry := cfg == nil || cfg.AutoRetryTransient
			if aborted, stop := prefetchBrewUpdate(ctx, r, brew.Bin, gate, autoRetry); stop {
				if aborted {
					markAborted()
				}
				return
			}

			out, err := queryBrewOutdated(ctx, r, brew.Bin, cfg.GreedyCasks)
			if err != nil || out == nil {
				if gate.HasOutageFailure() || (err != nil && ctx.Err() == nil && isGateOffline(gate.WaitIfOffline(ctx))) {
					markAborted()
				}
				return
			}
			rawOutdated, _ := json.Marshal(out)

			cat := LoadBrew7Catalog()
			running := automate.DetectRunningApps(ctx, r)
			depF, depC := CheckDeprecatedBrew(brew)
			curMacOS := currentMacOSVersion(ctx, r)

			cls := ClassifyBrewOutdated(BrewClassifyInput{
				Outdated: out,
				Config:   cfg,
				Brew:     brew,
				Catalog:  cat,
				Running:  running,
				Rules:    rules,
				CurMacOS: curMacOS,
				Now:      now,
			})

			var formulae, casks, majors, runningDeferred []string
			var brewEntries []state.PendingEntry
			var targets []brewPkg
			snoozedN := 0
			for _, f := range cls.Formulae {
				if f.SkipReason == BrewSkipPinned {
					continue
				}
				if f.Snoozed {
					snoozedN++
				}
				formulae = append(formulae, f.Name)
				if f.MajorBump {
					majors = append(majors, f.Name)
				}
				reason := "formula update"
				if f.MajorBump {
					reason = "major bump"
				}
				brewEntries = append(brewEntries, state.PendingEntry{
					Kind:        "formula",
					Name:        f.Name,
					OldVer:      f.OldVer,
					Version:     f.NewVer,
					Reason:      reason,
					Major:       f.MajorBump,
					Installable: true,
				})
				if IsValidBrewToken(f.Name) {
					targets = append(targets, brewPkg{Kind: "formula", Name: f.Name})
				}
			}
			for _, c := range cls.Casks {
				// Enforce identical guards to brew-upgrade: skip ignored, MinMacOS,
				// BundleIDMismatch, on-disk self-updated, and MDM/root-owned casks.
				if c.SkipReason != BrewSkipNone || c.IsMDM {
					continue
				}
				if c.Snoozed {
					snoozedN++
				}
				casks = append(casks, c.Name)
				if c.MajorBump {
					majors = append(majors, c.Name)
				}
				if c.RunningApp != "" {
					runningDeferred = append(runningDeferred, c.Name)
				}
				reason := "cask update"
				if c.MajorBump {
					reason = "major bump"
				} else if c.RunningApp != "" {
					reason = c.RunningApp + " is running"
				}
				brewEntries = append(brewEntries, state.PendingEntry{
					Kind:        "cask",
					Name:        c.Name,
					OldVer:      c.OldVer,
					Version:     c.NewVer,
					Reason:      reason,
					Major:       c.MajorBump,
					Running:     c.RunningApp != "",
					Installable: true,
				})
				if IsValidBrewToken(c.Name) {
					targets = append(targets, brewPkg{Kind: "cask", Name: c.Name})
				}
			}

			var (
				vulnsWg      sync.WaitGroup
				vulnsCancel  context.CancelFunc
				scannedVulns []state.FormulaVuln
			)
			if cfg.CheckSecurityAdvisories && len(out.Formulae) > 0 {
				var vulnsCtx context.Context
				vulnsCtx, vulnsCancel = context.WithCancel(ctx)
				outF := append([]BrewOutdatedFormula(nil), out.Formulae...)
				vulnsWg.Add(1)
				go func() {
					defer vulnsWg.Done()
					scannedVulns, _ = scanBrewFormulaVulns(vulnsCtx, r, brew, outF, cat, "/")
				}()
			}

			fetchedMap, prefetched, aborted := prefetchBrewTargets(ctx, cfg, r, brew, gate, targets)
			if aborted || gate.HasOutageFailure() {
				if vulnsCancel != nil {
					vulnsCancel()
					vulnsWg.Wait()
				}
				markAborted()
				return
			}
			if vulnsCancel != nil {
				vulnsWg.Wait()
				vulnsCancel()
			}

			var highSecFormulae []string
			highSecSet := make(map[string]state.FormulaVuln)
			for _, fv := range scannedVulns {
				if fv.HasHighOrCriticalFix() {
					highSecFormulae = append(highSecFormulae, fv.Formula)
					highSecSet[normalizeBrewFormulaName(fv.Formula)] = fv
				}
			}
			sort.Strings(highSecFormulae)
			if len(highSecFormulae) > 20 {
				highSecFormulae = highSecFormulae[:20]
			}
			seenSec := make(map[string]bool)
			for i := range brewEntries {
				e := &brewEntries[i]
				if fetchedMap[e.Kind+":"+e.Name] {
					e.Cached = true
				}
				if e.Kind == "formula" {
					nk := normalizeBrewFormulaName(e.Name)
					if fv, ok := highSecSet[nk]; ok {
						e.Critical = true
						e.HighCVE = true
						e.CVECount = len(fv.CVEs())
						e.Reason = "HIGH/CRITICAL security fix"
						seenSec[nk] = true
					}
				}
			}
			for _, fv := range scannedVulns {
				if !fv.HasHighOrCriticalFix() {
					continue
				}
				nk := normalizeBrewFormulaName(fv.Formula)
				if seenSec[nk] {
					continue
				}
				brewEntries = append(brewEntries, state.PendingEntry{
					Kind:        "formula",
					Name:        fv.Formula,
					OldVer:      fv.InstalledVer,
					Version:     fv.FixedInVersion,
					Reason:      "HIGH/CRITICAL security fix (pinned)",
					Critical:    true,
					Pinned:      fv.Pinned,
					Installable: !fv.Pinned,
					HighCVE:     true,
					CVECount:    len(fv.CVEs()),
				})
			}

			mu.Lock()
			p.OutdatedFormulae = formulae
			p.OutdatedCasks = casks
			p.MajorBumps = majors
			p.DeferredRunning = runningDeferred
			p.PrefetchedCount = prefetched
			p.DeprecatedCount = len(depF) + len(depC)
			p.SnoozedCount += snoozedN
			p.Entries = append(p.Entries, brewEntries...)
			if len(highSecFormulae) > 0 {
				if p.Security == nil {
					p.Security = &state.PendingSecurity{}
				}
				p.Security.HighFormulae = highSecFormulae
			}
			plan.BrewOutdated = rawOutdated
			plan.Fetched = fetchedMap
			mu.Unlock()
		}()
	}

	// 2. Unmanaged /Applications 4-tier audit.
	if cfg.AuditUnmanagedApps && cfg.CheckSparkleUpdates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apps := scanUnmanagedAppsWithFeeds(ctx, r, cfg, brew, true, feeds)
			outdated := 0
			snoozedApps := 0
			var appEntries []state.PendingEntry
			for _, a := range apps {
				if a.Outdated {
					if rules != nil && rules.IsSnoozed(state.RuleKey("app", a.Name), a.Latest, now) {
						snoozedApps++
					}
					outdated++
					appEntries = append(appEntries, state.PendingEntry{
						Kind:        "app",
						Name:        a.Name,
						AltCask:     a.HomebrewCask,
						OldVer:      a.Version,
						Version:     a.Latest,
						Reason:      "app update available",
						Installable: true,
					})
				}
			}
			mu.Lock()
			p.SparkleUpdates = outdated
			p.SnoozedCount += snoozedApps
			p.Entries = append(p.Entries, appEntries...)
			plan.UnmanagedApps = apps
			mu.Unlock()
		}()
	}

	// 3. macOS softwareupdate check (report-only, separating CLT vs OS updates).
	if cfg.ReportMacOS {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := r.Run(ctx, runner.CmdSpec{
				Name:    "/usr/sbin/softwareupdate",
				Args:    []string{"-l", "--no-scan"},
				Timeout: 20 * time.Second,
			})
			updates := ParseMacOSUpdates(res.Output)
			cltCnt := 0
			osCnt := 0
			for _, u := range updates {
				if u.IsCLT {
					cltCnt++
				} else {
					osCnt++
				}
			}
			checked := res.ExitCode == 0 || strings.Contains(res.Output, "No new software available") || len(updates) > 0
			var sofaAdv *state.MacOSSecurityAdvisory
			if cfg.CheckSecurityAdvisories {
				sofaAdv = FetchMacOSSecurityAdvisory(ctx, feeds, "", gate.HasOutageFailure())
			}
			var osEntries []state.PendingEntry
			hasKEV := sofaAdv != nil && len(sofaAdv.ActivelyExploitedCVEs) > 0
			kevCnt := 0
			cveCnt := 0
			macVer := ""
			if sofaAdv != nil {
				kevCnt = len(sofaAdv.ActivelyExploitedCVEs)
				cveCnt = sofaAdv.UniqueCVECount
				macVer = sofaAdv.LatestVersion
			}
			for _, u := range updates {
				if u.IsCLT {
					osEntries = append(osEntries, state.PendingEntry{
						Kind:        "clt",
						Name:        u.Label,
						Version:     u.Version,
						Reason:      "Command Line Tools update",
						Installable: true,
					})
				} else {
					ver := u.Version
					if ver == "" {
						ver = macVer
					}
					osEntries = append(osEntries, state.PendingEntry{
						Kind:        "macos",
						Name:        u.Label,
						Version:     ver,
						Reason:      "macOS update",
						Critical:    hasKEV,
						Installable: true,
						HasKEV:      hasKEV,
						KEVCount:    kevCnt,
						CVECount:    cveCnt,
					})
				}
			}
			if osCnt == 0 && hasKEV {
				osEntries = append(osEntries, state.PendingEntry{
					Kind:         "macos",
					Name:         "macOS",
					Version:      macVer,
					Reason:       "macOS actively exploited security advisory",
					Critical:     true,
					AdvisoryOnly: true,
					HasKEV:       true,
					KEVCount:     kevCnt,
					CVECount:     cveCnt,
				})
			}
			mu.Lock()
			p.MacOSUpdates = osCnt
			p.CLTUpdates = cltCnt
			p.Entries = append(p.Entries, osEntries...)
			if sofaAdv != nil && (len(sofaAdv.ActivelyExploitedCVEs) > 0 || sofaAdv.UniqueCVECount > 0) {
				if p.Security == nil {
					p.Security = &state.PendingSecurity{}
				}
				p.Security.MacOSLatest = sofaAdv.LatestVersion
				p.Security.MacOSCVECount = sofaAdv.UniqueCVECount
				if len(sofaAdv.ActivelyExploitedCVEs) > 0 {
					kevs := append([]string(nil), sofaAdv.ActivelyExploitedCVEs...)
					if len(kevs) > 20 {
						kevs = kevs[:20]
					}
					p.Security.MacOSKEVs = kevs
				}
			}
			plan.MacOSChecked = checked
			plan.MacOSUpdates = updates
			mu.Unlock()
		}()
	}

	wg.Wait()

	if gate.HasOutageFailure() {
		plan.NetworkAborted = true
		plan.CaptivePortal = gate.CaptivePortal()
	}

	// Capture fingerprint AFTER brew update & scans complete so APICatalogMtime reflects the updated catalog.
	plan.GeneratedAt = time.Now()
	plan.Fingerprint = CurrentPlanFingerprint(cfg, brew)

	p.TotalPending = len(p.OutdatedFormulae) + len(p.OutdatedCasks) + p.SparkleUpdates + p.MacOSUpdates + p.CLTUpdates
	p.EstApplySec = len(p.OutdatedFormulae)*3 + len(p.OutdatedCasks)*5
	if p.TotalPending > 0 && p.EstApplySec == 0 {
		p.EstApplySec = 5
	}
	return p, plan
}

func prefetchBrewUpdate(ctx context.Context, r runner.Runner, brewBin string, gate *engine.NetworkGate, autoRetry bool) (aborted, stop bool) {
	spec := runner.CmdSpec{
		Name:         brewBin,
		Args:         []string{"update"},
		Env:          []string{"SUDO_ASKPASS=/usr/bin/false"},
		Timeout:      90 * time.Second,
		DisableStall: true,
	}
	res := r.Run(ctx, spec)
	if (res.ExitCode == 0 && !res.TimedOut) || ctx.Err() != nil || !engine.IsNetworkError(res.Output, res.TimedOut) {
		return false, false
	}
	outcome := gate.WaitIfOffline(ctx)
	if isGateOffline(outcome) {
		return true, true
	}
	if outcome == engine.GateCancelled {
		return false, true
	}
	if !autoRetry {
		return false, false
	}
	if outcome != engine.GateRecovered {
		if err := sleepWithJitter(ctx, prefetchRetryBackoff, nil, nil); err != nil {
			return false, true
		}
	}
	res = r.Run(ctx, spec)
	if (res.ExitCode != 0 || res.TimedOut) && ctx.Err() == nil && engine.IsNetworkError(res.Output, res.TimedOut) {
		if isGateOffline(gate.WaitIfOffline(ctx)) {
			return true, true
		}
	}
	return false, false
}

func prefetchBrewTargets(
	ctx context.Context,
	cfg *config.Config,
	r runner.Runner,
	brew *BrewEnv,
	gate *engine.NetworkGate,
	targets []brewPkg,
) (map[string]bool, int, bool) {
	fetchedMap := make(map[string]bool, len(targets))
	prefetched := 0
	if len(targets) == 0 || ctx.Err() != nil {
		return fetchedMap, 0, gate.HasOutageFailure()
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
		onDone: func(_ int, p brewPkg, res runner.Result, _ time.Duration, _ bool, _ engine.TransientKind) {
			if res.ExitCode == 0 && !res.TimedOut && !res.Stalled {
				prefetched++
				fetchedMap[p.Kind+":"+p.Name] = true
			}
		},
	})
	return fetchedMap, prefetched, aborted
}
