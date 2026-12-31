package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// Enter must never confirm a change that replaces an installed app.

func replaceModel(t *testing.T, started *[]TaskRequest, rec *state.RunRecord, apps []state.UnmanagedApp) ReportModel {
	t.Helper()
	return NewReportModel(rec, NewThemeWithIcons(ModeColor, IconUnicode), 100, 30, ReportActions{
		PreloadedApps: apps,
		StartTask: func(_ context.Context, req TaskRequest) (*TaskHandle, error) {
			*started = append(*started, req)
			return doneHandle(), nil
		},
	})
}

// enterRefused presses Enter on the open dialog and expects nothing to happen,
// then expects y to start the task.
func enterRefused(t *testing.T, name string, m ReportModel, started *[]TaskRequest, want ...string) {
	t.Helper()
	box, _ := RenderPromptModal(m.promptState(), m.theme, 80)
	out := ansi.Strip(box)
	if strings.Contains(out, "Enter") {
		t.Errorf("%s offers Enter:\n%s", name, out)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("%s lacks %q:\n%s", name, w, out)
		}
	}
	after := press(t, m, "enter").(ReportModel)
	if len(*started) != 0 || after.confirm.kind != m.confirm.kind {
		t.Fatalf("%s: Enter confirmed it (started %d)", name, len(*started))
	}
	press(t, after, "y")
	if len(*started) != 1 {
		t.Fatalf("%s: y must confirm (started %d)", name, len(*started))
	}
}

func TestEnterDoesNotReplaceAnAppFromTheAppsTab(t *testing.T) {
	var started []TaskRequest
	apps := []state.UnmanagedApp{{Name: "Rectangle", Path: "/Applications/Rectangle.app", HomebrewCask: "rectangle",
		Version: "0.80", Latest: "2.0.7", Outdated: true, UpdateSource: "brew-catalog"}}
	m := replaceModel(t, &started, &state.RunRecord{Result: "ok"}, apps)
	m = press(t, m, "6", "space", "a").(ReportModel)
	if m.confirm.kind != confirmAdopt {
		t.Fatalf("no adopt dialog: %v", m.confirm.kind)
	}
	enterRefused(t, "outdated adopt", m, &started, "0.80", "2.0.7", "MAJOR")
}

// Linking falls back to a forced install when Homebrew's copy is newer, so only
// a link that cannot replace the app keeps Enter.
func TestLinkKeepsEnterOnlyWhenItCannotReplaceTheApp(t *testing.T) {
	app := state.UnmanagedApp{Name: "Rectangle", Path: "/Applications/Rectangle.app", HomebrewCask: "rectangle", Version: "0.80"}
	open := func(t *testing.T, a state.UnmanagedApp, started *[]TaskRequest) ReportModel {
		m := replaceModel(t, started, &state.RunRecord{Result: "ok"}, []state.UnmanagedApp{a})
		return press(t, m, "6", "space", "a").(ReportModel)
	}

	current := app
	current.Latest, current.UpdateSource = "0.80", "brew-catalog"
	var started []TaskRequest
	press(t, open(t, current, &started), "enter")
	if len(started) != 1 {
		t.Fatalf("linking a current app keeps Enter (started %d)", len(started))
	}

	for name, a := range map[string]state.UnmanagedApp{
		"no version from anywhere": app,
		"only the app's own feed": func() state.UnmanagedApp {
			a := current
			a.UpdateSource = "sparkle"
			return a
		}(),
	} {
		var started []TaskRequest
		enterRefused(t, name, open(t, a, &started), &started, "replace")
	}
}

func TestEnterDoesNotReplaceAnAppFromAttention(t *testing.T) {
	var started []TaskRequest
	rec := &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{
		ID: "apps-audit", Status: state.StatusWarn,
		SparkleUpdates: []state.SparkleUpdate{{AppName: "Rectangle", Current: "0.80", Latest: "2.0.7", HomebrewCask: "rectangle"}},
	}}}
	m := replaceModel(t, &started, rec, nil)
	m = press(t, m, "3", "a").(ReportModel)
	if m.confirm.kind != confirmAdopt {
		t.Fatalf("no adopt dialog: %v", m.confirm.kind)
	}
	enterRefused(t, "attention adopt", m, &started, "0.80", "2.0.7", "MAJOR")
}

func TestBatchAdoptShowsVersions(t *testing.T) {
	for _, n := range []int{2, 5} {
		var apps []state.UnmanagedApp
		for i, name := range []string{"Rectangle", "Alpha", "Bravo", "Charlie", "Delta"}[:n] {
			a := state.UnmanagedApp{Name: name, Path: "/Applications/" + name + ".app", HomebrewCask: strings.ToLower(name),
				Version: "1.0", Latest: "1.1", Outdated: true}
			if i == 0 {
				a.Version, a.Latest = "0.80", "2.0.7"
			}
			apps = append(apps, a)
		}
		var started []TaskRequest
		m := replaceModel(t, &started, &state.RunRecord{Result: "ok"}, apps)
		m = press(t, m, "6").(ReportModel)
		for _, a := range apps {
			m.setAppSelected(a.HomebrewCask, true)
		}
		m = press(t, m, "a").(ReportModel)
		if m.confirm.kind != confirmBatchAdopt {
			t.Fatalf("no batch dialog: %v", m.confirm.kind)
		}
		enterRefused(t, "batch adopt", m, &started, "0.80 → 2.0.7", "MAJOR", "1.0 → 1.1")
	}
}

func TestEnterDoesNotConfirmACaskUpgradeOrAnAppStepRetry(t *testing.T) {
	quiet := CachedUpgradeTarget{Kind: "cask", Name: "firefox", OldVer: "133.0", NewVer: "133.1"}
	for name, cs := range map[string]confirmState{
		"cask upgrade":    {kind: confirmDeferredUpgrade, cask: "firefox", pkgKind: "cask", cachedTargets: []CachedUpgradeTarget{quiet}},
		"brew step retry": {kind: confirmRetry, stepIDs: []string{"brew-upgrade"}},
		"app store retry": {kind: confirmRetryAll, stepIDs: []string{"rust", "mas"}},
	} {
		var started []TaskRequest
		m := replaceModel(t, &started, &state.RunRecord{Result: "ok"}, nil)
		m.confirm = cs
		enterRefused(t, name, m, &started)
	}

	// Nothing is replaced by a formula upgrade, another step or a re-check.
	for name, tc := range map[string]struct {
		cs     confirmState
		dryRun bool
	}{
		"formula upgrade": {cs: confirmState{kind: confirmDeferredUpgrade, cask: "jq", pkgKind: "formula"}},
		"rust retry":      {cs: confirmState{kind: confirmRetry, stepIDs: []string{"rust"}}},
		"re-check":        {cs: confirmState{kind: confirmRetry, stepIDs: []string{"brew-upgrade"}}, dryRun: true},
	} {
		var started []TaskRequest
		m := replaceModel(t, &started, &state.RunRecord{Result: "ok", DryRun: tc.dryRun}, nil)
		m.confirm = tc.cs
		press(t, m, "enter")
		if len(started) != 1 {
			t.Errorf("%s: Enter should still confirm (started %d)", name, len(started))
		}
	}
}
