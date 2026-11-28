package ui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/harvey/macup/internal/state"
)

func sampleRunRecord() *state.RunRecord {
	t0 := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	return &state.RunRecord{
		Version:       "4.0.0",
		Start:         t0,
		End:           t0.Add(180 * time.Second),
		DurationSec:   180,
		EstTotalSec:   300,
		Result:        "warnings",
		Parallel:      true,
		Host:          "Harvey\u2019s MacBook Pro", // curly apostrophe!
		MacOS:         "27.0.1",
		LogShort:      "~/Library/Logs/macup/macup-20261128-090000.log",
		MDPath:        "~/.local/share/macup/last-report.md",
		TotalSteps:    3,
		SelectedSteps: 3,
		DiskBeforeKiB: 480000000,
		DiskAfterKiB:  482000000,
		Warnings:      []string{"softwareupdate failed"},
		Failures:      []string{},
		TotalChanges:  1,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
				Status: state.StatusOK, Summary: "1 upgraded: gh", StartOffsetSec: 0, DurationSec: 120,
				Changes: []state.Change{{Group: "Formulae", Name: "gh", Old: "2.105.0", New: "2.106.0", Display: "gh 2.105.0 -> 2.106.0"}},
			},
			{
				Index: 2, ID: "macos-updates", ShortName: "macOS updates", Lane: state.LaneSystem,
				Status: state.StatusWarn, Summary: "couldn't check", StartOffsetSec: 0, DurationSec: 15,
				Problems: []state.Problem{{Severity: state.StatusWarn, StepID: "macos-updates", StepName: "macOS updates", Message: "softwareupdate failed"}},
				// Intentionally no FixHints to verify no blank "fix  " row is rendered!
			},
			{
				Index: 3, ID: "final-check", ShortName: "Final check", Lane: state.LaneWrapup,
				Status: state.StatusOK, Summary: "Homebrew: 0 outdated", StartOffsetSec: 120, DurationSec: 1,
				Health: []state.HealthEntry{
					{Key: "Homebrew", Value: "0 outdated"},
					{Key: "Node (nvm)", Value: "v26.13.1"},
					{Key: "Node (brew)", Value: "v26.13.1"},
				},
			},
		},
	}
}

func TestRenderReportASCIIPurityAndCurlyQuotes(t *testing.T) {
	rec := sampleRunRecord()
	out := RenderReport(rec, ReportOptions{Width: 99, Mode: ModeASCII, Full: true})

	if strings.Contains(out, "\x1b") {
		t.Fatalf("ASCII report must contain zero ANSI escape codes")
	}
	for i, r := range out {
		if r != '\n' && (r < 0x20 || r > 0x7e) {
			t.Fatalf("non-ASCII rune %U at byte %d in ASCII report", r, i)
		}
	}
	if !strings.Contains(out, "Harvey's MacBook Pro") {
		t.Errorf("expected curly apostrophe converted to ASCII ', got:\n%s", out)
	}
	if strings.Contains(out, "    fix  \n") || strings.Contains(out, "fix        ") {
		t.Errorf("expected no blank fix line when FixHints is empty:\n%s", out)
	}
	if !strings.Contains(out, "Node v26.13.1 (nvm, brew)") {
		t.Errorf("expected deduplicated Node version in Health:\n%s", out)
	}
}

func TestRenderReportMarkdownAndValidJSON(t *testing.T) {
	rec := sampleRunRecord()
	md := RenderReport(rec, ReportOptions{Mode: ModeMD, Full: true})
	if !strings.Contains(md, "## What changed (1)") || !strings.Contains(md, "gh 2.105.0 → 2.106.0") {
		t.Errorf("unexpected markdown:\n%s", md)
	}
	// Empty strings must still marshal to valid JSON (fixing v3.1 jstr "" bug).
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
