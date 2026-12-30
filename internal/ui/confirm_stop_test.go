package ui

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	tea "github.com/charmbracelet/bubbletea"
)

// Enter is pressed by habit; stopping a run takes y or a second Ctrl+C.
func TestEnterDoesNotStopARun(t *testing.T) {
	events := make(chan engine.Event)
	close(events)
	stopped := false
	m := NewTUIModel(TUIConfig{Theme: NewTheme(ModeASCII), Events: events, RunStart: time.Now(), Cancel: func() { stopped = true }})
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	m = next.(TUIModel)
	if !m.confirmCancel {
		t.Fatal("q did not ask")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m = next.(TUIModel); stopped || m.cancelling {
		t.Fatal("Enter stopped the run")
	}
	if !m.confirmCancel {
		t.Error("Enter closed the question")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if !stopped {
		t.Error("y did not stop the run")
	}
}
