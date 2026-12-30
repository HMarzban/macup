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
