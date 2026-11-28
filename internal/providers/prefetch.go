package providers

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// RunPrefetchScan performs a zero-disruption background check and pre-warms Homebrew's
// download cache for outdated formulae and casks without installing or touching running apps.
func RunPrefetchScan(ctx context.Context, cfg *config.Config, r runner.Runner, brew *BrewEnv) *state.PendingStatus {
	p := &state.PendingStatus{
		CheckedAt: time.Now(),
		Mode:      "prefetch",
	}

	var wg sync.WaitGroup
	var mu sync.Mutex

	// 1. Homebrew update + outdated + parallel brew fetch pre-warm.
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
			out, err := queryBrewOutdated(ctx, r, brew.Bin, cfg.GreedyCasks == "all")
			if err != nil || out == nil {
				return
			}
			cat := LoadBrew7Catalog()
			running := DetectRunningApps(ctx, r)

			var formulae, casks, majors, runningDeferred []string
			type fetchTarget struct {
				name string
				flag string
			}
			var targets []fetchTarget
			for _, f := range out.Formulae {
				if f.Pinned {
					continue
				}
				formulae = append(formulae, f.Name)
				oldV, newV, _ := FormatBrewVersionBump(f.InstalledVersions, f.CurrentVersion)
				if state.IsMajorBump(oldV, newV) {
					majors = append(majors, f.Name)
				}
				targets = append(targets, fetchTarget{name: f.Name, flag: "--formula"})
			}
			for _, c := range out.Casks {
				if cfg.IsIgnored(cfg.IgnoreCasks, c.Name) {
					continue
				}
				casks = append(casks, c.Name)
				oldV, newV, _ := FormatBrewVersionBump(c.InstalledVersions, c.CurrentVersion)
				if state.IsMajorBump(oldV, newV) {
					majors = append(majors, c.Name)
				}
				if app := findRunningAppForCask(cat, brew, c.Name, running); app != "" {
					runningDeferred = append(runningDeferred, c.Name)
				}
				targets = append(targets, fetchTarget{name: c.Name, flag: "--cask"})
			}

			// Pre-warm Homebrew download cache concurrently.
			prefetched := 0
			if len(targets) > 0 && ctx.Err() == nil {
				jobs := cfg.FetchJobs
				if jobs < 1 {
					jobs = 4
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
							res := r.Run(ctx, runner.CmdSpec{
								Name:    brew.Bin,
								Args:    []string{"fetch", "--retry", t.flag, t.name},
								Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
								Timeout: timeoutD,
							})
							if res.ExitCode == 0 {
								fmu.Lock()
								prefetched++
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
			mu.Unlock()
		}()
	}

	// 2. Unmanaged /Applications Sparkle check.
	if cfg.AuditUnmanagedApps && cfg.CheckSparkleUpdates {
		wg.Add(1)
		go func() {
			defer wg.Done()
			apps := ScanUnmanagedApps(ctx, r, cfg, brew, true)
			outdated := 0
			for _, a := range apps {
				if a.Outdated {
					outdated++
				}
			}
			mu.Lock()
			p.SparkleUpdates = outdated
			mu.Unlock()
		}()
	}

	// 3. macOS softwareupdate check (report-only).
	if cfg.ReportMacOS {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := r.Run(ctx, runner.CmdSpec{
				Name:    "softwareupdate",
				Args:    []string{"-l", "--no-scan"},
				Timeout: 20 * time.Second,
			})
			cnt := 0
			for _, ln := range strings.Split(res.Output, "\n") {
				if strings.HasPrefix(strings.TrimSpace(ln), "* Label:") || strings.HasPrefix(strings.TrimSpace(ln), "* ") {
					cnt++
				}
			}
			mu.Lock()
			p.MacOSUpdates = cnt
			mu.Unlock()
		}()
	}

	wg.Wait()
	p.TotalPending = len(p.OutdatedFormulae) + len(p.OutdatedCasks) + p.SparkleUpdates + p.MacOSUpdates
	p.EstApplySec = len(p.OutdatedFormulae)*3 + len(p.OutdatedCasks)*5
	if p.TotalPending > 0 && p.EstApplySec == 0 {
		p.EstApplySec = 5
	}
	return p
}
