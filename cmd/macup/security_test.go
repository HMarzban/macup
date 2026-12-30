package main

import (
	"strings"
	"testing"
)

func TestCompletionScriptsSafeAgainstShellInjection(t *testing.T) {
	// Bash completion must NEVER pass untrusted dynamic command output into `compgen -W`.
	for _, forbidden := range []string{`compgen -W "$casks"`, `compgen -W "$steps"`} {
		if strings.Contains(bashCompletionScript, forbidden) {
			t.Errorf("bashCompletionScript still contains unsafe %s", forbidden)
		}
	}
	if !strings.Contains(bashCompletionScript, "cut -s -f1") || !strings.Contains(bashCompletionScript, "while IFS= read -r item") {
		t.Errorf("bashCompletionScript missing safe line-reader completion loop")
	}
	// Zsh --only completion passes a quoted array to _values, which takes no "--"
	// separator, so option-like ids are filtered out before they get there.
	if !strings.Contains(zshCompletionScript, `_values -s , "step" "${ids[@]}"`) ||
		!strings.Contains(zshCompletionScript, `"$id" != -*`) {
		t.Errorf("zshCompletionScript passes unfiltered ids to _values")
	}
	if strings.Contains(zshCompletionScript, `'1:action:((${sub}))'`) {
		t.Errorf("zshCompletionScript still contains duplicate autopilot _arguments spec")
	}
}
