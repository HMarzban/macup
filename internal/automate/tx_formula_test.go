package automate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func newFormulaTx(t *testing.T, names ...string) *TxManager {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	tx := &TxManager{
		BrewPrefix: filepath.Join(root, "brew"), BrewBin: "/fake/brew", Runner: &txMockRunner{},
		Store:       state.NewStore(filepath.Join(root, "state"), filepath.Join(root, "logs"), 10, 10),
		DaemonState: state.NewDaemonState(), RetentionDays: 7,
	}
	if err := tx.Store.SavePlan(&state.PrefetchPlan{GeneratedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		installTestKeg(t, tx, name, "1.0")
	}
	return tx
}

func installTestKeg(t *testing.T, tx *TxManager, name, version string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(tx.BrewPrefix, "Cellar", name, version), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := atomicRelinkOpt(tx.BrewPrefix, name, version); err != nil {
		t.Fatal(err)
	}
}

func TestUnverifiedFormulaUpgradeKeepsUsableRollback(t *testing.T) {
	queryErr := errors.New("inventory unavailable")
	for _, tc := range []struct {
		name                    string
		batch, cancel, timedOut bool
		exit                    int
	}{
		{"cancelled batch", true, true, false, 130},
		{"cancelled after batch success", true, true, false, 0},
		{"inconclusive inventory", true, false, false, 1},
		{"cancelled single", false, true, false, 130},
		{"cancelled after single success", false, true, false, 0},
		{"single timeout", false, false, true, 0},
		{"interrupted without context cancellation", false, false, false, 130},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := newFormulaTx(t, "alpha", "beta")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			targets := []FormulaTarget{{Name: "homebrew/core/alpha", OldVer: "1.0", NewVer: "2.0"}}
			if tc.batch {
				targets = append(targets, FormulaTarget{Name: "beta", OldVer: "1.0", NewVer: "2.0"})
			}
			calls, queries := 0, 0
			got := tx.UpgradeFormulae(ctx, FormulaUpgradeReq{
				Targets: targets, Batch: tc.batch,
				BrewExec: func(context.Context, []string, []string) (string, int, bool) {
					calls++
					// Homebrew installed a revision different from the catalog.
					installTestKeg(t, tx, "alpha", "2.0_1")
					if tc.cancel {
						cancel()
					}
					return "interrupted", tc.exit, tc.timedOut
				},
				QueryStillOutdated: func(c context.Context) (map[string]bool, error) {
					queries++
					if c.Err() != nil {
						return nil, c.Err()
					}
					return nil, queryErr
				},
			})
			if calls != 1 || queries > 1 || (tc.cancel && queries != 0) {
				t.Errorf("brew calls = %d, inventory queries = %d", calls, queries)
			}
			if len(got.Outcomes) != len(targets) {
				t.Errorf("missing interruption outcomes: %+v", got.Outcomes)
			}
			for _, o := range got.Outcomes {
				if o.Err == nil || o.Upgraded || o.RolledBack || o.ErrorTriage.Summary == "" {
					t.Errorf("unverified result: %+v", o)
				}
				if tc.cancel && !errors.Is(o.Err, context.Canceled) {
					t.Errorf("lost cancellation: %v", o.Err)
				}
			}
			if len(tx.DaemonState.Quarantine) != 0 {
				t.Errorf("unexpected strike: %+v", tx.DaemonState.Quarantine)
			}
			if _, err := tx.Store.LoadPlan(); !os.IsNotExist(err) {
				t.Errorf("stale plan after interruption: %v", err)
			}
			records := tx.Store.ListRollbacks()
			if len(records) != 1 {
				t.Fatalf("wanted recovery only for changed formula, got %d records", len(records))
			}
			r := records[0]
			if r.Name != "homebrew/core/alpha" || r.Status != "failed" || r.OldVer != "1.0" || r.NewVer != "2.0_1" || r.Error == "" {
				t.Fatalf("lost recoverable transition: %+v", r)
			}
			if res := tx.Rollback(ctx, RollbackReq{Record: r}); res.Err != nil {
				t.Fatal(res.Err)
			}
			if v := DetectCurrentFormulaVersion(tx.BrewPrefix, "alpha"); v != "1.0" {
				t.Fatalf("restored version = %q", v)
			}
			if _, err := os.Stat(filepath.Join(tx.BrewPrefix, "Cellar", "alpha", "2.0_1")); !os.IsNotExist(err) {
				t.Errorf("unverified keg left in Cellar: %v", err)
			}
		})
	}
}

func TestFormulaCancelledDuringVerificationKeepsRecovery(t *testing.T) {
	tx := newFormulaTx(t, "alpha")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		cancel()
		return runner.Result{ExitCode: 134, Output: "dyld: Library not loaded"}
	}}
	res := tx.UpgradeFormulae(ctx, FormulaUpgradeReq{
		Targets: []FormulaTarget{{Name: "alpha", NewVer: "2.0"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			installTestKeg(t, tx, "alpha", "2.0")
			bin := filepath.Join(tx.BrewPrefix, "Cellar", "alpha", "2.0", "bin")
			if err := os.MkdirAll(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(bin, "alpha"), []byte("#!/bin/sh\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			return "", 0, false
		},
	})
	if len(res.Outcomes) != 1 || !errors.Is(res.Outcomes[0].Err, context.Canceled) || len(tx.DaemonState.Quarantine) != 0 {
		t.Fatalf("unexpected result %+v", res)
	}
	if records := tx.Store.ListRollbacks(); len(records) != 1 || records[0].Status != "failed" {
		t.Fatalf("unusable recovery record: %+v", records)
	}
}

func TestFormulaBatchRetriesOnlyConfirmedOutstandingTargets(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query func(context.Context) (map[string]bool, error)
		retry bool
	}{
		{"missing query", nil, false},
		{"missing inventory", func(context.Context) (map[string]bool, error) { return nil, nil }, false},
		{"confirmed outstanding", func(context.Context) (map[string]bool, error) { return map[string]bool{"beta": true}, nil }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := newFormulaTx(t, "alpha", "beta")
			retries := 0
			res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
				Batch:   true,
				Targets: []FormulaTarget{{Name: "alpha", NewVer: "2.0"}, {Name: "homebrew/core/beta", NewVer: "2.0"}},
				BatchBrewExec: func(context.Context, []string, []string) (string, int, bool) {
					installTestKeg(t, tx, "alpha", "2.0")
					return "partial", 1, false
				},
				QueryStillOutdated: tc.query,
				BrewExec: func(_ context.Context, args, _ []string) (string, int, bool) {
					retries++
					if !tc.retry || retries != 1 || args[len(args)-1] != "homebrew/core/beta" {
						t.Fatalf("unexpected retry: %v", args)
					}
					installTestKeg(t, tx, "beta", "2.0")
					return "", 0, false
				},
			})
			if len(res.Outcomes) != 2 || (retries == 1) != tc.retry || len(tx.DaemonState.Quarantine) != 0 {
				t.Fatalf("unexpected partial result: %+v retries=%d", res, retries)
			}
			for _, o := range res.Outcomes {
				if o.Upgraded != tc.retry || (o.Err == nil) != tc.retry {
					t.Errorf("unexpected outcome: %+v", o)
				}
			}
		})
	}
}

func TestFormulaNoMutationNeverReportsUpgrade(t *testing.T) {
	tx := newFormulaTx(t, "alpha", "beta")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	calls := 0
	req := FormulaUpgradeReq{
		Batch:    true,
		Targets:  []FormulaTarget{{Name: "alpha", NewVer: "2.0"}, {Name: "beta", NewVer: "2.0"}},
		BrewExec: func(context.Context, []string, []string) (string, int, bool) { calls++; return "", 0, false },
	}
	res := tx.UpgradeFormulae(ctx, req)
	if calls != 0 || len(res.Outcomes) != 2 || len(tx.Store.ListRollbacks()) != 0 {
		t.Fatalf("pre-cancelled batch executed: %+v calls=%d", res, calls)
	}
	if _, err := tx.Store.LoadPlan(); err != nil {
		t.Fatalf("plan removed without attempting an upgrade: %v", err)
	}
	res = tx.UpgradeFormulae(t.Context(), req)
	if calls != 1 || len(res.Outcomes) != 2 || len(tx.Store.ListRollbacks()) != 0 {
		t.Fatalf("unexpected command or rollback count: %+v calls=%d", res, calls)
	}
	for _, o := range res.Outcomes {
		if o.Upgraded || o.Err == nil {
			t.Errorf("verified previous keg as updated: %+v", o)
		}
	}
}

func TestInterruptedFormulaBeforeRelink(t *testing.T) {
	for _, removeLink := range []bool{false, true} {
		name := "revised keg without relink"
		if removeLink {
			name = "removed opt only"
		}
		t.Run(name, func(t *testing.T) {
			tx := newFormulaTx(t, "alpha")
			opt := filepath.Join(tx.BrewPrefix, "opt", "alpha")
			revised := filepath.Join(tx.BrewPrefix, "Cellar", "alpha", "2.0_1")
			res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
				Targets: []FormulaTarget{{Name: "alpha", OldVer: "1.0", NewVer: "2.0"}},
				BrewExec: func(context.Context, []string, []string) (string, int, bool) {
					if removeLink {
						if err := os.Remove(opt); err != nil {
							t.Fatal(err)
						}
					} else if err := os.MkdirAll(revised, 0o700); err != nil {
						t.Fatal(err)
					}
					return "interrupted", 130, false
				},
			})
			if len(res.Outcomes) != 1 || !errors.Is(res.Outcomes[0].Err, context.Canceled) || len(tx.DaemonState.Quarantine) != 0 {
				t.Fatalf("unexpected result %+v", res)
			}
			records := tx.Store.ListRollbacks()
			if len(records) != 1 || records[0].Status != "failed" {
				t.Fatalf("lost interrupted rollback: %+v", records)
			}
			if !removeLink && records[0].NewVer != "2.0_1" {
				t.Fatalf("new keg missing: %+v", records[0])
			}
			if res := tx.Rollback(t.Context(), RollbackReq{Record: records[0]}); res.Err != nil {
				t.Fatal(res.Err)
			}
			if dest, err := os.Readlink(opt); err != nil || filepath.Base(dest) != "1.0" {
				t.Fatalf("missing old opt link: %q %v", dest, err)
			}
			if _, err := os.Stat(revised); !os.IsNotExist(err) {
				t.Errorf("revised keg remains in Cellar: %v", err)
			}
		})
	}
}

func TestFormulaIntentWriteFailureCannotVerifyPreviousVersion(t *testing.T) {
	tx := newFormulaTx(t, "alpha")
	// A regular file reliably blocks mkdir even under privileged test runners.
	if err := os.WriteFile(tx.Store.RollbacksDir(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	warnings := 0
	res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets:  []FormulaTarget{{Name: "alpha", OldVer: "1.0", NewVer: "2.0"}},
		OnLog:    func(string) { warnings++ },
		BrewExec: func(context.Context, []string, []string) (string, int, bool) { return "", 0, false },
	})
	if warnings == 0 || len(res.Outcomes) != 1 || res.Outcomes[0].Err == nil || res.Outcomes[0].Upgraded || len(tx.DaemonState.Quarantine) != 0 {
		t.Fatalf("no-op reported success without intent (warnings=%d): %+v", warnings, res)
	}
}

// Nobody is watching an unattended run, so no rollback record means no upgrade.
func TestUnattendedFormulaUpgradeNeedsARollbackRecord(t *testing.T) {
	tx := newFormulaTx(t, "alpha")
	if err := os.WriteFile(tx.Store.RollbacksDir(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
		Targets:         []FormulaTarget{{Name: "alpha", OldVer: "1.0", NewVer: "2.0"}},
		RequireRollback: true,
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			t.Fatal("brew ran without a rollback record")
			return "", 1, false
		},
	})
	if len(res.Outcomes) != 0 || len(res.Dropped) != 1 || !strings.Contains(res.Dropped[0].Reason, "rollback record") {
		t.Fatalf("result = %+v", res)
	}
	if len(tx.DaemonState.Quarantine) != 0 {
		t.Fatal("a disk problem counted against the formula")
	}
}
