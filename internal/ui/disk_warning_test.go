package ui

import (
	"strings"
	"testing"
	"time"
)

func TestLiveHeaderShowsDiskWarning(t *testing.T) {
	const warn = "LOW DISK: 2.0 GB FREE"
	theme := NewTheme(ModeASCII)
	for _, width := range []int{80, 130} {
		m := NewTUIModel(TUIConfig{Theme: theme, Width: width, RunStart: time.Now(), DiskWarning: warn})
		if view := m.View(); !strings.Contains(view, warn) {
			t.Errorf("width %d: first run hides the warning:\n%s", width, view)
		}
		m.applyLiveSession(&LiveRunSession{Theme: theme})
		if view := m.View(); strings.Contains(view, warn) {
			t.Errorf("width %d: a later session without the warning still shows it", width)
		}
		m.applyLiveSession(&LiveRunSession{Theme: theme, DiskWarning: warn})
		if view := m.View(); !strings.Contains(view, warn) {
			t.Errorf("width %d: relaunched run hides the warning:\n%s", width, view)
		}
	}
}
