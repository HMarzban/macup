package ui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var asciiKeyHint = regexp.MustCompile(`\[(\[/\]|[^\]]+)\]`)

var footerKeyMsgs = map[string][]tea.KeyMsg{
	"^/v":    {{Type: tea.KeyDown}, {Type: tea.KeyUp}},
	"[/]":    {runeKey("]"), runeKey("[")},
	"</>":    {runeKey("<"), runeKey(">")},
	"n/N":    {runeKey("n"), runeKey("N")},
	"Enter":  {{Type: tea.KeyEnter}},
	"Esc":    {{Type: tea.KeyEsc}},
	"m/<-->": {runeKey("m"), {Type: tea.KeyRight}},
}

func runeKey(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func footerKeys(view string) (keys []string, line string) {
	lines := strings.Split(strings.TrimRight(ansi.Strip(view), "\n "), "\n")
	line = lines[len(lines)-1]
	for _, m := range asciiKeyHint.FindAllStringSubmatch(line, -1) {
		keys = append(keys, m[1])
	}
	return keys, line
}

// assertFooterKeysAct presses every key in the footer. Each must change the
// screen or start a command.
func assertFooterKeysAct(t *testing.T, name string, m tea.Model) {
	t.Helper()
	view := m.View()
	keys, line := footerKeys(view)
	for _, k := range keys {
		msgs := footerKeyMsgs[k]
		if msgs == nil && len(k) == 1 {
			msgs = []tea.KeyMsg{runeKey(k)}
		}
		if msgs == nil {
			t.Errorf("%s: no key mapping for [%s]", name, k)
			continue
		}
		acted := false
		for _, msg := range msgs {
			next, cmd := m.Update(msg)
			acted = acted || cmd != nil || next.View() != view
		}
		if !acted {
			t.Errorf("%s: [%s] does nothing: %q", name, k, strings.TrimSpace(line))
		}
	}
}

func footerKeyActions(rec *state.RunRecord, runs int) ReportActions {
	return ReportActions{
		StartTask:     noopStartTask,
		CanRelaunch:   true,
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) { return nil, nil },
		LoadHistory: func() []*state.RunRecord {
			out := make([]*state.RunRecord, runs)
			for i := range out {
				out[i] = rec
			}
			return out
		},
		RunDoctor: func() DoctorReport { return DoctorReport{} },
	}
}

func footerKeyReport(rec *state.RunRecord, runs, height int, keys ...string) ReportModel {
	m := NewReportModel(rec, NewThemeWithIcons(ModeASCII, IconASCII), 140, height, footerKeyActions(rec, runs))
	for _, k := range keys {
		next, _ := m.Update(runeKey(k))
		m = next.(ReportModel)
		if k == "7" {
			next, _ = m.Update(historyLoadedMsg{runs: m.actions.LoadHistory()})
			m = next.(ReportModel)
		}
	}
	return m
}

func TestFooterListsOnlyKeysThatAct(t *testing.T) {
	oneStep := &state.RunRecord{Version: "6.5.0", Result: "ok", Steps: []state.StepRecord{{ID: "a", ShortName: "A", Status: state.StatusOK, LogLines: []string{"one line"}}}}
	cases := map[string]ReportModel{
		"changes that fit":         footerKeyReport(checkRecord(), 2, 50, "2"),
		"help that fits":           footerKeyReport(checkRecord(), 2, 60, "?"),
		"doctor that fits":         footerKeyReport(checkRecord(), 2, 50, "D"),
		"logs that fit":            footerKeyReport(oneStep, 2, 50, "5"),
		"one step":                 footerKeyReport(oneStep, 2, 50, "4"),
		"one attention item":       footerKeyReport(sampleRunRecord(), 2, 50, "3"),
		"one saved run":            footerKeyReport(oneStep, 1, 50, "7"),
		"diff of two runs":         footerKeyReport(oneStep, 2, 50, "7", "d"),
		"autopilot asks in report": footerKeyReport(oneStep, 2, 50, "P", "3"),
	}
	next, _ := cases["autopilot asks in report"].Update(tea.KeyMsg{Type: tea.KeyEnter})
	cases["autopilot asks in report"] = next.(ReportModel)
	for name, m := range cases {
		assertFooterKeysAct(t, name, m)
	}

	var ap tea.Model = NewAutopilotModel(AutopilotSnapshot{Mode: "prefetch", Installed: true}, NewThemeWithIcons(ModeASCII, IconASCII), true, AutopilotActions{})
	ap, _ = ap.Update(runeKey("3"))
	ap, _ = ap.Update(tea.KeyMsg{Type: tea.KeyEnter})
	assertFooterKeysAct(t, "autopilot asks", ap)
}

// A dialog or task window takes every key, so the tab keys behind it must go.
func TestFooterIsEmptyBehindADialog(t *testing.T) {
	menu := footerKeyReport(urgentRecord(), 2, 40, "x")
	task := footerKeyReport(urgentRecord(), 2, 40)
	handle, err := noopStartTask(context.Background(), TaskRequest{})
	if err != nil {
		t.Fatal(err)
	}
	task.taskModal = newTaskModalState(1, TaskRequest{Kind: TaskRetry}, handle, func() {})
	for name, m := range map[string]ReportModel{"run menu": menu, "task window": task} {
		footer := ansi.Strip(m.renderBaseBottomBar(ShellWidth(m.width)))
		if keys := asciiKeyHint.FindAllString(footer, -1); len(keys) > 0 {
			t.Errorf("%s: footer still lists %s", name, fmt.Sprint(keys))
		}
	}
}
