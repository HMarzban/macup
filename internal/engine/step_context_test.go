package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestStepContextSanitizationPendingUpdatesAndNeutralDir(t *testing.T) {
	secretTok := "ghp_1234567890abcdefghij1234567890"
	secretURL := "https://alice:topsecretpass99@registry.example.com/pkg"
	secretEnv := "AWS_SECRET_ACCESS_KEY=myawssecretvalue1234567890"

	neutralDir := t.TempDir()
	explicitDir := t.TempDir()

	var (
		dirMu      sync.Mutex
		captured   = make(map[string]string)
		fakeRunner = &stubRunner{
			fn: func(_ int, spec runner.CmdSpec) runner.Result {
				dirMu.Lock()
				captured[spec.Name] = spec.Dir
				dirMu.Unlock()
				return runner.Result{ExitCode: 0}
			},
		}
	)

	var gotNeutralForDefault, gotNeutralForPreserve string
	steps := []*Step{
		{
			ID: "sanitized-default-cwd", ShortName: "Sanitized", Lane: state.LaneToolchains,
			PreserveCWD: false,
			Run: func(ctx context.Context, sc *StepContext) {
				gotNeutralForDefault = sc.NeutralWorkDir()
				sc.RunCmd(ctx, runner.CmdSpec{Name: "default-cmd"})
				sc.RunCmd(ctx, runner.CmdSpec{Name: "explicit-cmd", Dir: explicitDir})

				sc.AddChange(state.Change{
					Group: "\x1b[31mFormulae\x1b[0m",
					Name:  "tool\x07\x7f",
					Old:   "\x1b]52;c;YWJj\x071.0.0",
					New:   "2.0.0\x1b[32m\u009b",
					URL:   secretURL,
				})
				sc.AddCurrent("cli\x1b[32m", "1.2.3 "+secretTok)
				sc.AddDetail("detail \x1b[33mline\x00\twith\nnewline " + secretEnv)
				sc.AddFix("run \x1b[1mfix\x1b[0m " + secretTok)
				sc.AddFix("run \x1b[1mfix\x1b[0m " + secretTok) // duplicate ignored
				sc.AddFix("   \x07\x1b[0m   ")                  // empty after sanitize ignored
				sc.AddHealth("key\x1b[31m", "val "+secretURL)

				sc.AddPendingUpdates(2)
				sc.AddPendingUpdates(0)
				sc.AddPendingUpdates(-5)
				sc.AddPendingUpdates(3)
				sc.OK("done")
			},
		},
		{
			ID: "preserve-cwd-step", ShortName: "PreserveCWD", Lane: state.LaneToolchains,
			PreserveCWD: true,
			Run: func(ctx context.Context, sc *StepContext) {
				gotNeutralForPreserve = sc.NeutralWorkDir()
				sc.RunCmd(ctx, runner.CmdSpec{Name: "preserved-cmd"})
				sc.OK("done")
			},
		},
	}

	rec := Execute(context.Background(), Options{
		Steps: steps, Parallel: true, MaxWorkers: 2, NeutralDir: neutralDir,
		Config: config.Default(), Runner: fakeRunner,
	})
	if rec.Result != "ok" {
		t.Fatalf("unexpected run result %s: %v", rec.Result, rec.Failures)
	}

	if gotNeutralForDefault != neutralDir || gotNeutralForPreserve != "" {
		t.Errorf("NeutralWorkDir default=%q (want %q), preserve=%q (want empty)", gotNeutralForDefault, neutralDir, gotNeutralForPreserve)
	}
	if captured["default-cmd"] != neutralDir || captured["explicit-cmd"] != explicitDir || captured["preserved-cmd"] != "" {
		t.Errorf("unexpected captured Dir values: %+v", captured)
	}

	regularFile := filepath.Join(neutralDir, "not-a-dir")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := (&StepContext{NeutralDir: regularFile}).NeutralWorkDir(); got != "" {
		t.Errorf("expected empty NeutralWorkDir for regular file, got %q", got)
	}
	if got := (&StepContext{NeutralDir: filepath.Join(neutralDir, "missing")}).NeutralWorkDir(); got != "" {
		t.Errorf("expected empty NeutralWorkDir for missing dir, got %q", got)
	}

	st := rec.Steps[0]
	if st.PendingUpdates != 5 || len(st.Changes) != 1 {
		t.Fatalf("PendingUpdates=%d len(Changes)=%d, want 5 and 1", st.PendingUpdates, len(st.Changes))
	}
	ch := st.Changes[0]
	if ch.Group != "Formulae" || ch.Name != "tool" || ch.Old != "1.0.0" || ch.New != "2.0.0" || strings.ContainsAny(ch.New, "\x1b\u009b") {
		t.Errorf("unexpected sanitized Change: %+v", ch)
	}
	if ch.Display != "tool 1.0.0 -> 2.0.0" || !ch.MajorBump {
		t.Errorf("unexpected Display/MajorBump: %q / %v", ch.Display, ch.MajorBump)
	}
	if strings.Contains(ch.URL, "topsecretpass99") {
		t.Errorf("Change.URL leaked secret: %q", ch.URL)
	}
	if len(st.Current) != 1 || st.Current[0].Name != "cli" || strings.Contains(st.Current[0].Version, secretTok) {
		t.Errorf("unexpected sanitized Current: %+v", st.Current)
	}
	if len(st.Details) != 1 || strings.ContainsAny(st.Details[0], "\x1b\x00") || strings.Contains(st.Details[0], "myawssecretvalue1234567890") || !strings.Contains(st.Details[0], "\twith\nnewline") {
		t.Errorf("unexpected sanitized Detail: %q", st.Details)
	}
	if len(st.FixHints) != 1 || strings.Contains(st.FixHints[0], secretTok) || strings.Contains(st.FixHints[0], "\x1b") {
		t.Errorf("unexpected sanitized FixHints: %+v", st.FixHints)
	}
	if len(st.Health) != 1 || st.Health[0].Key != "key" || strings.Contains(st.Health[0].Value, "topsecretpass99") {
		t.Errorf("unexpected sanitized Health: %+v", st.Health)
	}
}

func TestStepTimeoutAndOptionsStepTimeout(t *testing.T) {
	t.Run("step_timeout_isolates_failure_from_sibling", func(t *testing.T) {
		hungTimedOut := make(chan struct{})
		steps := []*Step{
			{
				ID: "hung", ShortName: "Hung", Lane: state.LaneToolchains,
				Timeout: 40 * time.Millisecond,
				Run: func(ctx context.Context, sc *StepContext) {
					select {
					case <-ctx.Done():
						close(hungTimedOut)
					case <-time.After(2 * time.Second):
						sc.OK("should have timed out")
					}
				},
			},
			{
				ID: "sibling", ShortName: "Sibling", Lane: state.LaneToolchains,
				Run: func(ctx context.Context, sc *StepContext) {
					select {
					case <-hungTimedOut:
						if ctx.Err() != nil {
							sc.Fail("sibling context unexpectedly cancelled: " + ctx.Err().Error())
							return
						}
						sc.OK("sibling survived")
					case <-time.After(2 * time.Second):
						sc.Fail("timed out waiting for hung step")
					}
				},
			},
			{
				ID: "hard-child", ShortName: "HardChild", Lane: state.LaneWrapup,
				HardDependsOn: []string{"hung"},
				Run:           func(_ context.Context, sc *StepContext) { sc.OK("must not run") },
			},
		}

		rec := Execute(context.Background(), Options{
			Steps: steps, Parallel: true, MaxWorkers: 4, Config: config.Default(), Runner: &stubRunner{},
		})
		if rec.Result != "failed" {
			t.Fatalf("RunRecord.Result = %q, want %q (not interrupted)", rec.Result, "failed")
		}
		if len(rec.InterruptedIn) != 0 {
			t.Errorf("InterruptedIn = %v, want empty", rec.InterruptedIn)
		}
		byID := stepsByID(rec)
		hung := byID["hung"]
		if hung.Status != state.StatusFail || !strings.Contains(hung.Summary, "timed out after 40ms") {
			t.Errorf("hung record = status:%s summary:%q, want fail / timed out after 40ms", hung.Status, hung.Summary)
		}
		if len(hung.Problems) != 1 || hung.Problems[0].Severity != state.StatusFail || hung.Problems[0].Message != hung.Summary {
			t.Errorf("unexpected hung Problems: %+v", hung.Problems)
		}
		if byID["sibling"].Status != state.StatusOK {
			t.Errorf("sibling status = %s, want ok", byID["sibling"].Status)
		}
		if byID["hard-child"].Status != state.StatusSkip || byID["hard-child"].Summary != "skipped (hung failed)" {
			t.Errorf("hard-child = %s / %q, want skip / skipped (hung failed)", byID["hard-child"].Status, byID["hard-child"].Summary)
		}
	})

	t.Run("options_step_timeout_fallback_and_step_override", func(t *testing.T) {
		defaultTimedOut := make(chan struct{})
		steps := []*Step{
			{
				ID: "uses-default", ShortName: "Default", Lane: state.LaneToolchains,
				Run: func(ctx context.Context, sc *StepContext) {
					select {
					case <-ctx.Done():
						close(defaultTimedOut)
					case <-time.After(2 * time.Second):
						sc.OK("should have timed out")
					}
				},
			},
			{
				ID: "overrides-longer", ShortName: "Override", Lane: state.LaneToolchains,
				Timeout: 2 * time.Second,
				Run: func(ctx context.Context, sc *StepContext) {
					select {
					case <-defaultTimedOut:
						if ctx.Err() != nil {
							sc.Fail("override step cancelled early: " + ctx.Err().Error())
							return
						}
						sc.OK("override ok")
					case <-ctx.Done():
						sc.Fail("override step hit context deadline prematurely")
					}
				},
			},
		}

		rec := Execute(context.Background(), Options{
			Steps:       steps,
			Parallel:    true,
			MaxWorkers:  2,
			StepTimeout: 40 * time.Millisecond,
			Config:      config.Default(),
			Runner:      &stubRunner{},
		})
		if rec.Result != "failed" {
			t.Fatalf("RunRecord.Result = %q, want failed", rec.Result)
		}
		byID := stepsByID(rec)
		if byID["uses-default"].Status != state.StatusFail || !strings.Contains(byID["uses-default"].Summary, "timed out after 40ms") {
			t.Errorf("uses-default = %s / %q, want fail / timed out after 40ms", byID["uses-default"].Status, byID["uses-default"].Summary)
		}
		if byID["overrides-longer"].Status != state.StatusOK {
			t.Errorf("overrides-longer status = %s (%q), want ok", byID["overrides-longer"].Status, byID["overrides-longer"].Summary)
		}
	})

	t.Run("safemode_default_ceiling_and_parent_cancel_precedence", func(t *testing.T) {
		var gotSafeDeadline time.Time
		var hasSafeDeadline, hasInteractiveDeadline bool

		Execute(context.Background(), Options{
			Steps: []*Step{{
				ID: "safe-default", ShortName: "SafeDef", Lane: state.LaneToolchains, Autonomy: AutonomySafe,
				Run: func(ctx context.Context, sc *StepContext) {
					gotSafeDeadline, hasSafeDeadline = ctx.Deadline()
					sc.OK("ok")
				},
			}},
			SafeMode: true,
			Config:   config.Default(),
			Runner:   &stubRunner{},
		})
		if !hasSafeDeadline {
			t.Fatalf("expected SafeMode step with zero timeout to receive default deadline")
		}
		rem := time.Until(gotSafeDeadline)
		if rem <= defaultSafeModeStepTimeout-10*time.Second || rem > defaultSafeModeStepTimeout {
			t.Errorf("SafeMode default deadline remaining = %v, want ~%v", rem, defaultSafeModeStepTimeout)
		}

		Execute(context.Background(), Options{
			Steps: []*Step{{
				ID: "interactive-default", ShortName: "IntDef", Lane: state.LaneToolchains,
				Run: func(ctx context.Context, sc *StepContext) {
					_, hasInteractiveDeadline = ctx.Deadline()
					sc.OK("ok")
				},
			}},
			Config: config.Default(),
			Runner: &stubRunner{},
		})
		if hasInteractiveDeadline {
			t.Errorf("expected interactive step with no timeout configured to have no deadline")
		}

		if got := formatStepTimeout(15 * time.Minute); got != "15m0s" {
			t.Errorf("formatStepTimeout(15m) = %q, want 15m0s", got)
		}
		if got := formatStepTimeout(1500 * time.Millisecond); got != "2s" {
			t.Errorf("formatStepTimeout(1500ms) = %q, want 2s", got)
		}
		if got := formatStepTimeout(40 * time.Millisecond); got != "40ms" {
			t.Errorf("formatStepTimeout(40ms) = %q, want 40ms", got)
		}

		parentCtx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{})
		go func() {
			<-started
			cancel()
		}()
		rec := Execute(parentCtx, Options{
			Steps: []*Step{{
				ID: "cancel-me", ShortName: "CancelMe", Lane: state.LaneToolchains,
				Timeout: 5 * time.Second,
				Run: func(ctx context.Context, sc *StepContext) {
					close(started)
					<-ctx.Done()
				},
			}},
			Config: config.Default(),
			Runner: &stubRunner{},
		})
		if rec.Result != "interrupted" || rec.Steps[0].Summary != "interrupted" {
			t.Errorf("parent cancel got result=%q summary=%q, want interrupted/interrupted", rec.Result, rec.Steps[0].Summary)
		}
	})
}

func TestStepContextSanitizesNotesProblemsActivityHeadlineAndLogs(t *testing.T) {
	secretTok := "ghp_1234567890abcdefghij1234567890"
	secretURL := "https://alice:topsecretpass99@registry.example.com/pkg"
	secretEnv := "AWS_SECRET_ACCESS_KEY=myawssecretvalue1234567890"

	var logBuf bytes.Buffer
	events := make(chan Event, 64)

	steps := []*Step{{
		ID: "sanitize-all", ShortName: "SanitizeAll", Lane: state.LaneToolchains,
		Run: func(_ context.Context, sc *StepContext) {
			sc.Note("note \x1b[31mred\x1b[0m \x1b]52;c;YWJj\x07\x00\x07\r\x7f\u009b \x1b[33m" + secretTok + "\x1b[0m")
			sc.Warn("warn \x1b[33mamber\x1b[0m \x1b]0;title\x07\u009d " + secretURL)
			sc.Fail("fail \x1b[1merr\x1b[0m\x00\x7f " + secretEnv)
			sc.SetActivity("act \x1b[36mspin\x1b[0m\x1b]52;c;YWJj\x07\r\u009b " + secretTok)
			sc.SetHeadline("  \x1b[32mheadline\x1b[0m\x07\u009b " + secretURL + "  ")
			sc.SetHeadline("   \x1b[31m\x07\x7f\u009b   ") // empty after sanitize must not clobber headline
			sc.Log("log \x1b[35mline\x1b[0m\x00\x07\r\x7f\u009b\tkeep\nline2 " + secretTok + " " + secretEnv)
		},
	}}

	rec := Execute(context.Background(), Options{
		Steps:     steps,
		LogWriter: &logBuf,
		Events:    events,
		Config:    config.Default(),
		Runner:    &stubRunner{},
	})
	close(events)

	var activities, logEvents []string
	for ev := range events {
		switch ev.Kind {
		case EventStepActivity:
			activities = append(activities, ev.Activity)
		case EventStepLog:
			logEvents = append(logEvents, ev.LogLine)
		}
	}

	assertClean := func(label, s string) {
		t.Helper()
		for _, bad := range []string{"\x1b", "\x00", "\x07", "\r", "\x7f", "\u009b", "\u009d", "YWJj", secretTok, "topsecretpass99", "myawssecretvalue1234567890"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s leaked forbidden substring %q in %q", label, bad, s)
			}
		}
	}

	st := rec.Steps[0]
	if len(st.Notes) != 1 || !strings.Contains(st.Notes[0], "note red") || !strings.Contains(st.Notes[0], "[REDACTED") {
		t.Fatalf("unexpected sanitized Notes: %+v", st.Notes)
	}
	assertClean("Note", st.Notes[0])

	if len(st.Problems) != 2 {
		t.Fatalf("expected 2 Problems (warn+fail), got %+v", st.Problems)
	}
	if st.Problems[0].Severity != state.StatusWarn || !strings.Contains(st.Problems[0].Message, "warn amber") || !strings.Contains(st.Problems[0].Message, "[REDACTED]") {
		t.Errorf("unexpected sanitized Warn problem: %+v", st.Problems[0])
	}
	assertClean("Warn", st.Problems[0].Message)
	if st.Problems[1].Severity != state.StatusFail || !strings.Contains(st.Problems[1].Message, "fail err") || !strings.Contains(st.Problems[1].Message, "[REDACTED]") {
		t.Errorf("unexpected sanitized Fail problem: %+v", st.Problems[1])
	}
	assertClean("Fail", st.Problems[1].Message)

	if !strings.Contains(st.Summary, "headline") || !strings.Contains(st.Summary, "[REDACTED]") {
		t.Errorf("unexpected sanitized Summary (SetHeadline): %q", st.Summary)
	}
	assertClean("SetHeadline", st.Summary)

	if len(activities) != 1 || !strings.Contains(activities[0], "act spin") || !strings.Contains(activities[0], "[REDACTED") {
		t.Fatalf("unexpected sanitized Activity events: %+v", activities)
	}
	assertClean("SetActivity", activities[0])

	if len(st.LogLines) == 0 || len(logEvents) == 0 {
		t.Fatalf("expected LogLines and EventStepLog entries, got %d / %d", len(st.LogLines), len(logEvents))
	}
	lastLog := st.LogLines[len(st.LogLines)-1]
	if !strings.Contains(lastLog, "log line\tkeep\nline2") || !strings.Contains(lastLog, "[REDACTED") {
		t.Errorf("unexpected sanitized Log line: %q", lastLog)
	}
	for _, ln := range st.LogLines {
		assertClean("StepRecord.LogLines", ln)
	}
	for _, ln := range logEvents {
		assertClean("EventStepLog", ln)
	}
	assertClean("Options.LogWriter", logBuf.String())
}

func TestStepContextSanitizesMacOSSparkleAndDeferredRecords(t *testing.T) {
	secretTok := "ghp_1234567890abcdefghij1234567890"
	secretURL := "https://alice:topsecretpass99@updates.example.com/appcast.xml"
	origBundleIDs := []string{"com.example.\x1b[31mapp\x1b[0m", "com.example.helper\x07 " + secretTok}

	steps := []*Step{{
		ID: "sanitize-records", ShortName: "Records", Lane: state.LaneSystem,
		Run: func(_ context.Context, sc *StepContext) {
			sc.AddMacOSUpdate(state.MacOSUpdate{
				Name:    "\x1b[31mmacOS Sequoia\x1b[0m\x07",
				Label:   "macOS-15.4\x00\u009b " + secretTok,
				Version: "15.4\x1b]52;c;YWJj\x07",
			})
			sc.AddSparkleUpdate(state.SparkleUpdate{
				AppName:      "\x1b[32mDemoApp\x1b[0m\r",
				BundleID:     "com.demo.app\x7f",
				Current:      "1.0\x07",
				Latest:       "2.0\u009b",
				FeedURL:      secretURL,
				DownloadURL:  "https://bob:anotherpass88@dl.example.com/app.dmg\x1b[0m",
				HomebrewCask: "demo-app\x00",
			})
			sc.AddDeferredCask(state.DeferredCask{
				Cask:        "\x1b[33mcursor\x1b[0m",
				Kind:        "cask\x07",
				AppName:     "Cursor\x1b]0;evil\x07.app",
				Old:         "1.0\x00",
				New:         "2.0\u009b",
				Reason:      "running app \x1b[31m" + secretTok + "\x1b[0m",
				Replacement: "cursor-next\x7f",
				MinMacOS:    "15.0\r",
				BundleIDs:   origBundleIDs,
			})
			sc.OK("done")
		},
	}}

	rec := Execute(context.Background(), Options{
		Steps:  steps,
		Config: config.Default(),
		Runner: &stubRunner{},
	})

	assertClean := func(label, s string) {
		t.Helper()
		for _, bad := range []string{"\x1b", "\x00", "\x07", "\r", "\x7f", "\u009b", "YWJj", secretTok, "topsecretpass99", "anotherpass88"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s leaked forbidden substring %q in %q", label, bad, s)
			}
		}
	}

	st := rec.Steps[0]
	if len(st.MacOSUpdates) != 1 {
		t.Fatalf("expected 1 MacOSUpdate, got %d", len(st.MacOSUpdates))
	}
	m := st.MacOSUpdates[0]
	if m.Name != "macOS Sequoia" || m.Version != "15.4" || !strings.Contains(m.Label, "[REDACTED") {
		t.Errorf("unexpected sanitized MacOSUpdate: %+v", m)
	}
	assertClean("MacOS.Name", m.Name)
	assertClean("MacOS.Label", m.Label)
	assertClean("MacOS.Version", m.Version)

	if len(st.SparkleUpdates) != 1 {
		t.Fatalf("expected 1 SparkleUpdate, got %d", len(st.SparkleUpdates))
	}
	sp := st.SparkleUpdates[0]
	if sp.AppName != "DemoApp" || sp.BundleID != "com.demo.app" || sp.Current != "1.0" || sp.Latest != "2.0" || sp.HomebrewCask != "demo-app" {
		t.Errorf("unexpected sanitized SparkleUpdate: %+v", sp)
	}
	assertClean("Sparkle.FeedURL", sp.FeedURL)
	assertClean("Sparkle.DownloadURL", sp.DownloadURL)

	if len(st.DeferredCasks) != 1 {
		t.Fatalf("expected 1 DeferredCask, got %d", len(st.DeferredCasks))
	}
	dc := st.DeferredCasks[0]
	if dc.Cask != "cursor" || dc.Kind != "cask" || dc.AppName != "Cursor.app" || dc.Old != "1.0" || dc.New != "2.0" || dc.Replacement != "cursor-next" || dc.MinMacOS != "15.0" {
		t.Errorf("unexpected sanitized DeferredCask: %+v", dc)
	}
	assertClean("Deferred.Reason", dc.Reason)
	if len(dc.BundleIDs) != 2 || dc.BundleIDs[0] != "com.example.app" {
		t.Errorf("unexpected sanitized BundleIDs: %+v", dc.BundleIDs)
	}
	assertClean("Deferred.BundleIDs[1]", dc.BundleIDs[1])
	// Caller's slice must not be mutated in place.
	if !strings.Contains(origBundleIDs[0], "\x1b") {
		t.Errorf("AddDeferredCask mutated caller's BundleIDs slice in place")
	}
}

// The network error seen last belongs to the next ordinary warning, not to one
// that a retry cannot help.
func TestWarnNoRetryLeavesTheNetworkErrorForTheNextWarning(t *testing.T) {
	sc := &StepContext{rec: &state.StepRecord{}, lastNetErr: true}
	sc.WarnNoRetry("fix not confirmed for jq")
	sc.Warn("something failed")
	if got := sc.rec.Problems; got[0].Category != state.ProblemNoRetry || got[1].Category != "network" || got[0].Severity != state.StatusWarn {
		t.Fatalf("problems %+v", got)
	}
}
