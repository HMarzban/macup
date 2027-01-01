package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// A configured mode with no background agent is not running, and has no next run.
func TestNoAgentReadsAsNotSetUp(t *testing.T) {
	theme := NewTheme(ModeASCII)
	snap := AutopilotSnapshot{Mode: "prefetch", NextRun: "15:00", Cadence: "every 6h"}
	screens := map[string]string{
		"pulse":  RenderAutopilotPulseStrip(nil, &snap, 0, 100, theme),
		"narrow": RenderAutopilotPulseStrip(nil, &snap, 0, 70, theme),
		"status": RenderStatusCard(StatusCardInput{
			Pending: &state.PendingStatus{Mode: "prefetch", CheckedAt: time.Now().Add(-time.Hour)},
			Mode:    "prefetch", NextRun: "15:00",
		}, theme, 100),
		"autopilot": RenderAutopilotCard(snap, theme, 100),
	}
	for name, screen := range screens {
		screen = stripANSI(screen)
		if strings.Contains(screen, "15:00") {
			t.Errorf("%s: promises a next run with no agent:\n%s", name, screen)
		}
		if name != "autopilot" && !strings.Contains(screen, "not set up") {
			t.Errorf("%s: does not say the autopilot is not set up:\n%s", name, screen)
		}
	}
}
