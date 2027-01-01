package automate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// killedCaskUpgrade leaves what kill -9 leaves while brew moves the app: the
// new version's metadata, an empty app folder and an unverified record.
func killedCaskUpgrade(t *testing.T) (*TxManager, string) {
	t.Helper()
	tx, app := newFaultCaskTx(t)
	if _, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tx.BrewPrefix, "Caskroom", "demo", "2.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(app); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	return tx, app
}

func TestReconcileKeepsReportingABrokenAppUntilItIsHealthy(t *testing.T) {
	tx, app := killedCaskUpgrade(t)
	for run := 1; run <= 3; run++ {
		got := tx.Reconcile(t.Context())
		if len(got) != 1 || !got[0].Problem || got[0].Fix != "macup rollback demo" {
			t.Fatalf("run %d: %+v", run, got)
		}
		if !strings.Contains(got[0].Message, "macup rollback demo") {
			t.Fatalf("run %d message: %q", run, got[0].Message)
		}
		if rec := tx.Store.ListRollbacks()[0]; rec.Status != "failed" {
			t.Fatalf("run %d status = %q", run, rec.Status)
		}
	}

	writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0") // reinstalled
	got := tx.Reconcile(t.Context())
	if len(got) != 1 || got[0].Problem || tx.Store.ListRollbacks()[0].Status != "active" {
		t.Fatalf("healthy again: %+v", got)
	}
	if got := tx.Reconcile(t.Context()); len(got) != 0 {
		t.Fatalf("still reporting: %+v", got)
	}
}

// An uninstalled cask is no longer reported, but its saved copy stays: a failed
// reinstall leaves the same traces.
func TestReconcileIsQuietAboutAnUninstalledCaskAndKeepsItsCopy(t *testing.T) {
	tx, app := killedCaskUpgrade(t)
	tx.Reconcile(t.Context())
	for _, p := range []string{app, filepath.Join(tx.BrewPrefix, "Caskroom", "demo")} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	if got := tx.Reconcile(t.Context()); len(got) != 0 || tx.Store.ListRollbacks()[0].Status != "failed" {
		t.Fatalf("got %+v", got)
	}
	if got := UnsettledCasks(tx.Store, tx.BrewPrefix, false); len(got) != 0 {
		t.Fatalf("alerts %+v", got)
	}
}

func TestUnsettledCasks(t *testing.T) {
	tx, app := killedCaskUpgrade(t)

	// Before any run has looked: the record is unverified.
	got := UnsettledCasks(tx.Store, tx.BrewPrefix, false)
	if len(got) != 1 || got[0].Name != "demo" || !got[0].Critical || got[0].Fix != "macup rollback demo" {
		t.Fatalf("interrupted and broken: %+v", got)
	}
	// A run in progress owns its own record.
	if got := UnsettledCasks(tx.Store, tx.BrewPrefix, true); len(got) != 0 {
		t.Fatalf("running: %+v", got)
	}

	tx.Reconcile(t.Context())
	if got := UnsettledCasks(tx.Store, tx.BrewPrefix, true); len(got) != 1 || got[0].Fix != "macup rollback demo" {
		t.Fatalf("failed record: %+v", got)
	}

	// Without the saved copy, a reinstall is the only way back.
	rec := tx.Store.ListRollbacks()[0]
	if err := os.RemoveAll(filepath.Join(rec.BackupPath, rec.AppName)); err != nil {
		t.Fatal(err)
	}
	if got := UnsettledCasks(tx.Store, tx.BrewPrefix, false); len(got) != 1 || got[0].Fix != "brew reinstall --cask demo" {
		t.Fatalf("no backup: %+v", got)
	}

	// An intact app is not called broken, but it still needs checking.
	writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
	got = UnsettledCasks(tx.Store, tx.BrewPrefix, false)
	if len(got) != 1 || got[0].Critical || got[0].Fix != "macup --only brew-upgrade" {
		t.Fatalf("intact but unverified: %+v", got)
	}
	if rec := tx.Store.ListRollbacks()[0]; rec.Status != "failed" {
		t.Fatalf("status changed by a read: %q", rec.Status)
	}
}
