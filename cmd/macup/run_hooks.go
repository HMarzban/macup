package main

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// runPreHooks runs hooks.pre_run. An error means nothing may be changed.
func runPreHooks(ctx context.Context, cfg *config.Config, r runner.Runner, host string) error {
	if strings.TrimSpace(cfg.Hooks.PreRun) == "" {
		return nil
	}
	err := runner.RunShellHook(ctx, r, cfg.Hooks.PreRun, runner.HookPayload{
		Event:   "pre_run",
		Version: config.Version,
		Host:    host,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: pre_run hook failed, nothing was updated: %s\n", runner.RedactSecrets(err.Error()))
	}
	return err
}

// preRunFailureRecord is the saved outcome of a run that pre_run stopped.
func preRunFailureRecord(ctx context.Context, start time.Time, totalSteps int, err error) *state.RunRecord {
	message := "pre_run hook failed, nothing was updated: " + runner.RedactSecrets(err.Error())
	end := time.Now()
	rec := &state.RunRecord{
		Version: config.Version, Start: start, End: end, DurationSec: int(end.Sub(start).Seconds()),
		Result: "failed", TotalSteps: totalSteps,
		Steps: []state.StepRecord{{
			ID: "pre-run", Name: "pre_run hook", ShortName: "pre_run", Lane: state.LaneWrapup,
			Status: state.StatusFail, Summary: "hook failed",
			Problems: []state.Problem{{Severity: state.StatusFail, StepID: "pre-run", StepName: "pre_run hook", Message: message}},
		}},
		Warnings: []string{},
		Failures: []string{message},
	}
	if ctx.Err() != nil {
		rec.Result = "interrupted"
	}
	return rec
}

// markSkippedWrapUp records what a stopped run would otherwise have done at the
// end, so the report can say it did not happen.
func markSkippedWrapUp(cfg *config.Config, rec *state.RunRecord) {
	if rec.Result != "interrupted" {
		return
	}
	if cfg.AutoSnapshot && rec.SelectedSteps == rec.TotalSteps {
		rec.NotRun = append(rec.NotRun, "snapshot")
	}
	if strings.TrimSpace(cfg.Hooks.PostRun) != "" {
		rec.NotRun = append(rec.NotRun, "post_run hook")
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
	runPostRunHook(ctx, cfg, r, payload)
	if len(rec.Failures) > 0 && strings.TrimSpace(cfg.Hooks.OnFailure) != "" {
		failPayload := payload
		failPayload.Event = "on_failure"
		if err := runner.RunShellHook(ctx, r, cfg.Hooks.OnFailure, failPayload); err != nil {
			fmt.Fprintf(os.Stderr, "macup: on_failure hook warning: %s\n", runner.RedactSecrets(err.Error()))
		}
	}
	if strings.TrimSpace(cfg.Hooks.WebhookURL) != "" {
		if err := runner.SendWebhookWithFormat(ctx, cfg.Hooks.WebhookURL, cfg.Hooks.WebhookFormat, hideHome(payload)); err != nil {
			fmt.Fprintf(os.Stderr, "macup: webhook warning: %s\n", runner.RedactSecrets(err.Error()))
		}
	}
}

// hideHome writes the home folder, which holds the account name, as "~" in
// everything a webhook sends off the Mac.
func hideHome(p runner.HookPayload) runner.HookPayload {
	home, err := os.UserHomeDir()
	if err != nil || len(home) < 2 {
		return p
	}
	// The delimiter keeps /Users/ann from matching inside /Users/anna.
	re := regexp.MustCompile(regexp.QuoteMeta(home) + `([/\s:;,'")\]]|$)`)
	short := func(s string) string { return re.ReplaceAllString(s, "~${1}") }
	shortAll := func(in []string) []string {
		out := make([]string, len(in))
		for i, s := range in {
			out[i] = short(s)
		}
		return out
	}
	p.LogPath = short(p.LogPath)
	p.Warnings, p.Failures = shortAll(p.Warnings), shortAll(p.Failures)
	return p
}

func runPostRunHook(ctx context.Context, cfg *config.Config, r runner.Runner, payload runner.HookPayload) {
	if strings.TrimSpace(cfg.Hooks.PostRun) == "" {
		return
	}
	if err := runner.RunShellHook(ctx, r, cfg.Hooks.PostRun, payload); err != nil {
		fmt.Fprintf(os.Stderr, "macup: post_run hook warning: %s\n", runner.RedactSecrets(err.Error()))
	}
}

// daemonHooks runs one pre_run and one post_run around a background tick.
type daemonHooks struct {
	cfg     *config.Config
	store   *state.Store
	runner  runner.Runner
	ran     bool // pre_run ran this tick
	closed  bool
	records []*state.RunRecord // saved this tick
}

// beforeApply runs pre_run ahead of the tick's first change. A failure is saved
// and reported like any failed run.
func (h *daemonHooks) beforeApply(ctx context.Context) error {
	if strings.TrimSpace(h.cfg.Hooks.PreRun) == "" {
		return nil
	}
	start := time.Now()
	h.ran = true
	err := runPreHooks(ctx, h.cfg, h.runner, readHostName())
	if err == nil {
		return nil
	}
	rec := preRunFailureRecord(ctx, start, 0, err)
	rec.Trigger, rec.Host, rec.MacOS = "daemon", readHostName(), readMacOSVersion()
	// A hook that keeps failing must not push real runs out of the history.
	last, lastErr := h.store.LoadRun(1)
	if lastErr != nil || last.Trigger != "daemon" || !slices.Equal(last.Failures, rec.Failures) {
		persistRunRecord(h.store, rec, true)
	}
	h.report(ctx, rec)
	return err
}

// report queues a saved background run for the post-run hooks and webhook.
func (h *daemonHooks) report(_ context.Context, rec *state.RunRecord) {
	h.records = append(h.records, rec)
}

// close ends the tick: post_run, on_failure and the webhook run once for
// everything saved, and post_run still follows a pre_run that led to no record.
func (h *daemonHooks) close(ctx context.Context) {
	if h.closed {
		return
	}
	h.closed = true
	if len(h.records) > 0 {
		runPostHooks(ctx, h.cfg, h.runner, combineRuns(h.records))
		return
	}
	if h.ran {
		runPostRunHook(ctx, h.cfg, h.runner, runner.HookPayload{
			Event: "post_run", Version: config.Version, Host: readHostName(), Result: "ok",
		})
	}
}

// combineRuns sums the runs of one tick into the payload the hooks receive.
func combineRuns(records []*state.RunRecord) *state.RunRecord {
	all := *records[0]
	for _, rec := range records[1:] {
		all.TotalChanges += rec.TotalChanges
		all.DurationSec += rec.DurationSec
		all.Warnings = slices.Concat(all.Warnings, rec.Warnings)
		all.Notices = slices.Concat(all.Notices, rec.Notices)
		all.Failures = slices.Concat(all.Failures, rec.Failures)
		if rec.LogPath != "" {
			all.LogPath = rec.LogPath
		}
		if len(rec.Failures) > 0 || rec.Result == "interrupted" {
			all.Result = rec.Result
		}
	}
	return &all
}

// recordStagedApply saves what a background tick installed from the staged app
// queue, which no other run record covers.
func recordStagedApply(ctx context.Context, store *state.Store, hooks *daemonHooks, start time.Time, applied []state.Change, rolledBack []string) {
	if len(applied) == 0 && len(rolledBack) == 0 {
		return
	}
	end := time.Now()
	step := state.StepRecord{
		ID: "staged-apply", Name: "Staged app updates", ShortName: "Staged apps",
		Lane: state.LaneBrew, Status: state.StatusOK, Changes: applied,
		Summary: fmt.Sprintf("%d updated", len(applied)),
	}
	rec := &state.RunRecord{
		Version: config.Version, Trigger: "daemon", Start: start, End: end,
		DurationSec: int(end.Sub(start).Seconds()), Result: "ok",
		Host: readHostName(), MacOS: readMacOSVersion(),
		Warnings: []string{}, Failures: []string{}, TotalChanges: len(applied),
		Autonomous: &state.AutonomousSummary{AutoApplied: applied, RolledBack: rolledBack},
	}
	for _, token := range rolledBack {
		message := token + ": the update failed its health check and was rolled back"
		step.Status, rec.Result = state.StatusFail, "failed"
		step.Problems = append(step.Problems, state.Problem{Severity: state.StatusFail, StepID: step.ID, StepName: step.Name, Message: message})
		rec.Failures = append(rec.Failures, message)
	}
	rec.Steps = []state.StepRecord{step}
	persistRunRecord(store, rec, true)
	hooks.report(ctx, rec)
}
