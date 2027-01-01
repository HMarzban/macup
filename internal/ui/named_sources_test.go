package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

func TestStatusCardNamesTheToolBehindOtherUpdates(t *testing.T) {
	proj := &triage.Projection{Items: []triage.Item{
		{Disposition: triage.DispActionable, Kind: triage.KindOther, Name: "stable", StepID: "rust", StepName: "Rust", Source: "rust"},
	}}
	card := stripANSI(RenderStatusCard(StatusCardInput{
		Pending:    &state.PendingStatus{Mode: "off", CheckedAt: time.Now()},
		Projection: proj, Mode: "off",
	}, NewTheme(ModeASCII), 100))
	if !strings.Contains(card, "1 Rust") || strings.Contains(card, "App Store/other") {
		t.Errorf("Rust is not named:\n%s", card)
	}
}

// "Partial results" alone does not say what to re-run or distrust.
func TestPartialResultsNamesTheSource(t *testing.T) {
	d := DigestRun(&state.RunRecord{Result: "ok", DryRun: true, Steps: []state.StepRecord{
		{ID: "brew-update", ShortName: "Brew", Status: state.StatusOK},
		{ID: "rust", ShortName: "Rust", Status: state.StatusOK, Incomplete: true},
	}})
	if d.VerdictText != "Partial results: Rust" || d.VerdictPillText != "PARTIAL: RUST" {
		t.Errorf("verdict %q, pill %q", d.VerdictText, d.VerdictPillText)
	}
}

// Clearing the last action does not make an incomplete check complete.
func TestRecomputingKeepsPartialResults(t *testing.T) {
	rm := NewReportModel(&state.RunRecord{Result: "ok", Steps: []state.StepRecord{
		{ID: "rust", ShortName: "Rust", Status: state.StatusOK, Incomplete: true},
	}}, NewTheme(ModeASCII), 100, 30, ReportActions{})
	rm.recomputeUnresolved()
	if rm.digest.VerdictText != "Partial results: Rust" {
		t.Errorf("verdict became %q", rm.digest.VerdictText)
	}
}

// A first run that was interrupted left findings behind, but no finished check.
func TestStatusCardSaysNoCheckFinished(t *testing.T) {
	card := stripANSI(RenderStatusCard(StatusCardInput{
		Pending: &state.PendingStatus{Mode: "off", Incomplete: true}, Mode: "off",
	}, NewTheme(ModeASCII), 100))
	if !strings.Contains(card, "No update check has finished yet.") {
		t.Errorf("card:\n%s", card)
	}
}
