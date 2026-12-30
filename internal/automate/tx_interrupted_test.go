package automate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// brew left running after macup was killed leaves <version>.upgrading behind,
// and every later upgrade then refuses the app that is already there.
func TestCaskStuckByInterruptedInstallSuggestsRollbackOnlyWhenItRestores(t *testing.T) {
	const stuck = "Error: demo: It seems there is already an App at '/Applications/Demo.app'."
	for _, tc := range []struct {
		name, output, want string
		setup              func(t *testing.T, caskroom, app, backup string)
	}{
		{name: "snapshot restores it", output: stuck, want: "macup rollback demo"},
		{name: "another failure", output: "Error: demo: Download failed"},
		{name: "no interrupted install", output: stuck, setup: func(t *testing.T, caskroom, _, _ string) {
			mustDo(t, os.Rename(filepath.Join(caskroom, "1.0.upgrading"), filepath.Join(caskroom, "1.0")))
		}},
		{name: "app updated since", output: stuck, setup: func(t *testing.T, _, app, _ string) {
			writeTxTestApp(t, app, "Demo", "com.example.demo", "3.0")
		}},
		{name: "app copy is gone", output: stuck, setup: func(t *testing.T, _, _, backup string) {
			mustDo(t, os.RemoveAll(filepath.Join(backup, "Demo.app")))
		}},
		{name: "copy of Homebrew's record is gone", output: stuck, setup: func(t *testing.T, _, _, backup string) {
			mustDo(t, os.RemoveAll(filepath.Join(backup, "Caskroom")))
		}},
		{name: "copy was taken after the interruption", output: stuck, setup: func(t *testing.T, _, _, backup string) {
			mustDo(t, os.Mkdir(filepath.Join(backup, "Caskroom", "demo", "1.0.upgrading"), 0o755))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			caskroom := filepath.Join(tx.BrewPrefix, "Caskroom", "demo")
			mustDo(t, os.MkdirAll(filepath.Join(caskroom, "1.0"), 0o755))
			rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
			mustDo(t, err)
			mustDo(t, MarkRollbackActive(tx.Store, rec)) // the next run settles it

			// The orphaned brew finished replacing the app but not its record.
			writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
			mustDo(t, os.Rename(filepath.Join(caskroom, "1.0"), filepath.Join(caskroom, "1.0.upgrading")))
			if tc.setup != nil {
				tc.setup(t, caskroom, app, rec.BackupPath)
			}

			tx.BrewExec = func(context.Context, []string, []string) (string, int, bool) { return tc.output, 1, false }
			res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
				Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
			})
			if res.Err == nil || res.FixHint != tc.want {
				t.Fatalf("fix = %q, want %q (%+v)", res.FixHint, tc.want, res)
			}
		})
	}
}

func mustDo(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
