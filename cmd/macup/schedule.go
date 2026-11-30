package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// cmdSchedule manages the macOS LaunchAgent (`dev.macup.agent`).
func cmdSchedule(ctx context.Context, cfg *config.Config, store *state.Store, execRunner *runner.ExecRunner, fl cliFlags) int {
	sub := "status"
	sc := cfg.Schedule
	modeSet, everySet, atSet := false, false, false

	// Parse & validate schedule subcommand and options (--mode, --every, --at).
	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "status" || a == "install" || a == "pause" || a == "resume" || a == "uninstall" || a == "run-now":
			sub = a
		case a == "--mode":
			if i+1 >= len(fl.subArgs) {
				fmt.Fprintln(os.Stderr, "macup schedule: --mode requires 'off', 'prefetch', or 'smart-apply'")
				return 2
			}
			i++
			if !config.IsValidScheduleMode(fl.subArgs[i]) {
				fmt.Fprintf(os.Stderr, "macup schedule: invalid --mode %q (supported: off, prefetch, smart-apply)\n", fl.subArgs[i])
				return 2
			}
			sc.Mode = config.NormalizeScheduleMode(fl.subArgs[i])
			modeSet = true
		case strings.HasPrefix(a, "--mode="):
			val := strings.TrimPrefix(a, "--mode=")
			if !config.IsValidScheduleMode(val) {
				fmt.Fprintf(os.Stderr, "macup schedule: invalid --mode %q (supported: off, prefetch, smart-apply)\n", val)
				return 2
			}
			sc.Mode = config.NormalizeScheduleMode(val)
			modeSet = true
		case a == "--every":
			if i+1 >= len(fl.subArgs) {
				fmt.Fprintln(os.Stderr, "macup schedule: --every requires a positive hour interval (e.g. 6h)")
				return 2
			}
			i++
			hrs := parseEveryHours(fl.subArgs[i])
			if hrs <= 0 {
				fmt.Fprintf(os.Stderr, "macup schedule: invalid --every %q (expected e.g. 4h, 6h, 12h)\n", fl.subArgs[i])
				return 2
			}
			sc.IntervalHours = hrs
			sc.Hour = -1
			everySet = true
		case strings.HasPrefix(a, "--every="):
			val := strings.TrimPrefix(a, "--every=")
			hrs := parseEveryHours(val)
			if hrs <= 0 {
				fmt.Fprintf(os.Stderr, "macup schedule: invalid --every %q (expected e.g. 4h, 6h, 12h)\n", val)
				return 2
			}
			sc.IntervalHours = hrs
			sc.Hour = -1
			everySet = true
		case a == "--at":
			if i+1 >= len(fl.subArgs) {
				fmt.Fprintln(os.Stderr, "macup schedule: --at requires 24h time HH:MM (e.g. 08:30)")
				return 2
			}
			i++
			h, m, ok := parseClockHHMM(fl.subArgs[i])
			if !ok {
				fmt.Fprintf(os.Stderr, "macup schedule: invalid --at %q (expected 24h HH:MM, e.g. 08:30)\n", fl.subArgs[i])
				return 2
			}
			sc.Hour = h
			sc.Minute = m
			atSet = true
		case strings.HasPrefix(a, "--at="):
			val := strings.TrimPrefix(a, "--at=")
			h, m, ok := parseClockHHMM(val)
			if !ok {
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
		// Persist requested schedule flags into ~/.config/macup/config.toml so daemon/status stay in sync!
		if modeSet || everySet || atSet || sc.Mode != cfg.Schedule.Mode {
			if err := persistScheduleConfig(cfg.ConfigPath, sc); err != nil {
				fmt.Fprintf(os.Stderr, "macup schedule install: save config: %v\n", err)
				return 1
			}
			cfg.Schedule = sc
		}
		exePath, _ := os.Executable()
		stableBin := automate.ResolveStableBinaryPath(exePath)
		if err := automate.InstallAgent(ctx, execRunner, stableBin, sc, cfg.LogDir); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule install: %v\n", err)
			return 1
		}
		cadence := automate.FormatScheduleCadence(sc)
		lines := []string{
			okMark + " Installed LaunchAgent " + theme.Cyan.Render(automate.AgentLabel),
			theme.Dim.Render("Mode      ") + theme.Bold.Render(sc.Mode) + theme.Dim.Render(" ("+cadence+" · 15m fast-tick)"),
			theme.Dim.Render("Binary    ") + theme.Cyan.Render(state.ShortPath(stableBin)),
			theme.Dim.Render("Guards    ") + fmt.Sprintf("AC or >= %d%% · skip Low Power · disk >= %dGB · metered=%v · calls=%v",
				sc.MinBatteryPct, sc.MinFreeDiskGB, sc.SkipOnMetered, sc.SkipDuringCalls),
			theme.Dim.Render("Plist     ") + theme.Cyan.Render(state.ShortPath(automate.PlistPath())),
			theme.Dim.Render("Logs      ") + theme.Cyan.Render(state.ShortPath(filepath.Join(cfg.LogDir, "daemon.log"))),
			"",
			theme.Dim.Render("Manage    ") + theme.Cyan.Render("macup autopilot") +
				theme.Dim.Render(ui.SanitizeText(" · ", ascii)) + theme.Cyan.Render("macup schedule status") +
				theme.Dim.Render(ui.SanitizeText(" · ", ascii)) + theme.Cyan.Render("pause") +
				theme.Dim.Render(ui.SanitizeText(" · ", ascii)) + theme.Cyan.Render("uninstall"),
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Clock, "macup schedule install"), sc.Mode, lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0

	case "pause":
		if err := automate.PauseAgent(ctx, execRunner); err != nil {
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
		if err := automate.UninstallAgent(ctx, execRunner); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule uninstall: %v\n", err)
			return 1
		}
		fmt.Printf("%s Removed LaunchAgent %s.\n", okMark, automate.AgentLabel)
		return 0

	case "run-now":
		if err := automate.KickstartAgent(ctx, execRunner); err != nil {
			fmt.Fprintf(os.Stderr, "macup schedule run-now: %v (tip: run 'macup daemon --force' directly)\n", err)
			return 1
		}
		fmt.Printf("%s Triggered LaunchAgent %s in background.\n", okMark, automate.AgentLabel)
		return 0

	default:
		info := automate.InspectAgent(ctx, execRunner, cfg.LogDir, cfg.Schedule)
		guard := automate.EvaluateGuards(ctx, execRunner, cfg.Schedule)
		pending, _ := store.LoadPending()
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
		if info.StalePath {
			lines = append(lines, theme.YellowB.Render("Warning   ")+"Plist points inside Homebrew Cellar — run 'macup schedule install' to refresh")
		}
		if !nextRun.IsZero() && info.Loaded && !info.Paused {
			lines = append(lines, theme.Dim.Render("Next run  ")+nextRun.Format("15:04"))
		}
		if pending != nil && !pending.CheckedAt.IsZero() {
			lines = append(lines, theme.Dim.Render("Last scan ")+ui.SanitizeText(fmt.Sprintf("%s ago · %d pending (%d cached)",
				humanAge(time.Since(pending.CheckedAt)), pending.TotalPending, pending.PrefetchedCount), ascii))
		}
		if !info.Installed {
			lines = append(lines, "",
				theme.Dim.Render("Enable pre-warm (zero disruption):  ")+theme.Cyan.Render("macup schedule install --mode prefetch --every 6h"),
				theme.Dim.Render("Enable smart autopilot:             ")+theme.Cyan.Render("macup schedule install --mode smart-apply --every 6h"))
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

// applyScheduleMode atomically updates [schedule].mode in config.toml and synchronizes LaunchAgent state.
func applyScheduleMode(ctx context.Context, cfg *config.Config, r *runner.ExecRunner, mode string) error {
	if !config.IsValidScheduleMode(mode) {
		return fmt.Errorf("invalid autopilot mode %q (supported: off, prefetch, smart-apply)", mode)
	}
	norm := config.NormalizeScheduleMode(mode)
	if err := config.SetTOMLSectionString(cfg.ConfigPath, "schedule", "mode", norm); err != nil {
		return err
	}
	cfg.Schedule.Mode = norm

	if r == nil {
		return nil
	}
	info := automate.InspectAgent(ctx, r, cfg.LogDir, cfg.Schedule)
	if norm == "off" {
		if info.Installed && !info.Paused {
			return automate.PauseAgent(ctx, r)
		}
		return nil
	}
	if !info.Installed || info.StalePath {
		exePath, _ := os.Executable()
		return automate.InstallAgent(ctx, r, automate.ResolveStableBinaryPath(exePath), cfg.Schedule, cfg.LogDir)
	}
	if info.Paused || !info.Loaded {
		return automate.ResumeAgent(ctx, r)
	}
	return nil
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
			staged = append(staged, sc)
		}
		sort.Slice(staged, func(i, j int) bool { return staged[i].Token < staged[j].Token })
	}

	var quarantined []state.QuarantineEntry
	if ds != nil {
		for _, q := range ds.Quarantine {
			if q.Quarantined {
				quarantined = append(quarantined, q)
			}
		}
		sort.Slice(quarantined, func(i, j int) bool { return quarantined[i].Key < quarantined[j].Key })
	}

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
		lastStr = humanAge(now.Sub(pending.CheckedAt)) + " ago"
	}

	mode := config.NormalizeScheduleMode(cfg.Schedule.Mode)
	if !info.Installed && mode == "" {
		mode = "off"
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

func runPreHooks(ctx context.Context, cfg *config.Config, r runner.Runner, host string) {
	if strings.TrimSpace(cfg.Hooks.PreRun) == "" {
		return
	}
	if err := runner.RunShellHook(ctx, r, cfg.Hooks.PreRun, runner.HookPayload{
		Event:   "pre_run",
		Version: config.Version,
		Host:    host,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "macup: pre_run hook warning: %s\n", runner.RedactSecrets(err.Error()))
	}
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
		if err := runner.RunShellHook(ctx, r, cfg.Hooks.PostRun, payload); err != nil {
			fmt.Fprintf(os.Stderr, "macup: post_run hook warning: %s\n", runner.RedactSecrets(err.Error()))
		}
	}
	if len(rec.Failures) > 0 && strings.TrimSpace(cfg.Hooks.OnFailure) != "" {
		failPayload := payload
		failPayload.Event = "on_failure"
		if err := runner.RunShellHook(ctx, r, cfg.Hooks.OnFailure, failPayload); err != nil {
			fmt.Fprintf(os.Stderr, "macup: on_failure hook warning: %s\n", runner.RedactSecrets(err.Error()))
		}
	}
	if strings.TrimSpace(cfg.Hooks.WebhookURL) != "" {
		if err := runner.SendWebhookWithFormat(ctx, cfg.Hooks.WebhookURL, cfg.Hooks.WebhookFormat, payload); err != nil {
			fmt.Fprintf(os.Stderr, "macup: webhook warning: %s\n", runner.RedactSecrets(err.Error()))
		}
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
