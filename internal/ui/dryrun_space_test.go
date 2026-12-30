package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/state"
)

func TestDryRunClaimsNoDiskChange(t *testing.T) {
	rec := &state.RunRecord{
		Version: "6.5.0", Start: time.Now(), DryRun: true, Result: "ok",
		DurationSec: 40, EstTotalSec: 120,
		DiskBeforeKiB: 90 << 20, DiskAfterKiB: 92 << 20,
		Steps: []state.StepRecord{{ID: "housekeeping", ShortName: "Housekeeping", Status: state.StatusOK}},
	}
	cells := buildKPICells(rec, DigestRunWithRules(rec, nil, time.Time{}), NewTheme(ModeASCII))
	if got := ansi.Strip(cells[2].val + " " + cells[2].sub); strings.Contains(got, "freed") {
		t.Errorf("a dry run reports a disk change as its own: %q", got)
	}
	if got := ansi.Strip(cells[1].sub); !strings.Contains(got, "est. ") || strings.Contains(got, "usual ") {
		t.Errorf("the time guess is not called an estimate: %q", got)
	}
	for _, row := range DigestRunWithRules(rec, nil, time.Time{}).HealthRows {
		if row.Label == "Disk" && strings.Contains(row.Val, "(") {
			t.Errorf("disk row shows a delta: %q", row.Val)
		}
	}
}

func TestWrapTextWrapsWideCharactersByColumns(t *testing.T) {
	in := strings.Repeat("\u4fee\u590d", 30)
	lines := wrapText(in, 20, false)
	for _, l := range lines {
		if w := lipgloss.Width(l); w > 20 {
			t.Errorf("line is %d columns: %q", w, l)
		}
	}
	if got := strings.Join(lines, ""); got != in {
		t.Errorf("characters lost: %q", got)
	}
}

func TestNerdFontNamesAsTerminalsStoreThem(t *testing.T) {
	for _, name := range []string{"MesloLGSNF-Regular 13", "MesloLGSNFM-Regular 13", "JetBrainsMonoNFP-Bold 12", "HackNF 12"} {
		if !ContainsNerdFontName(name) {
			t.Errorf("%q not recognised", name)
		}
	}
	for _, name := range []string{"Monaco 12", "SFMono-Regular 13", "Menlo-Regular 12"} {
		if ContainsNerdFontName(name) {
			t.Errorf("%q wrongly recognised", name)
		}
	}
}
