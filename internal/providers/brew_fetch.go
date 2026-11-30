package providers

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

func resolveSudoCasks(ctx context.Context, r runner.Runner, brewBin string, casks []brewPkg, cat *Brew7Catalog) map[string]bool {
	sudoCasks := make(map[string]bool, len(casks))
	var unknown []string
	for _, c := range casks {
		if cat != nil {
			if meta, ok := cat.Casks[c.Name]; ok {
				if meta.NeedsSudo {
					sudoCasks[c.Name] = true
				}
				continue
			}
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

// fetchPool downloads all Homebrew formulae/casks with a sliding-window worker pool.
func fetchPool(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, pkgs []brewPkg) (timedOut, failed []string) {
	workers := sc.Config.FetchJobs
	if sc.SafeMode && workers > 3 {
		workers = 3
	}
	if workers > len(pkgs) {
		workers = len(pkgs)
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan brewPkg, len(pkgs))
	for _, p := range pkgs {
		jobs <- p
	}
	close(jobs)

	var (
		mu          sync.Mutex
		activeSince = make(map[string]time.Time)
		done        = 0
		timeoutD    = time.Duration(sc.Config.FetchTimeoutSec) * time.Second
	)

	updateProg := func() {
		names := make([]string, 0, len(activeSince))
		for k := range activeSince {
			names = append(names, k)
		}
		sort.Strings(names)
		sc.SetProgress(engine.Progress{
			Current: done,
			Total:   len(pkgs),
			Label:   "Downloading",
			Active:  names,
		})
		if len(names) > 0 {
			sc.SetActivity(fmt.Sprintf("Downloading %d/%d (%d active)", done, len(pkgs), len(names)))
		}
	}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range jobs {
				if ctx.Err() != nil {
					return
				}
				mu.Lock()
				activeSince[p.Name] = time.Now()
				updateProg()
				mu.Unlock()

				flag := "--formula"
				if p.Kind == "cask" {
					flag = "--cask"
				}
				sc.Logf("==> downloading %s (%s)", p.Name, p.Kind)
				started := time.Now()
				spec := runner.CmdSpec{
					Name:         brew.Bin,
					Args:         []string{"fetch", "--retry", flag, "--", p.Name},
					Env:          []string{"SUDO_ASKPASS=/usr/bin/false"},
					Timeout:      timeoutD,
					DisableStall: true,
					OnLine: func(line string) {
						sc.Log("[" + p.Name + "] " + line)
					},
				}
				res := sc.Runner.Run(ctx, spec)
				elapsed := time.Since(started)

				mu.Lock()
				delete(activeSince, p.Name)
				done++
				if res.Stalled {
					timedOut = append(timedOut, p.Name)
					sc.Logf("==> STALLED downloading %s after %ds", p.Name, sc.Config.StallSec)
				} else if res.TimedOut {
					timedOut = append(timedOut, p.Name)
					sc.Logf("==> TIMEOUT downloading %s after %ds", p.Name, sc.Config.FetchTimeoutSec)
				} else if res.ExitCode != 0 && ctx.Err() == nil {
					failed = append(failed, p.Name)
					tri := ClassifyBrewError(p.Name, p.Kind, res.Output, res.ExitCode)
					sc.Logf("==> download failed for %s (exit %d): %s", p.Name, res.ExitCode, tri.Summary)
				} else if elapsed >= 30*time.Second {
					sc.Logf("==> slow download: %s completed in %ds", p.Name, int(elapsed.Seconds()))
				}
				updateProg()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Strings(timedOut)
	sort.Strings(failed)
	return timedOut, failed
}

func runSudoCask(ctx context.Context, sc *engine.StepContext, brewBin, name string, args []string) runner.Result {
	if sc.Sudo != nil && sc.Sudo.IsTTY() {
		sc.Sudo.RefreshIfNeeded(ctx, os.Stdout)
	}
	validBefore := sc.Sudo != nil && sc.Sudo.Valid()
	if validBefore {
		var env []string
		if !sc.Config.BrewSudoReset {
			env = append(env, "HOMEBREW_SUDO_CHECKED=1")
		}
		res := sc.RunCmd(ctx, runner.CmdSpec{
			Name: brewBin,
			Args: args,
			Env:  env,
		})
		if sc.Sudo != nil && !sc.Sudo.Valid() {
			sc.Sudo.RecordMaybeReasked(name)
		}
		return res
	}
	if sc.Sudo == nil || !sc.Sudo.IsTTY() {
		sc.Warn(fmt.Sprintf("%s needs sudo (no terminal available)", name))
		sc.AddFix("brew " + strings.Join(args, " "))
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
