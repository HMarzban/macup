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
	// Zsh --only completion must use `_values -s , "step" --` via safe array helper.
	if !strings.Contains(zshCompletionScript, `_values -s , "step" -- "${ids[@]}"`) {
		t.Errorf("zshCompletionScript missing safe -- terminator in _values")
	}
	if strings.Contains(zshCompletionScript, `'1:action:((${sub}))'`) {
		t.Errorf("zshCompletionScript still contains duplicate autopilot _arguments spec")
	}
}
