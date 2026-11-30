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

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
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
		fp.CaskroomMtimeUnix = statMtimeUnixNano(filepath.Join(brew.Prefix, "Caskroom"))
		fp.PinnedMtimeUnix = statMtimeUnixNano(filepath.Join(brew.Prefix, "var", "homebrew", "pinned"))
	}
	_, fp.APICatalogMtime = brewAPICatalogPath()
	home, _ := os.UserHomeDir()
	fp.AppsMtimeUnix = statMtimeUnixNano("/Applications")
	if home != "" {
		fp.UserAppsMtimeUnix = statMtimeUnixNano(filepath.Join(home, "Applications"))
	}
	return fp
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

	// 1. Homebrew update + outdated + parallel brew fetch pre-warm (capped at <=3 workers in background).
	if brew != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = r.Run(ctx, runner.CmdSpec{
				Name:    brew.Bin,
				Args:    []string{"update"},
				Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
				Timeout: 90 * time.Second,
			})
			out, err := queryBrewOutdated(ctx, r, brew.Bin, cfg.GreedyCasks)
			if err != nil || out == nil {
				return
			}
			rawOutdated, _ := json.Marshal(out)

			cat := LoadBrew7Catalog()
			running := DetectRunningApps(ctx, r)
			depF, depC := CheckDeprecatedBrew(brew)

			var formulae, casks, majors, runningDeferred []string
			snoozedN := 0
			type fetchTarget struct {
				key  string
				name string
				flag string
			}
			var targets []fetchTarget
			for _, f := range out.Formulae {
				if f.Pinned {
					continue
				}
				oldV, newV, _ := FormatBrewVersionBump(f.InstalledVersions, f.CurrentVersion)
				if rules != nil && rules.IsSnoozed(state.RuleKey("formula", f.Name), newV, now) {
					snoozedN++
				}
				formulae = append(formulae, f.Name)
				if state.IsMajorBump(oldV, newV) {
					majors = append(majors, f.Name)
				}
				targets = append(targets, fetchTarget{key: "formula:" + f.Name, name: f.Name, flag: "--formula"})
			}
			curMacOS := currentMacOSVersion(ctx, r)
			for _, c := range out.Casks {
				if cfg.IsIgnored(cfg.IgnoreCasks, c.Name) {
					continue
				}
				if cat != nil {
					if meta, ok := cat.Casks[c.Name]; ok && meta.MinMacOS != "" && !MacOSVersionSatisfies(curMacOS, meta.MinMacOS) {
						continue
					}
				}
				oldV, newV, _ := FormatBrewVersionBump(c.InstalledVersions, c.CurrentVersion)
				if rules != nil && rules.IsSnoozed(state.RuleKey("cask", c.Name), newV, now) {
					snoozedN++
				}
				casks = append(casks, c.Name)
				if state.IsMajorBump(oldV, newV) {
					majors = append(majors, c.Name)
				}
				if app := findRunningAppForCask(cat, brew, c.Name, running); app != "" {
					runningDeferred = append(runningDeferred, c.Name)
				}
				targets = append(targets, fetchTarget{key: "cask:" + c.Name, name: c.Name, flag: "--cask"})
			}

			// Pre-warm Homebrew download cache concurrently (whisper-quiet cap <= 3 in background).
			fetchedMap := make(map[string]bool, len(targets))
			prefetched := 0
			if len(targets) > 0 && ctx.Err() == nil {
				jobs := cfg.FetchJobs
				if jobs < 1 {
					jobs = 3
				}
				if jobs > 3 {
					jobs = 3
				}
				if jobs > len(targets) {
					jobs = len(targets)
				}
				ch := make(chan fetchTarget, len(targets))
				for _, t := range targets {
					ch <- t
				}
				close(ch)
				var fwg sync.WaitGroup
				var fmu sync.Mutex
				timeoutD := time.Duration(cfg.FetchTimeoutSec) * time.Second
				for w := 0; w < jobs; w++ {
					fwg.Add(1)
					go func() {
						defer fwg.Done()
						for t := range ch {
							if ctx.Err() != nil {
								return
							}
							if !IsValidBrewToken(t.name) {
								continue
							}
							res := r.Run(ctx, runner.CmdSpec{
								Name:    brew.Bin,
								Args:    []string{"fetch", "--retry", t.flag, "--", t.name},
								Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
								Timeout: timeoutD,
							})
							if res.ExitCode == 0 {
								fmu.Lock()
								prefetched++
								fetchedMap[t.key] = true
								fmu.Unlock()
							}
						}
					}()
				}
				fwg.Wait()
			}

			mu.Lock()
			p.OutdatedFormulae = formulae
			p.OutdatedCasks = casks
			p.MajorBumps = majors
			p.DeferredRunning = runningDeferred
			p.PrefetchedCount = prefetched
			p.DeprecatedCount = len(depF) + len(depC)
			p.SnoozedCount += snoozedN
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
			apps := ScanUnmanagedApps(ctx, r, cfg, brew, true)
			outdated := 0
			snoozedApps := 0
			for _, a := range apps {
				if a.Outdated {
					if rules != nil && rules.IsSnoozed(state.RuleKey("app", a.Name), a.Latest, now) {
						snoozedApps++
					}
					outdated++
				}
			}
			mu.Lock()
			p.SparkleUpdates = outdated
			p.SnoozedCount += snoozedApps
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
			mu.Lock()
			p.MacOSUpdates = osCnt
			p.CLTUpdates = cltCnt
			plan.MacOSChecked = checked
			plan.MacOSUpdates = updates
			mu.Unlock()
		}()
	}

	wg.Wait()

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
