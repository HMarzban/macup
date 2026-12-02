package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"github.com/charmbracelet/lipgloss"
)

type fakeEmptyRunner struct {
	runCalls int
}

func (f *fakeEmptyRunner) Run(_ context.Context, _ runner.CmdSpec) runner.Result {
	f.runCalls++
	return runner.Result{}
}

func (f *fakeEmptyRunner) LookPath(_ string) (string, error) { return "", os.ErrNotExist }
func (f *fakeEmptyRunner) BaseEnv() []string                 { return nil }

func TestUniversalCatalogPriorsIconsAndCompletionTokens(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	root := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(root, "config.toml")
	cfg.StateDir = filepath.Join(root, "state")
	cfg.LogDir = filepath.Join(root, "logs")
	cfg.BackupDir = filepath.Join(root, "backups")
	cfg.NVMDir = filepath.Join(root, "nvm")
	cfg.ZSHDir = filepath.Join(root, "omz")
	cfg.AutoDiscoverEcosystems = true

	brewRoot := filepath.Join(root, "brew")
	brew := &providers.BrewEnv{
		Bin:    filepath.Join(brewRoot, "bin", "brew"),
		Prefix: brewRoot,
		NPM:    filepath.Join(brewRoot, "bin", "npm"),
		Node:   filepath.Join(brewRoot, "bin", "node"),
		Claude: filepath.Join(brewRoot, "bin", "claude"),
	}

	r := &fakeEmptyRunner{}
	_, catalog := providers.BuildSteps(context.Background(), cfg, r, brew)
	if r.runCalls != 0 {
		t.Fatalf("providers.BuildSteps must be zero-fork; got %d Run calls", r.runCalls)
	}
	if len(catalog) < 50 {
		t.Fatalf("expected full catalog with universal ecosystems, got only %d entries", len(catalog))
	}

	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	priors := store.LoadEstimates()
	nerd := ui.NerdIcons()
	uni := ui.UnicodeIcons()

	for _, p := range catalog {
		if sec, ok := priors[p.ID]; !ok || sec <= 0 {
			t.Errorf("provider %q missing positive cold-start prior in defaultStepPriors (got %d, ok=%v)", p.ID, sec, ok)
		}

		ng := nerd.Step(p.ID, p.Lane)
		nRunes := []rune(ng)
		if len(nRunes) != 1 || nRunes[0] < 0xE000 || nRunes[0] > 0xF8FF || lipgloss.Width(ng) != 1 {
			t.Errorf("provider %q Nerd icon %q (runes=%U, width=%d) must be 1-cell BMP PUA (U+E000..U+F8FF)", p.ID, ng, nRunes, lipgloss.Width(ng))
		}

		ug := uni.Step(p.ID, p.Lane)
		uRunes := []rune(ug)
		if len(uRunes) != 1 || (uRunes[0] >= 0xE000 && uRunes[0] <= 0xF8FF) || lipgloss.Width(ug) != 1 {
			t.Errorf("provider %q Unicode icon %q (runes=%U, width=%d) must be 1-cell non-PUA Unicode", p.ID, ug, uRunes, lipgloss.Width(ug))
		}

		if !providers.IsValidBrewToken(p.ID) {
			t.Errorf("provider %q failed providers.IsValidBrewToken (would be dropped from shell completions)", p.ID)
		}
	}
}
