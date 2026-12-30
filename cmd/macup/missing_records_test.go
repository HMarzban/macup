package main

import (
	"strings"
	"testing"
)

func TestInfoCommandsWithNoRecords(t *testing.T) {
	isolatedCLIHome(t)

	// Markdown stays Markdown.
	for _, args := range [][]string{{"history", "--md"}, {"report", "--md"}} {
		if out := runLocalCLI(t, 0, args...); !strings.HasPrefix(strings.TrimSpace(out), "#") {
			t.Errorf("macup %v printed %q", args, out)
		}
	}
	// A run that was asked for by number and is not there is an error.
	runLocalCLI(t, 1, "report", "7", "--plain")
	runLocalCLI(t, 1, "report", "7", "--json")
	runLocalCLI(t, 0, "report", "--json")

	out := runLocalCLI(t, 0, "diff", "--json")
	if !strings.Contains(out, `"groups": []`) || !strings.Contains(out, `"by_group": {}`) {
		t.Errorf("diff --json has null collections: %s", out)
	}
}
