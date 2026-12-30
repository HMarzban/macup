package main

import (
	"strings"
	"testing"
)

// UX 8: a typo must be refused with a suggestion, never ignored.
func TestTyposAreRefusedWithASuggestion(t *testing.T) {
	for args, want := range map[string]string{
		"chekc":                      `unknown command "chekc". Did you mean "check"?`,
		"autopilto":                  `Did you mean "autopilot"?`,
		"--dryrun":                   `Did you mean "--dry-run"?`,
		"autopilot off --dryrun":     `unknown flag "--dryrun". Did you mean "--dry-run"? Nothing changed.`,
		"status --jsn":               `Did you mean "--json"?`,
		"schedule install --evry 4h": `Did you mean "--every"?`,
		"report --bogus":             `unknown flag "--bogus". Nothing changed.`,
		"--skip brew":                `unknown flag "--skip". Nothing changed.`,
		"frobnicate":                 `unknown command "frobnicate"`,
	} {
		_, err := parseFlags(strings.Fields(args))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", args, err, want)
		}
	}
	for _, args := range []string{
		"audit --deep", "providers --active", "touchid --enable", "daemon --mode prefetch", "icons --mode=nerd",
		"rollback --no-pin jq", "rollback prune", "schedule install --mode prefetch --every 4h --at 09:00",
		"pin --list", "adopt --all --force", "settings theme dark", "diff 1 2", "config show", "rollback -- jq",
	} {
		if _, err := parseFlags(strings.Fields(args)); err != nil {
			t.Errorf("%q refused: %v", args, err)
		}
	}
}
