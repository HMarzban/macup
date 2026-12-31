package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// fitSteps gives the picker every header badge: an estimate, sudo and presets.
func fitSteps() ([]*engine.Step, map[string]int) {
	var steps []*engine.Step
	est := map[string]int{}
	add := func(lane state.Lane, sudo bool, ids ...string) {
		for _, id := range ids {
			steps = append(steps, &engine.Step{ID: id, Name: id, ShortName: id, Lane: lane, NeedsSudo: sudo})
			est[id] = 90
		}
	}
	add(state.LaneBrew, true, "brew-upgrade")
	add(state.LaneBrew, false, "brew-update", "brew-cleanup")
	add(state.LaneToolchains, false, "npm-global", "ruby-gems", "uv", "pipx", "bun", "deno", "mise", "poetry", "pdm")
	add(state.LaneSystem, true, "macos-updates")
	add(state.LaneWrapup, false, "final-check")
	return steps, est
}

func pickerPress(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
	}
	return m
}

func assertFits(t *testing.T, view string, width, height int) {
	t.Helper()
	lines := strings.Split(ansi.Strip(view), "\n")
	if len(lines) > height {
		t.Errorf("%dx%d: view is %d rows", width, height, len(lines))
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > width {
			t.Errorf("%dx%d: line is %d columns: %q", width, height, ansi.StringWidth(l), l)
		}
	}
}

func TestPickerFitsAnEightyColumnTerminal(t *testing.T) {
	steps, est := fitSteps()
	for _, theme := range []Theme{NewThemeWithIcons(ModeColor, IconUnicode), NewThemeWithIcons(ModeASCII, IconASCII)} {
		picker := NewPickerModel(PickerConfig{
			Theme: theme, Steps: steps, Est: est, Host: "a-long-host-name", MacOS: "27.3", Width: 80, Height: 24,
		})
		for name, keys := range map[string][]string{
			"all": nil, "toolchains": {"t"}, "brew": {"b"}, "no sudo": {"f"}, "none": {"n"},
			"empty filter": {"/"}, "long filter": append([]string{"/"}, strings.Split(strings.Repeat("u", 48), "")...),
		} {
			view := pickerPress(picker, keys...).View()
			t.Run(name, func(t *testing.T) {
				assertFits(t, view, 80, 24)
				pill := strings.Split(ansi.Strip(view), "\n")[1]
				want := []string{"Enter  Run", "Select at least 1 step", "Enter  Apply Filter"}
				complete := false
				for _, w := range want {
					_, rest, ok := strings.Cut(pill, w)
					if ok {
						complete = w != "Enter  Run" || strings.Contains(rest, "Step")
					}
				}
				if !complete {
					t.Errorf("run button is cut off: %q", pill)
				}
			})
		}
	}
}

func TestPickerListsEveryKey(t *testing.T) {
	steps, est := fitSteps()
	for _, width := range []int{80, 120} {
		picker := NewPickerModel(PickerConfig{Theme: NewThemeWithIcons(ModeASCII, IconASCII), Steps: steps, Est: est, Width: width, Height: 24})
		view := picker.View()
		assertFits(t, view, width, 24)
		lines := strings.Split(ansi.Strip(view), "\n")
		footer := strings.Join(lines[len(lines)-2:], " ")
		for _, key := range []string{"^/v", "<-/->", "[Space]", "[/]", "[1-4]", "[f]", "[b/t]", "[a/n]", "[x]", "[Enter]", "[q]"} {
			if !strings.Contains(footer, key) {
				t.Errorf("%d columns: footer does not list %s:\n%s", width, key, footer)
			}
		}
		if strings.Contains(footer, "...") {
			t.Errorf("%d columns: footer dropped keys:\n%s", width, footer)
		}
	}
}
