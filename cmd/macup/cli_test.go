package main

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func TestParseFlags(t *testing.T) {
	fl, err := parseFlags([]string{"diff", "--since=7d", "--json"})
	if err != nil {
		t.Fatalf("parseFlags error: %v", err)
	}
	if fl.subcmd != "diff" || fl.since != "7d" || !fl.jsonOut {
		t.Fatalf("unexpected flags: %+v", fl)
	}

	fl, err = parseFlags([]string{"--only", "brew,rust", "--dry-run", "--plain"})
	if err != nil {
		t.Fatalf("parseFlags error: %v", err)
	}
	if fl.only != "brew,rust" || !fl.dryRun || !fl.plain {
		t.Fatalf("unexpected flags: %+v", fl)
	}

	if _, err := parseFlags([]string{"--only"}); err == nil {
		t.Fatal("expected error for missing --only value")
	}
	if _, err := parseFlags([]string{"--unknown-flag"}); err == nil {
		t.Fatal("expected error for unknown flag")
	}

	for _, args := range [][]string{{"version"}, {"--version"}, {"-V"}} {
		fl, err := parseFlags(args)
		if err != nil || !fl.version {
			t.Fatalf("parseFlags(%v) = (%+v, %v), want version=true", args, fl, err)
		}
	}
	if fl, err := parseFlags([]string{"help"}); err != nil || !fl.help {
		t.Fatalf("parseFlags([help]) = (%+v, %v), want help=true", fl, err)
	}

	// Wave 2B Autopilot, Rollback, Status flags
	fl, err = parseFlags([]string{"autopilot", "smart-apply", "--plain"})
	if err != nil || fl.subcmd != "autopilot" || len(fl.subArgs) != 1 || fl.subArgs[0] != "smart-apply" || !fl.plain {
		t.Fatalf("parseFlags autopilot failed: fl=%+v err=%v", fl, err)
	}
	fl, err = parseFlags([]string{"autopilot", "--explain", "--json"})
	if err != nil || fl.subcmd != "autopilot" || !fl.explain || !fl.jsonOut {
		t.Fatalf("parseFlags autopilot --explain failed: fl=%+v err=%v", fl, err)
	}
	fl, err = parseFlags([]string{"status", "--greeting", "--plain"})
	if err != nil || fl.subcmd != "status" || !fl.greeting || !fl.plain {
		t.Fatalf("parseFlags status --greeting failed: fl=%+v err=%v", fl, err)
	}
	fl, err = parseFlags([]string{"rollback", "--list", "--prune", "--unquarantine", "gh"})
	if err != nil || fl.subcmd != "rollback" || !fl.list || !fl.prune || fl.unquarantine != "gh" {
		t.Fatalf("parseFlags rollback failed: fl=%+v err=%v", fl, err)
	}
	fl, err = parseFlags([]string{"rollback", "--unquarantine=jq"})
	if err != nil || fl.unquarantine != "jq" {
		t.Fatalf("parseFlags --unquarantine= failed: fl=%+v err=%v", fl, err)
	}
	if _, err := parseFlags([]string{"rollback", "--unquarantine"}); err == nil {
		t.Fatal("expected error for missing --unquarantine argument")
	}
}

func TestCompletionScriptsAndExplainCardASCII(t *testing.T) {
	checks := map[string]struct {
		script string
		tokens []string
	}{
		"zsh":  {zshCompletionScript, []string{"autopilot", "rollback", "--greeting", "--explain", "--unquarantine", "smart-apply"}},
		"bash": {bashCompletionScript, []string{"autopilot", "rollback", "--greeting", "--explain", "--unquarantine", "smart-apply"}},
		"fish": {fishCompletionScript, []string{"autopilot", "rollback", "-l greeting", "-l explain", "-l unquarantine", "smart-apply"}},
	}
	for name, tc := range checks {
		for _, tok := range tc.tokens {
			if !strings.Contains(tc.script, tok) {
				t.Errorf("%s completion script missing %q", name, tok)
			}
		}
	}

	// Verify renderExplainPolicyCard is 100% pure 7-bit ASCII in ModeASCII.
	asciiTheme := ui.NewTheme(ui.ModeASCII)
	decisions := []automate.PolicyDecision{
		{
			Name: "jq", Kind: "formula", OldVer: "1.7", NewVer: "1.7.1",
			Action:      automate.ActionAutoApply,
			Assessment:  state.RiskAssessment{Tier: state.RiskLow},
			Explanation: "patch bump · leaf formula",
		},
		{
			Name: "node", Kind: "formula", OldVer: "22.0", NewVer: "23.0",
			Action:      automate.ActionDefer,
			Assessment:  state.RiskAssessment{Tier: state.RiskHigh},
			Explanation: "major bump · 14 dependents",
		},
	}
	out := renderExplainPolicyCard(decisions, config.Default(), asciiTheme, 96)
	if !strings.Contains(out, "jq") || !strings.Contains(out, "auto-apply") || !strings.Contains(out, "node") {
		t.Fatalf("expected explain card contents, got:\n%s", out)
	}
	for i := 0; i < len(out); i++ {
		b := out[i]
		if b == 0x1b || b >= 0x80 {
			t.Fatalf("non-7-bit-ASCII byte 0x%02x at offset %d in plain explain card", b, i)
		}
	}
}

func TestParseEveryHoursAndClock(t *testing.T) {
	for input, want := range map[string]int{"6": 6, "6h": 6, "12hr": 12, "24hrs": 24, "0h": 0, "abc": 0} {
		if got := parseEveryHours(input); got != want {
			t.Errorf("parseEveryHours(%q) = %d, want %d", input, got, want)
		}
	}
	h, m, ok := parseClockHHMM("08:30")
	if !ok || h != 8 || m != 30 {
		t.Fatalf("parseClockHHMM(08:30) = (%d,%d,%v)", h, m, ok)
	}
	if _, _, ok := parseClockHHMM("25:00"); ok {
		t.Fatal("expected invalid hour 25 to fail")
	}
}

func TestSelectStepsByNumberAndName(t *testing.T) {
	steps := []*engine.Step{
		{ID: "brew-update", Name: "Homebrew: update", ShortName: "Homebrew update", Lane: state.LaneBrew},
		{ID: "rust", Name: "Rust & Cargo", ShortName: "Rust", Lane: state.LaneToolchains},
		{ID: "housekeeping", Name: "Housekeeping", ShortName: "Housekeeping", Lane: state.LaneWrapup},
	}
	sel, err := selectSteps(steps, nil, "mac", "15.0", ui.NewTheme(ui.ModeASCII), cliFlags{only: "1,rust"})
	if err != nil {
		t.Fatalf("selectSteps failed: %v", err)
	}
	if !sel["brew-update"] || !sel["rust"] || sel["housekeeping"] {
		t.Fatalf("unexpected selection: %#v", sel)
	}
	if _, err := selectSteps(steps, nil, "mac", "15.0", ui.NewTheme(ui.ModeASCII), cliFlags{only: "does-not-exist"}); err == nil {
		t.Fatal("expected error for unknown step token")
	}
}
