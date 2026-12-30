package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
)

func TestFleetSummaryKeepsValidReportsAndNamesTheBadOnes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	good := fleetReport{Schema: 1, Device: "alpha", CheckedAt: time.Now().UTC(), Mode: "prefetch", ChecksEnabled: true, Review: []string{}}
	bad := good
	bad.Device, bad.Pending = "beta", -1
	aa, _ := json.Marshal(good)
	bb, _ := json.Marshal(bad)
	missing := strings.Replace(strings.Replace(string(aa), "alpha", "gamma", 1), "\"snoozed\":0,", "", 1)

	var out string
	code, stderr := captureStderr(t, func() int {
		var code int
		code, out = captureStdout(t, func() int {
			return cmdFleet(cfg, nil, cliFlags{subArgs: []string{"summary"}}, strings.NewReader(string(bb)+string(aa)+missing))
		})
		return code
	})

	if code != 1 || !strings.Contains(out, "alpha | prefetch") || !strings.Contains(out, "Devices: 1") || !strings.Contains(out, "Rejected: 2") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	for _, want := range []string{`report 1 (beta): invalid field "pending"`, `report 3 (gamma): missing field "snoozed"`} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}
