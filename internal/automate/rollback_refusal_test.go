package automate

import (
	"strings"
	"testing"
	"time"
)

func TestRollbackRefusalNamesAnAppUpdatedSince(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
	if err := MarkRollbackActive(tx.Store, rec); err != nil {
		t.Fatal(err)
	}
	if err := RollbackRefusal(tx.BrewPrefix, rec, false); err != nil {
		t.Fatalf("refused the upgraded version: %v", err)
	}
	writeTxTestApp(t, app, "Demo", "com.example.demo", "3.0")
	if err := RollbackRefusal(tx.BrewPrefix, rec, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("want a refusal naming --force, got %v", err)
	}
	if err := RollbackRefusal(tx.BrewPrefix, rec, true); err != nil {
		t.Fatalf("--force refused: %v", err)
	}
}
