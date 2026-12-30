package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// clickOn clicks the first cell of the last occurrence of text on screen.
func clickOn(t *testing.T, m AutopilotModel, view, text string) AutopilotModel {
	t.Helper()
	x, y := -1, -1
	for row, line := range strings.Split(ansi.Strip(view), "\n") {
		if i := strings.LastIndex(line, text); i >= 0 {
			x, y = lipgloss.Width(line[:i]), row
		}
	}
	if y < 0 {
		t.Fatalf("%q is not on screen:\n%s", text, ansi.Strip(view))
	}
	next, _ := m.Update(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	return next.(AutopilotModel)
}

func TestStandaloneAutopilotDialogOwnsTheMouse(t *testing.T) {
	var modes []string
	var applied [][]CachedUpgradeTarget
	cands := []CachedUpgradeTarget{
		{Kind: "cask", Name: "slack", AppName: "Slack", OldVer: "4.41.97", NewVer: "4.41.105"},
		{Kind: "cask", Name: "firefox", AppName: "Firefox", OldVer: "133.0", NewVer: "134.0", Major: true, LeftOut: true},
	}
	open := func() AutopilotModel {
		a := NewAutopilotModel(AutopilotSnapshot{Mode: "smart-apply", Installed: true}, NewThemeWithIcons(ModeColor, IconUnicode), true, AutopilotActions{
			SetMode: func(mode string) (string, error) { modes = append(modes, mode); return "", nil },
			TogglePause: func(bool) (string, error) {
				modes = append(modes, "pause")
				return "", nil
			},
			FlushCandidates: func() []CachedUpgradeTarget { return cands },
			StartFlushTask: func(_ context.Context, ts []CachedUpgradeTarget) (*TaskHandle, error) {
				applied = append(applied, ts)
				return doneHandle(), nil
			},
		})
		a.width, a.height = 100, 36
		return a
	}
	closed := open()
	screen := closed.View()

	// The mode row and its status pill are behind the dialog.
	for _, behind := range []string{"prefetch", "ACTIVE"} {
		a := press(t, open(), "U").(AutopilotModel)
		a = clickOn(t, a, screen, behind)
		if len(modes) != 0 {
			t.Fatalf("a click on %q went through the dialog: %v", behind, modes)
		}
		if a.review.kind != confirmNone {
			t.Errorf("a click outside the dialog leaves it open")
		}
	}

	a := press(t, open(), "U").(AutopilotModel)
	a = clickOn(t, a, a.View(), "Firefox")
	if got := targetNames(includedTargets(a.review.cachedTargets)); got != "slack,firefox" {
		t.Fatalf("clicking a row did not include it: %q", got)
	}
	a = clickOn(t, a, a.View(), "downloaded")
	if a.review.kind == confirmNone || len(applied) != 0 {
		t.Fatal("a click on the dialog text must do nothing")
	}
	a = clickOn(t, a, a.View(), "Apply 2")
	if len(applied) != 1 || targetNames(applied[0]) != "slack,firefox" {
		t.Fatalf("the Apply button did not apply: %v", applied)
	}

	a = press(t, open(), "U").(AutopilotModel)
	a = clickOn(t, a, a.View(), "Cancel")
	if a.review.kind != confirmNone || len(applied) != 1 {
		t.Fatal("Cancel did not close the dialog")
	}
}
