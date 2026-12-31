package main

import (
	"strings"
	"testing"
)

// These stay at parseFlags: a wrong answer from runMain would be a real upgrade.

func stubTerminal(t *testing.T, interactive bool) {
	t.Helper()
	prev := isInteractiveTTYFn
	isInteractiveTTYFn = func() bool { return interactive }
	t.Cleanup(func() { isInteractiveTTYFn = prev })
}

func TestRunRefusesFlagsOfOtherCommands(t *testing.T) {
	stubTerminal(t, true)
	stray := []struct{ args, owner string }{
		{"--explain", "macup autopilot"},
		{"--yes", "macup rollback"},
		{"-y", "macup rollback"},
		{"--greeting", "macup status"},
		{"--prompt", "macup status"},
		{"--disable", "macup touchid"},
		{"--enable", "macup touchid"},
		{"--deep", "macup audit"},
		{"--prune", "macup rollback"},
		{"--test", "macup notify"},
		{"--complete", "macup adopt"},
		{"--unquarantine x", "macup rollback"},
		{"--unquarantine=x", "macup rollback"},
		{"--since 7d", "macup diff"},
		{"--since=7d", "macup diff"},
		{"--tab logs", "macup report"},
	}
	for _, s := range stray {
		for _, prefix := range []string{"", "run", "check", "--dry-run", "--plain --only brew"} {
			args := strings.Fields(prefix + " " + s.args)
			_, err := parseFlags(args)
			if err == nil || !strings.Contains(err.Error(), "Nothing changed.") || !strings.Contains(err.Error(), s.owner) {
				t.Errorf("parseFlags(%q) = %v, want a refusal naming %s", args, err, s.owner)
			}
		}
		// The command may follow the flag.
		args := append(strings.Fields(s.args), "run")
		if _, err := parseFlags(args); err == nil {
			t.Errorf("parseFlags(%q) accepted", args)
		}
	}
}

func TestLiveRunRefusesExitCode(t *testing.T) {
	stubTerminal(t, true)
	for _, args := range []string{"--exit-code", "run --exit-code", "--exit-code --plain"} {
		_, err := parseFlags(strings.Fields(args))
		if err == nil || !strings.Contains(err.Error(), "macup check") || !strings.Contains(err.Error(), "Nothing changed.") {
			t.Errorf("parseFlags(%q) = %v, want a refusal naming macup check", args, err)
		}
	}
	for _, args := range []string{"check --exit-code", "--dry-run --exit-code", "-n --exit-code", "run -n --exit-code"} {
		if fl, err := parseFlags(strings.Fields(args)); err != nil || !fl.exitCode {
			t.Errorf("parseFlags(%q) = %v, want it accepted", args, err)
		}
	}
}

func TestRunAndEarlyExitFlagsStillParse(t *testing.T) {
	stubTerminal(t, true)
	for _, args := range []string{
		"", "run", "-i", "--interactive", "-i --only brew",
		"-n --dry-run --only=brew --include-snoozed --force --serial",
		"-v --verbose --plain --icons ascii --json --md",
		"--full --compact --full-card --stay --no-stay",
		// Forms that never start an update keep their own flags.
		"--version --explain", "-V", "version", "--help --since 7d", "help all",
		"--list", "--list --plain", "--last", "--last 3 --tab logs", "--last=2 --md --full", "run --last",
		"--touchid", "--touchid --enable", "--touchid --disable --json",
		// Other commands read their own flags.
		"rollback --last --yes", "rollback --prune", "rollback --unquarantine jq",
		"status --prompt", "status --greeting", "autopilot --explain", "daemon --explain",
		"audit --deep", "adopt --complete", "diff --since 7d", "report --tab logs",
		"touchid --enable", "notify --test", "fleet summary --exit-code",
	} {
		if _, err := parseFlags(strings.Fields(args)); err != nil {
			t.Errorf("parseFlags(%q) = %v, want it accepted", args, err)
		}
	}
}

func TestPickerNeedsATerminal(t *testing.T) {
	stubTerminal(t, false)
	for _, args := range []string{"-i", "--interactive", "run -i", "check -i", "-i --only brew", "-i --json"} {
		_, err := parseFlags(strings.Fields(args))
		if err == nil || !strings.Contains(err.Error(), "terminal") || !strings.Contains(err.Error(), "Nothing changed.") {
			t.Errorf("parseFlags(%q) = %v, want a refusal", args, err)
		}
	}
	for _, args := range []string{"", "--dry-run", "-i --help", "-i --version", "-i --list", "-i --last"} {
		if _, err := parseFlags(strings.Fields(args)); err != nil {
			t.Errorf("parseFlags(%q) = %v, want it accepted", args, err)
		}
	}
}
