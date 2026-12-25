package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func TestDryRunRejectsUnsupportedMutations(t *testing.T) {
	for _, args := range [][]string{
		{"autopilot", "smart-apply", "--dry-run"}, {"-n", "autopilot", "run-now"},
		{"autopilot", "resume", "--dry-run=true"}, {"schedule", "install", "-n"},
		{"--dry-run", "schedule", "uninstall"}, {"pin", "jq", "-n"}, {"unpin", "jq", "-n"},
		{"snapshot", "-n"}, {"touchid", "enable", "-n"}, {"--touchid", "--disable", "--dry-run"},
		{"check", "--touchid", "--enable"}, {"--touchid", "--disable", "check"},
		{"completion", "install", "zsh", "--dry-run"}, {"-n", "completion", "INSTALL"},
		{"config", "init", "-n"}, {"settings", "theme", "gruvbox", "-n"},
		{"icons", "setup", "--mode=ascii", "-n"}, {"open", "-n"}, {"notify", "--test", "-n"},
	} {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("accepted %q as a preview", args)
		}
	}
	for _, args := range [][]string{
		{"-n"}, {"run", "-n"}, {"check", "--dry-run"}, {"init", "--quick", "-n"},
		{"adopt", "slack", "-n"}, {"rollback", "--prune", "-n"}, {"rollback", "jq", "-n"},
		{"completion", "zsh", "-n"}, {"status", "--greeting", "-n"},
		{"autopilot", "--explain", "-n"}, {"daemon", "--explain", "-n"}, {"menubar", "-n"}, {"plan", "-n"},
	} {
		if fl, err := parseFlags(args); err != nil || !fl.dryRun {
			t.Errorf("lost preview for %q: %v", args, err)
		}
	}
}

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

	// Autopilot, Rollback, Status flags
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

	// providers --active flag forwarding
	fl, err = parseFlags([]string{"providers", "--active", "--plain"})
	if err != nil || fl.subcmd != "providers" || len(fl.subArgs) != 1 || fl.subArgs[0] != "--active" || !fl.plain {
		t.Fatalf("parseFlags providers --active failed: fl=%+v err=%v", fl, err)
	}
}

func TestCompletionScriptsAndExplainCardASCII(t *testing.T) {
	checks := map[string]struct {
		script string
		tokens []string
	}{
		"zsh":  {zshCompletionScript, []string{"autopilot", "rollback", "--greeting", "--explain", "--unquarantine", "smart-apply", "--active", "--stay", "--include-snoozed", "--exit-code", "For check or fleet", "menubar)", "--dry-run", `if [ "$funcstack[1]" = "_macup" ]; then`, "--force[Bypass offline pre-flight check]", "brew python node go jvm ruby rust k8s editors"}},
		"bash": {bashCompletionScript, []string{"autopilot", "rollback", "--greeting", "--explain", "--unquarantine", "smart-apply", "--active", "--stay", "--include-snoozed", "--exit-code", "--exit-code --include-snoozed --force", "menubar)", "--dry-run --json --plain", "--tab)", "overview changes attention steps logs apps history", "brew python node go jvm ruby rust k8s editors"}},
		"fish": {fishCompletionScript, []string{"autopilot", "rollback", "-l greeting", "-l explain", "-l unquarantine", "smart-apply", "-l active", "-l stay", "-l include-snoozed", "-l exit-code", "For check or fleet", "bypass offline pre-flight", "brew python node go jvm ruby rust k8s editors"}},
	}
	for name, tc := range checks {
		for _, tok := range append(tc.tokens, "macup://plan", "macup://check") {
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

func TestDetectRebootNoticeRedactsBeforeRuneSafeTruncate(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "run.log")
	secret := "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
	// Include multibyte UTF-8 characters near the 120-rune boundary plus a secret after 120 chars.
	line := "System restart required — " + strings.Repeat("é", 90) + " token=" + secret + " trailing\n"
	if err := os.WriteFile(logPath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	got := detectRebootNotice(logPath)
	if got == "" {
		t.Fatal("expected reboot notice")
	}
	if strings.Contains(got, secret) || strings.Contains(got, "ghp_") {
		t.Fatalf("detectRebootNotice leaked secret: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("detectRebootNotice produced invalid UTF-8: %q", got)
	}
	if len([]rune(got)) > 120 {
		t.Fatalf("detectRebootNotice exceeded 120 runes: len=%d", len([]rune(got)))
	}
}

func TestSubcmdUsageAndRollbackEmptyScopeHint(t *testing.T) {
	asciiTheme := ui.NewTheme(ui.ModeASCII)
	for _, sub := range []string{"providers", "check", "snapshot", "doctor", "config", "init", "rollback", "audit", "menubar"} {
		code, out := captureStdout(t, func() int {
			if printSubcmdUsage(sub, asciiTheme) {
				return 0
			}
			return 1
		})
		if code != 0 || !strings.Contains(out, "macup "+sub) {
			t.Fatalf("printSubcmdUsage(%q) failed: code=%d out=%q", sub, code, out)
		}
		if sub == "menubar" && (!strings.Contains(out, "--dry-run") || !strings.Contains(out, "-n")) {
			t.Fatalf("printSubcmdUsage(menubar) missing -n/--dry-run:\n%s", out)
		}
		assertPure7BitASCII(t, "help "+sub, out)
	}

	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.LogDir = tmp
	store := state.NewStore(tmp, tmp, 10, 10)

	// Empty rollback list includes honest scope hint in pure 7-bit ASCII
	code, out := captureStdout(t, func() int {
		return cmdRollback(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "rollback", list: true, plain: true})
	})
	if code != 0 || !strings.Contains(out, rollbackScopeHint) {
		t.Fatalf("empty rollback --list --plain missing scope hint (code=%d):\n%s", code, out)
	}
	assertPure7BitASCII(t, "empty rollback --list --plain", out)

	// Not-found rollback stderr includes honest scope hint
	origErr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	rc := cmdRollback(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "rollback", subArgs: []string{"rust"}})
	_ = w.Close()
	os.Stderr = origErr
	var errBuf bytes.Buffer
	_, _ = io.Copy(&errBuf, r)
	_ = r.Close()
	if rc != 1 || !strings.Contains(errBuf.String(), rollbackScopeHint) {
		t.Fatalf("not-found rollback missing scope hint (rc=%d): %q", rc, errBuf.String())
	}
}

func TestApplyRelaunchFlags(t *testing.T) {
	base := cliFlags{
		subcmd:      "report",
		last:        true,
		tab:         "apps",
		only:        "brew",
		exitCode:    true,
		noStay:      true,
		stayOpen:    false,
		dryRun:      true,
		interactive: true,
		icons:       "nerd",
		plain:       false,
		serial:      true,
	}

	cases := []struct {
		name       string
		mode       ui.RelaunchMode
		wantDryRun bool
		wantPick   bool
	}{
		{name: "update", mode: ui.RelaunchUpdate, wantDryRun: false, wantPick: false},
		{name: "check", mode: ui.RelaunchCheck, wantDryRun: true, wantPick: false},
		{name: "picker", mode: ui.RelaunchPicker, wantDryRun: false, wantPick: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fl := base
			applyRelaunchFlags(&fl, tc.mode)
			if fl.subcmd != "run" {
				t.Errorf("subcmd = %q, want %q", fl.subcmd, "run")
			}
			if fl.last {
				t.Errorf("last = true, want false")
			}
			if fl.tab != "" {
				t.Errorf("tab = %q, want empty", fl.tab)
			}
			if fl.only != "" {
				t.Errorf("only = %q, want empty", fl.only)
			}
			if fl.exitCode {
				t.Errorf("exitCode = true, want false")
			}
			if fl.noStay {
				t.Errorf("noStay = true, want false")
			}
			if !fl.stayOpen {
				t.Errorf("stayOpen = false, want true")
			}
			if fl.dryRun != tc.wantDryRun {
				t.Errorf("dryRun = %v, want %v", fl.dryRun, tc.wantDryRun)
			}
			if fl.interactive != tc.wantPick {
				t.Errorf("interactive = %v, want %v", fl.interactive, tc.wantPick)
			}
			if fl.icons != "nerd" || !fl.serial {
				t.Errorf("expected non-relaunch flags preserved, got icons=%q serial=%v", fl.icons, fl.serial)
			}
		})
	}

	actions := buildReportActions(config.Default(), nil, nil, nil, nil, nil, nil)
	if !actions.CanRelaunch {
		t.Fatal("buildReportActions must set CanRelaunch=true")
	}
	if !shouldUseUnifiedTUI(ui.ModeColor, cliFlags{subcmd: "run"}, true) {
		t.Fatal("expected color TTY run to use unified TUI")
	}
	if shouldUseUnifiedTUI(ui.ModeASCII, cliFlags{subcmd: "run", plain: true}, true) {
		t.Fatal("expected --plain ASCII mode to bypass unified TUI")
	}
}
