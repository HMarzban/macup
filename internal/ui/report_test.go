package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/harvey/macup/internal/state"
)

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

func TestRenderReportASCIIPurityAndWidths(t *testing.T) {
	rec := sampleRunRecord()
	for _, width := range []int{60, 76, 100, 120} {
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

	// Verify adoptDoneMsg resolves Sparkle attention item in-place!
	nm, _ = m.Update(adoptDoneMsg{res: &AdoptExecResult{AppName: "iTerm", Cask: "iterm2"}})
	m = nm.(ReportModel)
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
