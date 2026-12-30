package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

func TestFastPresetSaysWhatItLeavesOut(t *testing.T) {
	steps := []*engine.Step{
		{ID: "brew-update", ShortName: "Homebrew update", Lane: state.LaneBrew},
		{ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew, NeedsSudo: true},
		{ID: "mas", ShortName: "App Store", Lane: state.LaneBrew, NeedsSudo: true},
		{ID: "rust", ShortName: "Rust", Lane: state.LaneToolchains},
	}
	var m tea.Model = NewPickerModel(PickerConfig{Theme: NewTheme(ModeASCII), Steps: steps, Width: 120, Height: 30})
	m = press(t, m, "f")
	out := ansi.Strip(m.View())
	for _, want := range []string{"Skipped, may need a password: Homebrew upgrade, App Store", "Formulae are not upgraded."} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}
