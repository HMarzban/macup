package automate

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestStagedAppUpdatesAreSummarizedOnceADay(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	apps := filepath.Join(root, "Applications")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+apps)
	cfg := config.Default()
	cfg.Schedule.Mode = "smart-apply"
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.Local)

	stage := func(token, app string) {
		t.Helper()
		writeTxTestApp(t, filepath.Join(apps, app), "probe", "org.example."+token, "1.0.0")
		ds, err := store.LoadDaemonState()
		if err != nil {
			t.Fatal(err)
		}
		ds.LastScanAt = now.Add(-time.Minute)
		ds.StagedCasks[token] = state.StagedCask{
			Token: token, AppName: app, SafeAuto: true,
			OldVer: "1.0.0", NewVer: "1.0.1", ClosedSince: now.Add(-6 * time.Minute),
		}
		if err := store.SaveDaemonState(ds); err != nil {
			t.Fatal(err)
		}
	}
	r := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/fake/brew" && slices.Contains(spec.Args, "upgrade") {
			for _, a := range [][2]string{{"lab", "Lab.app"}, {"pad", "Pad.app"}, {"ink", "Ink.app"}} {
				if slices.Contains(spec.Args, a[0]) {
					writeTxTestApp(t, filepath.Join(apps, a[1]), "probe", "org.example."+a[0], "1.0.1")
				}
			}
		}
		return runner.Result{}, spec.Name == "/fake/brew"
	})
	var sent []Notification
	tick := func() TickResult {
		t.Helper()
		res := RunTick(t.Context(), TickDeps{
			Config: cfg, Store: store, Runner: r, BrewBin: "/fake/brew", BrewPrefix: filepath.Join(root, "homebrew"),
			Now: func() time.Time { return now },
			EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
				return GuardResult{Allowed: true, ApplyAllowed: true, Online: true}
			},
			SendNotify: func(_ context.Context, _ runner.Runner, n Notification, _ NotifierConfig) (bool, error) {
				sent = append(sent, n)
				return true, nil
			},
		})
		if res.ExitCode != 0 {
			t.Fatalf("tick: %+v", res)
		}
		return res
	}
	text := func(n Notification) string { return n.Title + " " + n.Subtitle + " " + n.Body }

	stage("lab", "Lab.app")
	if res := tick(); len(res.StagedApplied) != 1 {
		t.Fatalf("staged apply: %+v", res)
	}
	if len(sent) != 1 || !strings.Contains(text(sent[0]), "lab 1.0.1") {
		t.Fatalf("summary: %+v", sent)
	}
	now = now.Add(2 * time.Hour)
	stage("pad", "Pad.app")
	tick()
	if len(sent) != 1 {
		t.Fatalf("second summary on the same day: %+v", sent)
	}
	now = now.Add(23 * time.Hour)
	stage("ink", "Ink.app")
	tick()
	if len(sent) != 2 || !strings.Contains(text(sent[1]), "pad 1.0.1") || !strings.Contains(text(sent[1]), "ink 1.0.1") {
		t.Fatalf("next day's summary: %+v", sent)
	}
}
