package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The dialog cannot tell whether a cask updates itself, and linking never
// replaces such an app, so the warning has to be true for both kinds.
func TestAdoptWarningIsTrueForSelfUpdatingApps(t *testing.T) {
	cs := confirmState{kind: confirmAdopt, appName: "Slack", cask: "slack", mayReplace: true}
	box, _ := RenderPromptModal(cs, NewTheme(ModeColor), 120)
	// Join the wrapped lines inside the box back into one sentence.
	text := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(box), "│", " ")), " ")
	want := "If Homebrew's version is newer, linking may replace the app, unless Homebrew marks it as self-updating."
	if !strings.Contains(text, want) {
		t.Fatalf("dialog lacks %q:\n%s", want, ansi.Strip(box))
	}
	if cs.yesKey() != "y" {
		t.Fatalf("yes key = %q, a possible replacement needs y", cs.yesKey())
	}
}
