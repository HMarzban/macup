package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/state"
)

func TestSnapshotDriftNamesWhatItCouldNotCompare(t *testing.T) {
	d := state.SnapshotDiff{OlderAt: time.Now(), NewerAt: time.Now(), Skipped: []string{"Homebrew casks", "npm globals"}}
	out := ansi.Strip(strings.Join(renderSnapshotDiffLines(d, false, true, true, 90, NewTheme(ModeASCII)), "\n"))
	if !strings.Contains(out, "Not compared, one snapshot could not read: Homebrew casks, npm globals") {
		t.Errorf("skipped sections are not named:\n%s", out)
	}
	if strings.Contains(out, "No changes outside macup between") {
		t.Errorf("claims a full comparison:\n%s", out)
	}
}
