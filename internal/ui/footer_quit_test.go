package ui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

func lastLine(view string) string {
	lines := strings.Split(strings.TrimRight(stripANSI(view), "\n "), "\n")
	return lines[len(lines)-1]
}

func TestReportFooterNeverDropsQuit(t *testing.T) {
	quit := regexp.MustCompile(`q\s+exit`)
	for _, width := range []int{60, 80, 100} {
		rm := NewReportModel(urgentRecord(), NewTheme(ModeColor), width, 30, ReportActions{
			StartTask: noopStartTask, CanRelaunch: true,
		})
		for _, tab := range []reportTab{tabOverview, tabChanges, tabAttention, tabSteps} {
			rm.activeTab = tab
			if line := lastLine(rm.View()); !quit.MatchString(line) {
				t.Errorf("%d columns, tab %d: footer lost quit: %q", width, tab, line)
			}
		}
	}
}

func TestPickerAndRunFootersNeverDropQuit(t *testing.T) {
	theme := NewTheme(ModeColor)
	steps := []*engine.Step{{ID: "brew-update", Name: "Brew update", ShortName: "Brew", Lane: state.LaneBrew}}
	for _, width := range []int{60, 80} {
		picker := NewPickerModel(PickerConfig{Theme: theme, Steps: steps, Width: width, Height: 30})
		// At 80 columns a second row holds every key; at 60 some are still dropped.
		if line := lastLine(picker.View()); !regexp.MustCompile(`q\s+cancel`).MatchString(line) || strings.Contains(line, "…") != (width == 60) {
			t.Errorf("%d columns: picker footer must keep quit and mark what it dropped: %q", width, line)
		}
		events := make(chan engine.Event)
		close(events)
		run := NewTUIModel(TUIConfig{Theme: theme, Steps: steps, Width: width, Height: 30, Events: events, RunStart: time.Now()})
		if line := lastLine(run.View()); !regexp.MustCompile(`q\s+stop`).MatchString(line) {
			t.Errorf("%d columns: run footer lost stop: %q", width, line)
		}
	}
}
