package main

import (
	"testing"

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
