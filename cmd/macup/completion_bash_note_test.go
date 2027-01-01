package main

import (
	"slices"
	"strings"
	"testing"
)

// Stock macOS bash loads nothing from that folder, so the source line has to be
// printed whole, where a card cannot cut it.
func TestBashCompletionInstallPrintsTheWholeSourceLine(t *testing.T) {
	isolatedCLIHome(t)

	code, out := captureStdout(t, func() int {
		return cmdCompletion(cliFlags{subcmd: "completion", subArgs: []string{"install", "bash"}, plain: true})
	})

	want := `source "$HOME/.local/share/bash-completion/completions/macup"`
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	if code != 0 || !slices.Contains(lines, want) || !strings.Contains(out, "~/.bash_profile") {
		t.Fatalf("code=%d output:\n%s", code, out)
	}
}
