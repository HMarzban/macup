package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// A session opened by `check`, then pointed at an older live run from History.
func checkSessionModel(t *testing.T, started *[]TaskRequest) ReportModel {
	t.Helper()
	dry, rules := reviewRecord()
	dry.DryRun = true
	m := NewReportModel(dry, NewThemeWithIcons(ModeColor, IconUnicode), 80, 30, ReportActions{
		CanRelaunch: true,
		LoadRules:   func() *state.RuleSet { return rules },
		StartTask: func(_ context.Context, req TaskRequest) (*TaskHandle, error) {
			*started = append(*started, req)
			return doneHandle(), nil
		},
	})
	old, _ := reviewRecord()
	old.Steps[0].Status = state.StatusFail
	m.loadRunIntoReport(old, false, 2)
	return m
}

func TestCheckSessionStaysMarkedDryAcrossHistory(t *testing.T) {
	var started []TaskRequest
	m := checkSessionModel(t, &started)
	if out := ansi.Strip(m.View()); !strings.Contains(out, "DRY RUN") {
		t.Errorf("masthead lacks the dry-run mark:\n%s", out)
	}
	m.execRetryCmd([]string{"brew-upgrade"})
	if len(started) != 1 || !started[0].DryRun {
		t.Fatalf("retry from a check session must stay a check: %+v", started)
	}
}

func TestChangeDialogInACheckSessionSaysItIsReal(t *testing.T) {
	var started []TaskRequest
	m := checkSessionModel(t, &started)
	for _, c := range []confirmState{
		{kind: confirmDeferredUpgrade, cask: "slack"},
		{kind: confirmPin, cask: "node"},
		{kind: confirmRollback},
	} {
		m.confirm = c
		if out := ansi.Strip(m.View()); !strings.Contains(out, "changes your Mac") {
			t.Errorf("kind %d: dialog does not say the change is real:\n%s", c.kind, out)
		}
	}
}

func TestUpdateEverythingNeedsY(t *testing.T) {
	for name, keys := range map[string][]string{
		"u":        {"x", "u"},
		"up+enter": {"x", "up", "enter"},
	} {
		rec, rules := reviewRecord()
		rec.DryRun, rec.TotalSteps, rec.SelectedSteps = true, 40, 3
		var m = press(t, NewReportModel(rec, NewThemeWithIcons(ModeColor, IconUnicode), 80, 30, ReportActions{
			CanRelaunch: true,
			LoadRules:   func() *state.RuleSet { return rules },
		}), keys...).(ReportModel)
		if m.RelaunchMode() != RelaunchNone {
			t.Fatalf("%s: started without confirmation", name)
		}
		out := ansi.Strip(m.View())
		if !strings.Contains(out, "all 40 steps") || !strings.Contains(out, "covered 3") {
			t.Errorf("%s: scope not named:\n%s", name, out)
		}
		if got := press(t, m, "enter").(ReportModel); got.RelaunchMode() != RelaunchNone {
			t.Fatalf("%s: Enter confirmed", name)
		}
		if got := press(t, m, "esc").(ReportModel); got.confirm.kind != confirmNone || got.RelaunchMode() != RelaunchNone {
			t.Fatalf("%s: Esc did not cancel", name)
		}
		if got := press(t, m, "y").(ReportModel); got.RelaunchMode() != RelaunchUpdate {
			t.Fatalf("%s: y did not start the update", name)
		}
	}
}
