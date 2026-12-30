package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// hookMarks configures post_run and on_failure hooks that append one line each.
func hookMarks(t *testing.T, cfg *config.Config) (post, onFailure func() []string) {
	t.Helper()
	dir := t.TempDir()
	read := func(name string) func() []string {
		return func() []string {
			data, _ := os.ReadFile(filepath.Join(dir, name))
			return nonEmptyLines(string(data))
		}
	}
	cfg.Hooks.PostRun = `echo "$MACUP_RESULT $MACUP_FAILURES" >> '` + filepath.Join(dir, "post") + `'`
	cfg.Hooks.OnFailure = `echo failed >> '` + filepath.Join(dir, "onfail") + `'`
	return read("post"), read("onfail")
}

func TestFailedPreRunStopsTheRun(t *testing.T) {
	cfg, store, brew, calls := newIsolatedRuntimeFixture(t)
	post, onFailure := hookMarks(t, cfg)
	cfg.Hooks.PreRun = "echo backup volume missing; exit 1"
	fl := cliFlags{only: "housekeeping", force: true, plain: true, noStay: true}

	var code int
	_, _ = captureStderr(t, func() int {
		code, _ = captureStdout(t, func() int {
			c, _ := runInteractivePipeline(context.Background(), cfg, store, runner.NewExecRunner(nil), brew, fl)
			return c
		})
		return code
	})
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if data, _ := os.ReadFile(calls); len(data) != 0 {
		t.Fatalf("brew ran after pre_run failed:\n%s", data)
	}
	rec, err := store.LoadRun(1)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Result != "failed" || len(rec.Failures) != 1 || rec.TotalChanges != 0 {
		t.Fatalf("record: %+v", rec)
	}
	wantAll(t, "failure", rec.Failures[0], "pre_run", "nothing was updated", "backup volume missing")
	if got := post(); len(got) != 1 || got[0] != "failed 1" {
		t.Fatalf("post_run = %v", got)
	}
	if len(onFailure()) != 1 {
		t.Fatalf("on_failure = %v", onFailure())
	}
	if _, err := os.Stat(store.PendingPath()); !os.IsNotExist(err) {
		t.Fatalf("a run that checked nothing wrote cached status: %v", err)
	}
}

func TestDaemonPreRunFailureIsRecordedOnce(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	post, onFailure := hookMarks(t, cfg)
	cfg.Hooks.PreRun = "exit 1"
	for range 2 {
		hooks := &daemonHooks{cfg: cfg, store: store, runner: runner.NewExecRunner(nil)}
		var err error
		_, _ = captureStderr(t, func() int { err = hooks.beforeApply(context.Background()); return 0 })
		if err == nil || !strings.Contains(err.Error(), "exit") {
			t.Fatalf("beforeApply = %v", err)
		}
		hooks.close(context.Background())
	}
	rec, err := store.LoadRun(1)
	if err != nil || rec.Trigger != "daemon" || rec.Result != "failed" {
		t.Fatalf("record: %+v %v", rec, err)
	}
	if n := len(store.ListRunFiles()); n != 1 {
		t.Fatalf("a repeating failure filled history with %d records", n)
	}
	if len(post()) != 2 || len(onFailure()) != 2 {
		t.Fatalf("post=%v onFailure=%v", post(), onFailure())
	}
}

func TestDaemonPairsPostRunWithPreRun(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	post, onFailure := hookMarks(t, cfg)
	cfg.Hooks.PreRun = "true"
	newHooks := func() *daemonHooks {
		return &daemonHooks{cfg: cfg, store: store, runner: runner.NewExecRunner(nil)}
	}
	ctx := context.Background()

	// A tick that changed nothing still closes what pre_run opened, once.
	quiet := newHooks()
	if err := quiet.beforeApply(ctx); err != nil {
		t.Fatal(err)
	}
	quiet.close(ctx)
	quiet.close(ctx)
	if got := post(); len(got) != 1 || got[0] != "ok 0" {
		t.Fatalf("post_run = %v", got)
	}

	recorded := newHooks()
	if err := recorded.beforeApply(ctx); err != nil {
		t.Fatal(err)
	}
	recorded.report(ctx, preRunFailureRecord(ctx, time.Now(), 1, context.Canceled))
	recorded.close(ctx)
	if got := post(); len(got) != 2 {
		t.Fatalf("post_run = %v", got)
	}

	newHooks().close(ctx) // pre_run never ran
	if len(post()) != 2 || len(onFailure()) != 1 {
		t.Fatalf("post=%v onFailure=%v", post(), onFailure())
	}
}

func TestFailedPreRunStopsTheTUIRun(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	post, onFailure := hookMarks(t, cfg)
	cfg.Hooks.PreRun = "exit 1"
	h := newUnifiedTUIHost(cfg, store, runner.NewExecRunner(nil), nil, unifiedTUIOptions{
		Fl: cliFlags{subcmd: "run"}, Mode: ui.ModeColor, Theme: ui.NewTheme(ui.ModeColor),
		Host: "test-host", MacOS: "15.4",
	})
	h.isTTY = func() bool { return false }
	h.loadConfig = func() (*config.Config, error) { return cfg, nil }
	h.buildSteps = func(_ context.Context, _ *config.Config, _ runner.Runner, _ *providers.BrewEnv) ([]*engine.Step, []providers.ProviderInfo) {
		return []*engine.Step{{ID: "brew-update", ShortName: "Homebrew", Name: "Homebrew", Lane: state.LaneBrew}}, nil
	}
	h.executeEngine = func(context.Context, engine.Options) *state.RunRecord {
		t.Error("the run went ahead after pre_run failed")
		return &state.RunRecord{Result: "ok"}
	}
	var rec *state.RunRecord
	_, _ = captureStderr(t, func() int {
		session, err := h.startRun(context.Background(), ui.LiveRunRequest{Mode: ui.RelaunchUpdate})
		if err != nil {
			t.Error(err)
			return 0
		}
		for range session.AuthEvents {
		}
		rec = <-session.ReadyCh
		<-session.EngDone
		return 0
	})
	if rec == nil || rec.Result != "failed" || len(rec.Failures) != 1 {
		t.Fatalf("record: %+v", rec)
	}
	if len(post()) != 1 || len(onFailure()) != 1 {
		t.Fatalf("post=%v onFailure=%v", post(), onFailure())
	}
	if _, err := os.Stat(store.PendingPath()); !os.IsNotExist(err) {
		t.Fatalf("a run that checked nothing wrote cached status: %v", err)
	}
}

func TestStagedAppUpdatesAreRecordedAndHooked(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	post, onFailure := hookMarks(t, cfg)
	cfg.Hooks.PreRun = "true"
	hooks := &daemonHooks{cfg: cfg, store: store, runner: runner.NewExecRunner(nil)}
	ctx := context.Background()
	if err := hooks.beforeApply(ctx); err != nil {
		t.Fatal(err)
	}
	applied := []state.Change{{Group: "Casks", Name: "lab", Old: "1.0", New: "1.1", Display: "lab 1.0 -> 1.1", AutoApplied: true}}
	recordStagedApply(ctx, store, hooks, time.Now(), applied, []string{"pad"})

	rec, err := store.LoadRun(1)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Trigger != "daemon" || rec.Result != "failed" || rec.TotalChanges != 1 || len(rec.Failures) != 1 {
		t.Fatalf("record: %+v", rec)
	}
	wantAll(t, "failure", rec.Failures[0], "pad", "rolled back")
	if len(rec.Steps) != 1 || len(rec.Steps[0].Changes) != 1 || rec.Autonomous == nil || len(rec.Autonomous.AutoApplied) != 1 {
		t.Fatalf("record does not show what changed: %+v", rec)
	}

	// A smart-apply run later in the same tick shares one post_run.
	hooks.report(ctx, preRunFailureRecord(ctx, time.Now(), 0, context.Canceled))
	hooks.close(ctx)
	if got := post(); len(got) != 1 || got[0] != "failed 2" {
		t.Fatalf("post_run = %v", got)
	}
	if len(onFailure()) != 1 {
		t.Fatalf("on_failure = %v", onFailure())
	}
}

func TestCheckIsNotComparedWithLiveRunDurations(t *testing.T) {
	cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
	fl := cliFlags{subcmd: "check", only: "housekeeping", force: true, jsonOut: true, noStay: true}
	_, out := captureStdout(t, func() int {
		code, _ := runInteractivePipeline(context.Background(), cfg, store, runner.NewExecRunner(nil), brew, fl)
		return code
	})
	if !strings.Contains(out, `"dry_run": true`) || strings.Contains(out, "est_total_secs") {
		t.Fatalf("check record:\n%s", out)
	}
}
