package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/state"
)

func rolledBackRecord() *state.RunRecord {
	return &state.RunRecord{
		Version: "6.5.0", Start: time.Now(), Result: "ok", TotalChanges: 1,
		Steps: []state.StepRecord{{
			ID: "brew_upgrade", ShortName: "Brew Upgrade", Status: state.StatusOK,
			Changes: []state.Change{
				{Group: "Homebrew formulae", Name: "toyecho", Display: "toyecho 1.0 -> 1.1", RolledBack: true},
				{Group: "Homebrew formulae", Name: "toysay", Display: "toysay 2.0 -> 2.1"},
			},
		}},
	}
}

func TestRolledBackChangesAreMarked(t *testing.T) {
	rec := rolledBackRecord()
	m := NewReportModel(rec, NewTheme(ModeASCII), 100, 30, ReportActions{})
	m.activeTab = tabChanges
	for name, out := range map[string]string{
		"card":     RenderReport(rec, ReportOptions{Mode: ModeASCII, Width: 100, CardMode: "full"}),
		"markdown": strings.ReplaceAll(renderMarkdown(rec, nil), "→", "->"),
		"changes":  ansi.Strip(m.View()),
	} {
		if !strings.Contains(out, "toyecho 1.0 -> 1.1 (rolled back)") {
			t.Errorf("%s does not mark the rolled back change:\n%s", name, out)
		}
		if strings.Contains(out, "toysay 2.0 -> 2.1 (rolled back)") {
			t.Errorf("%s marks a change that was not rolled back", name)
		}
	}
	if m.chgStepMap["Homebrew formulae\x00toyecho 1.0 -> 1.1 (rolled back)"] != "brew_upgrade" {
		t.Errorf("a marked change lost its step: %v", m.chgStepMap)
	}
}

func TestOnlyRolledBackChangesAreStillListed(t *testing.T) {
	rec := rolledBackRecord()
	rec.Steps[0].Changes = rec.Steps[0].Changes[:1]
	card := RenderReport(rec, ReportOptions{Mode: ModeASCII, Width: 100, CardMode: "full"})
	md := strings.ReplaceAll(renderMarkdown(rec, nil), "→", "->")
	for name, out := range map[string]string{"card": card, "markdown": md} {
		if !strings.Contains(out, "(rolled back)") || strings.Contains(out, emptyChangesText(false)) {
			t.Errorf("%s hides the rolled back change:\n%s", name, out)
		}
	}
}
