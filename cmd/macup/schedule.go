package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// cmdStatus reads ~/.local/share/macup/pending.json in <1ms (zero network, zero subprocesses!).
func cmdStatus(cfg *config.Config, store *state.Store, fl cliFlags) int {
	p, err := store.LoadPending()
	if err != nil {
		p = &state.PendingStatus{Mode: cfg.Schedule.Mode}
	}

	if fl.prompt {
		if p.TotalPending <= 0 {
			return 0
		}
		arrow := "↑"
		if fl.plain {
			arrow = "^"
		}
		bang := ""
		if len(p.MajorBumps) > 0 || p.MacOSUpdates > 0 {
			bang = "!"
		}
		fmt.Printf("%s%d%s", arrow, p.TotalPending, bang)
		return 0
	}

	if fl.jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(p)
		return 0
	}

	if fl.md {
		fmt.Printf("# macup status (%d pending)\n\n", p.TotalPending)
		if p.CheckedAt.IsZero() {
			fmt.Println("No cached status yet. Run `macup daemon --mode prefetch` or `macup schedule install`.")
			return 0
		}
		fmt.Printf("- **Checked:** %s (%s ago, mode `%s`)\n", p.CheckedAt.Format("2006-01-02 15:04"), humanAge(time.Since(p.CheckedAt)), p.Mode)
		fmt.Printf("- **Pending:** %d total (%d formulae, %d casks, %d Sparkle, %d macOS)\n",
			p.TotalPending, len(p.OutdatedFormulae), len(p.OutdatedCasks), p.SparkleUpdates, p.MacOSUpdates)
		if p.PrefetchedCount > 0 {
			fmt.Printf("- **Pre-fetched in cache:** %d packages\n", p.PrefetchedCount)
		}
		if len(p.MajorBumps) > 0 {
			fmt.Printf("- **Major bumps:** %s\n", strings.Join(p.MajorBumps, ", "))
		}
		if len(p.DeferredRunning) > 0 {
			fmt.Printf("- **Deferred (running):** %s\n", strings.Join(p.DeferredRunning, ", "))
		}
		return 0
	}

	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	ascii := theme.IsASCII()
	var lines []string

	if p.CheckedAt.IsZero() {
		lines = append(lines,
			theme.Dim.Render("No background check cached yet."),
			"",
			theme.Dim.Render("Pre-warm now       ")+theme.Cyan.Render("macup daemon --mode prefetch --force"),
			theme.Dim.Render("Enable schedule    ")+theme.Cyan.Render("macup schedule install"),
		)
	} else {
		checked := fmt.Sprintf("%s ago (%s · %s)", humanAge(time.Since(p.CheckedAt)), p.CheckedAt.Format("15:04"), p.Mode)
		lines = append(lines, theme.Dim.Render("Last check    ")+checked)
		if p.SkippedReason != "" {
			lines = append(lines, theme.Dim.Render("Guard status  ")+theme.Yellow.Render("paused: "+p.SkippedReason))
		}
		if p.TotalPending == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, theme.Dim.Render("Updates       ")+gs.Render(g)+" "+theme.GreenBold.Render("Up to date (0 pending)"))
		} else {
			var parts []string
			if len(p.OutdatedFormulae) > 0 {
				parts = append(parts, fmt.Sprintf("%d formulae", len(p.OutdatedFormulae)))
			}
			if len(p.OutdatedCasks) > 0 {
				parts = append(parts, fmt.Sprintf("%d casks", len(p.OutdatedCasks)))
			}
			if p.SparkleUpdates > 0 {
				parts = append(parts, fmt.Sprintf("%d Sparkle", p.SparkleUpdates))
			}
			if p.MacOSUpdates > 0 {
				parts = append(parts, fmt.Sprintf("%d macOS", p.MacOSUpdates))
			}
			lines = append(lines, theme.Dim.Render("Pending       ")+theme.YellowB.Render(fmt.Sprintf("%d available", p.TotalPending))+theme.Dim.Render(" ("+strings.Join(parts, ", ")+")"))
			if p.PrefetchedCount > 0 {
				lines = append(lines, theme.Dim.Render("Pre-warmed    ")+theme.Green.Render(fmt.Sprintf("%d downloaded in cache", p.PrefetchedCount))+
					theme.Dim.Render(fmt.Sprintf(" · est apply ~%ds", p.EstApplySec)))
			}
			if len(p.MajorBumps) > 0 {
				lines = append(lines, theme.Dim.Render("Major bumps   ")+theme.YellowB.Render(strings.Join(p.MajorBumps, ", ")))
			}
			if len(p.DeferredRunning) > 0 {
				lines = append(lines, theme.Dim.Render("Running apps  ")+theme.Yellow.Render(strings.Join(p.DeferredRunning, ", ")))
			}
		}
		lines = append(lines, "",
			theme.Dim.Render("Shell prompt  ")+theme.Cyan.Render("$(macup status --prompt)")+
				theme.Dim.Render(ui.SanitizeText("  ·  Schedule: ", ascii))+theme.Cyan.Render("macup schedule status"))
	}

	meta := fmt.Sprintf("%d pending", p.TotalPending)
	bdr, col := theme.Border, theme.BorderFg
	if p.TotalPending > 0 {
		bdr, col = theme.BorderWarn, theme.BorderWarnC
	}
	fmt.Println()
	fmt.Println(ui.RenderTitledCard("macup status", meta, lines, termWidth()-1, 0, bdr, col, theme))
	return 0
}

// cmdSchedule manages the macOS LaunchAgent (`dev.macup.agent`).
func cmdSchedule(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, fl cliFlags) int {
	sub := "status"
	sc := cfg.Schedule

	// Parse schedule subcommand and options (--mode, --every, --at).
	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "status" || a == "install" || a == "pause" || a == "resume" || a == "uninstall" || a == "run-now":
			sub = a
		case a == "--mode" && i+1 < len(fl.subArgs):
			i++
			sc.Mode = fl.subArgs[i]
		case strings.HasPrefix(a, "--mode="):
			sc.Mode = strings.TrimPrefix(a, "--mode=")
		case a == "--every" && i+1 < len(fl.subArgs):
			i++
			if hrs := parseEveryHours(fl.subArgs[i]); hrs > 0 {
				sc.IntervalHours = hrs
				sc.Hour = -1
			}
		case strings.HasPrefix(a, "--every="):
			if hrs := parseEveryHours(strings.TrimPrefix(a, "--every=")); hrs > 0 {
				sc.IntervalHours = hrs
				sc.Hour = -1
			}
		case a == "--at" && i+1 < len(fl.subArgs):
			i++
			if h, m, ok := parseClockHHMM(fl.subArgs[i]); ok {
				sc.Hour = h
				sc.Minute = m
			}
		case strings.HasPrefix(a, "--at="):
			if h, m, ok := parseClockHHMM(strings.TrimPrefix(a, "--at=")); ok {
				sc.Hour = h
				sc.Minute = m
			}
		}
	}
	if sc.Mode != "safe-apply" {
		sc.Mode = "prefetch"
	}

	mode := detectRenderMode(fl)
	theme := ui.NewTheme(mode)
	ascii := theme.IsASCII()

	switch sub {
	case "install":
		binPath, _ := os.Executable()
		if resolved, err := filepath.EvalSymlinks(binPath); err == nil && resolved != "" {
			binPath = resolved
		}
		if err := automate.InstallAgent(ctx, r, binPath, sc, cfg.LogDir); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule install: %v\n", err)
			return 1
		}
		cadence := fmt.Sprintf("every %dh", sc.IntervalHours)
		if sc.Hour >= 0 {
			cadence = fmt.Sprintf("daily at %02d:%02d", sc.Hour, sc.Minute)
		}
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines := []string{
			gs.Render(g) + " Installed LaunchAgent " + theme.Cyan.Render(automate.AgentLabel),
			theme.Dim.Render("Mode      ") + theme.Bold.Render(sc.Mode) + theme.Dim.Render(" ("+cadence+")"),
			theme.Dim.Render("Guards    ") + fmt.Sprintf("AC or battery >= %d%% · skip Low Power · skip metered=%v · skip calls=%v",
				sc.MinBatteryPct, sc.SkipOnMetered, sc.SkipDuringCalls),
			theme.Dim.Render("Plist     ") + theme.Cyan.Render(state.ShortPath(automate.PlistPath())),
			theme.Dim.Render("Logs      ") + theme.Cyan.Render(state.ShortPath(filepath.Join(cfg.LogDir, "daemon.log"))),
			"",
			theme.Dim.Render("Manage    ") + theme.Cyan.Render("macup schedule status") +
				theme.Dim.Render(ui.SanitizeText(" · ", ascii)) + theme.Cyan.Render("macup schedule pause") +
				theme.Dim.Render(ui.SanitizeText(" · ", ascii)) + theme.Cyan.Render("macup schedule uninstall"),
		}
		fmt.Println()
		fmt.Println(ui.RenderTitledCard("macup schedule install", sc.Mode, lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
		return 0

	case "pause":
		if err := automate.PauseAgent(ctx, r); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule pause: %v\n", err)
			return 1
		}
		fmt.Println("✔ Background schedule paused (run 'macup schedule resume' to re-enable).")
		return 0

	case "resume":
		if err := automate.ResumeAgent(ctx, r); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule resume: %v\n", err)
			return 1
		}
		fmt.Println("✔ Background schedule resumed.")
		return 0

	case "uninstall":
		if err := automate.UninstallAgent(ctx, r); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule uninstall: %v\n", err)
			return 1
		}
		fmt.Println("✔ Removed LaunchAgent " + automate.AgentLabel + ".")
		return 0

	case "run-now":
		if err := automate.KickstartAgent(ctx, r); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule run-now: %v (tip: run 'macup daemon --force' directly)\n", err)
			return 1
		}
		fmt.Println("✔ Triggered LaunchAgent " + automate.AgentLabel + " in background.")
		return 0

	default:
		info := automate.InspectAgent(ctx, r, cfg.LogDir)
		guard := automate.EvaluateGuards(ctx, r, cfg.Schedule)
		pending, _ := store.LoadPending()
		if fl.jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(map[string]any{
				"agent":   info,
				"guards":  guard,
				"pending": pending,
			})
			return 0
		}
		stateStr := theme.Dim.Render("not installed")
		switch {
		case info.Installed && info.Paused:
			stateStr = theme.YellowB.Render("paused")
		case info.Installed && info.Loaded:
			stateStr = theme.GreenBold.Render("active") + theme.Dim.Render(fmt.Sprintf(" (%s · %s)", info.Mode, info.Schedule))
		case info.Installed:
			stateStr = theme.Yellow.Render("installed (not loaded)")
		}
		guardStr := theme.Green.Render("ready")
		if !guard.Allowed {
			guardStr = theme.Yellow.Render("deferred: " + guard.Reason)
		} else if guard.BatteryPct >= 0 {
			pwr := "AC"
			if !guard.OnAC {
				pwr = "battery"
			}
			guardStr += theme.Dim.Render(ui.SanitizeText(fmt.Sprintf(" (%s %d%% · online)", pwr, guard.BatteryPct), ascii))
		}
		lines := []string{
			theme.Dim.Render("Agent     ") + stateStr,
			theme.Dim.Render("Guards    ") + guardStr,
			theme.Dim.Render("Plist     ") + theme.Dim.Render(state.ShortPath(info.PlistPath)),
			theme.Dim.Render("Log       ") + theme.Dim.Render(state.ShortPath(info.LogPath)),
		}
		if pending != nil && !pending.CheckedAt.IsZero() {
			lines = append(lines, theme.Dim.Render("Last run  ")+fmt.Sprintf("%s ago · %d pending (%d cached)",
				humanAge(time.Since(pending.CheckedAt)), pending.TotalPending, pending.PrefetchedCount))
		}
		if !info.Installed {
			lines = append(lines, "",
				theme.Dim.Render("Enable pre-warm (zero disruption):  ")+theme.Cyan.Render("macup schedule install --mode prefetch --every 6h"),
				theme.Dim.Render("Enable safe auto-apply (CLI only):  ")+theme.Cyan.Render("macup schedule install --mode safe-apply --at 08:30"))
		} else {
			lines = append(lines, "",
				theme.Dim.Render("Actions   ")+theme.Cyan.Render("macup schedule run-now")+
					theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render("pause")+
					theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render("resume")+
					theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render("uninstall"))
		}
		meta := automate.AgentLabel
		fmt.Println()
		fmt.Println(ui.RenderTitledCard("macup schedule", meta, lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
		return 0
	}
}

// cmdDaemon runs a single autonomous background pass (invoked by launchd or manually).
func cmdDaemon(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, brew *providers.BrewEnv, fl cliFlags) int {
	daemonMode := cfg.Schedule.Mode
	force := fl.force
	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "--force":
			force = true
		case a == "--mode" && i+1 < len(fl.subArgs):
			i++
			daemonMode = fl.subArgs[i]
		case strings.HasPrefix(a, "--mode="):
			daemonMode = strings.TrimPrefix(a, "--mode=")
		}
	}
	if daemonMode != "safe-apply" {
		daemonMode = "prefetch"
	}

	lock, err := store.AcquireLock()
	if err != nil {
		// Another macup run is already active; exit quietly so launchd treats it cleanly.
		fmt.Printf("[%s] macup daemon: skipped (%v)\n", time.Now().Format(time.RFC3339), err)
		return 0
	}
	defer lock.Release()

	prevPending, _ := store.LoadPending()
	if !force {
		guard := automate.EvaluateGuards(ctx, execRunner, cfg.Schedule)
		if !guard.Allowed {
			fmt.Printf("[%s] macup daemon (%s): skipped by guard — %s\n", time.Now().Format(time.RFC3339), daemonMode, guard.Reason)
			if prevPending == nil {
				prevPending = &state.PendingStatus{}
			}
			prevPending.CheckedAt = time.Now()
			prevPending.Mode = daemonMode
			prevPending.SkippedReason = guard.Reason
			_ = store.SavePending(prevPending)
			return 0
		}
	}

	fmt.Printf("[%s] macup daemon starting (mode=%s)\n", time.Now().Format(time.RFC3339), daemonMode)

	var pending *state.PendingStatus
	if daemonMode == "prefetch" {
		pending = providers.RunPrefetchScan(ctx, cfg, execRunner, brew)
		_ = store.SavePending(pending)
		fmt.Printf("[%s] macup daemon prefetch complete: %d pending (%d cached)\n",
			time.Now().Format(time.RFC3339), pending.TotalPending, pending.PrefetchedCount)
	} else {
		// Safe-apply mode: run DAG with SafeMode=true (non-sudo CLI updates only + pre-fetch GUI casks).
		steps, _ := providers.BuildSteps(ctx, cfg, execRunner, brew)
		sel := make(map[string]bool, len(steps))
		for _, st := range steps {
			sel[st.ID] = true
		}
		estMap := store.LoadEstimates()
		runStart := time.Now()
		logFile, logPath, lerr := store.CreateLogFile(runStart)
		if lerr != nil {
			fmt.Fprintf(os.Stderr, "macup daemon: couldn't create log: %v\n", lerr)
			return 1
		}
		defer logFile.Close()

		shared := engine.NewSharedState()
		if brew != nil {
			shared.BrewBin = brew.Bin
			shared.BrewPrefix = brew.Prefix
		}
		rec := engine.Execute(ctx, engine.Options{
			Steps:      steps,
			Selected:   sel,
			Estimates:  estMap,
			Parallel:   true,
			MaxWorkers: cfg.MaxParallelSteps,
			SafeMode:   true,
			LogWriter:  logFile,
			Shared:     shared,
			Config:     cfg,
			Runner:     execRunner,
			RunStart:   runStart,
		})
		rec.Host = readHostName()
		rec.MacOS = readMacOSVersion()
		rec.LogPath = logPath
		rec.LogShort = state.ShortPath(logPath)
		rec.MDPath = state.ShortPath(store.LastMDPath())
		rec.DiskAfterKiB = state.FreeDiskKiB()

		summaryASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: false, CardMode: "auto"})
		fullASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: true, CardMode: "full"})
		mdReport := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true})
		_ = store.SaveRun(rec, summaryASCII, fullASCII, mdReport)
		runPostHooks(ctx, cfg, execRunner, rec)

		// Build remaining pending status from deferred casks, Sparkle, and macOS updates.
		pending = buildPendingFromRun(rec, "safe-apply")
		_ = store.SavePending(pending)
		fmt.Printf("[%s] macup daemon safe-apply complete: %d updated, %d pending\n",
			time.Now().Format(time.RFC3339), rec.TotalChanges, pending.TotalPending)
	}

	// Notify at most once per distinct pending count to prevent notification fatigue.
	if cfg.Schedule.NotifyOnUpdates && pending != nil && pending.TotalPending > 0 {
		prevCnt := 0
		if prevPending != nil {
			prevCnt = prevPending.TotalPending
		}
		if pending.TotalPending != prevCnt {
			msg := fmt.Sprintf("%d updates ready (%d cached) — run macup", pending.TotalPending, pending.PrefetchedCount)
			sendNotification("macup", msg)
		}
	}
	return 0
}

func buildPendingFromRun(rec *state.RunRecord, mode string) *state.PendingStatus {
	p := &state.PendingStatus{
		CheckedAt: time.Now(),
		Mode:      mode,
	}
	if rec == nil {
		return p
	}
	for _, st := range rec.Steps {
		for _, dc := range st.DeferredCasks {
			p.OutdatedCasks = append(p.OutdatedCasks, dc.Cask)
			if dc.Cached {
				p.PrefetchedCount++
			}
			if strings.Contains(strings.ToLower(dc.Reason), "running") {
				p.DeferredRunning = append(p.DeferredRunning, dc.Cask)
			}
			if state.IsMajorBump(dc.Old, dc.New) {
				p.MajorBumps = append(p.MajorBumps, dc.Cask)
			}
		}
		p.SparkleUpdates += len(st.SparkleUpdates)
		p.MacOSUpdates += len(st.MacOSUpdates)
	}
	p.TotalPending = len(p.OutdatedFormulae) + len(p.OutdatedCasks) + p.SparkleUpdates + p.MacOSUpdates
	p.EstApplySec = len(p.OutdatedCasks)*5 + len(p.OutdatedFormulae)*3
	return p
}

func runPreHooks(ctx context.Context, cfg *config.Config, r runner.Runner, host string) {
	if strings.TrimSpace(cfg.Hooks.PreRun) == "" {
		return
	}
	_ = runner.RunShellHook(ctx, r, cfg.Hooks.PreRun, runner.HookPayload{
		Event:   "pre_run",
		Version: config.Version,
		Host:    host,
	})
}

func runPostHooks(ctx context.Context, cfg *config.Config, r runner.Runner, rec *state.RunRecord) {
	if rec == nil {
		return
	}
	payload := runner.HookPayload{
		Event:       "post_run",
		Version:     rec.Version,
		Host:        rec.Host,
		Result:      rec.Result,
		DurationSec: rec.DurationSec,
		Changes:     rec.TotalChanges,
		Warnings:    rec.Warnings,
		Failures:    rec.Failures,
		LogPath:     rec.LogPath,
	}
	if strings.TrimSpace(cfg.Hooks.PostRun) != "" {
		_ = runner.RunShellHook(ctx, r, cfg.Hooks.PostRun, payload)
	}
	if len(rec.Failures) > 0 && strings.TrimSpace(cfg.Hooks.OnFailure) != "" {
		failPayload := payload
		failPayload.Event = "on_failure"
		_ = runner.RunShellHook(ctx, r, cfg.Hooks.OnFailure, failPayload)
	}
	if strings.TrimSpace(cfg.Hooks.WebhookURL) != "" {
		_ = runner.SendWebhook(ctx, cfg.Hooks.WebhookURL, payload)
	}
}

func parseEveryHours(s string) int {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimSuffix(s, "h")
	s = strings.TrimSuffix(s, "hr")
	s = strings.TrimSuffix(s, "hrs")
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func parseClockHHMM(s string) (hour, min int, ok bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}
