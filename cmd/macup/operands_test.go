package main

import (
	"strings"
	"testing"
)

// A word a command would ignore is refused before anything runs.
func TestStrayArgumentsAreRefused(t *testing.T) {
	for _, args := range []string{
		"-- bogus", "--plain -- bogus", "-- --bogus", "--only brew -- extra", "run -- bogus", "check -- bogus",
		"status extra", "history abc", "doctor now", "list brew", "providers brew", "audit slack",
		"report abc", "report 1 2", "last latest", "rollback a b", "rollback --no-pin a b",
		"config bogus", "config show extra", "diff 1 2 3", "autopilot off now", "open a b", "notify status now",
		"touchid maybe", "touchid enable now", "completion zsh extra", "completion install zsh extra",
	} {
		_, err := parseFlags(strings.Fields(args))
		if err == nil || !strings.Contains(err.Error(), args[strings.LastIndexByte(args, ' ')+1:]) {
			t.Errorf("macup %s: err = %v", args, err)
		}
	}
	for _, args := range []string{
		"", "--plain", "run", "check --only brew", "status --prompt", "history --json", "report", "report 2", "last 3",
		"report --last 2", "rollback", "rollback app", "rollback app --no-pin", "rollback list", "rollback last",
		"rollback --unquarantine app", "config", "config path", "config edit", "diff", "diff 2", "diff 1 3",
		"autopilot off", "autopilot run-now", "open macup://report", "notify test", "touchid enable",
		"touchid --disable", "completion zsh", "completion install fish", "providers --active", "audit --deep",
		"daemon --mode smart-apply", "schedule --every 6h", "status extra --help", "-- ",
	} {
		if _, err := parseFlags(strings.Fields(args)); err != nil {
			t.Errorf("macup %s: %v", args, err)
		}
	}
	// Deliberately parser only: running a bare macup from a test would upgrade
	// the machine the test runs on.
}
