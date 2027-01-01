package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// Color alone must not be what tells a failed bar from a good one.
func TestWaterfallBarsDifferWithoutColor(t *testing.T) {
	rec := &state.RunRecord{DurationSec: 30, Steps: []state.StepRecord{
		{ID: "a", Lane: state.LaneBrew, Status: state.StatusOK, DurationSec: 30},
		{ID: "b", Lane: state.LaneToolchains, Status: state.StatusWarn, DurationSec: 30},
		{ID: "c", Lane: state.LaneSystem, Status: state.StatusFail, DurationSec: 30},
	}}
	for _, mode := range []RenderMode{ModeColor, ModeMono, ModeASCII} {
		lines := BuildWaterfallLines(rec, 80, "", NewTheme(mode))
		glyph := map[rune]bool{}
		for _, line := range lines[:3] {
			fields := strings.Fields(stripANSI(line))
			bar := []rune(fields[len(fields)-2])
			glyph[bar[len(bar)/2]] = true
		}
		if len(glyph) != 3 {
			t.Errorf("mode %v: ok, warn and fail share a glyph:\n%s", mode, stripANSI(strings.Join(lines, "\n")))
		}
	}
}
