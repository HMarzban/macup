package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// oneMany matches "1 steps", "1 of 1 steps" or "1 GUI casks", but not "v1.1 steps".
var oneMany = regexp.MustCompile(`(^|[^.\d#])\b1 (of 1 )?([A-Za-z-]+ ){0,2}?(steps|lines|runs|casks|apps|failures|snapshots|updates|packages|releases|fonts)\b`)

func TestCountsOfOneAreSingular(t *testing.T) {
	theme := NewTheme(ModeColor)
	rec := &state.RunRecord{Version: "6.5.0", Result: "ok", DurationSec: 4,
		Steps: []state.StepRecord{{ID: "brew-upgrade", Name: "Homebrew", Status: state.StatusOK, DurationSec: 4}}}
	d := DigestRun(rec)
	diff := state.RunDiff{FromRun: 1, ToRun: 2, RunCount: 1, TotalUpdates: 1, UniqueItems: 1}
	staged := AutopilotSnapshot{Mode: "prefetch", Installed: true, Staged: []state.StagedCask{{Token: "cursor"}}}
	record := []*state.RollbackRecord{{Kind: "cask", Name: "cursor", Status: "active"}}
	quarantine := []state.QuarantineEntry{{Key: "cask:cursor", BadVersion: "2", FailCount: 1, Quarantined: true}}
	settings := NewSettingsModel(AppSettings{MaxParallelSteps: 1}, theme, true, nil)
	report := NewReportModel(rec, theme, 120, 40, ReportActions{})

	for name, out := range map[string]string{
		"kpi":        RenderKPIStripOnly(rec, d, 100, theme),
		"slowest":    strings.Join(BuildSlowestLines(rec, d, 90, false, theme), "\n") + report.View(),
		"every step": RenderEveryStepCard(rec, 100, theme),
		"diff":       RenderDiffCard(diff, "", 100, true, theme) + RenderDiffMarkdown(diff),
		"autopilot":  RenderAutopilotCard(staged, theme, 100),
		"rollback":   RenderRollbackCard(record, quarantine, theme, 100),
		"parallel":   settings.valueDisplay("max_parallel"),
		"picker":     sliceNeutralViewport([]string{"a", "b", "c"}, 0, 2, theme),
	} {
		for _, line := range strings.Split(ansi.Strip(out), "\n") {
			if oneMany.MatchString(line) {
				t.Errorf("%s: %q", name, strings.TrimSpace(line))
			}
		}
	}
}
