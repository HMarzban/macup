package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestStatusAndPlanShowAdvisoriesWithNoVerifiedFix(t *testing.T) {
	_, cfg, store := rollbackFixture(t)
	if err := store.SavePending(&state.PendingStatus{
		Mode: "check", CheckedAt: time.Now(), SecurityChecksEnabled: true,
		Security: &state.PendingSecurity{UnverifiedFormulae: []string{"openssl@3"}},
	}); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() int{
		"status card": func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", plain: true}) },
		"status md":   func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", md: true}) },
		"status json": func() int { return cmdStatus(cfg, store, cliFlags{subcmd: "status", jsonOut: true}) },
		"plan":        func() int { return cmdPlan(cfg, store, cliFlags{subcmd: "plan"}) },
		"plan json":   func() int { return cmdPlan(cfg, store, cliFlags{subcmd: "plan", jsonOut: true}) },
	} {
		code, out := captureStdout(t, run)
		if code != 0 || !strings.Contains(out, "openssl@3") || !strings.Contains(strings.ToLower(out), "unverified") {
			t.Errorf("%s: code %d\n%s", name, code, out)
		}
	}
}
