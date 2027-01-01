package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func fixRecord(hints ...string) *state.RunRecord {
	return &state.RunRecord{
		Result: "failed",
		Steps: []state.StepRecord{{
			ID: "brew-upgrade", ShortName: "Brew", Status: state.StatusFail,
			FixHints: hints,
			Problems: []state.Problem{{Severity: state.StatusFail, Message: "upgrade failed"}},
		}},
	}
}

// Two commands on one line would both run when pasted.
func TestStaticCardPutsEachFixCommandOnItsOwnLine(t *testing.T) {
	for _, mode := range []RenderMode{ModeASCII, ModeColor} {
		rec := fixRecord("brew unpin postgresql@16")
		card := stripANSI(RenderAttentionCardEx(rec, DigestRun(rec), 110, 0, 0, false, NewTheme(mode)))
		var fix, then string
		for _, line := range strings.Split(card, "\n") {
			if strings.Contains(line, "brew unpin postgresql@16") {
				fix = line
			}
			if strings.Contains(line, "macup --only brew-upgrade") {
				then = line
			}
		}
		if !strings.Contains(fix, "fix    brew unpin postgresql@16") || strings.Contains(fix, "macup") {
			t.Errorf("mode %v: first command needs its own fix line, got %q\n%s", mode, fix, card)
		}
		if !strings.Contains(then, "then   macup --only brew-upgrade") {
			t.Errorf("mode %v: the retry must be a separate then line, got %q\n%s", mode, then, card)
		}
	}
}

func TestStaticCardWrapsALongCommandInsteadOfCuttingIt(t *testing.T) {
	long := `sudo softwareupdate -i "macOS Golden Gate Supplemental Update for Apple silicon 27.4-26E100"`
	rec := fixRecord(long)
	card := stripANSI(RenderAttentionCardEx(rec, DigestRun(rec), 70, 0, 0, false, NewTheme(ModeASCII)))
	if !strings.Contains(card, `27.4-26E100"`) {
		t.Fatalf("the end of the command was lost:\n%s", card)
	}
}

func TestWrappedFixCommandHasOnePromptSign(t *testing.T) {
	long := `sudo softwareupdate -i "macOS Golden Gate Supplemental Update for Apple silicon 27.4-26E100"`
	rec := fixRecord(long)
	rm := NewReportModel(rec, NewTheme(ModeASCII), 120, 40, ReportActions{})
	rm.activeTab = tabAttention
	view := stripANSI(rm.View())
	if !strings.Contains(view, "FIX COMMAND") {
		t.Fatalf("no fix command pane:\n%s", view)
	}
	if n := strings.Count(view, "$ "); n != 1 {
		t.Errorf("want one $ prompt for one command, got %d:\n%s", n, view)
	}
}

// A sentence about where to click is not something to paste into a shell.
func TestProseIsNotOfferedAsACommand(t *testing.T) {
	rec := &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{
		ID: "apps-audit", ShortName: "Apps", Status: state.StatusWarn,
		SparkleUpdates: []state.SparkleUpdate{{AppName: "IINA", Current: "1.3", Latest: "1.4"}},
	}}}
	rm := NewReportModel(rec, NewTheme(ModeASCII), 120, 40, ReportActions{})
	rm.activeTab = tabAttention
	view := stripANSI(rm.View())
	if strings.Contains(view, "$ Update inside") || strings.Contains(view, "FIX COMMAND") {
		t.Errorf("instruction shown as a command:\n%s", view)
	}
	if !strings.Contains(view, "Update inside IINA") {
		t.Errorf("instruction lost:\n%s", view)
	}
	if strings.Contains(view, "Copy fix command") || strings.Contains(view, "copy cmd") {
		t.Errorf("copy offered with no command to copy:\n%s", view)
	}
}

func TestShellCommandsAreToldApartFromInstructions(t *testing.T) {
	for s, want := range map[string]bool{
		"brew upgrade --cask iina":                      true,
		"HOMEBREW_NO_AUTO_UPDATE=1 brew upgrade jq":     true,
		`open -a "Rancher Desktop"`:                     true,
		"Update inside IINA":                            false,
		"Start your Docker runtime":                     false,
		"System Settings -> General -> Software Update": false,
		"": false,
	} {
		if got := isShellCommand(s); got != want {
			t.Errorf("isShellCommand(%q) = %v, want %v", s, got, want)
		}
	}
}
