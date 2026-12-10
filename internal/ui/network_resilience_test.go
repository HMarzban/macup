package ui

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type stubExecCmd struct{}

func (stubExecCmd) Run() error          { return nil }
func (stubExecCmd) SetStdin(io.Reader)  {}
func (stubExecCmd) SetStdout(io.Writer) {}
func (stubExecCmd) SetStderr(io.Writer) {}

func assertPure7BitASCII(t *testing.T, label, s string) {
	t.Helper()
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == 0x1b {
			t.Fatalf("%s contains ANSI ESC byte at offset %d", label, i)
		}
		if b >= 0x80 {
			lo := maxInt(0, i-16)
			hi := minInt(len(s), i+16)
			t.Fatalf("%s contains non-7-bit byte 0x%02x near %q", label, b, s[lo:hi])
		}
	}
}

func assertNoLineExceedsWidth(t *testing.T, label, view string, maxW int) {
	t.Helper()
	for li, ln := range strings.Split(view, "\n") {
		if gw := lipgloss.Width(ln); gw > maxW {
			t.Errorf("%s line %d width=%d > %d: %q", label, li, gw, maxW, stripANSI(ln))
		}
	}
}

func TestLiveDAGNetworkMastheadAndFooter(t *testing.T) {
	steps := []*engine.Step{
		{ID: "brew-upgrade", Name: "Homebrew upgrade", ShortName: "Homebrew", Lane: state.LaneBrew},
		{ID: "rust", Name: "Rust & Cargo", ShortName: "Rust", Lane: state.LaneToolchains},
	}

	makeModel := func(theme Theme, w int, dryRun bool) TUIModel {
		evCh := make(chan engine.Event, 8)
		m := NewTUIModel(TUIConfig{
			Theme:    theme,
			Steps:    steps,
			Events:   evCh,
			RunStart: time.Now().Add(-5 * time.Second),
			Host:     "MacBook-Pro",
			MacOS:    "15.2",
			DryRun:   dryRun,
			Parallel: true,
			EstTotal: 120,
		})
		m.width = w
		m.height = 30
		return m
	}

	// Verify 78 cols, 110 cols, and ModeASCII across Offline, Captive Portal, and Reconnected states.
	for _, tc := range []struct {
		name   string
		theme  Theme
		width  int
		dryRun bool
		ascii  bool
	}{
		{"color_78", NewThemeWithIcons(ModeColor, IconNerd), 78, false, false},
		{"color_78_dry", NewThemeWithIcons(ModeColor, IconNerd), 78, true, false},
		{"color_110", NewThemeWithIcons(ModeColor, IconUnicode), 110, false, false},
		{"ascii_78", NewTheme(ModeASCII), 78, false, true},
		{"ascii_110", NewTheme(ModeASCII), 110, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := makeModel(tc.theme, tc.width, tc.dryRun)
			var mod tea.Model = m

			// Start both steps running.
			mod, _ = mod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "brew-upgrade"}))
			mod, _ = mod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "rust"}))
			baselineLines := strings.Count(mod.(TUIModel).View(), "\n") + 1

			// Online baseline must include ETA ("left").
			if !strings.Contains(stripANSI(mod.(TUIModel).View()), "left") && tc.width >= 100 {
				t.Errorf("online view expected ETA 'left'")
			}

			// 1. Offline transition with 14s elapsed + both running steps NetWaiting.
			mod, _ = mod.Update(engineEventMsg(engine.Event{
				Kind:    engine.EventNetworkState,
				Network: &engine.NetworkState{Status: engine.NetworkReconnecting, Elapsed: 14 * time.Second},
			}))
			mod, _ = mod.Update(engineEventMsg(engine.Event{
				Kind: engine.EventStepActivity, StepID: "brew-upgrade", Activity: "offline — waiting", NetWaiting: true,
			}))
			mod, _ = mod.Update(engineEventMsg(engine.Event{
				Kind: engine.EventStepActivity, StepID: "rust", Activity: "offline — waiting", NetWaiting: true,
			}))
			m = mod.(TUIModel)
			offView := m.View()
			offPlain := stripANSI(offView)

			// Zero extra vertical rows!
			if gotLines := strings.Count(offView, "\n") + 1; gotLines != baselineLines {
				t.Errorf("offline state changed vertical height: got %d, want %d", gotLines, baselineLines)
			}
			assertNoLineExceedsWidth(t, tc.name+"/offline", offView, tc.width)
			if tc.ascii {
				assertPure7BitASCII(t, tc.name+"/offline", offView)
				if !strings.Contains(offView, "[OFFLINE 14s]") {
					t.Errorf("ASCII offline masthead expected [OFFLINE 14s], got:\n%s", offView)
				}
				if !strings.Contains(offView, "[2 waiting]") {
					t.Errorf("ASCII offline footer expected [2 waiting], got:\n%s", offView)
				}
			} else {
				wantPill := "OFFLINE · waiting 14s"
				if tc.width < BPNarrow && tc.dryRun {
					wantPill = "OFFLINE · 14s"
				}
				if !strings.Contains(offPlain, wantPill) {
					t.Errorf("offline masthead expected %q, got:\n%s", wantPill, offPlain)
				}
				if !strings.Contains(offPlain, "2 waiting") {
					t.Errorf("offline footer expected '2 waiting', got:\n%s", offPlain)
				}
			}
			// ETA MUST be suppressed while offline!
			if strings.Contains(offPlain, " left") {
				t.Errorf("ETA must be suppressed while offline, got:\n%s", offPlain)
			}

			// 2. Captive Portal transition.
			mod, _ = mod.Update(engineEventMsg(engine.Event{
				Kind:    engine.EventNetworkState,
				Network: &engine.NetworkState{Status: engine.NetworkCaptive, Detail: "captive portal"},
			}))
			capView := mod.(TUIModel).View()
			assertNoLineExceedsWidth(t, tc.name+"/captive", capView, tc.width)
			if tc.ascii {
				assertPure7BitASCII(t, tc.name+"/captive", capView)
				if !strings.Contains(capView, "[CAPTIVE PORTAL]") {
					t.Errorf("ASCII captive masthead expected [CAPTIVE PORTAL], got:\n%s", capView)
				}
			} else if !strings.Contains(stripANSI(capView), "CAPTIVE PORTAL") {
				t.Errorf("captive masthead expected CAPTIVE PORTAL, got:\n%s", stripANSI(capView))
			}

			// 3. Reconnected transition -> RECONNECTED pill (only because we were previously offline).
			mod, _ = mod.Update(engineEventMsg(engine.Event{
				Kind:    engine.EventNetworkState,
				Network: &engine.NetworkState{Status: engine.NetworkOnline},
			}))
			recView := mod.(TUIModel).View()
			assertNoLineExceedsWidth(t, tc.name+"/reconnected", recView, tc.width)
			if tc.ascii {
				assertPure7BitASCII(t, tc.name+"/reconnected", recView)
				if !strings.Contains(recView, "[RECONNECTED]") {
					t.Errorf("ASCII reconnected masthead expected [RECONNECTED], got:\n%s", recView)
				}
			} else if !strings.Contains(stripANSI(recView), "RECONNECTED") {
				t.Errorf("reconnected masthead expected RECONNECTED, got:\n%s", stripANSI(recView))
			}
		})
	}

	// Online event when already online must NOT spuriously trigger RECONNECTED.
	mOnline := makeModel(NewTheme(ModeColor), 110, false)
	mod, _ := mOnline.Update(engineEventMsg(engine.Event{
		Kind:    engine.EventNetworkState,
		Network: &engine.NetworkState{Status: engine.NetworkOnline},
	}))
	if !mod.(TUIModel).netReconnectedAt.IsZero() {
		t.Fatalf("NetworkOnline when already online must not set netReconnectedAt")
	}
}

func TestLiveDAGStepActivityFormattingAndInspector(t *testing.T) {
	now := time.Now()

	// 1. NetWaiting (wide vs narrow vs ASCII).
	rWait := &stepRowState{NetWaiting: true, NetWaitSince: now.Add(-12 * time.Second)}
	if got, amber := formatRunningActivity(rWait, 52, false); !amber || got != "offline — waiting for network (12s)…" {
		t.Errorf("wide NetWaiting = (%q, %v)", got, amber)
	}
	if got, amber := formatRunningActivity(rWait, 30, false); !amber || got != "offline · waiting (12s)…" {
		t.Errorf("narrow NetWaiting = (%q, %v)", got, amber)
	}
	if got, amber := formatRunningActivity(rWait, 30, true); !amber || got != "offline - waiting (12s)..." {
		t.Errorf("ASCII narrow NetWaiting = (%q, %v)", got, amber)
	}

	// 2. RetryAttempt countdown, expired countdown, and all 6 narrow cause shortenings.
	rRetry := &stepRowState{
		RetryAttempt: 2, RetryMax: 3,
		RetryUntil: now.Add(5 * time.Second),
		RetryCause: "connection reset",
	}
	if got, amber := formatRunningActivity(rRetry, 52, false); !amber || got != "retry 2/3 in 5s (connection reset)…" {
		t.Errorf("wide RetryAttempt countdown = (%q, %v)", got, amber)
	}
	if got, amber := formatRunningActivity(rRetry, 30, false); !amber || got != "retry 2/3 in 5s (conn reset)…" {
		t.Errorf("narrow RetryAttempt countdown = (%q, %v)", got, amber)
	}
	if got, amber := formatRunningActivity(rRetry, 30, true); !amber || got != "retry 2/3 in 5s (conn reset)..." {
		t.Errorf("ASCII narrow RetryAttempt = (%q, %v)", got, amber)
	}
	rRetry.RetryUntil = now.Add(-1 * time.Second)
	if got, amber := formatRunningActivity(rRetry, 52, false); !amber || got != "retry 2/3 running (connection reset)…" {
		t.Errorf("expired RetryAttempt = (%q, %v)", got, amber)
	}

	shortCases := map[string]string{
		"connection reset":   "conn reset",
		"timed out":          "timeout",
		"DNS lookup":         "dns",
		"TLS handshake":      "tls drop",
		"connection refused": "refused",
		"unexpected EOF":     "eof",
	}
	for full, want := range shortCases {
		if got := shortenNetCause(full); got != want {
			t.Errorf("shortenNetCause(%q) = %q, want %q", full, got, want)
		}
	}

	// 3. Brew fetch retry pass (Progress.Retrying > 0).
	rFetch := &stepRowState{
		Progress: &engine.Progress{Current: 4, Total: 9, Retrying: 2, Label: "Downloading"},
	}
	if got, amber := formatRunningActivity(rFetch, 52, false); !amber || got != "Downloading 4/9 (retrying 2 dropped)" {
		t.Errorf("wide Progress.Retrying = (%q, %v)", got, amber)
	}
	if got, amber := formatRunningActivity(rFetch, 30, false); !amber || got != "Downloading 4/9 (retry 2)" {
		t.Errorf("narrow Progress.Retrying = (%q, %v)", got, amber)
	}

	// 4. Full TUIModel renders at 78 cols, 110 cols, and 136 cols (Wide Inspector) cleanly,
	//    and EventStepDone clears all transient retry/wait flags.
	steps := []*engine.Step{
		{ID: "brew-upgrade", Name: "Homebrew upgrade", ShortName: "Homebrew", Lane: state.LaneBrew},
		{ID: "rust", Name: "Rust & Cargo", ShortName: "Rust", Lane: state.LaneToolchains},
		{ID: "uv", Name: "uv tools", ShortName: "uv", Lane: state.LaneToolchains},
	}
	evCh := make(chan engine.Event, 8)
	m := NewTUIModel(TUIConfig{
		Theme:    NewThemeWithIcons(ModeColor, IconUnicode),
		Steps:    steps,
		Events:   evCh,
		RunStart: now,
		Parallel: true,
	})
	var mod tea.Model = m
	mod, _ = mod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "brew-upgrade"}))
	mod, _ = mod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "rust"}))
	mod, _ = mod.Update(engineEventMsg(engine.Event{Kind: engine.EventStepStart, StepID: "uv"}))
	mod, _ = mod.Update(engineEventMsg(engine.Event{
		Kind: engine.EventStepProgress, StepID: "brew-upgrade",
		Progress: &engine.Progress{Current: 4, Total: 9, Retrying: 2, Label: "Retrying downloads", Active: []string{"ripgrep"}},
	}))
	mod, _ = mod.Update(engineEventMsg(engine.Event{
		Kind: engine.EventStepActivity, StepID: "rust",
		Activity: "retry 2/3 in 5s (connection reset)…", RetryAttempt: 2, RetryMax: 3, RetryWaitSec: 5, RetryCause: "connection reset",
	}))
	mod, _ = mod.Update(engineEventMsg(engine.Event{
		Kind: engine.EventStepActivity, StepID: "uv",
		Activity: "offline — waiting for network…", NetWaiting: true,
	}))

	m = mod.(TUIModel)
	for _, w := range []int{78, 110, 136} {
		m.width, m.height = w, 30
		v := m.View()
		assertNoLineExceedsWidth(t, "dag_activity", v, w)
		plain := stripANSI(v)
		if w >= 100 && w < BPWide {
			if !strings.Contains(plain, "Downloading 4/9 (retrying 2 dropped)") {
				t.Errorf("w=%d missing wide fetch retry activity:\n%s", w, plain)
			}
			if !strings.Contains(plain, "retry 2/3 in 5s (connection reset)") {
				t.Errorf("w=%d missing wide backoff activity:\n%s", w, plain)
			}
			if !strings.Contains(plain, "offline — waiting for network") {
				t.Errorf("w=%d missing wide net-wait activity:\n%s", w, plain)
			}
		}
		if w == 78 {
			if !strings.Contains(plain, "Downloading 4/9 (retry 2)") {
				t.Errorf("w=78 missing narrow fetch retry activity:\n%s", plain)
			}
			if !strings.Contains(plain, "conn reset") {
				t.Errorf("w=78 missing shortened 'conn reset':\n%s", plain)
			}
		}
	}

	// EventStepDone clears transient fields cleanly.
	mod, _ = mod.Update(engineEventMsg(engine.Event{
		Kind: engine.EventStepDone, StepID: "rust",
		Record: &state.StepRecord{ID: "rust", Status: state.StatusOK, Summary: "up to date"},
	}))
	doneRow := mod.(TUIModel).rowByID["rust"]
	if doneRow.NetWaiting || doneRow.RetryAttempt != 0 || doneRow.RetryMax != 0 || !doneRow.RetryUntil.IsZero() || doneRow.RetryCause != "" {
		t.Fatalf("EventStepDone must clear retry/wait fields, got %+v", doneRow)
	}

	// ColorizeLogLine highlights retrying/offline/captive portal lines cleanly without panic.
	colorTheme := NewTheme(ModeColor)
	for _, sample := range []string{"   retrying 2/3 in 2s...", "network offline; waiting", "captive portal detected"} {
		out := ColorizeLogLine(sample, 60, "", colorTheme)
		if stripANSI(out) != sample {
			t.Errorf("ColorizeLogLine(%q) text mismatch: %q", sample, stripANSI(out))
		}
	}
}

func TestReportNetworkRecoveryTabsRetryAndExports(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconUnicode)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	rec := &state.RunRecord{
		Version:     "6.1.1",
		Host:        "MacBook-Pro",
		MacOS:       "15.2",
		Start:       now,
		End:         now.Add(42 * time.Second),
		DurationSec: 42,
		Parallel:    true,
		Result:      "failed",
		Failures:    []string{"connection reset by peer", "DNS lookup failed"},
		Warnings:    []string{"brew warning"},
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Brew upgrade", Lane: state.LaneBrew,
				Status: state.StatusWarn, Summary: "1 warning, 1 deferred", DurationSec: 18, Retries: 2,
				Changes: []state.Change{{Group: "Formulae", Name: "ripgrep", Display: "ripgrep 14.0 -> 14.1"}},
				Problems: []state.Problem{
					{Severity: state.StatusWarn, Message: "postinstall script exited 1"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Old: "4.39", New: "4.40", Reason: "running", Cached: true},
				},
			},
			{
				Index: 2, ID: "rust", ShortName: "Rust", Lane: state.LaneToolchains,
				Status: state.StatusFail, Summary: "failed (network)", DurationSec: 12, Retries: 1,
				Problems: []state.Problem{
					{Severity: state.StatusFail, Category: "network", Message: "net: connection reset by peer"},
				},
			},
			{
				Index: 3, ID: "uv", ShortName: "uv", Lane: state.LaneToolchains,
				Status: state.StatusFail, Summary: "failed (DNS)", DurationSec: 8,
				// Empty Category tests historical fallback via engine.IsNetworkError!
				Problems: []state.Problem{
					{Severity: state.StatusFail, Message: "could not resolve host: pypi.org"},
				},
			},
			{
				Index: 4, ID: "macos-updates", ShortName: "macOS updates", Lane: state.LaneSystem,
				Status: state.StatusWarn, Summary: "1 update available", DurationSec: 4,
				MacOSUpdates: []state.MacOSUpdate{
					{Name: "macOS 15.3", Version: "15.3", SizeKiB: 3 * 1024 * 1024, Restart: true},
				},
			},
		},
	}

	var ranStepIDs []string
	var ranDryRun bool
	rm := NewReportModel(rec, theme, 120, 34, ReportActions{
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) {
			ranStepIDs = append([]string(nil), stepIDs...)
			ranDryRun = dryRun
			return stubExecCmd{}, &RetryExecResult{StepIDs: stepIDs}
		},
	})

	// 1. Digest detects both categorized ("network") & historical fallback problems, stripping "net: ".
	if rm.digest.NetFailCount != 2 || strings.Join(rm.digest.NetFailStepIDs, ",") != "rust,uv" {
		t.Fatalf("expected NetFailCount=2 NetFailStepIDs=[rust,uv], got count=%d ids=%v", rm.digest.NetFailCount, rm.digest.NetFailStepIDs)
	}
	foundStripped := false
	for _, it := range rm.digest.AttentionItems {
		if it.StepID == "rust" && it.ErrorTag == "net" && !strings.HasPrefix(it.Detail, "net: ") {
			foundStripped = true
		}
	}
	if !foundStripped {
		t.Fatalf("expected 'net: ' prefix stripped and ErrorTag=='net' on rust item")
	}

	// 2. Tab 1 Overview: interactive bottom line with 'press R to retry once back online',
	//    and static/no-retry card hides dead 'R' and shows 'macup --only rust,uv'.
	ovInteractive := stripANSI(rm.View())
	if !strings.Contains(ovInteractive, "2 steps hit network drops — press R to retry once back online") {
		t.Errorf("Tab 1 Overview missing interactive net recovery callout:\n%s", ovInteractive)
	}
	staticCardNoRetry := stripANSI(RenderAttentionCardEx(rec, rm.digest, 100, 2, 4, true, theme, false))
	if strings.Contains(staticCardNoRetry, "press R") || !strings.Contains(staticCardNoRetry, "run: macup --only rust,uv once online") {
		t.Errorf("Tab 1 Overview without BuildRetryExec must hide dead R and show CLI command:\n%s", staticCardNoRetry)
	}
	narrowCard := stripANSI(RenderAttentionCardEx(rec, rm.digest, 68, 2, 4, true, theme, true))
	if !strings.Contains(narrowCard, "R retry when online") {
		t.Errorf("compact Overview card (iw<68) expected 'R retry when online':\n%s", narrowCard)
	}

	// 3. Tab 3 Attention (master-detail >=94 cols): pinned 2-row dock, Quick Action R, click clamping on dock!
	rm.activeTab = tabAttention
	attnWide := stripANSI(rm.View())
	if !strings.Contains(attnWide, "2 network drops — R retry") {
		t.Errorf("Tab 3 master-detail missing pinned bottom net dock:\n%s", attnWide)
	}
	if !strings.Contains(attnWide, "Retry all 2 network-dropped steps") {
		t.Errorf("Tab 3 Right Detail Pane missing Quick Action 'Retry all 2 network-dropped steps':\n%s", attnWide)
	}
	// Clicking on the pinned bottom dock row (contentY >= listH) must NOT change attnCursor!
	rm.attnCursor = 0
	viewH := maxInt(4, rm.bodyHeight()-CardChromeRows(rm.theme))
	listH, showDock := rm.attentionListHeight(viewH)
	if !showDock || listH != viewH-2 {
		t.Fatalf("expected showNetDock=true listH=%d, got (%v, %d)", viewH-2, showDock, listH)
	}
	dockClickY := 4 + CardHeaderRows(rm.theme) + listH + 1 // bottom dock row
	mod, _ := rm.Update(tea.MouseMsg{X: ShellMarginCols(120) + 4, Y: dockClickY, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	rm = mod.(ReportModel)
	if rm.attnCursor != 0 {
		t.Fatalf("clicking Tab 3 bottom net dock must not select obscured row, cursor=%d", rm.attnCursor)
	}

	// 4. Tab 3 Narrow Accordion (78 cols): pinned bottom dock with narrow phrasing & zero overflow!
	rmNarrow := NewReportModel(rec, theme, 78, 30, ReportActions{
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) {
			return stubExecCmd{}, &RetryExecResult{StepIDs: stepIDs}
		},
	})
	rmNarrow.activeTab = tabAttention
	narrowAttn := rmNarrow.View()
	assertNoLineExceedsWidth(t, "tab3_narrow_78", narrowAttn, 78)
	if !strings.Contains(stripANSI(narrowAttn), "2 steps hit network drops — R retry once online") {
		t.Errorf("Tab 3 narrow accordion missing net dock:\n%s", stripANSI(narrowAttn))
	}

	// 5. Smarter 'R': [y] runs primary [rust, uv]; [a] runs allWarnFail [rust, uv, brew-upgrade]!
	mod = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmRetryAll || strings.Join(rm.confirm.stepIDs, ",") != "rust,uv" ||
		strings.Join(rm.confirm.altStepIDs, ",") != "rust,uv,brew-upgrade" {
		t.Fatalf("unexpected confirmRetryAll state: %+v", rm.confirm)
	}
	ranStepIDs = nil
	ranDryRun = true
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	rm = mod.(ReportModel)
	if strings.Join(ranStepIDs, ",") != "rust,uv" || ranDryRun {
		t.Fatalf("confirm [y] expected [rust,uv] with dryRun=false, got ids=%v dryRun=%v", ranStepIDs, ranDryRun)
	}

	// Re-open via Command Palette 'retry-all' and press [a] -> runs allWarnFail!
	mod, _ = rm.executePaletteCmd("retry-all")
	rm = mod.(ReportModel)
	if rm.confirm.kind != confirmRetryAll {
		t.Fatalf("palette retry-all expected confirmRetryAll, got %v", rm.confirm.kind)
	}
	ranStepIDs = nil
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	rm = mod.(ReportModel)
	if strings.Join(ranStepIDs, ",") != "rust,uv,brew-upgrade" {
		t.Fatalf("confirm [a] expected [rust,uv,brew-upgrade], got %v", ranStepIDs)
	}

	// 6. Confirm prompt action keys NEVER clipped at 78 cols even with 6 long step IDs!
	longPrompt := formatRetryConfirmPrompt(
		[]string{"brew-update", "brew-upgrade", "rust", "uv-tools", "go-tools", "node-nvm"},
		[]string{"brew-update", "brew-upgrade", "rust", "uv-tools", "go-tools", "node-nvm", "bun"},
		true, false, ShellWidth(78), false,
	)
	if lipgloss.Width(longPrompt) > ShellWidth(78) {
		t.Errorf("confirm prompt exceeds 78-col shell width (%d > %d): %q", lipgloss.Width(longPrompt), ShellWidth(78), longPrompt)
	}
	for _, keyHint := range []string{"[y]", "[a]", "cancel"} {
		if !strings.Contains(longPrompt, keyHint) {
			t.Errorf("78-col confirm prompt clipped %q: %q", keyHint, longPrompt)
		}
	}
	dryPrompt := formatRetryConfirmPrompt(
		[]string{"brew-update", "brew-upgrade", "rust", "uv-tools", "go-tools", "node-nvm"},
		[]string{"brew-update", "brew-upgrade", "rust", "uv-tools", "go-tools", "node-nvm", "bun"},
		true, true, ShellWidth(78), false,
	)
	if lipgloss.Width(dryPrompt) > ShellWidth(78) {
		t.Errorf("dry-run confirm prompt exceeds 78-col shell width (%d > %d): %q", lipgloss.Width(dryPrompt), ShellWidth(78), dryPrompt)
	}
	for _, want := range []string{"Re-check", "dry-run", "[y]", "[a]", "cancel"} {
		if !strings.Contains(dryPrompt, want) {
			t.Errorf("78-col dry-run confirm prompt missing %q: %q", want, dryPrompt)
		}
	}

	// 7. Tab 4 Steps expanded drawer shows "(2 retries)" and "(1 retry)"!
	rm.activeTab = tabSteps
	rm.stepExpanded["brew-upgrade"] = true
	rm.stepExpanded["rust"] = true
	stepsView := stripANSI(rm.View())
	if !strings.Contains(stepsView, "(2 retries)") || !strings.Contains(stepsView, "(1 retry)") {
		t.Errorf("Tab 4 Steps drawer expected '(2 retries)' and '(1 retry)':\n%s", stepsView)
	}

	// 8. Markdown export emits `net` tag on network problems and NOT on non-net warnings.
	md := RenderReport(rec, ReportOptions{Mode: ModeMD, Full: true})
	if !strings.Contains(md, "- **Rust (fail):** `net`") || !strings.Contains(md, "- **uv (fail):** `net`") {
		t.Errorf("Markdown export missing `net` tags:\n%s", md)
	}
	if strings.Contains(md, "postinstall script exited 1") && strings.Contains(md, "**Brew upgrade (warn):** `net`") {
		t.Errorf("Markdown export falsely tagged non-network warning with `net`:\n%s", md)
	}

	// 9. Static --plain (ModeASCII) report: [net] prefix + net retry line + pure 7-bit ASCII!
	plain := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
	assertPure7BitASCII(t, "plain_report", plain)
	if !strings.Contains(plain, "[net] connection reset by peer") {
		t.Errorf("--plain report missing [net] prefix:\n%s", plain)
	}
	if !strings.Contains(plain, "net retry  macup --only rust,uv  (2 network drops; retry once online)") {
		t.Errorf("--plain report missing bottom net retry line:\n%s", plain)
	}

	// 10. Live recomputeUnresolved() sync when items resolve.
	for i := range rm.digest.AttentionItems {
		if rm.digest.AttentionItems[i].StepID == "rust" {
			rm.digest.AttentionItems[i].Resolved = true
		}
	}
	rm.recomputeUnresolved()
	if rm.digest.NetFailCount != 1 || strings.Join(rm.digest.NetFailStepIDs, ",") != "uv" {
		t.Fatalf("recomputeUnresolved must sync NetFailCount=1 NetFailStepIDs=[uv], got (%d, %v)", rm.digest.NetFailCount, rm.digest.NetFailStepIDs)
	}
}

func TestRetryTargetsExclusionsAndBadgePriority(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	rec := &state.RunRecord{
		Version: "6.1.1",
		Result:  "failed",
		Steps: []state.StepRecord{
			{
				ID: "brew-upgrade", ShortName: "Brew upgrade", Status: state.StatusFail,
				Problems: []state.Problem{
					// Same step has BOTH TeamIDMismatch and a network error: TeamIDMismatch MUST block batch R!
					{Severity: state.StatusFail, Message: "cursor: TeamID changed (A -> B) — rolled back"},
					{Severity: state.StatusFail, Category: "network", Message: "connection reset"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Reason: "running", Cached: true},
				},
			},
			{
				ID: "macos-updates", ShortName: "macOS updates", Status: state.StatusFail,
				Problems: []state.Problem{
					// macos-updates WITH an actual failure MUST be retryable (unlike AttnMacOS notification rows)!
					{Severity: state.StatusFail, Category: "network", Message: "softwareupdate: network connection was lost"},
				},
				MacOSUpdates: []state.MacOSUpdate{
					{Name: "macOS BSI", IsBSI: true},
				},
			},
			{
				ID: "apps-audit", ShortName: "Apps audit", Status: state.StatusFail,
				Problems: []state.Problem{
					{Severity: state.StatusFail, Category: "network", Message: "sparkle feed timed out"},
				},
			},
		},
	}

	rm := NewReportModel(rec, theme, 120, 34, ReportActions{})
	pri, allWF, netOnly := rm.retryTargets()
	if strings.Join(pri, ",") != "macos-updates" || strings.Join(allWF, ",") != "macos-updates" || !netOnly {
		t.Fatalf("expected only macos-updates retryable (brew-upgrade blocked by TeamID, apps-audit excluded), got pri=%v all=%v netOnly=%v", pri, allWF, netOnly)
	}

	// Verify badge priority: team-id! > sha256! > BSI > http 403 > rolled-back > net > deprecated!
	cases := []struct {
		name string
		item AttentionItem
		want string
	}{
		{"snoozed_over_net", AttentionItem{Snoozed: true, ErrorTag: "net"}, "snoozed"},
		{"teamid_over_net", AttentionItem{TeamIDMismatch: true, ErrorTag: "net"}, "team-id!"},
		{"sha256_over_net", AttentionItem{ErrorTag: "sha256!"}, "sha256!"},
		{"bsi_over_net", AttentionItem{IsBSI: true, ErrorTag: "net"}, "BSI"},
		{"403_over_net", AttentionItem{ErrorTag: "http 403"}, "http 403"},
		{"rollback_over_net", AttentionItem{AutoRolledBack: true, ErrorTag: "net"}, "rolled-back"},
		{"net_over_deprecated", AttentionItem{ErrorTag: "net", Replacement: "newpkg"}, "net"},
	}
	for _, tc := range cases {
		got := stripANSI(rm.attentionRowTag(tc.item))
		if !strings.Contains(got, tc.want) {
			t.Errorf("attentionRowTag(%s) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSmartContextAwareFootersNetworkResilience(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)

	// 8. Flaky network resilience: 2 net failures + 1 non-net warning MUST advertise
	//    'retry 2 net' on Tab 1 & Tab 3 and populate confirmRetryAll + altStepIDs on 'R'!
	netRec := &state.RunRecord{
		Version:  "6.1.1",
		Result:   "failed",
		Failures: []string{"connection reset by peer", "DNS lookup failed"},
		Warnings: []string{"formulae cleanup had a minor warning"},
		Steps: []state.StepRecord{
			{
				ID: "rust", ShortName: "Rust", Status: state.StatusFail,
				Problems: []state.Problem{{Severity: state.StatusFail, Category: "network", Message: "connection reset by peer"}},
			},
			{
				ID: "uv", ShortName: "uv", Status: state.StatusFail,
				Problems: []state.Problem{{Severity: state.StatusFail, Category: "network", Message: "DNS lookup failed"}},
			},
			{
				ID: "brew-upgrade", ShortName: "Brew upgrade", Status: state.StatusWarn,
				Problems: []state.Problem{{Severity: state.StatusWarn, Message: "some formula build warning"}},
			},
		},
	}
	rmNet := NewReportModel(netRec, theme, 122, 36, ReportActions{
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) {
			return nil, &RetryExecResult{StepIDs: stepIDs}
		},
	})
	rmNet.activeTab = tabOverview
	footNetOv := stripANSI(rmNet.renderBottomBar(118))
	if !strings.Contains(footNetOv, "retry 2 net") {
		t.Errorf("Tab 1 Overview with 2 net failures should advertise 'retry 2 net': %s", footNetOv)
	}
	rmNet.activeTab = tabAttention
	footNetAttn := stripANSI(rmNet.renderBottomBar(118))
	if !strings.Contains(footNetAttn, "retry 2 net") {
		t.Errorf("Tab 3 Attention with 2 net failures should advertise 'retry 2 net': %s", footNetAttn)
	}
	var modNet tea.Model = rmNet
	modNet, _ = modNet.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	rmNet = modNet.(ReportModel)
	if rmNet.confirm.kind != confirmRetryAll {
		t.Fatalf("expected 'R' to open confirmRetryAll, got %v", rmNet.confirm.kind)
	}
	if strings.Join(rmNet.confirm.stepIDs, ",") != "rust,uv" {
		t.Fatalf("expected confirmRetryAll stepIDs=[rust,uv], got %v", rmNet.confirm.stepIDs)
	}
	if strings.Join(rmNet.confirm.altStepIDs, ",") != "rust,uv,brew-upgrade" {
		t.Fatalf("expected confirmRetryAll altStepIDs=[rust,uv,brew-upgrade], got %v", rmNet.confirm.altStepIDs)
	}

	// 9. Runs with ONLY AttnDeferred + AttnSparkle + TeamIDMismatch MUST hide 'R' on Tab 1 & Tab 3!
	nonRetryRec := &state.RunRecord{
		Version: "6.1.1",
		Result:  "failed",
		Steps: []state.StepRecord{
			{
				ID: "brew-upgrade", ShortName: "Brew upgrade", Status: state.StatusFail,
				Problems: []state.Problem{
					{Severity: state.StatusFail, Message: "cursor: TeamID changed (OLD1 -> NEW2) — rolled back automatically"},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Old: "4.39", New: "4.40", Reason: "running", Cached: true},
				},
			},
			{
				ID: "apps-audit", ShortName: "Apps audit", Status: state.StatusWarn,
				SparkleUpdates: []state.SparkleUpdate{
					{AppName: "AppCleaner", Current: "3.6.8", Latest: "3.7.0", HomebrewCask: "appcleaner"},
				},
			},
		},
	}
	rmNonRetry := NewReportModel(nonRetryRec, theme, 122, 36, ReportActions{
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) { return nil, nil },
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) {
			return nil, &RetryExecResult{StepIDs: stepIDs}
		},
	})
	rmNonRetry.activeTab = tabOverview
	footNoROv := stripANSI(rmNonRetry.renderBottomBar(118))
	if strings.Contains(footNoROv, "retry") {
		t.Errorf("Tab 1 Overview with only Deferred+Sparkle+TeamIDMismatch MUST hide R retry: %s", footNoROv)
	}
	rmNonRetry.activeTab = tabAttention
	footNoRAttn := stripANSI(rmNonRetry.renderBottomBar(118))
	if strings.Contains(footNoRAttn, " R ") || strings.Contains(footNoRAttn, "retry 1") || strings.Contains(footNoRAttn, "retry 2") {
		t.Errorf("Tab 3 Attention with only Deferred+Sparkle+TeamIDMismatch MUST hide R retry: %s", footNoRAttn)
	}
	var modNoR tea.Model = rmNonRetry
	modNoR, _ = modNoR.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	rmNonRetry = modNoR.(ReportModel)
	if rmNonRetry.confirm.kind != confirmNone {
		t.Fatalf("pressing 'R' when only Deferred+Sparkle+TeamIDMismatch exist must be a no-op, got %v", rmNonRetry.confirm.kind)
	}
}

func TestExecRetryPassesActiveRecordDryRun(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	makeRec := func(dryRun bool) *state.RunRecord {
		return &state.RunRecord{
			Version: "6.1.1",
			Result:  "failed",
			DryRun:  dryRun,
			Steps: []state.StepRecord{
				{
					ID: "rust", ShortName: "Rust", Status: state.StatusFail,
					Problems: []state.Problem{{Severity: state.StatusFail, Category: "network", Message: "connection reset by peer"}},
				},
			},
		}
	}

	var calls []bool
	var ranIDs []string
	actions := ReportActions{
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) {
			calls = append(calls, dryRun)
			ranIDs = append([]string(nil), stepIDs...)
			return stubExecCmd{}, &RetryExecResult{StepIDs: stepIDs}
		},
	}

	// 1. Dry-run record (`macup check`) passes dryRun == true.
	rm := NewReportModel(makeRec(true), theme, 120, 34, actions)
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	rm = mod.(ReportModel)
	if len(calls) != 1 || !calls[0] || strings.Join(ranIDs, ",") != "rust" {
		t.Fatalf("expected dry-run retry to pass dryRun=true for [rust], got calls=%v ids=%v", calls, ranIDs)
	}

	// 2. Live record passes dryRun == false (also mirrors Tab 7 History switching active m.rec).
	rmLive := NewReportModel(makeRec(false), theme, 120, 34, actions)
	mod = rmLive
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if len(calls) != 2 || calls[1] || strings.Join(ranIDs, ",") != "rust" {
		t.Fatalf("expected live retry to pass dryRun=false for [rust], got calls=%v ids=%v", calls, ranIDs)
	}

	// 3. Switching active record on the same model (History tab switch) reflects the new record's DryRun.
	rm.rec = makeRec(false)
	_ = rm.execRetryCmd([]string{"rust"})
	if len(calls) != 3 || calls[2] {
		t.Fatalf("expected switched live record to pass dryRun=false, got calls=%v", calls)
	}
	rm.rec = makeRec(true)
	_ = rm.execRetryCmd([]string{"rust"})
	if len(calls) != 4 || !calls[3] {
		t.Fatalf("expected switched dry-run record to pass dryRun=true, got calls=%v", calls)
	}
}

func TestDryRunRetryUXWordingAndOverviewRetryCue(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	dryRec := &state.RunRecord{
		Version:  "6.1.1",
		Result:   "failed",
		DryRun:   true,
		Failures: []string{"connection reset by peer"},
		Steps: []state.StepRecord{
			{
				ID: "rust", ShortName: "Rust", Status: state.StatusFail,
				Problems: []state.Problem{{Severity: state.StatusFail, Category: "network", Message: "connection reset by peer"}},
			},
		},
	}
	actions := ReportActions{
		BuildRetryExec: func(stepIDs []string, dryRun, trustTeamID bool) (tea.ExecCommand, *RetryExecResult) {
			return stubExecCmd{}, &RetryExecResult{StepIDs: stepIDs}
		},
	}

	rm := NewReportModel(dryRec, theme, 122, 34, actions)
	// Footer & confirm prompts must say re-check / dry-run so users know nothing mutates.
	footOv := stripANSI(rm.renderBottomBar(118))
	if !strings.Contains(footOv, "re-check 1 net") {
		t.Errorf("dry-run Tab 1 footer expected 're-check 1 net': %s", footOv)
	}
	rm.activeTab = tabAttention
	attnView := stripANSI(rm.View())
	if !strings.Contains(attnView, "Re-check step 'rust' (dry-run)") || !strings.Contains(attnView, "R re-check") {
		t.Errorf("dry-run Tab 3 view expected dry-run re-check cues:\n%s", attnView)
	}
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	rm = mod.(ReportModel)
	if !strings.Contains(rm.confirm.prompt, "Re-check step 'rust' (dry-run)?") {
		t.Errorf("dry-run single 'r' prompt mismatch: %q", rm.confirm.prompt)
	}
	rm.confirm = confirmState{}
	mod = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'R'}})
	rm = mod.(ReportModel)
	if !strings.Contains(rm.confirm.prompt, "Re-check 1 net drop (dry-run: rust)?") {
		t.Errorf("dry-run batch 'R' prompt mismatch: %q", rm.confirm.prompt)
	}
	// Command Palette retry-all label reflects dry-run.
	foundPal := false
	for _, c := range rm.filteredPaletteCmds() {
		if c.id == "retry-all" {
			foundPal = true
			if !strings.Contains(c.label, "Re-check") || !strings.Contains(c.label, "dry-run") {
				t.Errorf("dry-run palette retry-all label mismatch: %+v", c)
			}
		}
	}
	if !foundPal {
		t.Fatal("missing retry-all command in palette")
	}
	// Static --plain dry-run report suggests `macup check --only`, pure 7-bit ASCII.
	plainDry := RenderReport(dryRec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
	assertPure7BitASCII(t, "plain_dry_report", plainDry)
	if !strings.Contains(plainDry, "net re-check  macup check --only rust") {
		t.Errorf("plain dry-run report should recommend 'macup check --only rust':\n%s", plainDry)
	}

	// Toast after dry-run retry says Re-checked (dry-run).
	mod, _ = rm.Update(retryDoneMsg{res: &RetryExecResult{
		StepIDs: []string{"rust"},
		Records: []state.StepRecord{{ID: "rust", ShortName: "Rust", Status: state.StatusOK, DurationSec: 2}},
	}})
	rm = mod.(ReportModel)
	if !strings.Contains(rm.toastText, "Re-checked Rust (dry-run)") {
		t.Errorf("dry-run retry toast mismatch: %q", rm.toastText)
	}

	// Overview recovered-retry cue: visible when Retries > 0 and hidden when Retries == 0.
	recovRec := &state.RunRecord{
		Version: "6.1.1",
		Result:  "ok",
		Steps: []state.StepRecord{
			{ID: "brew-upgrade", ShortName: "Brew upgrade", Status: state.StatusOK, Retries: 2, Summary: "up to date"},
		},
	}
	rmRecov := NewReportModel(recovRec, theme, 120, 34, ReportActions{})
	ovRecov := stripANSI(rmRecov.View())
	if !strings.Contains(ovRecov, "recovered (2 retries)") {
		t.Errorf("Tab 1 Overview missing recovered retry cue:\n%s", ovRecov)
	}
	mdRecov := RenderReport(recovRec, ReportOptions{Mode: ModeMD, Full: true})
	if !strings.Contains(mdRecov, "recovered (2 retries)") {
		t.Errorf("Markdown export missing recovered retry cue:\n%s", mdRecov)
	}
	cleanRec := &state.RunRecord{
		Version: "6.1.1",
		Result:  "ok",
		Steps: []state.StepRecord{
			{ID: "brew-upgrade", ShortName: "Brew upgrade", Status: state.StatusOK, Summary: "up to date"},
		},
	}
	if d := DigestRun(cleanRec); d.TotalRetries != 0 || d.RecoveredRetries != 0 {
		t.Fatalf("clean run should have 0 retries, got %+v", d)
	}
	for _, hr := range DigestRun(cleanRec).HealthRows {
		if hr.Label == "Network" {
			t.Fatalf("clean 0-retry run must not emit Network health row: %+v", hr)
		}
	}
}

func TestStepPickerFilterAndAutonomyCues(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconNerd)
	steps := []*engine.Step{
		{ID: "brew-update", ShortName: "Brew update", Name: "Homebrew update", Lane: state.LaneBrew, Autonomy: engine.AutonomySafe},
		{ID: "uv-python", ShortName: "uv Python", Name: "uv Python runtimes", Lane: state.LaneToolchains, Autonomy: engine.AutonomyIdleOnly},
		{ID: "macports", ShortName: "MacPorts", Name: "MacPorts packages", Lane: state.LaneSystem, NeedsSudo: true, Autonomy: engine.AutonomyInteractiveOnly},
	}
	pm := NewPickerModel(PickerConfig{
		Theme:  theme,
		Steps:  steps,
		Est:    map[string]int{"brew-update": 4, "uv-python": 3},
		Width:  132,
		Height: 34,
	})

	view := stripANSI(pm.View())
	if !strings.Contains(view, "safe") || !strings.Contains(view, "idle") || !strings.Contains(view, "filter") {
		t.Errorf("wide Step Picker missing autonomy cues or / filter hint:\n%s", view)
	}

	// Open filter with '/', verify Apply Filter pill, type 'python', apply with Enter.
	var mod tea.Model = pm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	pm = mod.(PickerModel)
	if !pm.searching {
		t.Fatal("expected '/' to activate picker search")
	}
	searchView := stripANSI(pm.View())
	if !strings.Contains(searchView, "Apply Filter") {
		t.Errorf("expected 'Apply Filter' CTA while searching:\n%s", searchView)
	}
	for _, ch := range "python" {
		mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{ch}})
	}
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEnter})
	pm = mod.(PickerModel)
	if pm.searching || pm.query != "python" {
		t.Fatalf("expected searching=false query='python', got searching=%v query=%q", pm.searching, pm.query)
	}
	if vis := pm.filteredSteps(); len(vis) != 1 || vis[0].ID != "uv-python" {
		t.Fatalf("expected only uv-python visible, got %+v", vis)
	}

	// 'n' deselects ONLY filtered steps (brew-update & macports stay selected!).
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	pm = mod.(PickerModel)
	if pm.selected["uv-python"] || !pm.selected["brew-update"] || !pm.selected["macports"] {
		t.Fatalf("expected 'n' while filtered to only deselect uv-python, got %+v", pm.selected)
	}

	// Esc clears filter without cancelling the picker.
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	pm = mod.(PickerModel)
	if pm.Cancelled() || pm.query != "" {
		t.Fatalf("first Esc should clear active filter without cancelling, got cancelled=%v query=%q", pm.Cancelled(), pm.query)
	}

	// Filter by autonomy keyword 'safe' and non-matching query empty state.
	pm.query = "safe"
	if vis := pm.filteredSteps(); len(vis) != 1 || vis[0].ID != "brew-update" {
		t.Fatalf("expected 'safe' filter to match brew-update, got %+v", vis)
	}
	pm.query = "zzzz-nomatch"
	emptyView := stripANSI(pm.View())
	if !strings.Contains(emptyView, "No steps match") {
		t.Errorf("expected clean empty filter state:\n%s", emptyView)
	}

	// Esc clears empty filter, second Esc cancels picker cleanly.
	mod = pm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyEsc})
	pm = mod.(PickerModel)
	if !pm.Cancelled() {
		t.Fatal("expected second Esc with empty query to cancel picker")
	}
}
