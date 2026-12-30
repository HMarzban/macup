package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// urgentRecord lists its steps in run order, which is not the order of urgency.
func urgentRecord() *state.RunRecord {
	return &state.RunRecord{
		Result: "failed", Failures: []string{"docker"}, RebootNotice: "Restart to finish an update.",
		DurationSec: 140, SelectedSteps: 4, TotalSteps: 4,
		Steps: []state.StepRecord{
			{ID: "brew-upgrade", ShortName: "Brew", Status: state.StatusWarn,
				DeferredCasks: []state.DeferredCask{{Cask: "zed", Old: "1.0", New: "1.1", Reason: "app is running"}}},
			{ID: "pip", ShortName: "Pip", Status: state.StatusWarn,
				Problems: []state.Problem{{Severity: state.StatusWarn, Message: "pip is old"}}},
			{ID: "docker", ShortName: "Docker", Status: state.StatusFail,
				Problems: []state.Problem{{Severity: state.StatusFail, Message: "not running"}}},
			{ID: "macos-updates", ShortName: "macOS", Status: state.StatusWarn,
				MacOSUpdates: []state.MacOSUpdate{{Name: "macOS Golden Gate", Version: "27.4", Restart: true,
					CVECount: 3, ActivelyExploitedCVEs: []string{"CVE-2026-1"}}}},
		},
	}
}

func assertOrder(t *testing.T, text string, parts ...string) {
	t.Helper()
	last := -1
	for _, p := range parts {
		i := strings.Index(text, p)
		if i < 0 {
			t.Fatalf("missing %q in:\n%s", p, text)
		}
		if i < last {
			t.Fatalf("%q is out of order in:\n%s", p, text)
		}
		last = i
	}
}

func TestStaticCardListsExploitedThenFailedThenRestartThenTheRest(t *testing.T) {
	rec := urgentRecord()
	card := stripANSI(RenderAttentionCardEx(rec, DigestRun(rec), 110, 1, 0, false, NewTheme(ModeASCII)))
	assertOrder(t, card, "macOS Golden Gate", "not running", "Restart needed", "pip is old", "Deferred")
}

func TestAttentionListPutsExploitedFirst(t *testing.T) {
	rec := urgentRecord()
	rec.Steps = append(rec.Steps, state.StepRecord{ID: "cask", ShortName: "Cask", Status: state.StatusFail,
		Problems: []state.Problem{{Severity: state.StatusFail, Message: "team-id! signer changed for foo"}}})
	items := DigestRun(rec).AttentionItems
	if len(items) == 0 || !items[0].HasKEV {
		t.Fatalf("first item is not the exploited one: %+v", items[0].Title)
	}
}

func TestHeaderNamesExploitedFlawsBesideFailures(t *testing.T) {
	d := DigestRun(urgentRecord())
	if d.VerdictPillText != "1 EXPLOITED, 1 FAILURE" {
		t.Errorf("pill = %q", d.VerdictPillText)
	}
}

func TestShortTerminalShowsItemsInsteadOfTiles(t *testing.T) {
	for _, mode := range []RenderMode{ModeColor, ModeASCII} {
		rm := NewReportModel(urgentRecord(), NewTheme(mode), 80, 24, ReportActions{StartTask: noopStartTask})
		view := stripANSI(rm.View())
		for _, want := range []string{"macOS Golden Gate", "Docker", "Restart", "2m20s", "more"} {
			if !strings.Contains(view, want) {
				t.Errorf("mode %v: 80x24 overview missing %q:\n%s", mode, want, view)
			}
		}
		for _, tile := range []string{"DURATION", "SPACE", "·  —"} {
			if strings.Contains(view, tile) {
				t.Errorf("mode %v: tiles still shown on a short terminal:\n%s", mode, view)
			}
		}
	}
}

func TestTallTerminalKeepsTheTiles(t *testing.T) {
	rm := NewReportModel(urgentRecord(), NewTheme(ModeColor), 120, 40, ReportActions{StartTask: noopStartTask})
	if view := stripANSI(rm.View()); !strings.Contains(view, "DURATION") {
		t.Errorf("tiles gone at 120x40:\n%s", view)
	}
}
