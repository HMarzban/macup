package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func openFixture() ReportModel {
	rec := &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{
		ID: "apps-audit", ShortName: "Apps", Status: state.StatusWarn,
		SparkleUpdates: []state.SparkleUpdate{{AppName: "IINA", Current: "1.3", Latest: "1.4", DownloadURL: "https://github.com/iina/iina/releases"}},
	}}}
	rm := NewReportModel(rec, NewTheme(ModeASCII), 110, 34, ReportActions{})
	rm.activeTab = tabAttention
	return rm
}

// "Opened" is only true if /usr/bin/open said so.
func TestOpenReportsFailureAndOffersTheAddress(t *testing.T) {
	old := runOpen
	defer func() { runOpen = old }()
	runOpen = func(...string) error { return errors.New("no browser") }

	rm := openFixture()
	cmd := rm.openExternalCmd()
	next, _ := rm.Update(cmd())
	rm = next.(ReportModel)
	view := stripANSI(rm.View())
	if strings.Contains(view, "Opened") || !strings.Contains(view, "Could not open, press y to copy") {
		t.Fatalf("failure not reported:\n%s", view)
	}
	next, copyCmd := rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if copyCmd == nil || next.(ReportModel).openFailed != "" {
		t.Error("y did not copy the address")
	}
}

func TestOpenSaysOpenedWhenItDid(t *testing.T) {
	old := runOpen
	defer func() { runOpen = old }()
	var got []string
	runOpen = func(args ...string) error { got = args; return nil }

	rm := openFixture()
	msg, ok := rm.openExternalCmd()().(toastMsg)
	if !ok || !strings.HasPrefix(msg.text, "Opened download link") {
		t.Fatalf("unexpected result %#v", msg)
	}
	if len(got) != 2 || got[0] != "--" || got[1] != "https://github.com/iina/iina/releases" {
		t.Errorf("open arguments = %q", got)
	}
}
