package main

import (
	"context"
	"fmt"
	"os"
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
		if err := runner.SendWebhookWithFormat(ctx, cfg.Hooks.WebhookURL, cfg.Hooks.WebhookFormat, payload); err != nil {
			fmt.Fprintf(os.Stderr, "macup: webhook warning: %s\n", runner.RedactSecrets(err.Error()))
		}
	}
}

func runPostRunHook(ctx context.Context, cfg *config.Config, r runner.Runner, payload runner.HookPayload) {
	if strings.TrimSpace(cfg.Hooks.PostRun) == "" {
		return
	}
	if err := runner.RunShellHook(ctx, r, cfg.Hooks.PostRun, payload); err != nil {
		fmt.Fprintf(os.Stderr, "macup: post_run hook warning: %s\n", runner.RedactSecrets(err.Error()))
	}
}

// daemonHooks keeps pre_run and post_run paired across one background tick.
type daemonHooks struct {
	cfg    *config.Config
	store  *state.Store
	runner runner.Runner
	ran    bool // pre_run ran this tick
	posted bool // post_run has followed it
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
	h.report(context.Background(), rec)
	return err
}

// report runs the post-run hooks and webhook for a saved background run.
func (h *daemonHooks) report(ctx context.Context, rec *state.RunRecord) {
	runPostHooks(ctx, h.cfg, h.runner, rec)
	h.posted = true
}

// close runs post_run when pre_run ran but the tick saved nothing to report.
func (h *daemonHooks) close(ctx context.Context) {
	if !h.ran || h.posted {
		return
	}
	h.posted = true
	runPostRunHook(ctx, h.cfg, h.runner, runner.HookPayload{
		Event: "post_run", Version: config.Version, Host: readHostName(), Result: "ok",
	})
}
