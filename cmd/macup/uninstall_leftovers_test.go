package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The pin a formula rollback sets stays in Homebrew after macup is gone.
func TestScheduleUninstallNamesThePinsThatStay(t *testing.T) {
	cfg, store := scheduleFixture(t)
	prefix := t.TempDir()
	cfg.BrewBin = filepath.Join(prefix, "bin", "brew")
	writeFiles(t, map[string]string{
		cfg.BrewBin: "#!/bin/sh\nexit 0\n",
		filepath.Join(prefix, "var", "homebrew", "pinned", "openssl@3"): "",
		filepath.Join(prefix, "var", "homebrew", "pinned", "gh"):        "",
	})
	if err := os.Chmod(cfg.BrewBin, 0o755); err != nil {
		t.Fatal(err)
	}

	code, out := captureStdout(t, func() int {
		return cmdSchedule(context.Background(), cfg, store, &launchctlFake{}, cliFlags{subcmd: "schedule", subArgs: []string{"uninstall"}, plain: true})
	})

	if code != 0 || !strings.Contains(out, "brew unpin gh openssl@3") {
		t.Fatalf("code=%d output:\n%s", code, out)
	}
}
