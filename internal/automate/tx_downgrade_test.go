package automate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The app may have updated itself, or been upgraded again, since the snapshot.
func TestRollbackDoesNotSilentlyDiscardALaterUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, now string
		legacy    bool // record written before the installed version was kept
		blocked   bool
	}{
		{"still the upgraded version", "2.0", false, false},
		{"updated since", "3.0", false, true},
		{"updated since, older record", "3.0", true, true},
		{"older record, same version", "2.0", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
			if err := MarkRollbackActive(tx.Store, rec); err != nil {
				t.Fatal(err)
			}
			if tc.legacy {
				rec.Installed = ""
			}
			writeTxTestApp(t, app, "Demo", "com.example.demo", tc.now)

			res := tx.Rollback(t.Context(), RollbackReq{Record: rec})
			version := func(path string) string {
				data, err := os.ReadFile(filepath.Join(path, "Contents", "Info.plist"))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			if !tc.blocked {
				if res.Err != nil || !strings.Contains(version(app), "<string>1.0</string>") {
					t.Fatalf("rollback = %+v", res)
				}
				return
			}
			if res.Err == nil || !strings.Contains(res.Err.Error(), "--force") || !strings.Contains(version(app), tc.now) {
				t.Fatalf("expected a refusal naming --force, got %+v", res)
			}

			if res := tx.Rollback(t.Context(), RollbackReq{Record: rec, ForceIfRunning: true}); res.Err != nil {
				t.Fatal(res.Err)
			}
			if !strings.Contains(version(app), "<string>1.0</string>") {
				t.Fatal("forced rollback did not restore")
			}
			kept := false
			for _, r := range tx.Store.ListRollbacks() {
				if r.ID != rec.ID && r.CanRestore() {
					kept = strings.Contains(version(filepath.Join(r.BackupPath, r.AppName)), tc.now)
				}
			}
			if !kept {
				t.Fatal("the displaced version was not kept")
			}
		})
	}
}

// Nothing in a damaged app is worth keeping, so restoring it needs no --force,
// which could not copy it aside anyway.
func TestRollbackRepairsADamagedNewerApp(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	writeTxTestApp(t, app, "Demo", "com.example.demo", "3.0")
	if err := os.Remove(filepath.Join(app, "Contents", "MacOS", "Demo")); err != nil {
		t.Fatal(err)
	}
	if res := tx.Rollback(t.Context(), RollbackReq{Record: rec}); res.Err != nil {
		t.Fatal(res.Err)
	}
	if !IsAppBundleIntact(app) || bundleVersions(app) != "1.0" {
		t.Fatalf("not restored: %q", bundleVersions(app))
	}
}
