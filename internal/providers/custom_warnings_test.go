package providers

import (
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/config"
)

func TestCustomStepWarnings(t *testing.T) {
	cfg := config.Default()
	cfg.CustomSteps = []config.CustomStep{
		{Name: "No ID", UpdateCmd: "true"},
		{ID: "idle"},
		{ID: "dupe", UpdateCmd: "true"},
		{ID: "dupe", UpdateCmd: "true"},
		{ID: "brew-upgrade", UpdateCmd: "true"},
		{ID: "odd", UpdateCmd: "true", Lane: "bogus", Interval: "abc", TimeoutSec: -1},
		{ID: "fine", UpdateCmd: "true", Lane: "WrapUp", Interval: "7d", TimeoutSec: 30},
		{ID: "plain", UpdateCmd: "true", Lane: "toolchains"},
	}
	var got []string
	for _, w := range CustomStepWarnings(cfg) {
		got = append(got, w.String())
	}
	want := []string{
		`[[custom_steps]] number 1: no id, so the step is skipped`,
		`[[custom_steps]] "idle": no update_cmd, so the step is skipped`,
		`[[custom_steps]] "dupe": another step already has this id, so this one is skipped`,
		`[[custom_steps]] "brew-upgrade": another step already has this id, so this one is skipped`,
		`[[custom_steps]] "odd" lane = "bogus": not a lane, using toolchains`,
		`[[custom_steps]] "odd" interval = "abc": not an interval such as 24h or 7d, so it has no effect`,
		`[[custom_steps]] "odd" timeout_sec = -1: out of range, using 180`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("warnings = %q\nwant %q", got, want)
	}
}
