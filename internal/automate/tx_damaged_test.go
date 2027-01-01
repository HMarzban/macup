package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Without a snapshot the least macup owes the user is to say the app is broken.
func TestCaskLeftDamagedWithoutSnapshotSaysHowToRepair(t *testing.T) {
	for _, tc := range []struct {
		name   string
		exit   int
		breaks bool
	}{{"interrupted", 130, true}, {"failed", 1, true}, {"failed but intact", 1, false}} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			tx.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
				if tc.breaks {
					if err := os.RemoveAll(app); err != nil {
						t.Fatal(err)
					}
				}
				return "Error: stopped", tc.exit, false
			}
			res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
				Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
				SkipCoWBackup: true,
			})
			said := strings.Contains(res.RollbackNote, "brew reinstall --cask demo")
			if said != tc.breaks || res.RolledBack {
				t.Fatalf("result = %+v", res)
			}
			if tc.breaks && (res.FixHint != "brew reinstall --cask demo" || !strings.Contains(res.Err.Error(), "reinstall")) {
				t.Fatalf("fix hint missing: %+v", res)
			}
		})
	}
}

// No snapshot is no reason to skip the read-only checks, or to stay quiet.
func TestCaskWithoutSnapshotIsStillVerified(t *testing.T) {
	for _, tc := range []struct {
		name, damage string
	}{{"healthy", ""}, {"app removed", "bundle"}, {"executable removed", "exec"}} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			var warnings []string
			tx.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
				target := map[string]string{"bundle": app, "exec": filepath.Join(app, "Contents", "MacOS")}[tc.damage]
				if target != "" {
					if err := os.RemoveAll(target); err != nil {
						t.Fatal(err)
					}
				}
				return "", 0, false
			}
			res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
				Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
				SkipCoWBackup: true, OnWarning: func(m string) { warnings = append(warnings, m) },
			})
			said := strings.Join(warnings, "\n")
			if !strings.Contains(said, "no rollback snapshot for demo: upgrading it needs administrator access") {
				t.Fatalf("warnings = %q", said)
			}
			// An upgrade that never gets a snapshot is not news on every run.
			if res.NoRecord {
				t.Fatalf("expected no snapshot warning for an administrator upgrade: %+v", res)
			}
			damaged := tc.damage != ""
			if res.Upgraded == damaged || (res.Err != nil) != damaged || res.RolledBack {
				t.Fatalf("result = %+v", res)
			}
			strikes := len(tx.DaemonState.Quarantine)
			if (strikes > 0) != damaged {
				t.Fatalf("strikes = %d", strikes)
			}
			if tc.damage == "bundle" && res.FixHint != "brew reinstall --cask demo" {
				t.Fatalf("fix hint = %q", res.FixHint)
			}
		})
	}
}
