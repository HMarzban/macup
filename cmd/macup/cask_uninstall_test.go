package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
)

// The cask's zap must cover everything macup creates outside the Caskroom.
func TestCaskZapCoversEveryPathMacupWrites(t *testing.T) {
	data, err := os.ReadFile("../../.goreleaser.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, cask, ok := strings.Cut(string(data), "\nhomebrew_casks:\n")
	if !ok {
		t.Fatal("no homebrew_casks section")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", "")
	cfg := config.Default()
	paths := []string{
		filepath.Dir(cfg.ConfigPath), cfg.StateDir, cfg.LogDir,
		automate.DefaultNotifierAppDir(), automate.PlistPath(),
	}
	for _, shell := range []string{"zsh", "bash", "fish"} {
		dest, _, err := installShellCompletion(shell)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, dest)
	}
	for _, p := range paths {
		want := `- "~` + strings.TrimPrefix(p, home) + `"`
		if !strings.Contains(cask, want) {
			t.Errorf("zap trash is missing %s", want)
		}
	}
	for _, want := range []string{
		"zap:", `- "` + automate.AgentLabel + `"`, "caveats:",
		"macup schedule uninstall", "macup touchid --disable", "brew unpin", "--zap",
	} {
		if !strings.Contains(cask, want) {
			t.Errorf("cask section is missing %q", want)
		}
	}
}
