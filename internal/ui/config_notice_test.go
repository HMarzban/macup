package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/state"
)

func TestReportOpensWithTheConfigNotice(t *testing.T) {
	notice := "config.toml: 1 setting has no effect. Press D for details."
	m := NewReportModel(&state.RunRecord{}, NewTheme(ModeASCII), 100, 30, ReportActions{ConfigNotice: notice})
	if !strings.Contains(ansi.Strip(m.View()), notice) {
		t.Fatalf("notice not shown:\n%s", ansi.Strip(m.View()))
	}
	if m.Init() == nil {
		t.Fatal("notice is never cleared")
	}
	next, _ := m.Update(toastClearMsg{seq: m.toastSeq})
	if strings.Contains(ansi.Strip(next.View()), notice) {
		t.Fatal("notice did not clear")
	}
}
