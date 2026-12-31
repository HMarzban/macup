package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// A check that is on but did not finish is not the same as a check turned off.
func TestFleetAndMenuBarSeparateEnabledFromLastResult(t *testing.T) {
	for name, src := range map[string]state.SourceStatus{
		"failed":      {State: state.SourceFailed, Reason: "brew vulns did not finish"},
		"unconfirmed": {State: state.SourceFailed, Reason: "fix not confirmed for yq", Unconfirmed: []string{"yq"}},
		"complete":    {State: state.SourceOK, CheckedAt: time.Now()},
	} {
		t.Run(name, func(t *testing.T) {
			isolatedCLIHome(t)
			cfg := config.Default()
			store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
			if err := store.SavePending(&state.PendingStatus{
				CheckedAt: time.Now().Add(-time.Minute), SecurityChecksEnabled: true,
				Sources: map[string]state.SourceStatus{state.SourceHomebrewSecurity: src},
			}); err != nil {
				t.Fatal(err)
			}
			incomplete := src.State == state.SourceFailed

			view, err := menuStatus(cfg, store, time.Now())
			if err != nil || !view.ChecksEnabled || view.CheckIncomplete != incomplete {
				t.Fatalf("menubar = %+v, %v", view, err)
			}
			_, plain := captureStdout(t, func() int { return cmdMenuBar(cfg, store, cliFlags{plain: true}) })
			if strings.Contains(plain, "(checks unconfirmed)") != incomplete {
				t.Errorf("menubar --plain = %q", plain)
			}

			flags := cliFlags{subArgs: []string{"report", "lab"}, jsonOut: true, exitCode: true}
			code, out := captureStdout(t, func() int { return cmdFleet(cfg, store, flags, nil) })
			reports, err := readFleetReports(strings.NewReader(out))
			if err != nil || !reports[0].ChecksEnabled || reports[0].CheckIncomplete != incomplete || (code == 10) != incomplete {
				t.Fatalf("code %d, %q, %v", code, out, err)
			}
			// A healthy report keeps the fields an older collector accepts.
			if strings.Contains(out, "security_check_incomplete") != incomplete {
				t.Errorf("report = %s", out)
			}
			if incomplete {
				review := strings.Join(reports[0].Review, ",")
				if !strings.Contains(review, "security check did not complete") || strings.Contains(review, "disabled") {
					t.Errorf("review = %q", review)
				}
			}
		})
	}
}

func TestFleetSummaryRejectsRepeatedOrNullCheckState(t *testing.T) {
	good := fleetReport{Schema: 1, Device: "alpha", CheckedAt: time.Now().UTC(), Mode: "off", ChecksEnabled: true, Review: []string{}}
	raw, err := json.Marshal(good)
	if err != nil {
		t.Fatal(err)
	}
	for _, extra := range []string{
		`"security_check_incomplete":true,"security_check_incomplete":false,`,
		`"security_check_incomplete":null,`,
	} {
		if _, err := readFleetReports(strings.NewReader("{" + extra + string(raw[1:]))); err == nil {
			t.Errorf("accepted %s", extra)
		}
	}
}
