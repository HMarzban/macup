package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// The pin a formula rollback sets stays in Homebrew after macup is gone. A pin
// no rollback record explains may be the user's, so no command releases it.
func TestScheduleUninstallNamesThePinsThatStay(t *testing.T) {
	cfg, store := scheduleFixture(t)
	prefix := t.TempDir()
	cfg.BrewBin = filepath.Join(prefix, "bin", "brew")
	writeFiles(t, map[string]string{
		cfg.BrewBin: "#!/bin/sh\nexit 0\n",
		filepath.Join(prefix, "var", "homebrew", "pinned", "gh"): "",
	})
	if err := os.Chmod(cfg.BrewBin, 0o755); err != nil {
		t.Fatal(err)
	}
	pin := filepath.Join(prefix, "var", "homebrew", "pinned", "openssl@3")
	if err := os.Symlink("../../../Cellar/openssl@3/3.0", pin); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRollback(&state.RollbackRecord{ID: "one", Kind: "formula", Name: "openssl@3", OldVer: "3.0", NewVer: "3.1", Status: "rolled_back"}); err != nil {
		t.Fatal(err)
	}

	code, out := captureStdout(t, func() int {
		return cmdSchedule(context.Background(), cfg, store, &launchctlFake{}, cliFlags{subcmd: "schedule", subArgs: []string{"uninstall"}, plain: true})
	})

	if code != 0 || !strings.Contains(out, "brew unpin openssl@3\n") || !strings.Contains(out, "possibly by you: gh ") {
		t.Fatalf("code=%d output:\n%s", code, out)
	}
}
