package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func checkRecord() *state.RunRecord {
	step := func(i int, id, name string, st state.Status, summary string) state.StepRecord {
		return state.StepRecord{Index: i, ID: id, ShortName: name, Status: st, Summary: summary}
	}
	brew := step(1, "brew-upgrade", "Homebrew upgrade", state.StatusOK, "4 outdated (2 formulae, 2 casks)")
	brew.PendingUpdates = 4
	brew.Details = []string{
		"formula node: 22.11.0 -> 24.1.0",
		"formula openssl@3: 3.3.2 -> 3.4.0",
		"cask slack: 4.41.97 -> 4.41.105",
		"cask firefox: 133.0 -> 134.0",
	}
	brew.BrewImpact = map[string]state.BrewImpact{
		state.RuleKey("cask", "slack"): {RiskTags: []state.RiskTag{state.TagRunningApp}},
	}
	npm := step(2, "brew-npm", "Homebrew npm", state.StatusOK, "npm 10.9.0 -> 11.0.0 available")
	npm.PendingUpdates = 1
	macos := step(3, "macos-updates", "macOS updates", state.StatusWarn, "couldn't check")
	macos.Incomplete = true
	detectOnly := func(st state.StepRecord) state.StepRecord {
		st.Status, st.Summary, st.NotChecked = state.StatusSkip, "not checked", true
		return st
	}
	return &state.RunRecord{
		Version: "6.5.0", DryRun: true, Result: "warnings",
		Start: time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 30, 9, 1, 0, 0, time.UTC),
		SelectedSteps: 8, TotalSteps: 8,
		Steps: []state.StepRecord{
			brew, npm, macos,
			detectOnly(step(4, "claude-code", "Claude Code", state.StatusOK, "")),
			detectOnly(step(5, "gcloud", "gcloud", state.StatusOK, "")),
			step(6, "ruby-gems", "RubyGems", state.StatusOK, "RubyGems up to date (dry-run)"),
			step(7, "housekeeping", "Housekeeping", state.StatusSkip, "skipped (dry-run)"),
			step(8, "final-check", "Final check", state.StatusOK, "4 outdated in Homebrew (nothing was changed)"),
		},
	}
}

func lineWith(t *testing.T, out, needle string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	t.Fatalf("no line contains %q:\n%s", needle, out)
	return ""
}

func assertCheckSummary(t *testing.T, out string) {
	t.Helper()
	if !strings.Contains(out, "5 updates available. Nothing was changed.") {
		t.Errorf("missing headline:\n%s", out)
	}
	for name, want := range map[string][]string{
		"node ":      {"22.11.0 -> 24.1.0", "MAJOR"},
		"openssl@3 ": {"3.3.2", "-> 3.4.0"},
		"slack ":     {"4.41.97 -> 4.41.105", "app is running"},
		"firefox ":   {"133.0", "-> 134.0", "MAJOR"},
		"npm ":       {"10.9.0", "-> 11.0.0"},
	} {
		line := lineWith(t, out, name)
		for _, w := range want {
			if !strings.Contains(line, w) {
				t.Errorf("row %q lacks %q: %q", name, w, line)
			}
		}
	}
	if line := lineWith(t, out, "openssl@3 "); strings.Contains(line, "MAJOR") {
		t.Errorf("openssl is a minor bump: %q", line)
	}
	_, after, ok := strings.Cut(out, "Not checked:")
	if !ok {
		t.Fatalf("missing not-checked list:\n%s", out)
	}
	notChecked, next, ok := strings.Cut(after, "Next:")
	if !ok {
		t.Fatalf("missing next commands:\n%s", out)
	}
	for _, name := range []string{"macOS updates", "Claude Code", "gcloud"} {
		if !strings.Contains(notChecked, name) {
			t.Errorf("not-checked list lacks %q: %q", name, notChecked)
		}
	}
	for _, name := range []string{"RubyGems", "Housekeeping", "Final check", "Homebrew upgrade"} {
		if strings.Contains(notChecked, name) {
			t.Errorf("not-checked list wrongly names %q: %q", name, notChecked)
		}
	}
	for _, cmd := range []string{"macup plan", "macup -i", "macup (update all)"} {
		if !strings.Contains(next, cmd) {
			t.Errorf("next commands lack %q: %q", cmd, next)
		}
	}
}

func TestCheckReportListsWhatIsOutdatedPlain(t *testing.T) {
	for _, width := range []int{80, 120} {
		out := RenderReport(checkRecord(), ReportOptions{Width: width, Mode: ModeASCII, Icons: IconASCII})
		assertCheckSummary(t, out)
		if strings.Contains(out, "No changes applied") {
			t.Errorf("width %d still says only that nothing was applied:\n%s", width, out)
		}
		for _, line := range strings.Split(out, "\n") {
			if len(line) > width {
				t.Errorf("width %d overflow (%d): %q", width, len(line), line)
			}
		}
		for i := 0; i < len(out); i++ {
			if out[i] > 0x7f || out[i] == 0x1b {
				t.Fatalf("--plain output must stay 7-bit ASCII:\n%s", out)
			}
		}
	}
}

func TestCheckChangesTabListsWhatIsOutdated(t *testing.T) {
	m := NewReportModel(checkRecord(), NewThemeWithIcons(ModeColor, IconUnicode), 80, 30, ReportActions{})
	m.activeTab = tabChanges
	out := ansi.Strip(m.renderChangesTab(78, 24))
	assertCheckSummary(t, out)
	for _, line := range strings.Split(out, "\n") {
		if lipgloss.Width(line) > 78 {
			t.Errorf("overflow (%d): %q", lipgloss.Width(line), line)
		}
	}
}

func TestCheckSummaryWithNothingOutdated(t *testing.T) {
	rec := checkRecord()
	rec.Steps = rec.Steps[5:] // only RubyGems (compared), housekeeping, final check
	out := RenderReport(rec, ReportOptions{Width: 80, Mode: ModeASCII, Icons: IconASCII})
	if !strings.Contains(out, "No updates found. Nothing was changed.") {
		t.Errorf("missing empty headline:\n%s", out)
	}
	if strings.Contains(out, "macup (update all)") {
		t.Errorf("nothing to update, so no update command:\n%s", out)
	}
}

// An empty list from a Homebrew that was never asked is not "no updates".
func TestCheckSummaryWithHomebrewUnchecked(t *testing.T) {
	rec := checkRecord()
	rec.Steps = rec.Steps[5:]
	rec.Steps = append(rec.Steps, state.StepRecord{ID: "brew-upgrade", ShortName: "Homebrew upgrade",
		Status: state.StatusWarn, Incomplete: true, Scan: &state.SourceStatus{State: state.SourceFailed, Reason: "no brew"}})
	out := RenderReport(rec, ReportOptions{Width: 80, Mode: ModeASCII, Icons: IconASCII})
	if strings.Contains(out, "No updates found") || !strings.Contains(out, "Homebrew was not checked. Nothing was changed.") {
		t.Errorf("headline:\n%s", out)
	}
}

func TestCheckChangesTabOffersScrolling(t *testing.T) {
	m := NewReportModel(checkRecord(), NewTheme(ModeColor), 80, 12, ReportActions{})
	m.activeTab = tabChanges
	if foot := ansi.Strip(m.renderBaseBottomBar(ShellWidth(m.width))); !strings.Contains(foot, "scroll") {
		t.Fatalf("a list longer than the screen has no scroll hint: %q", foot)
	}
}

func TestCheckChangesTabScrolls(t *testing.T) {
	var m tea.Model = NewReportModel(checkRecord(), NewTheme(ModeColor), 80, 12, ReportActions{})
	rm := m.(ReportModel)
	rm.activeTab = tabChanges
	before := ansi.Strip(rm.View())
	after := ansi.Strip(press(t, rm, "down", "down", "down").View())
	if before == after {
		t.Fatalf("down does not move the list:\n%s", after)
	}
	end := ansi.Strip(press(t, rm, "G").View())
	if !strings.Contains(end, "Next:") {
		t.Fatalf("the end of the list is unreachable:\n%s", end)
	}
}
