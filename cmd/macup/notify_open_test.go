package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

type stubFnRunner struct {
	run  func(ctx context.Context, spec runner.CmdSpec) runner.Result
	look func(file string) (string, error)
}

func (s *stubFnRunner) Run(ctx context.Context, spec runner.CmdSpec) runner.Result {
	if s.run != nil {
		return s.run(ctx, spec)
	}
	return runner.Result{}
}

func (s *stubFnRunner) LookPath(file string) (string, error) {
	if s.look != nil {
		return s.look(file)
	}
	return file, nil
}

func (s *stubFnRunner) BaseEnv() []string { return nil }

func captureStderr(t *testing.T, fn func() int) (int, string) {
	t.Helper()
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	code := fn()
	_ = w.Close()
	os.Stderr = orig
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return code, buf.String()
}

func TestParseFlagsNotifyOpenAndReportTab(t *testing.T) {
	fl, err := parseFlags([]string{"report", "--tab", "attention"})
	if err != nil || fl.subcmd != "report" || fl.tab != "attention" {
		t.Fatalf("parseFlags report --tab attention: fl=%+v err=%v", fl, err)
	}
	fl2, err := parseFlags([]string{"notify", "--test"})
	if err != nil || fl2.subcmd != "notify" || !fl2.testFlag {
		t.Fatalf("parseFlags notify --test: fl=%+v err=%v", fl2, err)
	}
	fl3, err := parseFlags([]string{"open", "--", "macup://attention"})
	if err != nil || fl3.subcmd != "open" || len(fl3.subArgs) != 1 || fl3.subArgs[0] != "macup://attention" {
		t.Fatalf("parseFlags open -- macup://attention: fl=%+v err=%v", fl3, err)
	}
}

func TestBuildRunNotificationUXAndDeepLinks(t *testing.T) {
	nClean := buildRunNotification(&state.RunRecord{TotalChanges: 12, DurationSec: 69}, nil)
	if nClean.Title != "macup" || !strings.Contains(nClean.Subtitle, "12 updated") || nClean.DeepLink != "macup://report" {
		t.Errorf("unexpected clean run notification: %+v", nClean)
	}

	nWarn := buildRunNotification(&state.RunRecord{TotalChanges: 5, Warnings: []string{"Deferred: slack"}, DurationSec: 42}, nil)
	if nWarn.DeepLink != "macup://attention" || !strings.Contains(nWarn.Subtitle, "1 ready for review") {
		t.Errorf("unexpected warning run notification: %+v", nWarn)
	}

	nFail := buildRunNotification(&state.RunRecord{Failures: []string{"brew-upgrade: timeout"}, DurationSec: 55}, nil)
	if nFail.DeepLink != "macup://attention" || !strings.Contains(nFail.Subtitle, "1 failure") || !strings.Contains(nFail.Body, "brew-upgrade: timeout") {
		t.Errorf("unexpected failure run notification: %+v", nFail)
	}

	// KEV / formula CVE surfacing + snooze suppression via internal/triage.
	secRec := &state.RunRecord{
		DurationSec: 5,
		Steps: []state.StepRecord{
			{
				ID: "macos-updates",
				MacOSAdvisory: &state.MacOSSecurityAdvisory{
					LatestVersion:         "26.4.1",
					UniqueCVECount:        8,
					ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
				},
			},
		},
	}
	nKEV := buildRunNotification(secRec, nil)
	if nKEV.DeepLink != "macup://attention" || !strings.Contains(nKEV.Subtitle, "KEV alert") {
		t.Errorf("expected KEV alert notification, got %+v", nKEV)
	}
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("macos", "26.4.1"), IgnoreVersion: "26.4.1"})
	nSnoozed := buildRunNotification(secRec, rules)
	if nSnoozed.DeepLink != "macup://report" || !strings.Contains(nSnoozed.Subtitle, "Run complete") {
		t.Errorf("expected snoozed KEV to suppress attention notification, got %+v", nSnoozed)
	}
}

func TestRunNotificationCoverage(t *testing.T) {
	for _, tc := range []struct {
		name string
		rec  state.RunRecord
		want string
	}{
		{"interrupted", state.RunRecord{Result: "interrupted"}, "Run interrupted"},
		{"filtered", state.RunRecord{SelectedSteps: 1, TotalSteps: 3}, "Selected steps complete"},
		{"incomplete advisory", state.RunRecord{Steps: []state.StepRecord{{ID: "macos-updates", Incomplete: true}}}, "Run incomplete"},
		{"filtered missing results", state.RunRecord{SelectedSteps: 1, TotalSteps: 3, Steps: []state.StepRecord{{Incomplete: true}}}, "Run incomplete"},
		{"incomplete after changes", state.RunRecord{TotalChanges: 3, Steps: []state.StepRecord{{Incomplete: true}}}, "Run incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.rec.DurationSec = 22
			n := buildRunNotification(&tc.rec, nil)
			wantBody := "See the run report"
			if tc.rec.TotalChanges > 0 {
				wantBody = "3 updated · " + wantBody
			}
			if !strings.Contains(n.Subtitle, tc.want) || n.DeepLink != "macup://report" || n.Body != wantBody {
				t.Errorf("unexpected notification for partial coverage: %+v", n)
			}
		})
	}
}

func TestReportModelSetInitialTab(t *testing.T) {
	rm := ui.NewReportModel(&state.RunRecord{Version: "6.2.0"}, ui.NewTheme(ui.ModeASCII), 100, 32, ui.ReportActions{})
	for _, tab := range []string{"overview", "changes", "attention", "steps", "logs", "apps", "history"} {
		if !rm.SetInitialTab(tab) {
			t.Errorf("SetInitialTab(%q) returned false", tab)
		}
	}
	if rm.SetInitialTab("nonexistent") {
		t.Errorf("SetInitialTab(nonexistent) should return false")
	}
}

func TestCmdNotifyHonestDeliveryAndPlainASCII(t *testing.T) {
	// Include non-ASCII Unicode in HOME & notifier app dir to verify --plain stays pure 7-bit ASCII.
	root := t.TempDir()
	unicodeHome := filepath.Join(root, "José-☕")
	appDir := filepath.Join(unicodeHome, "Library", "Application Support", "macup")
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", unicodeHome)
	t.Setenv("TERM_PROGRAM", "Ghostty")
	prevAppDirFn := notifierAppDirFn
	notifierAppDirFn = func() string { return appDir }
	t.Cleanup(func() { notifierAppDirFn = prevAppDirFn })

	stateDir := filepath.Join(root, "state")
	cfg := config.Default()
	cfg.StateDir = stateDir
	store := state.NewStore(stateDir, stateDir, 5, 5)

	// 1. osascript fallback: honest delivery status + JSON "delivery":"fallback" + pure 7-bit ASCII under --plain.
	fbRunner := &stubFnRunner{
		run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			switch spec.Name {
			case "/usr/bin/osacompile":
				return runner.Result{ExitCode: 1, Output: "compile unavailable"}
			case "/usr/bin/osascript":
				return runner.Result{ExitCode: 0}
			default:
				return runner.Result{ExitCode: 1}
			}
		},
	}
	code, jsonOut := captureStdout(t, func() int {
		return cmdNotify(context.Background(), cfg, store, fbRunner, cliFlags{subcmd: "notify", testFlag: true, jsonOut: true})
	})
	if code != 0 {
		t.Fatalf("cmdNotify --test --json (fallback) exit=%d", code)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &payload); err != nil {
		t.Fatalf("unmarshal fallback JSON: %v\n%s", err, jsonOut)
	}
	if payload["delivery"] != "fallback" {
		t.Fatalf("expected delivery=fallback, got %+v", payload)
	}
	statusStr, _ := payload["status"].(string)
	if !strings.Contains(statusStr, "osascript fallback") || strings.Contains(statusStr, "macup.app active") {
		t.Fatalf("fallback status must be honest, got %q", statusStr)
	}

	code, plainOut := captureStdout(t, func() int {
		return cmdNotify(context.Background(), cfg, store, fbRunner, cliFlags{subcmd: "notify", testFlag: true, plain: true})
	})
	if code != 0 {
		t.Fatalf("cmdNotify --test --plain (fallback) exit=%d", code)
	}
	assertPure7BitASCII(t, "notify --test --plain fallback", plainOut)
	if !strings.Contains(plainOut, "osascript fallback") || strings.Contains(plainOut, "Send a test alert") {
		t.Fatalf("unexpected fallback --plain output:\n%s", plainOut)
	}

	// 2. Native macup.app delivery: JSON "delivery":"macup.app" and pure 7-bit ASCII status under --plain.
	appRunner := &stubFnRunner{
		run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			switch spec.Name {
			case "/usr/bin/osacompile":
				for i := 0; i < len(spec.Args)-1; i++ {
					if spec.Args[i] == "-o" {
						outApp := spec.Args[i+1]
						_ = os.MkdirAll(filepath.Join(outApp, "Contents", "MacOS"), 0o755)
						_ = os.WriteFile(filepath.Join(outApp, "Contents", "MacOS", "applet"), []byte("bin"), 0o755)
					}
				}
				return runner.Result{ExitCode: 0}
			case "/usr/bin/codesign", "/usr/bin/open":
				return runner.Result{ExitCode: 0}
			default:
				return runner.Result{ExitCode: 0}
			}
		},
	}
	code, appJSON := captureStdout(t, func() int {
		return cmdNotify(context.Background(), cfg, store, appRunner, cliFlags{subcmd: "notify", testFlag: true, jsonOut: true})
	})
	if code != 0 {
		t.Fatalf("cmdNotify --test --json (macup.app) exit=%d", code)
	}
	payload = nil
	if err := json.Unmarshal([]byte(appJSON), &payload); err != nil {
		t.Fatalf("unmarshal macup.app JSON: %v\n%s", err, appJSON)
	}
	if payload["delivery"] != "macup.app" {
		t.Fatalf("expected delivery=macup.app, got %+v", payload)
	}
	if st, _ := payload["status"].(string); !strings.Contains(st, "macup.app") {
		t.Fatalf("expected macup.app status, got %q", st)
	}

	// Verify status --plain with Unicode app path produces zero bytes > 0x7F.
	code, statusPlain := captureStdout(t, func() int {
		return cmdNotify(context.Background(), cfg, store, appRunner, cliFlags{subcmd: "notify", plain: true})
	})
	if code != 0 {
		t.Fatalf("cmdNotify status --plain exit=%d", code)
	}
	assertPure7BitASCII(t, "notify status --plain unicode HOME", statusPlain)
}

func TestCmdReportInvalidTabExitsOne(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.LogDir = tmp
	store := state.NewStore(tmp, tmp, 5, 5)

	code, errOut := captureStderr(t, func() int {
		c, _ := cmdLastOrReport(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "report", tab: "bogus", plain: true})
		return c
	})
	if code != 1 {
		t.Fatalf("cmdLastOrReport --tab bogus exit = %d, want 1", code)
	}
	for _, want := range []string{"bogus", "overview", "changes", "attention", "steps", "logs", "apps", "history"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("invalid --tab stderr missing %q: %q", want, errOut)
		}
	}
}

func TestBashTabCompletionAndPrintUsageOpen(t *testing.T) {
	if !strings.Contains(bashCompletionScript, "--tab)") ||
		!strings.Contains(bashCompletionScript, "overview changes attention steps logs apps history") {
		t.Fatal("bash completion missing --tab) tab names completion")
	}

	_, asciiHelp := captureStdout(t, func() int {
		printAllUsage(ui.ModeASCII, ui.NewTheme(ui.ModeASCII))
		return 0
	})
	assertPure7BitASCII(t, "printUsage ASCII", asciiHelp)
	if !strings.Contains(asciiHelp, "open [macup://<route>]") {
		t.Fatalf("ASCII printUsage missing open command:\n%s", asciiHelp)
	}

	_, styledHelp := captureStdout(t, func() int {
		printAllUsage(ui.ModeColor, ui.NewTheme(ui.ModeColor))
		return 0
	})
	if !strings.Contains(styledHelp, "open [macup://<route>]") {
		t.Fatalf("styled printUsage missing open command:\n%s", styledHelp)
	}
}
