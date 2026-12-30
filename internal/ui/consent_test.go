package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func press(t *testing.T, m tea.Model, keys ...string) tea.Model {
	t.Helper()
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "space":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		}
		m, _ = m.Update(msg)
	}
	return m
}

func doneHandle() *TaskHandle {
	done := make(chan struct{})
	close(done)
	return &TaskHandle{Events: make(chan TaskEvent, 1), Done: done, Cancel: func() {}}
}

func targetNames(ts []CachedUpgradeTarget) string {
	var n []string
	for _, x := range ts {
		n = append(n, x.Name)
	}
	return strings.Join(n, ",")
}

// slack is running, docker needs a password, node is major and manual-only,
// wget is snoozed.
func reviewRecord() (*state.RunRecord, *state.RuleSet) {
	rec := &state.RunRecord{
		Version: "6.5.0", Result: "ok", TotalSteps: 1, SelectedSteps: 1,
		Steps: []state.StepRecord{{
			Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Status: state.StatusOK,
			DeferredCasks: []state.DeferredCask{
				{Cask: "node", Kind: "formula", Old: "22.11.0", New: "24.1.0", Cached: true, DependentsCount: 7, Reason: "deferred"},
				{Cask: "slack", Kind: "cask", AppName: "Slack", Old: "4.41.97", New: "4.41.105", Cached: true, Reason: "Slack is running", RiskTags: []state.RiskTag{state.TagRunningApp}},
				{Cask: "docker", Kind: "cask", AppName: "Docker", Old: "4.36.0", New: "4.37.1", Cached: true, NeedsSudo: true, Reason: "deferred"},
				{Cask: "wget", Kind: "formula", Old: "1.0", New: "1.1", Cached: true, Reason: "deferred"},
			},
		}},
	}
	rules := state.NewRuleSet()
	rules.Policies[state.RuleKey("formula", "node")] = state.PolicyManualOnly
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "wget"), Until: time.Now().Add(48 * time.Hour)})
	return rec, rules
}

func reviewModel(t *testing.T, started *[]TaskRequest) ReportModel {
	t.Helper()
	rec, rules := reviewRecord()
	return NewReportModel(rec, NewThemeWithIcons(ModeColor, IconUnicode), 80, 24, ReportActions{
		LoadRules: func() *state.RuleSet { return rules },
		StartTask: func(_ context.Context, req TaskRequest) (*TaskHandle, error) {
			*started = append(*started, req)
			return doneHandle(), nil
		},
	})
}

func TestReviewTargetsApplyTheUsersRules(t *testing.T) {
	rules := state.NewRuleSet()
	rules.Policies[state.RuleKey("formula", "node")] = state.PolicyManualOnly
	rules.SetSnooze(state.SnoozeRule{Key: state.RuleKey("cask", "zoom"), Until: time.Now().Add(time.Hour)})
	got := ReviewTargets([]CachedUpgradeTarget{
		{Kind: "formula", Name: "node", OldVer: "22.1", NewVer: "22.2"},
		{Kind: "cask", Name: "firefox", OldVer: "133.0", NewVer: "134.0"},
		{Kind: "cask", Name: "zoom", OldVer: "6.1", NewVer: "6.2"},
		{Kind: "formula", Name: "jq", OldVer: "1.7", NewVer: "1.8"},
	}, rules, time.Now())
	if names := targetNames(got); names != "jq,node,firefox" {
		t.Fatalf("order/filter = %q", names)
	}
	if got[0].LeftOut || !got[1].LeftOut || !got[1].Manual || !got[2].LeftOut || !got[2].Major {
		t.Fatalf("flags = %+v", got)
	}
}

func TestBatchDialogStatesWhatWillHappen(t *testing.T) {
	var started []TaskRequest
	m := press(t, reviewModel(t, &started), "U").(ReportModel)
	if m.confirm.kind != confirmBatchCached {
		t.Fatalf("no batch dialog: %v", m.confirm.kind)
	}
	box, _ := RenderPromptModal(m.confirm, m.theme, 80)
	out := ansi.Strip(box)
	if !strings.Contains(out, "Apply 2 downloaded updates") {
		t.Errorf("title:\n%s", out)
	}
	lower := strings.ToLower(out)
	for name, want := range map[string][]string{
		"slack":  {"[x]", "4.41.97", "4.41.105", "will quit and reopen"},
		"docker": {"[x]", "4.36.0", "4.37.1", "quits if running", "needs password"},
		"node":   {"[ ]", "22.11.0", "24.1.0", "MAJOR", "manual-only", "7 dependents"},
	} {
		at := strings.Index(lower, " "+name+" ")
		if at < 0 {
			t.Errorf("no row for %s:\n%s", name, out)
			continue
		}
		// A row runs from its checkbox to the next one; notes may wrap.
		row := lower[strings.LastIndex(lower[:at], "["):]
		if next := strings.Index(row[1:], "["); next >= 0 {
			row = row[:next+1]
		}
		for _, w := range want {
			if !strings.Contains(row, strings.ToLower(w)) {
				t.Errorf("%s row lacks %q: %q\n%s", name, w, row, out)
			}
		}
	}
	if strings.Contains(out, "wget") {
		t.Errorf("a snoozed formula must never be offered:\n%s", out)
	}
	if !strings.Contains(out, "Left out") || strings.Contains(out, "Enter") {
		t.Errorf("left-out group missing or Enter offered:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if lipgloss.Width(line) > 80 {
			t.Errorf("overflow: %q", line)
		}
	}
	ascii, _ := RenderPromptModal(m.confirm, NewThemeWithIcons(ModeASCII, IconASCII), 80)
	assertPure7BitASCII(t, "batch dialog", ascii)
}

func TestBatchDialogNeedsYAndHonoursTheSelection(t *testing.T) {
	var started []TaskRequest
	m := press(t, reviewModel(t, &started), "U", "enter").(ReportModel)
	if len(started) != 0 || m.confirm.kind != confirmBatchCached {
		t.Fatalf("Enter must not apply a batch (started=%d)", len(started))
	}
	// Leave slack out, then apply.
	first := m.confirm.cachedTargets[0].Name
	press(t, m, "space", "y")
	if len(started) != 1 {
		t.Fatalf("y did not apply: %d", len(started))
	}
	names := targetNames(started[0].CachedTargets)
	if strings.Contains(names, first) || strings.Contains(names, "node") || strings.Contains(names, "wget") || names == "" {
		t.Fatalf("applied %q after leaving out %q", names, first)
	}
}

func TestMajorMigrateRollbackAndBatchAdoptNeedY(t *testing.T) {
	for name, cs := range map[string]confirmState{
		"major upgrade": {kind: confirmDeferredUpgrade, cask: "firefox", pkgKind: "cask", cachedTargets: []CachedUpgradeTarget{{Kind: "cask", Name: "firefox", OldVer: "133.0", NewVer: "134.0", Major: true}}},
		"migrate":       {kind: confirmMigrate, migrateOld: "old", migrateNew: "new", pkgKind: "formula"},
		"rollback":      {kind: confirmRollback, rollbackRec: &state.RollbackRecord{ID: "r1", Name: "jq"}},
		"batch adopt":   {kind: confirmBatchAdopt, targets: []AdoptTarget{{AppName: "A", Cask: "a"}}},
	} {
		var started []TaskRequest
		m := reviewModel(t, &started)
		m.confirm = cs
		box, _ := RenderPromptModal(cs, m.theme, 80)
		if strings.Contains(ansi.Strip(box), "Enter") {
			t.Errorf("%s still offers Enter:\n%s", name, ansi.Strip(box))
		}
		after := press(t, m, "enter").(ReportModel)
		if len(started) != 0 || after.confirm.kind != cs.kind {
			t.Errorf("%s: Enter must not confirm", name)
		}
		press(t, after, "y")
		if len(started) != 1 {
			t.Errorf("%s: y must confirm (started %d)", name, len(started))
		}
	}
}

func TestSingleUpgradeDialogShowsVersions(t *testing.T) {
	var started []TaskRequest
	m := press(t, reviewModel(t, &started), "3").(ReportModel)
	for i, it := range m.visibleAttentionItems() {
		if it.PackageName == "slack" {
			m.attnCursor = i
		}
	}
	m = press(t, m, "u").(ReportModel)
	box, _ := RenderPromptModal(m.confirm, m.theme, 80)
	out := ansi.Strip(box)
	for _, w := range []string{"4.41.97", "4.41.105", "will quit and reopen"} {
		if !strings.Contains(out, w) {
			t.Errorf("single upgrade dialog lacks %q:\n%s", w, out)
		}
	}
}

func TestStandaloneAutopilotUsesTheSameDialog(t *testing.T) {
	var applied [][]CachedUpgradeTarget
	cands := []CachedUpgradeTarget{
		{Kind: "cask", Name: "slack", AppName: "Slack", OldVer: "4.41.97", NewVer: "4.41.105"},
		{Kind: "cask", Name: "firefox", AppName: "Firefox", OldVer: "133.0", NewVer: "134.0", Major: true, LeftOut: true},
	}
	a := NewAutopilotModel(AutopilotSnapshot{Mode: "smart-apply", Installed: true}, NewThemeWithIcons(ModeColor, IconUnicode), true, AutopilotActions{
		FlushCandidates: func() []CachedUpgradeTarget { return cands },
		StartFlushTask: func(_ context.Context, ts []CachedUpgradeTarget) (*TaskHandle, error) {
			applied = append(applied, ts)
			return doneHandle(), nil
		},
	})
	a.width, a.height = 80, 24
	a = press(t, a, "U").(AutopilotModel)
	if len(applied) != 0 {
		t.Fatal("U started an upgrade without asking")
	}
	out := ansi.Strip(a.View())
	for _, w := range []string{"Apply 1 downloaded update", "4.41.97", "4.41.105", "[ ] Firefox"} {
		if !strings.Contains(out, w) {
			t.Errorf("dialog lacks %q:\n%s", w, out)
		}
	}
	a = press(t, a, "enter").(AutopilotModel)
	if len(applied) != 0 {
		t.Fatal("Enter applied the batch")
	}
	press(t, a, "y")
	if len(applied) != 1 || targetNames(applied[0]) != "slack" {
		t.Fatalf("applied %v", applied)
	}
}

func TestOverviewUpgradeHintNamesItsTarget(t *testing.T) {
	var started []TaskRequest
	m := reviewModel(t, &started)
	m.width, m.height = 120, 40
	first := ""
	for _, it := range m.visibleAttentionItems() {
		if it.canDirectUpgrade() && !it.Snoozed {
			first = fallbackStr(it.AppName, it.PackageName)
			break
		}
	}
	foot := ansi.Strip(m.renderBaseBottomBar(ShellWidth(m.width)))
	if first == "" || !strings.Contains(foot, "upgrade "+first) {
		t.Fatalf("footer does not name %q: %q", first, foot)
	}
}

func TestStandaloneAutopilotAdvertisesApplyForDownloadedFormulae(t *testing.T) {
	a := NewAutopilotModel(AutopilotSnapshot{Mode: "prefetch", Installed: true}, NewThemeWithIcons(ModeColor, IconUnicode), true, AutopilotActions{
		FlushCandidates: func() []CachedUpgradeTarget { return []CachedUpgradeTarget{{Kind: "formula", Name: "jq"}} },
		StartFlushTask: func(context.Context, []CachedUpgradeTarget) (*TaskHandle, error) {
			return doneHandle(), nil
		},
	})
	a.width, a.height = 80, 24
	if out := ansi.Strip(a.View()); !strings.Contains(out, "U  apply") {
		t.Fatalf("no apply hint with a downloaded formula and nothing staged:\n%s", out)
	}
}

func modeModel(mode string, installed bool, set *[]string) AutopilotModel {
	snap := AutopilotSnapshot{Mode: mode, Installed: installed, GuardsClear: true}
	a := NewAutopilotModel(snap, NewThemeWithIcons(ModeColor, IconUnicode), true, AutopilotActions{
		SetMode: func(m string) (string, error) { *set = append(*set, m); return "", nil },
	})
	a.width, a.height = 80, 24
	return a
}

func TestAutopilotArrowsOnlyHighlightAMode(t *testing.T) {
	for _, key := range []string{"m", "l", "h", "1", "3"} {
		var set []string
		press(t, modeModel("prefetch", true, &set), key)
		if len(set) != 0 {
			t.Errorf("%q changed the mode to %v", key, set)
		}
	}
	var set []string
	a := press(t, modeModel("prefetch", true, &set), "1").(AutopilotModel)
	if out := ansi.Strip(a.View()); !strings.Contains(out, "Enter") {
		t.Errorf("a highlighted mode must say how to apply it:\n%s", out)
	}
	press(t, a, "enter")
	if strings.Join(set, ",") != "off" {
		t.Errorf("Enter applied %v, want off", set)
	}
}

func TestAutopilotConfirmsUnattendedUpgradesAndAgentInstall(t *testing.T) {
	for name, tc := range map[string]struct {
		mode      string
		installed bool
		keys      []string
		want      string
		says      string
	}{
		"smart-apply":   {"prefetch", true, []string{"3", "enter"}, "smart-apply", "unattended"},
		"agent install": {"off", false, []string{"2", "enter"}, "prefetch", "background agent"},
	} {
		var set []string
		a := press(t, modeModel(tc.mode, tc.installed, &set), tc.keys...).(AutopilotModel)
		if len(set) != 0 {
			t.Fatalf("%s: applied without confirmation: %v", name, set)
		}
		if out := ansi.Strip(a.View()); !strings.Contains(out, tc.says) || !strings.Contains(out, "y ") {
			t.Errorf("%s: confirmation text missing:\n%s", name, out)
		}
		b := press(t, a, "enter").(AutopilotModel)
		if len(set) != 0 {
			t.Fatalf("%s: Enter confirmed", name)
		}
		press(t, press(t, b, "esc"), "y")
		if len(set) != 0 {
			t.Fatalf("%s: applied after Esc: %v", name, set)
		}
		press(t, a, "y")
		if strings.Join(set, ",") != tc.want {
			t.Errorf("%s: y applied %v", name, set)
		}
	}
}

// N-M18: "reset defaults" is about preferences. The autopilot mode decides
// whether a background agent exists, so only picking it may change it.
func TestResetDefaultsKeepsAutopilotMode(t *testing.T) {
	m := NewSettingsModel(AppSettings{ScheduleMode: "off", ScheduleIntervalHours: 12, FetchJobs: 2}, NewTheme(ModeColor), true, nil)
	m.resetDefaults()
	if got := m.Current().ScheduleMode; got != "off" {
		t.Fatalf("reset defaults changed autopilot mode to %q", got)
	}
}
