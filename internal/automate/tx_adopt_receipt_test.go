package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeToyReceipt lays out what `brew install --cask` leaves in the Caskroom.
func writeToyReceipt(t *testing.T, tx *TxManager, token, version, appPath string) string {
	t.Helper()
	dir := filepath.Join(tx.BrewPrefix, "Caskroom", token)
	for _, d := range []string{filepath.Join(dir, version), filepath.Join(dir, ".metadata", version)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(appPath, filepath.Join(dir, version, filepath.Base(appPath))); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	return dir
}

// Otherwise brew keeps reporting the new version and never offers it again.
func TestRollingBackAForcedAdoptionRemovesItsNewReceipt(t *testing.T) {
	for _, upgradedSince := range []bool{false, true} {
		tx, app := newFaultCaskTx(t)
		tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
		var receipt string
		tx.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
			writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
			receipt = writeToyReceipt(t, tx, "demo", "2.0", app)
			return "", 0, false
		}
		res := tx.AdoptCask(t.Context(), AdoptReq{Token: "demo", AppName: "Demo.app", AppPath: app, Force: true})
		if res.Status != "adopted" || !res.UsedForce {
			t.Fatalf("adopt = %+v", res)
		}
		if upgradedSince {
			writeToyReceipt(t, tx, "demo", "3.0", app)
		}
		rec := tx.Store.ListRollbacks()[0]
		rb := tx.Rollback(t.Context(), RollbackReq{Record: rec, ForceIfRunning: true})
		if rb.Err != nil {
			t.Fatal(rb.Err)
		}
		_, err := os.Lstat(receipt)
		if !upgradedSince && !os.IsNotExist(err) {
			t.Fatalf("receipt survived the rollback: %v", err)
		}
		if upgradedSince && (err != nil || !strings.Contains(rec.Error, "brew reinstall --cask demo")) {
			t.Fatalf("a receipt macup did not write was touched or not reported: %v %q", err, rec.Error)
		}
		if data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(data), "<string>1.0</string>") {
			t.Fatalf("app not restored: %v", err)
		}
	}
}
