package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A change that can close an app takes y. Enter alone, pressed twice on an
// Attention row, must never get there.
func TestOpenAppConfirmationsNeedY(t *testing.T) {
	upgrade := func(warn string, target CachedUpgradeTarget) confirmState {
		return confirmState{kind: confirmDeferredUpgrade, cask: target.Name, appName: target.AppName,
			pkgKind: target.Kind, openWarning: warn, cachedTargets: []CachedUpgradeTarget{target}}
	}
	slack := CachedUpgradeTarget{Kind: "cask", Name: "slack", AppName: "Slack", OldVer: "4.41.97", NewVer: "4.41.105"}
	running := slack
	running.Running = true
	for name, cs := range map[string]confirmState{
		"running app":      upgrade("Slack is running: it will quit and reopen", running),
		"running, no text": upgrade("", running),
		"open-app warning": upgrade("Slack will quit and reopen if it is running", slack),
		"adopt an open app": {kind: confirmAdopt, appName: "Slack", cask: "slack", adoptAltKey: "u",
			adoptAlt: adoptExecOpts{force: true, quitOpen: true}},
	} {
		var started []TaskRequest
		m := reviewModel(t, &started)
		m.confirm = cs
		box, _ := RenderPromptModal(cs, m.theme, 80)
		if out := ansi.Strip(box); strings.Contains(out, "Enter") {
			t.Errorf("%s still offers Enter:\n%s", name, out)
		}
		after := press(t, m, "enter").(ReportModel)
		if after.confirm.kind != cs.kind || len(started) != 0 {
			t.Errorf("%s: Enter confirmed it", name)
		}
	}
}

func TestSecondEnterDoesNotUpgradeARunningApp(t *testing.T) {
	var started []TaskRequest
	m := press(t, reviewModel(t, &started), "3").(ReportModel)
	for i, it := range m.visibleAttentionItems() {
		if it.PackageName == "slack" {
			m.attnCursor = i
		}
	}
	m = press(t, m, "enter", "enter").(ReportModel)
	if m.confirm.kind != confirmDeferredUpgrade || len(started) != 0 {
		t.Fatalf("Enter, Enter: dialog %d, %d upgrade(s) started", m.confirm.kind, len(started))
	}
	press(t, m, "y")
	if len(started) != 1 {
		t.Fatalf("y did not upgrade: %d", len(started))
	}
}
