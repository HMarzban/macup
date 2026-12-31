package automate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The preview refuses a damaged copy and another app at the path, as the restore does.
func TestRollbackRefusalChecksTheCopyAndTheLiveApp(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := MarkRollbackActive(tx.Store, rec); err != nil {
		t.Fatal(err)
	}
	writeTxTestApp(t, app, "Demo", "org.other.app", "1.0")
	if err := RollbackRefusal(tx.BrewPrefix, rec, true); err == nil || !strings.Contains(err.Error(), "different application") {
		t.Errorf("other app: %v", err)
	}
	writeTxTestApp(t, app, "Demo", "com.example.demo", "1.0")
	if err := os.Remove(filepath.Join(rec.BackupPath, rec.AppName, "Contents", "Info.plist")); err != nil {
		t.Fatal(err)
	}
	if err := RollbackRefusal(tx.BrewPrefix, rec, true); err == nil || !strings.Contains(err.Error(), "incomplete app bundle") {
		t.Errorf("damaged copy: %v", err)
	}
}
