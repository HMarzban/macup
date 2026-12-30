package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestZshCompletionOffersOnlyRealStepsAndTheScheduleFlags(t *testing.T) {
	script := filepath.Join(t.TempDir(), "_macup")
	if err := os.WriteFile(script, []byte(zshCompletionScript), 0o600); err != nil {
		t.Fatal(err)
	}
	// _values has no "--" separator: whatever it is given is offered as a value.
	cmd := exec.Command("/bin/zsh", "-f", "-c", `compdef() { }
_values() { print -rl -- "$@" }
macup() { print -r -- " 1  brew-update           Homebrew: update" }
source "$1"
_macup_only_steps`, "zsh", script)
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	offered := strings.Split(strings.TrimSpace(string(out)), "\n")
	if !slices.Contains(offered, "brew-update") || slices.Contains(offered, "--") {
		t.Errorf("_values got %q", offered)
	}

	_, block, _ := strings.Cut(zshCompletionScript, "\n        schedule)\n")
	block, _, _ = strings.Cut(block, ";;")
	for _, flag := range []string{"--mode", "--every", "--at"} {
		if !strings.Contains(block, "'"+flag+"[") {
			t.Errorf("zsh schedule completion has no %s flag:\n%s", flag, block)
		}
	}
}
