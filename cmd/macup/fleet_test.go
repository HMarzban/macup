package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestFleetSecurityRequiresBothCachedAndCurrentChecks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	for _, tc := range []struct {
		cached, enabled, reportOS bool
		wantCode                  int
	}{{false, true, true, 10}, {true, false, true, 10}, {true, true, false, 10}, {true, true, true, 0}} {
		cfg.ReportMacOS = tc.reportOS
		cfg.CheckSecurityAdvisories = tc.enabled
		p := &state.PendingStatus{CheckedAt: time.Now().Add(-time.Minute), SecurityChecksEnabled: tc.cached}
		if err := store.SavePending(p); err != nil {
			t.Fatal(err)
		}
		flags := cliFlags{subArgs: []string{"report", "lab"}, jsonOut: true, exitCode: true}
		code, out := captureStdout(t, func() int { return cmdFleet(cfg, store, flags, nil) })
		reports, err := readFleetReports(strings.NewReader(out))
		if err != nil || code != tc.wantCode || reports[0].ChecksEnabled != (tc.cached && tc.enabled && tc.reportOS) {
			t.Fatalf("case %+v: code %d, %q, error %v", tc, code, out, err)
		}
		flags.subArgs = []string{"summary"}
		code, summary := captureStdout(t, func() int { return cmdFleet(cfg, nil, flags, strings.NewReader(out)) })
		var result struct {
			ReviewCount int `json:"review_count"`
			Devices     int `json:"devices"`
		}
		if err := json.Unmarshal([]byte(summary), &result); err != nil || result.Devices != 1 || code != tc.wantCode || (result.ReviewCount > 0) != (tc.wantCode != 0) {
			t.Fatalf("case %+v: code %d, %q, error %v", tc, code, summary, err)
		}
	}
}

func TestSecurityChecksDisabledStepsFlagFleetAndMenuBar(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	p := &state.PendingStatus{CheckedAt: time.Now().Add(-time.Minute), SecurityChecksEnabled: true}
	if err := store.SavePending(p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		disableSteps []string
		wantCode     int
		wantEnabled  bool
	}{
		{[]string{"macos-updates"}, 10, false},
		{[]string{"brew-upgrade"}, 10, false},
		{[]string{"housekeeping"}, 0, true},
	} {
		cfg.DisableSteps = tc.disableSteps
		flags := cliFlags{subArgs: []string{"report", "lab"}, jsonOut: true, exitCode: true}
		code, out := captureStdout(t, func() int { return cmdFleet(cfg, store, flags, nil) })
		reports, err := readFleetReports(strings.NewReader(out))
		if err != nil || code != tc.wantCode || reports[0].ChecksEnabled != tc.wantEnabled {
			t.Fatalf("disable_steps=%v: code=%d want=%d checks=%v out=%q err=%v", tc.disableSteps, code, tc.wantCode, reports[0].ChecksEnabled, out, err)
		}
		if !tc.wantEnabled && !strings.Contains(strings.Join(reports[0].Review, ","), "unconfirmed") {
			t.Fatalf("disable_steps=%v: expected unconfirmed review reason, got %v", tc.disableSteps, reports[0].Review)
		}
		mCode, mOut := captureStdout(t, func() int { return cmdMenuBar(cfg, store, cliFlags{plain: true}) })
		if mCode != 0 {
			t.Fatalf("menubar --plain returned %d: %q", mCode, mOut)
		}
		assertPure7BitASCII(t, "menubar --plain", mOut)
		if strings.Contains(mOut, "(checks unconfirmed)") != !tc.wantEnabled {
			t.Fatalf("disable_steps=%v: menubar --plain unconfirmed mismatch: %q", tc.disableSteps, mOut)
		}
	}
}

func TestFleetCollectorExactThresholds(t *testing.T) {
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	policy := config.TeamPolicy{MaxCheckAgeHours: 4, MaxSecurityFindings: 2}
	r := fleetReport{CheckedAt: now.Add(-4 * time.Hour), Mode: "off", ChecksEnabled: true, SecurityFindings: 2}
	r.evaluate(policy, now)
	if len(r.Review) != 0 {
		t.Fatalf("exact limits should pass: %v", r.Review)
	}
	r.SecurityFindings++
	r.evaluate(policy, now.Add(time.Nanosecond))
	if len(r.Review) != 2 || r.Review[0] != "stale check" || r.Review[1] != "security threshold exceeded" {
		t.Fatalf("exceeded limits: %v", r.Review)
	}
}

func TestFleetCollectorNeverPassesAnInvalidBatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	r := fleetReport{Schema: 1, Device: "lab", Mode: "off", Review: []string{}}
	valid, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*fleetReport){
		func(r *fleetReport) { r.Device = "LAB" },
		func(r *fleetReport) { r.Schema++ },
		func(r *fleetReport) { r.Mode = "unknown" },
		func(r *fleetReport) { r.SecurityFindings = -1 },
		func(r *fleetReport) { r.Snoozed = 1000001 },
		func(r *fleetReport) { r.Review = []string{strings.Repeat("x", 4096)} },
	} {
		bad := r
		bad.Device = "second"
		change(&bad)
		data, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		code, out := captureStdout(t, func() int {
			return cmdFleet(cfg, nil, cliFlags{subArgs: []string{"summary"}}, strings.NewReader(string(valid)+string(data)))
		})
		// The valid rows are shown, but the batch still fails and says what it dropped.
		if code != 1 || !strings.Contains(out, "lab | off") || !strings.Contains(out, "Devices: 1") || !strings.Contains(out, "Rejected: 1") {
			t.Fatalf("partial batch: %d %q", code, out)
		}
	}
}

func TestTeamPolicyRejectsUnsafeDaemonRequests(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Team.PrefetchOnly = true
	cfg.Schedule.Mode = "off"
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	for _, args := range [][]string{
		{"--force", "--mode=safe-apply"}, {"--mode", "SMART-APPLY"},
		{"--mode"}, {"--mode=typo"}, {"--explan"}, {"--dry-run"},
	} {
		flags, err := parseFlags(append([]string{"daemon"}, args...))
		if err != nil {
			continue // a mistyped flag is refused before the daemon runs; main exits 2
		}
		if code := cmdDaemon(context.Background(), cfg, store, nil, nil, flags); code != 2 {
			t.Fatalf("daemon %v: exit %d", args, code)
		}
	}
	if _, err := os.Stat(cfg.StateDir); !os.IsNotExist(err) {
		t.Fatal("invalid arguments caused daemon state writes")
	}
}
