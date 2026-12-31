package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// Homebrew installs its own version over an outdated app or on a reinstall, so
// the scanned version is stale. A plain link leaves the app alone.
func TestAdoptedRowDropsTheReplacedVersion(t *testing.T) {
	apps := []state.UnmanagedApp{
		{Name: "Slack", HomebrewCask: "slack", Version: "4.41.97", Latest: "4.41.105", Outdated: true},
		{Name: "Zed", HomebrewCask: "zed", Version: "0.150.1", Latest: "0.150.1"},
		{Name: "Raycast", HomebrewCask: "raycast", Version: "1.80.0", Latest: "1.80.0"},
	}
	for _, tc := range []struct {
		name       string
		cask       string
		force      bool
		outdated   bool
		staleShown bool
		version    string
	}{
		{"outdated app", "slack", false, true, false, "4.41.97"},
		{"reinstall", "zed", true, false, false, "0.150.1"},
		{"link only", "raycast", false, false, true, "1.80.0"},
	} {
		rm := NewReportModel(&state.RunRecord{Version: "6.5.0"}, NewTheme(ModeColor), 140, 30, ReportActions{})
		rm.appsList, rm.appsLoaded, rm.appsScanned = apps, true, true
		rm.appsFilter = appsFilterAll
		req := TaskRequest{Kind: TaskAdopt, Force: tc.force,
			Targets: []AdoptTarget{{Cask: tc.cask, Outdated: tc.outdated}}}
		rm.reconcileTaskOutcome(req, &TaskOutcome{Kind: TaskAdopt,
			Adopt: &AdoptExecResult{Cask: tc.cask, Outcome: AdoptOutcome{Cask: tc.cask, Status: AdoptStatusAdopted}}})
		out := ansi.Strip(rm.renderAppsTab(140, 24))
		if got := strings.Contains(out, tc.version); got != tc.staleShown {
			t.Errorf("%s: scanned version shown=%v:\n%s", tc.name, got, out)
		}
		if got := strings.Contains(out, "updated"); got == tc.staleShown {
			t.Errorf("%s: \"updated\" shown=%v:\n%s", tc.name, got, out)
		}
		if apps[0].Version != "4.41.97" || apps[1].Version != "0.150.1" {
			t.Fatalf("%s: the scan's own list was changed: %+v", tc.name, apps)
		}
	}
}
