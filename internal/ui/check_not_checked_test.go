package ui

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

var uncheckedNames = []string{"gcloud", "agy", "shell plugins", "bun", "uv python", "go tools", "uv tools", "pipx", "editor extensions"}

func uncheckedRecord() *state.RunRecord {
	rec := &state.RunRecord{Version: "6.5.0", DryRun: true, Result: "ok", SecurityChecksEnabled: true}
	add := func(id, name string, st state.Status, summary string) *state.StepRecord {
		rec.Steps = append(rec.Steps, state.StepRecord{Index: len(rec.Steps) + 1, ID: id, ShortName: name, Status: st, Summary: summary})
		return &rec.Steps[len(rec.Steps)-1]
	}
	add("docker", "OrbStack", state.StatusOK, "engine up")
	add("containers", "Containers", state.StatusOK, "3/3 running")
	add("raycast", "Raycast", state.StatusOK, "running")
	add("custom", "Cleanup only", state.StatusOK, "nothing installed")
	for _, name := range uncheckedNames {
		add(strings.ReplaceAll(name, " ", "-"), name, state.StatusSkip, "not checked").NotChecked = true
	}
	rec.SelectedSteps, rec.TotalSteps = len(rec.Steps), len(rec.Steps)
	return rec
}

// listedAfter returns the names of one "label a, b, c" list, which may wrap.
func listedAfter(out, label string) []string {
	var names []string
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		_, rest, ok := strings.Cut(l, label)
		if !ok {
			continue
		}
		for {
			rest = strings.TrimSpace(strings.Trim(rest, "│| "))
			for _, n := range strings.Split(rest, ",") {
				if n = strings.TrimSpace(n); n != "" {
					names = append(names, n)
				}
			}
			i++
			if !strings.HasSuffix(rest, ",") || i >= len(lines) {
				return names
			}
			rest = lines[i]
		}
	}
	return names
}

func TestNotCheckedListMatchesTheHeaderCount(t *testing.T) {
	rec := uncheckedRecord()
	tui := NewReportModel(rec, NewThemeWithIcons(ModeColor, IconUnicode), 100, 40, ReportActions{})
	tui.activeTab = tabChanges
	for name, out := range map[string]string{
		"plain": RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Icons: IconASCII}),
		"md":    RenderReport(rec, ReportOptions{Width: 100, Mode: ModeMD, Icons: IconASCII}),
		"tui":   ansi.Strip(tui.renderChangesTab(98, 36)),
	} {
		if got := listedAfter(out, "Not checked:"); !slices.Equal(got, uncheckedNames) {
			t.Errorf("%s list = %q\n%s", name, got, out)
		}
		if strings.Contains(out, "Could not check:") {
			t.Errorf("%s: nothing failed:\n%s", name, out)
		}
	}
	if got := DigestRun(rec).NotCheckedCount; got != len(uncheckedNames) {
		t.Errorf("header counts %d, list has %d", got, len(uncheckedNames))
	}
}

func TestFailedChecksAreListedApartFromNotChecked(t *testing.T) {
	rec := uncheckedRecord()
	step := func(id, name string, st state.Status, summary string) state.StepRecord {
		return state.StepRecord{ID: id, ShortName: name, Status: st, Summary: summary}
	}
	// The listing worked; only its CVE lookup failed.
	brew := step("brew-upgrade", "Homebrew upgrade", state.StatusWarn, "nothing outdated")
	brew.Incomplete, brew.Scan = true, &state.SourceStatus{State: state.SourceOK}
	brew.Advisory = &state.SourceStatus{State: state.SourceFailed, Reason: "brew vulns did not finish"}
	// The listing worked and found outdated apps.
	apps := step("apps-audit", "Apps", state.StatusWarn, "3 apps outside Brew/MAS have updates available")
	// A health problem is not a failed update check.
	raycast := step("raycast", "Raycast", state.StatusWarn, "not running")
	mise := step("mise", "mise", state.StatusWarn, "check failed (dry-run)")
	gems := step("ruby-gems", "RubyGems", state.StatusSkip, "cancelled")
	feeds := step("apps-audit", "Apps", state.StatusOK, "up to date")
	feeds.Scan = &state.SourceStatus{State: state.SourceFailed, Reason: "offline: app update feeds were not checked"}

	rec.Steps = append(rec.Steps, brew, apps, raycast, mise, gems)
	out := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Icons: IconASCII})
	if got := listedAfter(out, "Could not check:"); !slices.Equal(got, []string{"mise", "RubyGems"}) {
		t.Errorf("could-not-check = %q\n%s", got, out)
	}
	if !strings.Contains(out, "Homebrew CVE check failed") {
		t.Errorf("the failed CVE lookup is not explained:\n%s", out)
	}
	rec.Steps = []state.StepRecord{feeds}
	out = RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Icons: IconASCII})
	if got := listedAfter(out, "Could not check:"); !slices.Equal(got, []string{"apps outside Homebrew"}) {
		t.Errorf("offline feeds: %q\n%s", got, out)
	}
}
