package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func TestReportClearsOldColumnsOnShrink(t *testing.T) {
	m := NewReportModel(sampleRunRecord(), NewTheme(ModeColor), 144, 30, ReportActions{})
	m.activeTab = tabAttention
	for _, width := range []int{144, 78, 78, 122, 144, 78} {
		oldWidth := m.width
		next, cmd := m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		m = next.(ReportModel)
		if m.activeTab != tabAttention || m.width != width || m.settingsMod.width != width || m.autopilotMod.width != width {
			t.Fatalf("resize to %d lost tab or child dimensions", width)
		}
		if width < oldWidth {
			if cmd == nil || cmd() != tea.ClearScreen() {
				t.Fatalf("shrinking %d to %d columns must clear the previous frame", oldWidth, width)
			}
		} else if cmd != nil {
			t.Fatalf("unexpected redraw command for %d to %d columns", oldWidth, width)
		}
	}
}

func sampleRunRecord() *state.RunRecord {
	t0 := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	return &state.RunRecord{
		Version:       "4.0.0",
		Start:         t0,
		End:           t0.Add(102 * time.Second),
		DurationSec:   102,
		EstTotalSec:   300,
		Result:        "warnings",
		Parallel:      true,
		Host:          "Harvey\u2019s MacBook Pro", // curly apostrophe!
		MacOS:         "27.2.1",
		LogShort:      "~/Library/Logs/macup/macup-20261128-090000.log",
		MDPath:        "~/.local/share/macup/last-report.md",
		TotalSteps:    4,
		SelectedSteps: 4,
		SudoNeeded:    true,
		PasswordCount: 1,
		DiskBeforeKiB: 480000000,
		DiskAfterKiB:  482000000,
		Warnings:      []string{"softwareupdate failed", "1 app outside Brew/MAS"},
		Failures:      []string{},
		TotalChanges:  2,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
				Status: state.StatusOK, Summary: "2 upgraded: gh, cursor", StartOffsetSec: 0, DurationSec: 72, EstSec: 200,
				Changes: []state.Change{
					{Group: "Formulae", Name: "gh", Old: "2.105.0", New: "2.106.0", Display: "gh 2.105.0 -> 2.106.0"},
					{Group: "Casks", Name: "cursor", Old: "3.32.4", New: "3.32.10", Display: "cursor 3.32.4 -> 3.32.10"},
				},
			},
			{
				Index: 2, ID: "rust", ShortName: "Rust", Lane: state.LaneToolchains,
				Status: state.StatusOK, Summary: "rustc 1.100.1", StartOffsetSec: 0, DurationSec: 45,
				Current: []state.CurrentItem{{Name: "rustc", Version: "1.100.1"}},
			},
			{
				Index: 3, ID: "apps-audit", ShortName: "Apps audit", Lane: state.LaneSystem,
				Status: state.StatusWarn, Summary: "1 outdated", StartOffsetSec: 0, DurationSec: 12,
				Problems: []state.Problem{{Severity: state.StatusWarn, StepID: "apps-audit", StepName: "Apps audit", Message: "1 app outside Brew/MAS has updates available"}},
				SparkleUpdates: []state.SparkleUpdate{
					{AppName: "iTerm", Current: "3.7.7", Latest: "3.7.9", HomebrewCask: "iterm2"},
				},
			},
			{
				Index: 4, ID: "final-check", ShortName: "Final check", Lane: state.LaneWrapup,
				Status: state.StatusOK, Summary: "Homebrew: 0 outdated", StartOffsetSec: 72, DurationSec: 30,
				Health: []state.HealthEntry{
					{Key: "Homebrew", Value: "0 outdated"},
					{Key: "Node (nvm)", Value: "v26.13.1"},
					{Key: "Node (brew)", Value: "v26.13.1"},
				},
			},
		},
	}
}

func TestEmptyChangesNeverImplyUpdatesWereUnnecessary(t *testing.T) {
	for _, name := range []string{"deferred", "incomplete", "selected", "interrupted", "dry-run"} {
		t.Run(name, func(t *testing.T) {
			rec := &state.RunRecord{
				Version: "6.3.0", Result: "ok", TotalSteps: 1, SelectedSteps: 1,
				Steps: []state.StepRecord{{Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Status: state.StatusOK}},
			}
			want := "No updates recorded."
			switch name {
			case "deferred":
				rec.TotalSteps = 5
				rec.Steps[0].DeferredCasks = []state.DeferredCask{{
					Cask: "demo", AppName: "Demo.app", Old: "1.0.0", New: "1.0.1", Cached: true, Reason: "Demo.app is running",
				}}
			case "incomplete":
				rec.Steps[0].Incomplete = true
			case "selected":
				rec.TotalSteps = 5
			case "interrupted":
				rec.Result = "interrupted"
			case "dry-run":
				rec.DryRun = true
				rec.Steps[0].PendingUpdates = 1
				want = "Dry run. No changes applied."
			}
			m := NewReportModel(rec, NewTheme(ModeASCII), 100, 36, ReportActions{})
			m.histRuns = []*state.RunRecord{rec}
			static := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
			if name == "deferred" && (!strings.Contains(static, "Deferred") || !strings.Contains(static, "1.0.0 -> 1.0.1")) {
				t.Errorf("missing deferred version: %s", static)
			}
			for view, out := range map[string]string{
				"static":   static,
				"receipt":  RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, CardMode: "receipt"}),
				"overview": strings.Join(m.overviewLines(100, 30), "\n"),
				"changes":  m.renderChangesTab(100, 30),
				"history":  m.renderHistoryBottomCard(100),
				"markdown": RenderReport(rec, ReportOptions{Mode: ModeMD}),
			} {
				if view != "markdown" {
					assertPure7BitASCII(t, view, out)
				}
				if !strings.Contains(out, want) || strings.Contains(out, "nothing to update") || strings.Contains(out, "All systems current") {
					t.Errorf("%s misrepresented %s: %s", view, name, out)
				}
			}
		})
	}
}

func TestRenderReportASCIIPurityAndWidths(t *testing.T) {
	rec := sampleRunRecord()
	// Add a second Sparkle update so wide 2-column Attention grid is also exercised!
	rec.Steps[2].SparkleUpdates = append(rec.Steps[2].SparkleUpdates, state.SparkleUpdate{
		AppName: "AppCleaner", Current: "3.6.8", Latest: "3.7.0", HomebrewCask: "appcleaner",
	})
	for _, width := range []int{60, 76, 100, 120, 144, 180} {
		out := RenderReport(rec, ReportOptions{Width: width, Mode: ModeASCII, Full: true})
		if strings.Contains(out, "\x1b") {
			t.Fatalf("width=%d: ASCII report must contain zero ANSI escape codes", width)
		}
		for i, r := range out {
			if r != '\n' && (r < 0x20 || r > 0x7e) {
				t.Fatalf("width=%d: non-ASCII rune %U at byte %d in ASCII report", width, r, i)
			}
		}
		// Check every bordered line fits strictly within outer width.
		for lnIdx, ln := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if strings.HasPrefix(ln, "+") || strings.HasPrefix(ln, "|") {
				if gotW := lipgloss.Width(ln); gotW != width {
					t.Errorf("width=%d line %d: got %d cols, want %d:\n%s", width, lnIdx, gotW, width, ln)
				}
			}
		}
	}

	out100 := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
	if !strings.Contains(out100, "Harvey's MacBook Pro") {
		t.Errorf("expected curly apostrophe converted to ASCII ':\n%s", out100)
	}
	if !strings.Contains(out100, "Node v26.13.1 (nvm, brew)") {
		t.Errorf("expected deduplicated Node version in Health:\n%s", out100)
	}
	if !strings.Contains(out100, "macup adopt --force iterm2") {
		t.Errorf("expected --force adopt hint for outdated Sparkle app:\n%s", out100)
	}
}

func TestRenderReportBentoColorAndReceipt(t *testing.T) {
	rec := sampleRunRecord()
	out := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeColor, Full: false})
	if !strings.Contains(out, "UPDATES") || !strings.Contains(out, "DURATION") || !strings.Contains(out, "SPACE") || !strings.Contains(out, "HEALTH") {
		t.Errorf("expected 4-column KPI strip in Bento report:\n%s", out)
	}
	if !strings.Contains(out, "Timeline") || !strings.Contains(out, "Slowest steps") {
		t.Errorf("expected 2-col Timeline + Slowest cards:\n%s", out)
	}

	receipt := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, CardMode: "receipt"})
	lineCount := len(strings.Split(strings.TrimRight(receipt, "\n"), "\n"))
	if lineCount > 10 {
		t.Errorf("expected compact scrollback receipt <=10 lines, got %d:\n%s", lineCount, receipt)
	}
}

func TestInteractiveReportModelNavigationAndLogs(t *testing.T) {
	rec := sampleRunRecord()
	// Write a sample run log and verify lazy loading in Tab 5!
	logPath := filepath.Join(t.TempDir(), "macup-test.log")
	_ = os.WriteFile(logPath, []byte("[brew-upgrade] upgraded gh\n[apps-audit] WARN: iTerm outdated\n +- macup 4.0.0\n"), 0o644)
	rec.LogPath = logPath

	m := NewReportModel(rec, NewTheme(ModeColor), 104, 36, ReportActions{})
	for _, tabKey := range []string{"1", "2", "3", "4", "5", "?"} {
		nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(tabKey)})
		m = nm.(ReportModel)
		view := m.View()
		if strings.TrimSpace(view) == "" {
			t.Fatalf("tab %q rendered empty view", tabKey)
		}
	}
	// Close help, check logs lazily loaded and excluded appended static card.
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = nm.(ReportModel)
	if len(m.allLogs) != 2 {
		t.Fatalf("expected 2 log lines parsed (excluding appended card), got %d: %v", len(m.allLogs), m.allLogs)
	}

	// Verify TaskAdopt outcome resolves Sparkle attention item in-place!
	m, _ = deliverTaskOutcome(m, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind:  TaskAdopt,
		Adopt: &AdoptExecResult{AppName: "iTerm", Cask: "iterm2"},
	})
	if m.digest.UnresolvedAttn != 0 {
		t.Fatalf("expected 0 unresolved attention items after adopt, got %d", m.digest.UnresolvedAttn)
	}
}

func TestRenderReportMarkdownAndValidJSON(t *testing.T) {
	rec := sampleRunRecord()
	md := RenderReport(rec, ReportOptions{Mode: ModeMD, Full: true})
	if !strings.Contains(md, "## What changed (2)") || !strings.Contains(md, "gh 2.105.0 → 2.106.0") {
		t.Errorf("unexpected markdown:\n%s", md)
	}
	rec.Host = ""
	rec.LogShort = ""
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("json marshal failed: %v", err)
	}
	var roundtrip state.RunRecord
	if err := json.Unmarshal(raw, &roundtrip); err != nil {
		t.Fatalf("json unmarshal failed: %v", err)
	}
}

func TestPickerModelNavigationAndSelection(t *testing.T) {
	steps := []*engine.Step{
		{ID: "brew-update", Name: "Homebrew update", ShortName: "Homebrew update", Lane: state.LaneBrew},
		{ID: "brew-upgrade", Name: "Homebrew upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew},
		{ID: "rust", Name: "Rust", ShortName: "Rust", Lane: state.LaneToolchains},
		{ID: "apps-audit", Name: "Apps audit", ShortName: "Apps audit", Lane: state.LaneSystem},
	}
	pm := NewPickerModel(PickerConfig{
		Theme:  NewTheme(ModeASCII),
		Steps:  steps,
		Est:    map[string]int{"brew-upgrade": 60, "rust": 12},
		Host:   "MacBook Pro",
		MacOS:  "27.2.1",
		Width:  104,
		Height: 34,
	})
	// View renders cleanly at wide and narrow widths with pure ASCII
	v := pm.View()
	if !strings.Contains(v, "INTERACTIVE PICKER") || strings.Contains(v, "\x1b") {
		t.Fatalf("unexpected ASCII picker render:\n%s", v)
	}
	// Toggle step 0 off via Space
	nm, _ := pm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	pm = nm.(PickerModel)
	if pm.Selected()["brew-update"] {
		t.Fatalf("expected brew-update toggled off")
	}
	// Toggle lane 1 (Brew) on via '1'
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	pm = nm.(PickerModel)
	if !pm.Selected()["brew-update"] || !pm.Selected()["brew-upgrade"] {
		t.Fatalf("expected brew lane toggled back on")
	}
	// Press 'n' (none) -> Enter should NOT confirm with 0 selected
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	pm = nm.(PickerModel)
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	pm = nm.(PickerModel)
	if pm.Confirmed() {
		t.Fatalf("picker must not confirm when 0 steps are selected")
	}
	// Press 'a' (all) -> Enter confirms
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	pm = nm.(PickerModel)
	nm, _ = pm.Update(tea.KeyMsg{Type: tea.KeyEnter})
	pm = nm.(PickerModel)
	if !pm.Confirmed() || len(pm.Selected()) != 4 {
		t.Fatalf("expected picker confirmed with 4 steps, got confirmed=%v sel=%v", pm.Confirmed(), pm.Selected())
	}
}

func TestSevenTabReportAppsHistoryAndCommandPalette(t *testing.T) {
	rec := sampleRunRecord()
	older := sampleRunRecord()
	older.Start = rec.Start.Add(-24 * time.Hour)
	older.TotalChanges = 1

	apps := []state.UnmanagedApp{
		{Name: "iTerm", Version: "3.7.7", Latest: "3.7.9", Outdated: true, HasSparkle: true, HomebrewCask: "iterm2"},
		{Name: "Blender", Version: "5.2.2", HomebrewCask: "blender"},
	}

	actions := ReportActions{
		PreloadedApps: apps,
		LoadHistory:   func() []*state.RunRecord { return []*state.RunRecord{rec, older} },
		RunDoctor: func() DoctorReport {
			return DoctorReport{
				Checks:  []DoctorCheck{{Name: "Config", Status: state.StatusOK, Detail: "Valid TOML"}},
				Healthy: 1,
			}
		},
	}

	m := NewReportModel(rec, NewTheme(ModeColor), 104, 36, actions)

	// Tab 6 (Apps): select first app, verify view and TaskAdopt batch outcome syncs Attention!
	nm, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'6'}})
	m = nm.(ReportModel)
	if !strings.Contains(m.View(), "Apps Audit & Homebrew Adoption") || !strings.Contains(m.View(), "iterm2") {
		t.Fatalf("expected Tab 6 Apps view with iterm2:\n%s", m.View())
	}
	m, _ = deliverTaskOutcome(m, TaskRequest{Kind: TaskAdopt}, &TaskOutcome{
		Kind:       TaskAdopt,
		BatchAdopt: &BatchAdoptExecResult{Adopted: []string{"iterm2"}},
	})
	if m.digest.UnresolvedAttn != 0 || !m.appsAdopted["iterm2"] {
		t.Fatalf("expected batch adopt to resolve attention & mark app adopted (unres=%d)", m.digest.UnresolvedAttn)
	}

	// Tab 7 (History): load runs, toggle diff ('d'), verify RenderDiffCard renders!
	nm, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'7'}})
	m = nm.(ReportModel)
	if cmd != nil {
		nm, _ = m.Update(cmd())
		m = nm.(ReportModel)
	}
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	m = nm.(ReportModel)
	if !strings.Contains(m.View(), "macup diff") {
		t.Fatalf("expected Tab 7 History diff card after pressing 'd':\n%s", m.View())
	}

	// Command Palette (:) -> type "doctor" -> Enter -> doctorLoadedMsg renders Doctor overlay!
	nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{':'}})
	m = nm.(ReportModel)
	if m.overlay != overlayPalette || !strings.Contains(m.View(), "Command Palette") {
		t.Fatalf("expected Command Palette overlay after ':'")
	}
	for _, r := range "doctor" {
		nm, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = nm.(ReportModel)
	}
	nm, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = nm.(ReportModel)
	if cmd != nil {
		nm, _ = m.Update(cmd())
		m = nm.(ReportModel)
	}
	if m.overlay != overlayDoctor || !strings.Contains(m.View(), "macup doctor") {
		t.Fatalf("expected inline Doctor overlay from Command Palette:\n%s", m.View())
	}
}

func TestDoctorAndDiffCardASCIIPurityAndWidths(t *testing.T) {
	rep := DoctorReport{
		Checks: []DoctorCheck{
			{Name: "Touch ID for sudo", Status: state.StatusWarn, Detail: "Off — sudo prompts for password", Fix: "macup touchid --enable"},
			{Name: "Homebrew", Status: state.StatusOK, Detail: "7.0.17 · 276 formulae · 20 casks"},
		},
		DurationMs: 420,
		Healthy:    1,
		Warnings:   1,
	}
	diff := state.ComputeRunDiff([]*state.RunRecord{sampleRunRecord()}, 1, 1)
	for _, w := range []int{60, 76, 100, 144, 180} {
		for _, out := range []string{
			RenderDoctorCard(rep, w, NewTheme(ModeASCII)),
			RenderDiffCard(diff, "", w, true, NewTheme(ModeASCII)),
		} {
			if strings.Contains(out, "\x1b") {
				t.Fatalf("width=%d: ASCII card contained ANSI escapes", w)
			}
			for i, r := range out {
				if r != '\n' && (r < 0x20 || r > 0x7e) {
					t.Fatalf("width=%d: non-ASCII rune %U at byte %d", w, r, i)
				}
			}
			for lnIdx, ln := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if gotW := lipgloss.Width(ln); gotW != w {
					t.Errorf("width=%d line %d: got %d cols, want %d:\n%s", w, lnIdx, gotW, w, ln)
				}
			}
		}
	}
}

func TestResponsiveFullTerminalDimensions(t *testing.T) {
	rec := sampleRunRecord()
	steps := []*engine.Step{
		{ID: "brew-update", Name: "Homebrew update", ShortName: "Homebrew update", Lane: state.LaneBrew},
		{ID: "rust", Name: "Rust", ShortName: "Rust", Lane: state.LaneToolchains},
		{ID: "apps-audit", Name: "Apps audit", ShortName: "Apps audit", Lane: state.LaneSystem},
		{ID: "orbstack", Name: "OrbStack", ShortName: "OrbStack", Lane: state.LaneServices},
		{ID: "final-check", Name: "Final check", ShortName: "Final check", Lane: state.LaneWrapup},
	}

	for _, sz := range [][2]int{{76, 26}, {108, 36}, {148, 44}, {184, 50}} {
		tw, th := sz[0], sz[1]
		wantW := ShellWidth(tw)
		if wantW < 140 && tw >= 148 {
			t.Fatalf("expected full terminal width usage for tw=%d, got ShellWidth=%d", tw, wantW)
		}

		// 1. ReportModel uses full width & pinned footer height
		rm := NewReportModel(rec, NewTheme(ModeASCII), tw, th, ReportActions{})
		rv := rm.View()
		rLines := strings.Split(rv, "\n")
		if len(rLines) != th-1 {
			t.Errorf("ReportModel(%dx%d): got %d lines, want %d (pinned footer)", tw, th, len(rLines), th-1)
		}
		if gotW := lipgloss.Width(strings.TrimLeft(rLines[2], " ")); gotW != wantW {
			t.Errorf("ReportModel(%dx%d): top rule width=%d, want %d", tw, th, gotW, wantW)
		}

		// 2. Live TUIModel uses full width & pinned footer height
		tm := NewTUIModel(TUIConfig{
			Theme:    NewTheme(ModeASCII),
			Steps:    steps,
			RunStart: time.Now(),
			Host:     "MacBook Pro",
			MacOS:    "27.2.1",
		})
		tm.width = tw
		tm.height = th
		tv := tm.View()
		tLines := strings.Split(tv, "\n")
		if len(tLines) != th-1 {
			t.Errorf("TUIModel(%dx%d): got %d lines, want %d (pinned footer)", tw, th, len(tLines), th-1)
		}

		// 3. PickerModel uses full width & pinned footer height
		pm := NewPickerModel(PickerConfig{
			Theme:  NewTheme(ModeASCII),
			Steps:  steps,
			Width:  tw,
			Height: th,
		})
		pv := pm.View()
		pLines := strings.Split(pv, "\n")
		if len(pLines) != th-1 {
			t.Errorf("PickerModel(%dx%d): got %d lines, want %d (pinned footer)", tw, th, len(pLines), th-1)
		}
	}
}
