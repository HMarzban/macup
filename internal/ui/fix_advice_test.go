package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

const (
	noRecordMsg    = "Upgraded without a rollback record, so cannot be rolled back: ltsolo"
	unconfirmedMsg = "Homebrew CVE check: fix not confirmed for yq"
)

func finalWarning(msg string) state.Problem {
	return state.Problem{Severity: state.StatusWarn, Message: msg, Category: state.ProblemNoRetry}
}

// adviceOutputs is every place a run's fix commands are printed, plus the
// Attention items behind the TUI.
func adviceOutputs(rec *state.RunRecord) (string, RunDigest) {
	d := DigestRun(rec)
	card := stripANSI(RenderAttentionCardEx(rec, d, 120, 0, 0, false, NewTheme(ModeASCII)))
	return card + "\n" + renderMarkdown(rec, nil), d
}

// Running the step again cannot create a missing rollback record or confirm a
// fix, and it would upgrade other packages.
func TestWarningsThatARetryCannotHelpOfferNoCommand(t *testing.T) {
	rec := &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{
		ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusWarn,
		Problems: []state.Problem{finalWarning(noRecordMsg), finalWarning(unconfirmedMsg)},
	}}}
	out, d := adviceOutputs(rec)
	if strings.Contains(out, "--only brew-upgrade") {
		t.Errorf("a retry is offered:\n%s", out)
	}
	if len(d.AttentionItems) != 2 {
		t.Fatalf("items %+v", d.AttentionItems)
	}
	for _, it := range d.AttentionItems {
		if len(it.FixCommands) != 0 {
			t.Errorf("%q offers %v", it.Title, it.FixCommands)
		}
		plan := PlanAttentionActions(it, AttentionPlanContext{CanRetry: true})
		for _, key := range []string{"r", "y"} {
			if _, ok := plan.Find(key); ok {
				t.Errorf("%q offers action %q", it.Title, key)
			}
		}
	}
}

// Another problem in the same step keeps its retry; the final warning still
// gets none, and the combined retry line leaves the step out.
func TestRetryStaysForTheProblemsItCanHelp(t *testing.T) {
	rec := &state.RunRecord{Result: "failed", Steps: []state.StepRecord{{
		ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusFail,
		Problems: []state.Problem{{Severity: state.StatusFail, Message: "upgrade failed"}, finalWarning(noRecordMsg)},
	}}}
	out, d := adviceOutputs(rec)
	if !strings.Contains(out, "macup --only brew-upgrade") {
		t.Errorf("the failure lost its retry:\n%s", out)
	}
	for _, it := range d.AttentionItems {
		want := it.Detail != noRecordMsg
		if got := slices.Contains(it.FixCommands, "macup --only brew-upgrade"); got != want {
			t.Errorf("%q fixes = %v", it.Title, it.FixCommands)
		}
	}

	rec.Steps = []state.StepRecord{
		{ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusWarn, Problems: []state.Problem{finalWarning(noRecordMsg)}},
		{ID: "rust", ShortName: "Rust", Status: state.StatusFail, Problems: []state.Problem{{Severity: state.StatusFail, Message: "boom"}}},
		{ID: "bun", ShortName: "bun", Status: state.StatusFail, Problems: []state.Problem{{Severity: state.StatusFail, Message: "boom"}}},
	}
	out, _ = adviceOutputs(rec)
	if !strings.Contains(out, "macup --only rust,bun") {
		t.Errorf("retry all must name only the steps a retry helps:\n%s", out)
	}
}

// Each item carries its own package's commands, never those of a held package
// or of another failure.
func TestAnItemDoesNotCarryAnotherPackagesFix(t *testing.T) {
	const (
		held   = "brew upgrade --dry-run --formula lifetest/tap/ltmain"
		dl     = "brew upgrade --formula lifetest/tap/ltdl"
		fail   = "brew upgrade --formula lifetest/tap/ltfail"
		later  = "brew upgrade --cask maccy"
		unpin  = "brew unpin openssl@3"
		undo   = "macup rollback jq"
		dlErr  = "SHA256 checksum mismatch for lifetest/tap/ltdl; refused to install"
		failed = "lifetest/tap/ltfail upgrade failed: exit 1, see log"
		other  = "Couldn't check Homebrew vulnerabilities: brew vulns did not finish"
	)
	rec := &state.RunRecord{Result: "failed", Steps: []state.StepRecord{{
		ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusFail,
		FixHints:      []string{held, dl, fail, later, unpin, undo, "brew update"},
		DeferredCasks: []state.DeferredCask{{Cask: "lifetest/tap/ltmain", Kind: "formula", Old: "1.0", New: "2.0", Reason: "held"}},
		Problems: []state.Problem{
			{Severity: state.StatusWarn, Message: dlErr},
			{Severity: state.StatusWarn, Message: failed},
			{Severity: state.StatusWarn, Message: other},
		},
		FailedPackages: []state.FailedPackage{
			{Kind: "formula", Name: "lifetest/tap/ltdl", Reason: dlErr},
			{Kind: "formula", Name: "lifetest/tap/ltfail", Reason: failed},
		},
	}}}
	want := map[string][]string{
		dlErr:  {dl, "brew update", "macup --only brew-upgrade"},
		failed: {fail, "brew update", "macup --only brew-upgrade"},
		other:  {"brew update", "macup --only brew-upgrade"},
	}
	seen := 0
	for _, it := range DigestRun(rec).AttentionItems {
		if w, ok := want[it.Detail]; ok {
			seen++
			if !slices.Equal(it.FixCommands, w) {
				t.Errorf("%q\n got %q\nwant %q", it.Detail, it.FixCommands, w)
			}
		}
	}
	if seen != len(want) {
		t.Fatalf("saw %d of %d items", seen, len(want))
	}
}

// "pre-run" and "staged-apply" are records, not steps --only accepts.
func TestNoCommandNamesAStepThatDoesNotExist(t *testing.T) {
	for id, want := range map[string]string{"pre-run": "macup config edit", "staged-apply": ""} {
		rec := &state.RunRecord{Result: "failed", Steps: []state.StepRecord{{
			ID: id, ShortName: id, Status: state.StatusFail,
			Problems: []state.Problem{{Severity: state.StatusFail, Message: "hook failed"}},
		}}}
		out, d := adviceOutputs(rec)
		for _, it := range d.AttentionItems {
			out += strings.Join(it.FixCommands, "\n")
			if _, ok := PlanAttentionActions(it, AttentionPlanContext{CanRetry: true}).Find("r"); ok {
				t.Errorf("%s: retry action offered", id)
			}
		}
		if strings.Contains(out, "--only "+id) {
			t.Errorf("%s: offers a step that does not exist:\n%s", id, out)
		}
		if want != "" && !strings.Contains(out, want) {
			t.Errorf("%s: want %q:\n%s", id, want, out)
		}
	}
}

func TestOneStepIsSingular(t *testing.T) {
	rec := &state.RunRecord{Steps: []state.StepRecord{{ID: "rust", Status: state.StatusOK}}}
	if got := DigestRun(rec).CountsText; got != "1 step: 1 ok" {
		t.Errorf("CountsText = %q", got)
	}
}
