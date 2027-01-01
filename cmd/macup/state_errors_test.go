package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
)

func TestUnreadableStateFileIsNamedByPlanAndDoctor(t *testing.T) {
	tmp := evalTempDir(t)
	t.Setenv("HOME", tmp)
	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.RulesPath(), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, errOut := captureStderr(t, func() int { return cmdPlan(cfg, store, cliFlags{subcmd: "plan", plain: true}) })
	if code != 1 {
		t.Fatalf("plan exit %d", code)
	}
	wantAll(t, "plan", errOut, "rules.json", "invalid character")

	rep := runDoctorReport(context.Background(), cfg, store, &fakeScriptRunner{}, &providers.BrewEnv{Prefix: filepath.Join(tmp, "brew")})
	for _, check := range rep.Checks {
		if check.Name == "State & snapshot" {
			if check.Status != state.StatusFail {
				t.Fatalf("doctor state check = %v %q", check.Status, check.Detail)
			}
			wantAll(t, "doctor", check.Detail, "rules.json", "invalid character")
			return
		}
	}
	t.Fatal("no state check in the doctor report")
}
