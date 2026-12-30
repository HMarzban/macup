package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/automate"
)

// Bash splits words at ':', so a reply must only carry what follows the colon.
func TestBashCompletionDoesNotDoubleTheDeeplinkScheme(t *testing.T) {
	script := filepath.Join(t.TempDir(), "macup.bash")
	if err := os.WriteFile(script, []byte(bashCompletionScript), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/bash", "--norc", "--noprofile", "-c", `source "$1"
COMP_WORDBREAKS=$' \t\n"\'><=;|&(:'
COMP_LINE="macup open macup://pl"; COMP_POINT=${#COMP_LINE}
COMP_WORDS=(macup open macup : //pl); COMP_CWORD=4
_macup_complete
printf '%s\n' "${COMPREPLY[@]}"`, "bash", script)
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}

	out, err := cmd.Output()

	if err != nil || strings.TrimSpace(string(out)) != "//plan" {
		t.Fatalf("replies = %q (%v), want //plan", out, err)
	}
}

func TestOpaqueDeeplinksAreRejected(t *testing.T) {
	for _, raw := range []string{"macup:run://x", "macup:anything://", "macup:run"} {
		if route, _, ok := automate.ParseDeepLink(raw); ok {
			t.Errorf("%q opened %q", raw, route)
		}
	}
	if route, _, ok := automate.ParseDeepLink(" macup://plan/ "); !ok || route != "plan" {
		t.Errorf("a normal link: route=%q ok=%v", route, ok)
	}
}
