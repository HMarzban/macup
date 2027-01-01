package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// cmdSchedule manages the macOS LaunchAgent (`dev.macup.agent`).
func cmdSchedule(ctx context.Context, cfg *config.Config, store *state.Store, execRunner runner.Runner, fl cliFlags) int {
	execRunner = realRunner(execRunner)
	sub := "status"
	sc := cfg.Schedule
	modeSet, everySet, atSet := false, false, false

	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "status" || a == "install" || a == "pause" || a == "resume" || a == "uninstall" || a == "run-now":
			sub = a
		case a == "--mode" || strings.HasPrefix(a, "--mode="):
			val, ok := consumeFlagVal(fl.subArgs, &i, "--mode")
			if !ok {
				fmt.Fprintln(os.Stderr, "macup schedule: --mode requires 'off', 'prefetch', or 'smart-apply'")
				return 2
			}
			if err := cfg.Team.CheckMode(val); err != nil {
				fmt.Fprintln(os.Stderr, "macup schedule:", err)
				return 2
			}
			sc.Mode = config.NormalizeScheduleMode(val)
			modeSet = true
		case a == "--every" || strings.HasPrefix(a, "--every="):
			val, ok := consumeFlagVal(fl.subArgs, &i, "--every")
			if !ok {
				fmt.Fprintln(os.Stderr, "macup schedule: --every requires a positive hour interval (e.g. 6h)")
				return 2
			}
			hrs := parseEveryHours(val)
			if hrs <= 0 {
				fmt.Fprintf(os.Stderr, "macup schedule: invalid --every %q (expected e.g. 4h, 6h, 12h)\n", val)
				return 2
			}
			sc.IntervalHours = hrs
			sc.Hour = -1
			everySet = true
		case a == "--at" || strings.HasPrefix(a, "--at="):
			val, ok := consumeFlagVal(fl.subArgs, &i, "--at")
			if !ok {
				fmt.Fprintln(os.Stderr, "macup schedule: --at requires 24h time HH:MM (e.g. 08:30)")
				return 2
			}
			h, m, valid := parseClockHHMM(val)
			if !valid {
				fmt.Fprintf(os.Stderr, "macup schedule: invalid --at %q (expected 24h HH:MM, e.g. 08:30)\n", val)
				return 2
			}
			sc.Hour = h
			sc.Minute = m
			atSet = true
		default:
			fmt.Fprintf(os.Stderr, "macup schedule: unknown argument %q (try 'macup schedule --help')\n", a)
			return 2
		}
	}

	_, _, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	cols := termWidth()
	w := ui.StaticWidth(cols)
	okG, okSty := theme.StatusGlyph(state.StatusOK)
	okMark := okSty.Render(okG)

	switch sub {
	case "install":
		exePath, _ := os.Executable()
		stableBin := automate.ResolveStableBinaryPath(exePath)
		extraEnv, envWarns := automate.CaptureLaunchdEnv(os.Environ())
		if err := automate.InstallAgent(ctx, execRunner, stableBin, cfg.LogDir, extraEnv); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule install: %v\n", err)
			return 1
		}
		// Saved only now, so a failed install leaves the old schedule in force.
		if modeSet || everySet || atSet || sc.Mode != cfg.Schedule.Mode {
			if err := persistScheduleConfig(cfg.ConfigPath, sc); err != nil {
				fmt.Fprintf(os.Stderr, "macup schedule install: save config: %v\n", err)
				return 1
			}
			cfg.Schedule = sc
		}
		cadence := automate.FormatScheduleCadence(sc)
		lines := []string{
			okMark + " Installed LaunchAgent " + theme.Cyan.Render(automate.AgentLabel),
			theme.Dim.Render("Mode      ") + theme.Bold.Render(sc.Mode) + theme.Dim.Render(ui.SanitizeText(" ("+cadence+" · 15m fast-tick)", ascii)),
			theme.Dim.Render("Binary    ") + theme.Cyan.Render(state.ShortPath(stableBin)),
			theme.Dim.Render("Guards    ") + ui.SanitizeText(fmt.Sprintf("AC or >= %d%% · skip Low Power · disk >= %dGB · metered=%v · calls=%v",
				sc.MinBatteryPct, sc.MinFreeDiskGB, sc.SkipOnMetered, sc.SkipDuringCalls), ascii),
			theme.Dim.Render("Plist     ") + theme.Cyan.Render(state.ShortPath(automate.PlistPath())),
			theme.Dim.Render("Logs      ") + theme.Cyan.Render(state.ShortPath(filepath.Join(cfg.LogDir, "daemon.log"))),
		}
		for _, wMsg := range envWarns {
			lines = append(lines, theme.YellowB.Render("Warning   ")+ui.SanitizeText(runner.RedactSecrets(wMsg), ascii))
		}
		lines = append(lines,
			"",
			theme.Dim.Render("Manage    ")+theme.Cyan.Render("macup autopilot")+
				theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render("macup schedule status")+
				theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render("pause")+
				theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render("uninstall"),
		)
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Clock, "macup schedule install"), sc.Mode, lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0

	case "pause":
		if err := stopAgent(ctx, cfg, store, execRunner, automate.PauseAgent); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule pause: %v\n", err)
			return 1
		}
		fmt.Printf("%s Background schedule paused (run 'macup schedule resume' to re-enable).\n", okMark)
		return 0

	case "resume":
		if err := automate.ResumeAgent(ctx, execRunner); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule resume: %v\n", err)
			return 1
		}
		fmt.Printf("%s Background schedule resumed.\n", okMark)
		return 0

	case "uninstall":
		if err := stopAgent(ctx, cfg, store, execRunner, automate.UninstallAgent); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule uninstall: %v\n", err)
			return 1
		}
		fmt.Printf("%s Removed LaunchAgent %s.\n", okMark, automate.AgentLabel)
		printLeftoverPins(cfg, store, execRunner)
		return 0

	case "run-now":
		msg, err := runAgentNow(ctx, cfg, store, execRunner)
		if err != nil {
			tip := ""
			if cfg.Team.EffectiveMode(cfg.Schedule.Mode) != "off" {
				tip = " (tip: run 'macup daemon --force' directly)"
			}
			fmt.Fprintf(os.Stderr, "macup schedule run-now: %v%s\n", err, tip)
			return 1
		}
		fmt.Printf("%s %s (LaunchAgent %s).\n", okMark, msg, automate.AgentLabel)
		return 0

	default:
		info := automate.InspectAgent(ctx, execRunner, cfg.LogDir, cfg.Schedule)
		guard := automate.EvaluateGuards(ctx, execRunner, cfg.Schedule)
		pending, _ := store.LoadPending()
		if pending != nil {
			pending.Mode = cfg.Team.EffectiveMode(cfg.Schedule.Mode)
		}
		ds, _ := store.LoadDaemonState()
		nextRun := automate.NextScheduledRun(time.Now(), cfg.Schedule, ds)
		if fl.jsonOut {
			return printJSON(map[string]any{
				"agent":    info,
				"guards":   guard,
				"pending":  pending,
				"next_run": nextRun,
			})
		}
		stateStr := theme.Dim.Render("not installed")
		switch {
		case info.Installed && info.Paused:
			stateStr = theme.YellowB.Render("paused")
		case info.Installed && info.Loaded:
			stateStr = theme.GreenBold.Render("active") + theme.Dim.Render(ui.SanitizeText(fmt.Sprintf(" (%s · %s)", info.Mode, info.Schedule), ascii))
		case info.Installed:
			stateStr = theme.Yellow.Render("installed (not loaded)")
		}
		guardStr := theme.Green.Render("all clear")
		if !guard.Allowed {
			guardStr = theme.Yellow.Render("deferred: " + guard.Reason)
		} else if !guard.ApplyAllowed {
			guardStr = theme.Yellow.Render("prefetch-only: " + guard.ApplyReason)
		}
		lines := []string{
			theme.Dim.Render("Agent     ") + stateStr,
			theme.Dim.Render("Guards    ") + guardStr,
			theme.Dim.Render("Plist     ") + theme.Dim.Render(state.ShortPath(info.PlistPath)),
			theme.Dim.Render("Log       ") + theme.Dim.Render(state.ShortPath(info.LogPath)),
		}
		if info.BinaryWarning != "" {
			what, path, _ := strings.Cut(info.BinaryWarning, ": ")
			lines = append(lines,
				theme.YellowB.Render("Warning   ")+ui.SanitizeText(what, ascii),
				theme.Dim.Render("          "+ui.SanitizeText(path, ascii)),
				theme.Dim.Render("Fix       ")+theme.Cyan.Render("macup schedule install"))
		}
		if !nextRun.IsZero() && info.Loaded && !info.Paused {
			lines = append(lines, theme.Dim.Render("Next run  ")+nextRun.Format("15:04"))
		}
		if pending != nil && !pending.CheckedAt.IsZero() {
			lines = append(lines, theme.Dim.Render("Last scan ")+ui.SanitizeText(fmt.Sprintf("%s ago · %d pending (%d cached)",
				ui.HumanAge(time.Since(pending.CheckedAt)), pending.TotalPending, pending.PrefetchedCount), ascii))
		}
		if !info.Installed {
			lines = append(lines, "",
				theme.Dim.Render("Enable prefetch:     ")+theme.Cyan.Render("macup schedule install --mode prefetch --every 6h"))
			if !cfg.Team.PrefetchOnly {
				lines = append(lines, theme.Dim.Render("Enable smart apply:  ")+theme.Cyan.Render("macup schedule install --mode smart-apply --every 6h"))
			}
		} else {
			toggleAction := "pause"
			if info.Paused {
				toggleAction = "resume"
			}
			lines = append(lines, "",
				theme.Dim.Render("Actions   ")+theme.Cyan.Render("macup autopilot")+
					theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render("macup schedule run-now")+
					theme.Dim.Render(ui.SanitizeText(" · ", ascii))+theme.Cyan.Render(toggleAction))
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Clock, "macup schedule"), automate.AgentLabel, lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	}
}

func persistScheduleConfig(cfgPath string, sc config.ScheduleConfig) error {
	if err := config.SetTOMLSectionString(cfgPath, "schedule", "mode", config.NormalizeScheduleMode(sc.Mode)); err != nil {
		return err
	}
	if err := config.SetTOMLSectionInt(cfgPath, "schedule", "interval_hours", sc.IntervalHours); err != nil {
		return err
	}
	if err := config.SetTOMLSectionInt(cfgPath, "schedule", "hour", sc.Hour); err != nil {
		return err
	}
	return config.SetTOMLSectionInt(cfgPath, "schedule", "minute", sc.Minute)
}

// applyScheduleMode updates [schedule].mode in config.toml and the LaunchAgent.
// An agent that cannot be enabled leaves the mode as it was.
func applyScheduleMode(ctx context.Context, cfg *config.Config, r runner.Runner, mode string) error {
	if err := cfg.Team.CheckMode(mode); err != nil {
		return err
	}
	norm := config.NormalizeScheduleMode(mode)
	save := func(mode string) error {
		if err := config.SetTOMLSectionString(cfg.ConfigPath, "schedule", "mode", mode); err != nil {
			return err
		}
		cfg.Schedule.Mode = mode
		return nil
	}
	r = realRunner(r)
	if r == nil {
		return save(norm)
	}
	info := automate.InspectAgent(ctx, r, cfg.LogDir, cfg.Schedule)
	// A reinstall rewrites the captured environment, so only a broken agent gets one.
	if norm != "off" && (!info.Installed || automate.AgentBinaryWarning() != "") {
		exePath, _ := os.Executable()
		extraEnv, envWarns := automate.CaptureLaunchdEnv(os.Environ())
		for _, wMsg := range envWarns {
			fmt.Fprintf(os.Stderr, "macup schedule warning: %s\n", runner.RedactSecrets(wMsg))
		}
		if err := automate.InstallAgent(ctx, r, automate.ResolveStableBinaryPath(exePath), cfg.LogDir, extraEnv); err != nil {
			return err
		}
		return save(norm)
	}
	prev := cfg.Schedule.Mode
	if err := save(norm); err != nil {
		return err
	}
	if norm == "off" {
		if info.Installed && !info.Paused {
			store := state.NewStore(cfg.StateDir, cfg.LogDir, cfg.RunsKeep, cfg.LogsKeep)
			return stopAgent(ctx, cfg, store, r, automate.PauseAgent)
		}
		return nil
	}
	if info.Paused || !info.Loaded {
		if err := automate.ResumeAgent(ctx, r); err != nil {
			return errors.Join(err, save(prev))
		}
	}
	return nil
}

// printLeftoverPins names the formulae Homebrew still holds. A rollback pins
// what it restores, and that pin stays after macup is removed.
func printLeftoverPins(cfg *config.Config, store *state.Store, r runner.Runner) {
	if r == nil {
		return
	}
	brew, _, err := providers.FindBrew(cfg, r)
	if err != nil {
		return
	}
	ours, others := automate.PinsMacupMade(store, brew.Prefix)
	if len(ours) > 0 {
		fmt.Printf("Homebrew still holds what macup pinned. Release with: brew unpin %s\n", strings.Join(ours, " "))
	}
	if len(others) > 0 {
		fmt.Printf("Also pinned, possibly by you: %s (release only if you did not mean to hold them)\n", strings.Join(others, ", "))
	}
}

// realRunner turns a nil *ExecRunner back into a nil Runner.
func realRunner(r runner.Runner) runner.Runner {
	if er, ok := r.(*runner.ExecRunner); ok && er == nil {
		return nil
	}
	return r
}

// runAgentNow starts the background agent and asks it for a scan. Without the
// request it would exit quietly whenever no scan is due. Guards still apply.
func runAgentNow(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner) (string, error) {
	if cfg.Team.EffectiveMode(cfg.Schedule.Mode) == "off" {
		return "", errors.New("Autopilot is off, so nothing was triggered (turn it on with: macup autopilot prefetch)")
	}
	if err := store.UpdateDaemonState(func(ds *state.DaemonState) {
		ds.ScanRequestedAt = time.Now()
		ds.ResetBackoff()
	}); err != nil {
		return "", fmt.Errorf("cannot save the request: %w", err)
	}
	err := automate.KickstartAgent(ctx, r)
	// launchd holds back a restart soon after a pass, and the call times out.
	if errors.Is(err, automate.ErrLaunchctlTimeout) || errors.Is(err, context.DeadlineExceeded) {
		return "Request saved; the background agent starts the pass shortly", nil
	}
	if err != nil {
		return "", err
	}
	return triggeredMessage(cfg), nil
}

// stopAgent unloads the agent, which also kills a pass that is running. It holds
// the run lock so a tick cannot start meanwhile, and refuses while the agent is
// in the middle of one.
func stopAgent(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, stop func(context.Context, runner.Runner) error) error {
	lock, err := store.AcquireLock()
	if err == nil {
		defer lock.Release()
	} else if r != nil && automate.InspectAgent(ctx, r, cfg.LogDir).PID > 0 {
		return fmt.Errorf("the background agent is in the middle of a run; try again when it finishes (%v)", err)
	}
	return stop(ctx, r)
}

// buildAutopilotSnapshot assembles the decoupled pure-data UI snapshot for `macup autopilot` & Report [P].
func buildAutopilotSnapshot(ctx context.Context, cfg *config.Config, store *state.Store, r *runner.ExecRunner) ui.AutopilotSnapshot {
	now := time.Now()
	info := automate.InspectAgent(ctx, r, cfg.LogDir, cfg.Schedule)
	guard := automate.EvaluateGuards(ctx, r, cfg.Schedule, automate.ProbeOptions{SkipNetHead: true})
	pending, _ := store.LoadPending()
	rules, _ := store.LoadRules()
	ds, _ := store.LoadDaemonState()
	rollbacks := store.ListRollbacks()

	uiGuards := make([]ui.GuardRow, 0, len(guard.Rows))
	for _, gr := range guard.Rows {
		id := gr.ID
		if id == "activity" {
			id = "calls"
		}
		uiGuards = append(uiGuards, ui.GuardRow{
			ID:     id,
			Label:  gr.Label,
			Value:  gr.Detail,
			OK:     gr.Status == "ok",
			Detail: gr.Detail,
		})
	}

	var staged []state.StagedCask
	if ds != nil {
		for _, sc := range ds.StagedCasks {
			if !goneSince(pending, "cask", sc.Token, sc.StagedAt) {
				staged = append(staged, sc)
			}
		}
		sort.Slice(staged, func(i, j int) bool { return staged[i].Token < staged[j].Token })
	}

	quarantined := ds.ActiveQuarantined(now)

	nextStr := ""
	if nt := automate.NextScheduledRun(now, cfg.Schedule, ds); !nt.IsZero() && info.Loaded && !info.Paused {
		if nt.After(now) {
			nextStr = nt.Format("15:04")
		} else {
			nextStr = "due now"
		}
	}
	lastStr := ""
	if pending != nil && !pending.CheckedAt.IsZero() {
		lastStr = ui.HumanAge(now.Sub(pending.CheckedAt)) + " ago"
	}

	mode := config.NormalizeScheduleMode(cfg.Schedule.Mode)
	if !info.Installed && mode == "" {
		mode = "off"
	}
	if pending != nil {
		pending.Mode = mode
	}
	guardReason := guard.Reason
	if guardReason == "" && !guard.ApplyAllowed {
		guardReason = guard.ApplyReason
	}

	return ui.AutopilotSnapshot{
		Installed:    info.Installed,
		Loaded:       info.Loaded,
		Paused:       info.Paused,
		Mode:         mode,
		Cadence:      automate.FormatScheduleCadence(cfg.Schedule),
		NextRun:      nextStr,
		LastRun:      lastStr,
		GuardsClear:  guard.Allowed && guard.ApplyAllowed,
		GuardReason:  guardReason,
		Guards:       uiGuards,
		Staged:       staged,
		Rollbacks:    rollbacks,
		Quarantined:  quarantined,
		Pending:      pending,
		Rules:        rules,
		PinnedCount:  len(cfg.IgnoreCasks) + len(cfg.IgnoreApps) + len(cfg.IgnoreGoTools) + len(cfg.IgnoreMAS),
		NotifyPolicy: config.NormalizeNotifyPolicy(cfg.Schedule.NotifyPolicy),
		QuietHours:   cfg.Schedule.QuietStart + "-" + cfg.Schedule.QuietEnd,
		PlistPath:    info.PlistPath,
		LogPath:      info.LogPath,
	}
}

func parseEveryHours(s string) int {
	s = strings.TrimSpace(strings.ToLower(s))
	for _, suf := range []string{"hrs", "hr", "h"} {
		if strings.HasSuffix(s, suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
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
