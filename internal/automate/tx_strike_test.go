package automate

import (
	"context"
	"path/filepath"
	"testing"
)

// Failures where Homebrew never reached the package must not count against its version.
func TestUpgradeRefusalsAreNotStrikes(t *testing.T) {
	for name, output := range map[string]string{
		"lock":          "Error: A `brew upgrade app` process has already locked /opt/homebrew/Cellar/app.\nPlease wait for it to finish or terminate it to continue.",
		"sudo terminal": "==> Running installer for demo with `sudo`\nsudo: a terminal is required to read the password; either use the -S option",
		"sudo askpass":  "sudo: no password was provided\nsudo: a password is required",
		"sudo attempts": "sudo: 1 incorrect password attempt",
		"no tty":        "Error: Failure while executing; `/usr/bin/sudo` exited with 1.\nsudo: no tty present and no askpass program specified",
	} {
		t.Run(name, func(t *testing.T) {
			tx := newFormulaTx(t, "app")
			fail := func(context.Context, []string, []string) (string, int, bool) { return output, 1, false }
			tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
				Targets: []FormulaTarget{{Name: "app", OldVer: "1.0", NewVer: "2.0"}}, BrewExec: fail,
			})
			if len(tx.DaemonState.Quarantine) != 0 {
				t.Fatalf("formula strikes = %+v", tx.DaemonState.Quarantine)
			}

			cask, app := newFaultCaskTx(t)
			cask.BrewExec = fail
			cask.UpgradeCask(t.Context(), CaskUpgradeReq{
				Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
			})
			if len(cask.DaemonState.Quarantine) != 0 {
				t.Fatalf("cask strikes = %+v", cask.DaemonState.Quarantine)
			}
		})
	}
}
