package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestDoctorReportsAnAgentThatCannotDoItsWork(t *testing.T) {
	for name, tc := range map[string]struct {
		info   automate.AgentInfo
		status state.Status
		want   string
	}{
		"not installed": {automate.AgentInfo{Mode: "prefetch"}, state.StatusOK, "Off"},
		"not loaded":    {automate.AgentInfo{Installed: true, Mode: "prefetch"}, state.StatusWarn, "not loaded"},
		"missing binary": {automate.AgentInfo{Installed: true, Loaded: true, Mode: "prefetch", BinaryWarning: "Background agent runs /x/macup, binary is missing"},
			state.StatusWarn, "binary is missing"},
		"turned off, paused":   {automate.AgentInfo{Installed: true, Paused: true, Mode: "off"}, state.StatusOK, "Off"},
		"turned off, unloaded": {automate.AgentInfo{Installed: true, Mode: "off", BinaryWarning: "stale"}, state.StatusOK, "Off"},
		"paused":               {automate.AgentInfo{Installed: true, Paused: true, Mode: "prefetch"}, state.StatusWarn, "Paused"},
		"active":               {automate.AgentInfo{Installed: true, Loaded: true, Mode: "prefetch", Schedule: "every 6h"}, state.StatusOK, "Active"},
	} {
		got := agentDoctorCheck(tc.info)
		if got.Status != tc.status || !strings.Contains(got.Detail, tc.want) {
			t.Errorf("%s: %s %q, want %s containing %q", name, got.Status, got.Detail, tc.status, tc.want)
		}
	}
}

func TestStatusWarnsAboutAMissingAgentBinary(t *testing.T) {
	dir := isolatedCLIHome(t)
	store := state.NewStore(dir, dir, 5, 5)
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = dir, dir
	writeAgentPlist(t, filepath.Join(dir, "gone", "macup"))
	if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now(), Mode: "prefetch"}); err != nil {
		t.Fatal(err)
	}

	for label, fl := range map[string]cliFlags{
		"card": {plain: true}, "markdown": {md: true}, "json": {jsonOut: true},
	} {
		_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, fl) })
		if !strings.Contains(out, "binary is missing") {
			t.Errorf("status %s does not mention the missing agent binary:\n%s", label, out)
		}
	}
	// The prompt badge stays a badge.
	_, out := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{prompt: true}) })
	if strings.Contains(out, "missing") {
		t.Errorf("status --prompt = %q", out)
	}

	cfg.Schedule.Mode = "off"
	_, out = captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{plain: true}) })
	if strings.Contains(out, "missing") {
		t.Errorf("an agent that is off needs no warning:\n%s", out)
	}
}

func writeAgentPlist(t *testing.T, bin string) {
	t.Helper()
	plist := automate.BuildLaunchdPlist(bin, filepath.Dir(bin), nil)
	if err := state.WriteAtomic(automate.PlistPath(), []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
}
