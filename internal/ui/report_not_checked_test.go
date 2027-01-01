package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func TestReportCountsStepsThatWereNotChecked(t *testing.T) {
	rec := &state.RunRecord{Result: "ok", DryRun: true, Steps: []state.StepRecord{
		{ID: "a", Status: state.StatusOK},
		{ID: "b", Status: state.StatusSkip, NotChecked: true},
		{ID: "c", Status: state.StatusSkip, NotChecked: true},
		{ID: "d", Status: state.StatusSkip},
	}}
	got := DigestRun(rec).CountsText
	if !strings.Contains(got, "1 ok · 2 not checked · 1 skipped") {
		t.Fatalf("counts = %q", got)
	}
}
