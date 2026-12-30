package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// One stray t must not put a package on automatic updates.
func TestPolicyKeyAsksBeforeChangingAnything(t *testing.T) {
	rules := state.NewRuleSet()
	rec := &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{
		ID: "brew-upgrade", ShortName: "Brew", Status: state.StatusWarn,
		DeferredCasks: []state.DeferredCask{{Cask: "zed", Old: "1.0", New: "1.1", Reason: "app is running"}},
	}}}
	rm := NewReportModel(rec, NewTheme(ModeASCII), 100, 34, ReportActions{
		StartTask:   noopStartTask,
		LoadRules:   func() *state.RuleSet { return rules },
		UpdateRules: func(edit func(*state.RuleSet) error) error { return edit(rules) },
	})
	rm = press(t, rm, "3", "t").(ReportModel)
	if got := rules.PolicyFor("cask:zed"); got != state.PolicyDefault {
		t.Fatalf("t alone changed the policy to %q", got)
	}
	view := stripANSI(rm.View())
	for _, want := range []string{"Auto-policy", "background", "Never in the background", "(now)"} {
		if !strings.Contains(view, want) {
			t.Errorf("chooser missing %q:\n%s", want, view)
		}
	}
	for _, key := range []string{"esc", "enter"} {
		closed := press(t, rm, key).(ReportModel)
		if closed.confirm.kind != confirmNone || rules.PolicyFor("cask:zed") != state.PolicyDefault {
			t.Fatalf("%s did not just close the chooser", key)
		}
	}
	rm = press(t, rm, "2").(ReportModel)
	if got := rules.PolicyFor("cask:zed"); got != state.PolicyManualOnly || rm.confirm.kind != confirmNone {
		t.Fatalf("2 should choose manual only, got %q", got)
	}
	rm = press(t, rm, "t", "3").(ReportModel)
	if got := rules.PolicyFor("cask:zed"); got != state.PolicyDefault {
		t.Errorf("3 should go back to default, got %q", got)
	}
}
