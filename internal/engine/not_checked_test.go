package engine

import (
	"context"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func TestNotCheckedStepIsNotReportedAsOK(t *testing.T) {
	step := func(id string, run func(*StepContext)) *Step {
		return &Step{ID: id, Name: id, Run: func(_ context.Context, sc *StepContext) { run(sc) }}
	}
	rec := Execute(context.Background(), Options{DryRun: true, Steps: []*Step{
		step("silent", func(sc *StepContext) { sc.NotChecked() }),
		step("version", func(sc *StepContext) { sc.NotChecked(); sc.SetHeadline("v1.2 (dry-run)") }),
		// A step that did query part of its tool is not "not checked".
		step("partial", func(sc *StepContext) { sc.NotChecked(); sc.OK("current") }),
	}})
	for i, want := range []struct {
		status     state.Status
		notChecked bool
		summary    string
	}{
		{state.StatusSkip, true, "not checked"},
		{state.StatusSkip, true, "not checked · v1.2"},
		{state.StatusOK, false, "up to date"},
	} {
		got := rec.Steps[i]
		if got.Status != want.status || got.NotChecked != want.notChecked || got.Summary != want.summary {
			t.Errorf("%s: status %q, not checked %v, summary %q; want %+v", got.ID, got.Status, got.NotChecked, got.Summary, want)
		}
	}
	if rec.Result != "ok" || len(rec.Warnings) != 0 {
		t.Errorf("result %q warnings %v", rec.Result, rec.Warnings)
	}
}
