package main

import (
	"slices"
	"strings"
	"testing"
)

// These stay at parseFlags: a wrong answer from runMain would make a real change.

func TestCommandsRefuseFlagsTheyDoNotRead(t *testing.T) {
	stubTerminal(t, true)
	for _, c := range []struct{ args, flag string }{
		// A preview-style flag ignored before a real change.
		{"schedule install --explain", "--explain"},
		{"schedule uninstall --explain", "--explain"},
		{"adopt --all --explain", "--explain"},
		{"rollback jq --explain", "--explain"},
		{"rollback --last --explain", "--explain"},
		{"pin jq --explain", "--explain"},
		{"notify setup --explain", "--explain"},
		{"config init --explain", "--explain"},
		{"settings theme nord --explain", "--explain"},
		{"icons setup --mode ascii --explain", "--explain"},
		{"init --explain", "--explain"},
		{"touchid --enable --explain", "--explain"},
		{"--touchid --disable --explain", "--explain"},
		{"report --dry-run", "--dry-run"},
		{"--last --dry-run", "--dry-run"},
		// A flag that asks for less than what would happen.
		{"adopt --all --only rectangle", "--only"},
		{"adopt --all -i", "-i"},
		{"rollback --last --only brew", "--only"},
		{"daemon --only brew", "--only"},
		// A flag that shows something else than the change.
		{"adopt --all --list", "--list"},
		{"adopt --all --last", "--last"},
		{"schedule install --last", "--last"},
		{"adopt --all --touchid", "--touchid"},
		// Flags of another command.
		{"daemon --greeting", "--greeting"},
		{"daemon --yes", "--yes"},
		{"adopt --all -y", "-y"},
		{"autopilot off --force", "--force"},
		{"schedule install --force", "--force"},
		{"status --deep", "--deep"},
		{"doctor --prune", "--prune"},
		{"audit --since 7d", "--since"},
		{"history --tab logs", "--tab"},
		{"diff --test", "--test"},
		{"pin --list --unquarantine jq", "--unquarantine"},
		{"completion zsh --force", "--force"},
		{"list --include-snoozed", "--include-snoozed"},
		{"--list --explain", "--explain"},
		{"--last --force", "--force"},
	} {
		args := strings.Fields(c.args)
		_, err := parseFlags(args)
		if err == nil || !strings.Contains(err.Error(), c.flag) || !strings.Contains(err.Error(), "Nothing changed.") &&
			!strings.Contains(err.Error(), "cannot be combined") {
			t.Errorf("parseFlags(%q) = %v, want %s refused", args, err, c.flag)
		}
	}
}

// What completion, the launchd agent, the menu bar, notification routes, the
// menu bar plugins and the docs pass stays accepted.
func TestCommandsKeepTheFlagsTheyRead(t *testing.T) {
	stubTerminal(t, true)
	for _, args := range []string{
		"daemon", "daemon --force", "daemon --explain --json", "daemon --mode smart-apply --force",
		"menubar --json", "menubar --plain", "menubar --dry-run", "status --json", "status --prompt", "status --greeting --plain",
		"report --tab changes", "report --tab attention", "report --tab steps", "report --tab logs", "report --tab apps", "report --tab history",
		"report --md", "report 2 --full --no-stay --compact", "last --json", "autopilot", "autopilot --explain --dry-run",
		"rollback", "rollback --last --yes --force --no-pin", "rollback jq -n --json", "rollback --prune --dry-run", "rollback --list --md",
		"doctor", "doctor --json --plain", "plan --json", "settings", "settings show --json", "check", "check --exit-code --plain",
		"adopt rectangle --force --dry-run --json", "adopt --all --force", "adopt --complete", "audit --deep --json",
		"diff --since 7d --md", "init --quick --dry-run --json", "pin --list --json", "pin jq --plain", "unpin --app Foo",
		"touchid --enable --plain", "--touchid --json", "notify --test --json", "schedule install --mode prefetch --every 6h --plain",
		"schedule run-now", "providers --active --json", "history --json", "list --plain", "--list --plain", "--last 2 --md",
		"config show --json", "open macup://plan", "icons preview --icons nerd", "completion install zsh", "snapshot diff 1 2 --md",
		"fleet summary --exit-code --json", "version", "status --explain --version", "adopt --explain --help",
	} {
		if _, err := parseFlags(strings.Fields(args)); err != nil {
			t.Errorf("parseFlags(%q) = %v, want it accepted", args, err)
		}
	}
}

// Every flag a completion script offers for a command must be one it accepts.
func TestCompletionOffersOnlyFlagsEachCommandAccepts(t *testing.T) {
	stubTerminal(t, true)
	values := map[string][]string{
		"--only": {"brew"}, "--since": {"7d"}, "--tab": {"logs"}, "--unquarantine": {"jq"},
		"--icons": {"ascii"}, "--mode": {"off"}, "--every": {"6h"}, "--at": {"08:30"},
	}
	commands := []string{
		"run", "init", "plan", "menubar", "fleet", "settings", "icons", "report", "status", "autopilot", "rollback",
		"schedule", "daemon", "check", "audit", "adopt", "pin", "unpin", "diff", "doctor", "snapshot", "providers",
		"history", "last", "list", "config", "touchid", "notify", "open", "completion",
	}
	for _, cmd := range commands {
		offered := map[string][]string{
			"bash": bashReplies(t, cmd+` -`),
			"zsh":  zshOptions(t, cmd),
			"fish": fishOptions(t, cmd),
		}
		for shell, flags := range offered {
			flags = slices.Clone(flags)
			slices.Sort(flags)
			for _, flag := range slices.Compact(flags) {
				if !strings.HasPrefix(flag, "-") {
					continue
				}
				args := append([]string{cmd, flag}, values[flag]...)
				if _, err := parseFlags(args); err != nil {
					t.Errorf("%s offers %q, which is refused: %v", shell, args, err)
				}
			}
		}
	}
}

func TestSwitchFlagsRefuseAValue(t *testing.T) {
	for _, args := range [][]string{{"--json=1"}, {"audit", "--deep=true"}, {"rollback", "--yes=true"}, {"pin", "--list=x"}} {
		name, _, _ := strings.Cut(args[len(args)-1], "=")
		if _, err := parseFlags(args); err == nil || !strings.Contains(err.Error(), name+" takes no value") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

// `macup -v` once started a live upgrade with raw output.
func TestShortVAloneAsksForTheVersion(t *testing.T) {
	for _, c := range []struct {
		args             []string
		version, verbose bool
	}{
		{[]string{"-v"}, true, false},
		{[]string{"run", "-v"}, false, true},
		{[]string{"-v", "--plain"}, false, true},
		{[]string{"--verbose"}, false, true},
	} {
		fl, err := parseFlags(c.args)
		if err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if fl.version != c.version || fl.verbose != c.verbose {
			t.Errorf("%v: version=%v verbose=%v, want %v %v", c.args, fl.version, fl.verbose, c.version, c.verbose)
		}
	}
}
