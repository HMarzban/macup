package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// interruptedUpgrade leaves what a killed run leaves: an intent record and whatever brew did.
func interruptedUpgrade(t *testing.T, tx *TxManager, nowInstalled string) *state.RollbackRecord {
	t.Helper()
	rec, err := CaptureFormulaIntent(tx.Store, tx.BrewPrefix, "app", "2.0", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if nowInstalled != "1.0" {
		installTestKeg(t, tx, "app", nowInstalled)
		writeSmokeBin(t, tx, "app", nowInstalled)
	}
	return rec
}

func TestReconcileVerifiesInterruptedFormulaUpgrades(t *testing.T) {
	for _, tc := range []struct {
		name, installed, status string
		crashes                 bool
	}{
		{"crashing result is rolled back", "2.0", "rolled_back", true},
		{"healthy result is kept", "2.0", "active", false},
		{"nothing changed", "1.0", "", false},
		{"changed by someone else", "3.0", "intent", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := newFormulaTx(t, "app")
			tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
				if tc.crashes && strings.Contains(spec.Name, "/Cellar/app/") {
					return runner.Result{ExitCode: 139, Output: "segmentation fault"}
				}
				return runner.Result{}
			}}
			interruptedUpgrade(t, tx, tc.installed)
			tx.Reconcile(t.Context())

			records := tx.Store.ListRollbacks()
			status := ""
			if len(records) == 1 {
				status = records[0].Status
			}
			if status != tc.status {
				t.Fatalf("status = %q, want %q", status, tc.status)
			}
			want := tc.installed
			if tc.status == "rolled_back" {
				want = "1.0"
				if !tx.DaemonState.IsQuarantined(state.RuleKey("formula", "app"), "2.0") {
					t.Fatal("broken version was not quarantined")
				}
			}
			if got := DetectCurrentFormulaVersion(tx.BrewPrefix, "app"); got != want {
				t.Fatalf("installed %s, want %s", got, want)
			}
		})
	}
}

// Killing macup can leave brew running; its packages are not ours to judge yet.
func TestReconcileLeavesPackagesBrewStillHolds(t *testing.T) {
	tx := newFormulaTx(t, "app")
	interruptedUpgrade(t, tx, "2.0")
	locks := filepath.Join(tx.BrewPrefix, "var", "homebrew", "locks")
	if err := os.MkdirAll(locks, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(locks, "app.formula.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if got := tx.Reconcile(t.Context()); len(got) != 0 || tx.Store.ListRollbacks()[0].Status != "intent" {
		t.Fatalf("reconciled a locked formula: %+v", got)
	}
}

func TestReconcileKeepsTheSnapshotOfAMissingApp(t *testing.T) {
	for _, missing := range []bool{true, false} {
		tx, app := newFaultCaskTx(t)
		rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now().Add(-30*24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if missing {
			if err := os.RemoveAll(app); err != nil {
				t.Fatal(err)
			}
			if n, _ := tx.Store.PruneRollbacks(time.Now(), false); n != 0 {
				t.Fatal("pruned the only copy of a missing app")
			}
		}
		got := tx.Reconcile(t.Context())
		records := tx.Store.ListRollbacks()
		if !missing {
			if records[0].Status != "active" {
				t.Fatalf("unchanged app left unsettled: %+v", records[0])
			}
			continue
		}
		if len(got) != 1 || !strings.Contains(got[0].Message, "macup rollback demo") || records[0].Status != "failed" {
			t.Fatalf("got %+v record %+v", got, records[0])
		}
		if _, err := os.Stat(filepath.Join(rec.BackupPath, "Demo.app")); err != nil {
			t.Fatal(err)
		}
	}
}

// A cask can ship a new build under the same short version (1.2,100 -> 1.2,101).
func TestReconcileKeepsTheSnapshotOfANewBuild(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	setBuild := func(build string) {
		t.Helper()
		path := filepath.Join(app, "Contents", "Info.plist")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		head, _, _ := strings.Cut(string(data), "  <key>CFBundleVersion</key>")
		head, _, _ = strings.Cut(head, "</dict></plist>")
		plist := head + "  <key>CFBundleVersion</key><string>" + build + "</string>\n</dict></plist>"
		if err := os.WriteFile(path, []byte(plist), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setBuild("100")
	rec, err := BackupCaskCoW(t.Context(), tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0,100", "1.0,101", 7, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	setBuild("101")

	tx.Reconcile(t.Context())

	records := tx.Store.ListRollbacks()
	if len(records) != 1 || records[0].Status != "active" {
		t.Fatalf("records = %+v", records)
	}
	if _, err := os.Stat(filepath.Join(rec.BackupPath, "Demo.app")); err != nil {
		t.Fatal(err)
	}
}
