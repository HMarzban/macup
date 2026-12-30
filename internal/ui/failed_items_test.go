package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func failedUpgradeRecord() *state.RunRecord {
	summary := "SHA256 checksum mismatch for toyecho; refused to install"
	rec := &state.RunRecord{
		Version: "6.5.0",
		Start:   time.Now(),
		Result:  "failed",
		Steps: []state.StepRecord{{
			ID: "brew_upgrade", ShortName: "Brew Upgrade", Status: state.StatusWarn,
			Problems: []state.Problem{{Severity: state.StatusWarn, Message: summary}},
			FailedPackages: []state.FailedPackage{
				{Kind: "formula", Name: "toyecho", OldVer: "1.0", NewVer: "1.1", Reason: summary},
				{Kind: "cask", Name: "toyapp", OldVer: "2.0", NewVer: "3.0", Reason: "upgrade failed"},
			},
		}},
	}
	rec.PromoteFailedOperations()
	return rec
}

func TestFailedPackagesAreListedWithTheirReason(t *testing.T) {
	d := DigestRunWithRules(failedUpgradeRecord(), nil, time.Time{})

	var fails []AttentionItem
	for _, it := range d.AttentionItems {
		if it.Kind == AttnWarn {
			t.Errorf("a failed package must not also show as a warning: %q", it.Title)
		}
		if it.Kind == AttnFail {
			fails = append(fails, it)
		}
	}
	if len(fails) != 2 {
		t.Fatalf("want 2 failed items, got %d: %+v", len(fails), d.AttentionItems)
	}
	var app AttentionItem
	for _, it := range fails {
		if it.PackageName == "toyapp" {
			app = it
		}
	}
	if app.Title != "Brew Upgrade: toyapp 2.0 -> 3.0: upgrade failed" {
		t.Errorf("title = %q", app.Title)
	}
	if len(app.FixCommands) != 1 || app.FixCommands[0] != "brew upgrade --cask toyapp" {
		t.Errorf("fix = %v", app.FixCommands)
	}
}

func TestFailedPackageNameMatchIsAWholeWord(t *testing.T) {
	rec := &state.RunRecord{Start: time.Now(), Steps: []state.StepRecord{{
		ID: "brew_upgrade", ShortName: "Brew Upgrade", Status: state.StatusWarn,
		Problems: []state.Problem{{Severity: state.StatusWarn, Message: "google-chrome is deprecated"}},
		FailedPackages: []state.FailedPackage{
			{Kind: "formula", Name: "go", Reason: "upgrade failed"},
		},
	}}}
	var warns, fails int
	for _, it := range DigestRunWithRules(rec, nil, time.Time{}).AttentionItems {
		switch it.Kind {
		case AttnWarn:
			warns++
		case AttnFail:
			fails++
		}
	}
	if warns != 1 || fails != 1 {
		t.Fatalf("warns=%d fails=%d, want 1 and 1", warns, fails)
	}
}

func TestRetryKeepsFailedPackagesCounted(t *testing.T) {
	rec := failedUpgradeRecord()
	patchRunRecordForRetry(rec, nil)
	if rec.Result != "failed" || !strings.Contains(strings.Join(rec.Failures, "\n"), "toyapp") {
		t.Fatalf("result=%q failures=%v", rec.Result, rec.Failures)
	}
}

func TestUpgradingAFailedPackageClearsIt(t *testing.T) {
	rec := failedUpgradeRecord()
	markPackageResolvedOnRecord(rec, "cask", "toyapp")
	if len(rec.Steps[0].FailedPackages) != 1 || rec.Steps[0].FailedPackages[0].Name != "toyecho" {
		t.Fatalf("failed packages = %+v", rec.Steps[0].FailedPackages)
	}
	if strings.Contains(strings.Join(rec.Failures, "\n"), "toyapp") {
		t.Fatalf("failures still name toyapp: %v", rec.Failures)
	}
}

func TestOpenReportClearsAFailureItUpgraded(t *testing.T) {
	rec := failedUpgradeRecord()
	m := ReportModel{rec: rec, digest: DigestRunWithRules(rec, nil, time.Time{})}
	m.markPackageResolved("cask", "toyapp", "")
	if strings.Contains(strings.Join(rec.Failures, "\n"), "toyapp") {
		t.Fatalf("failures still name toyapp: %v", rec.Failures)
	}
}

func TestCardAndMarkdownNameEveryFailedPackage(t *testing.T) {
	rec := failedUpgradeRecord()
	card := RenderReport(rec, ReportOptions{Mode: ModeASCII, Width: 80, CardMode: "full"})
	md := renderMarkdown(rec, nil)
	for name, out := range map[string]string{"card": card, "markdown": md} {
		if !strings.Contains(out, "toyapp 2.0") || !strings.Contains(out, "upgrade failed") {
			t.Errorf("%s does not name the failed app and reason:\n%s", name, out)
		}
		if got := strings.Count(out, "checksum mismatch for toyecho"); got != 1 {
			t.Errorf("%s shows the toyecho failure %d times", name, got)
		}
	}
	if !strings.Contains(md, "(fail):** SHA256 checksum mismatch") {
		t.Errorf("a failed package's warning must read as a failure:\n%s", md)
	}
	if len(rec.Steps[0].Problems) != 1 || rec.Steps[0].Problems[0].Severity != state.StatusWarn {
		t.Errorf("rendering changed the record: %+v", rec.Steps[0].Problems)
	}
}
