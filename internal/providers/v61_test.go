package providers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type v61MockRunner struct {
	runFn  func(spec runner.CmdSpec) runner.Result
	lookFn func(file string) (string, error)
}

func (m *v61MockRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	if m.runFn != nil {
		return m.runFn(spec)
	}
	return runner.Result{}
}

func (m *v61MockRunner) LookPath(file string) (string, error) {
	if m.lookFn != nil {
		return m.lookFn(file)
	}
	return "/usr/bin/" + file, nil
}

func (m *v61MockRunner) BaseEnv() []string { return nil }

func TestV61MinMacOSExtractionAndComparison(t *testing.T) {
	// Symbol codenames (including macOS 15 -> 26 Tahoe -> 27 Golden Gate jump)
	ver, name := extractMinMacOS(map[string]interface{}{":macos": ":sequoia"})
	if ver != "15" || name != "Sequoia" {
		t.Fatalf("expected (15, Sequoia), got (%q, %q)", ver, name)
	}
	ver, name = extractMinMacOS(map[string]interface{}{":macos": ":tahoe"})
	if ver != "26" || name != "Tahoe" {
		t.Fatalf("expected (26, Tahoe), got (%q, %q)", ver, name)
	}
	ver, name = extractMinMacOS(map[string]interface{}{":macos": ":golden_gate"})
	if ver != "27" || name != "Golden Gate" {
		t.Fatalf("expected (27, Golden Gate), got (%q, %q)", ver, name)
	}
	// List of supported releases (lowest wins)
	ver, name = extractMinMacOS(map[string]interface{}{":macos": []interface{}{":sonoma", ":sequoia"}})
	if ver != "14" || name != "Sonoma" {
		t.Fatalf("expected (14, Sonoma), got (%q, %q)", ver, name)
	}
	// Version satisfaction checks
	if !MacOSVersionSatisfies("26.1", "15") {
		t.Fatal("expected macOS 26.1 to satisfy 15")
	}
	if !MacOSVersionSatisfies("26.0", "26") {
		t.Fatal("expected macOS 26.0 to satisfy 26")
	}
	if MacOSVersionSatisfies("15.4", "26") {
		t.Fatal("expected macOS 15.4 NOT to satisfy 26 (Tahoe)")
	}
	if MacOSVersionSatisfies("26.2", "27") {
		t.Fatal("expected macOS 26.2 NOT to satisfy 27 (Golden Gate)")
	}
}

func TestV61BrewErrorTriageAndGreedyDefault(t *testing.T) {
	if got := brewGreedyFlag(""); got != "--greedy-auto-updates" {
		t.Fatalf("expected default greedy flag --greedy-auto-updates, got %q", got)
	}
	if got := brewGreedyFlag("auto-updates"); got != "--greedy-auto-updates" {
		t.Fatalf("expected auto-updates -> --greedy-auto-updates, got %q", got)
	}
	if got := brewGreedyFlag("all"); got != "--greedy" {
		t.Fatalf("expected all -> --greedy, got %q", got)
	}
	if got := brewGreedyFlag("none"); got != "" {
		t.Fatalf("expected none -> empty flag, got %q", got)
	}

	tri := ClassifyBrewError("docker", "cask", "Error: SHA256 mismatch\nExpected: aaa\nActual: bbb", 1)
	if tri.Tag != "sha256!" || !strings.Contains(strings.ToLower(tri.Summary), "sha256") {
		t.Fatalf("expected sha256! triage, got %+v", tri)
	}
	tri = ClassifyBrewError("figma", "cask", "curl: (22) The requested URL returned error: 403 Forbidden (cf-ray: xyz)", 1)
	if tri.Tag != "http 403" || tri.FixHint != "brew upgrade --cask figma" {
		t.Fatalf("expected http 403 cask triage, got %+v", tri)
	}
	// cloudflared formula failure without 403/challenge MUST NOT false-positive as Cloudflare 403!
	tri = ClassifyBrewError("cloudflared", "formula", "Error: cloudflared: failed to build from source", 1)
	if tri.Tag != "" {
		t.Fatalf("expected cloudflared non-403 failure NOT to trigger http 403, got %+v", tri)
	}
	tri = ClassifyBrewError("gh", "formula", "API rate limit exceeded — HTTP 403 bad credentials for api.github.com", 1)
	if tri.Tag != "github-403" {
		t.Fatalf("expected github-403 triage, got %+v", tri)
	}
	tri = ClassifyBrewError("node", "formula", "curl: (28) Operation timed out connecting to ghcr.io", 1)
	if tri.Tag != "ghcr-timeout" {
		t.Fatalf("expected ghcr-timeout triage, got %+v", tri)
	}
}

func TestV61ParseMacOSUpdatesAndMASErrors(t *testing.T) {
	sample := `Software Update Tool
Finding available software
Software Update found the following new or updated software:
* Label: macOS_BSI_27.2.1-a
	Title: macOS Background Security Improvement 27.2.1 (a), Version: 27.2.1, Size: 120000KiB, Recommended: YES,
* Label: Command Line Tools for Xcode-16.4
	Title: Command Line Tools for Xcode, Version: 16.4, Size: 850000KiB, Recommended: YES, Action: restart,
* Label: macOS Tahoe 26.3-25D11
	Title: macOS Tahoe 26.3, Version: 26.3, Size: 3200000KiB, Recommended: YES, Action: restart,
`
	updates := ParseMacOSUpdates(sample)
	if len(updates) != 3 {
		t.Fatalf("expected 3 parsed updates, got %d: %+v", len(updates), updates)
	}
	if !updates[0].IsBSI || updates[0].Label != "macOS_BSI_27.2.1-a" {
		t.Fatalf("expected first update to be BSI with exact label, got %+v", updates[0])
	}
	if !updates[1].IsCLT || updates[1].Restart || updates[1].Label != "Command Line Tools for Xcode-16.4" {
		t.Fatalf("expected second update to be rebootless CLT with label, got %+v", updates[1])
	}
	if !updates[2].Restart || updates[2].IsCLT || updates[2].IsBSI {
		t.Fatalf("expected third update to be standard macOS restart update, got %+v", updates[2])
	}

	// mas v4 error triage
	_, hint := masErrorReason("Error Domain=PKInstallErrorDomain Code=112 \"An error occurred while running scripts\"")
	if !strings.Contains(strings.ToLower(hint), "installer") {
		t.Fatalf("expected PKInstallErrorDomain installer hint, got %q", hint)
	}
	_, hint = masErrorReason("Error Domain=ASDErrorDomain Code=509 \"Not signed in\"")
	if !strings.Contains(strings.ToLower(hint), "app store") {
		t.Fatalf("expected ASDErrorDomain App Store hint, got %q", hint)
	}
}

func TestV61CustomStepRequiresAndInterval(t *testing.T) {
	if d, ok := ParseHumanInterval("24h"); !ok || d != 24*time.Hour {
		t.Fatalf("expected 24h, got (%v, %v)", d, ok)
	}
	if d, ok := ParseHumanInterval("7d"); !ok || d != 7*24*time.Hour {
		t.Fatalf("expected 7d, got (%v, %v)", d, ok)
	}
	if d, ok := ParseHumanInterval("2w"); !ok || d != 14*24*time.Hour {
		t.Fatalf("expected 2w, got (%v, %v)", d, ok)
	}
	if _, ok := ParseHumanInterval("bogus"); ok {
		t.Fatal("expected bogus interval to fail parsing")
	}

	// Verify fail-closed AutonomyInteractiveOnly on custom step & Requires zero-fork detection!
	cs := config.CustomStep{
		ID:        "my-tool",
		Name:      "My Tool",
		UpdateCmd: "echo updated",
		Requires:  []string{"nonexistent-binary-xyz"},
		Interval:  "7d",
	}
	st := buildCustomStep(cs)
	if st.Autonomy != engine.AutonomyInteractiveOnly {
		t.Fatalf("custom steps MUST default fail-closed to AutonomyInteractiveOnly, got %v", st.Autonomy)
	}

	cfg := config.Default()
	tmp := t.TempDir()
	cfg.StateDir = tmp
	cfg.LogDir = tmp
	store := state.NewStore(tmp, tmp, 10, 10)
	missingRunner := &v61MockRunner{
		lookFn: func(file string) (string, error) {
			return "", context.DeadlineExceeded
		},
	}
	if st.Detect == nil || st.Detect(context.Background(), missingRunner, cfg) {
		t.Fatal("expected custom step Detect() to return false when Requires binary is absent")
	}

	// Verify Interval throttling skips when run recently in daemon-state.json!
	ds, _ := store.LoadDaemonState()
	if ds == nil {
		ds = &state.DaemonState{}
	}
	ds.CustomStepLastRun = map[string]time.Time{"my-tool": time.Now().Add(-1 * time.Hour)}
	_ = store.SaveDaemonState(ds)
	okRunner := &v61MockRunner{}
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:    []*engine.Step{st},
		Selected: map[string]bool{st.ID: true},
		Config:   cfg,
		Runner:   okRunner,
		Store:    store,
	})
	if len(rec.Steps) != 1 || rec.Steps[0].Status != state.StatusSkip || !strings.Contains(strings.ToLower(rec.Steps[0].Summary), "interval") {
		t.Fatalf("expected recent interval custom step to skip, got steps=%+v", rec.Steps)
	}
}
