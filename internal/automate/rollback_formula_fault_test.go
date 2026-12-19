package automate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestLinkedFormulaRollbackFaults(t *testing.T) {
	for _, tc := range []struct {
		fault string
		calls []string
	}{
		{"quarantine directory", nil},
		{"unlink", []string{"unlink"}},
		{"interrupted unlink", []string{"unlink", "link"}},
		{"move", []string{"unlink", "link"}},
		{"link", []string{"unlink", "link", "link"}},
		{"link did nothing", []string{"unlink", "link", "link"}},
		{"pin", []string{"unlink", "link", "pin"}},
		{"success", []string{"unlink", "link", "pin"}},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			tx := newFormulaTx(t, "alpha")
			installTestKeg(t, tx, "alpha", "2.0")
			rack := filepath.Join(tx.BrewPrefix, "Cellar", "alpha")
			opt := filepath.Join(tx.BrewPrefix, "opt", "alpha")
			linked := filepath.Join(tx.BrewPrefix, "var", "homebrew", "linked", "alpha")
			if err := os.MkdirAll(filepath.Dir(linked), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(rack, "2.0"), linked); err != nil {
				t.Fatal(err)
			}
			rec := &state.RollbackRecord{Kind: "formula", Name: "org/tap/alpha", OldVer: "1.0", NewVer: "2.0", WasLinked: true, Status: "active"}
			if err := tx.Store.SaveRollback(rec); err != nil {
				t.Fatal(err)
			}
			quarantine := filepath.Join(tx.Store.RollbacksDir(), "quarantined-kegs")
			if tc.fault == "quarantine directory" {
				if err := os.WriteFile(quarantine, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var calls []string
			tx.Runner = &txMockRunner{runFn: func(ctx context.Context, spec runner.CmdSpec) runner.Result {
				if ctx.Err() != nil || spec.Name != tx.BrewBin || len(spec.Args) < 3 || !slices.Equal(spec.Args[len(spec.Args)-2:], []string{"--", rec.Name}) {
					t.Fatalf("unexpected rollback invocation: %v %v", spec.Args, ctx.Err())
				}
				op := spec.Args[0]
				calls = append(calls, op)
				switch op {
				case "pin":
					if tc.fault == "pin" {
						return runner.Result{ExitCode: 1}
					}
				case "unlink":
					if tc.fault == "unlink" {
						return runner.Result{ExitCode: 1, Output: "unlink failed"}
					}
					for _, link := range []string{linked, opt} {
						if err := os.Remove(link); err != nil {
							t.Fatal(err)
						}
					}
					if tc.fault == "interrupted unlink" {
						return runner.Result{TimedOut: true}
					}
					if tc.fault == "move" {
						// Simulate a collision between preflight and the rename.
						if err := os.WriteFile(filepath.Join(quarantine, "alpha", "2.0"), nil, 0o600); err != nil {
							t.Fatal(err)
						}
					}
				case "link":
					if len(calls) == 2 && tc.fault == "link" {
						return runner.Result{ExitCode: 1, Output: "link failed"}
					}
					if len(calls) == 2 && tc.fault == "link did nothing" {
						return runner.Result{}
					}
					version := "2.0"
					if _, err := os.Stat(filepath.Join(rack, version)); os.IsNotExist(err) {
						version = "1.0"
					}
					if err := atomicRelinkOpt(tx.BrewPrefix, "alpha", version); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(filepath.Join(rack, version), linked); err != nil {
						t.Fatal(err)
					}
				}
				return runner.Result{}
			}}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			result := tx.Rollback(ctx, RollbackReq{Record: rec, PinFormula: true})
			success := tc.fault == "success" || tc.fault == "pin"
			if tc.fault == "pin" && rec.Error == "" {
				t.Error("rollback silently reported a successful pin")
			}
			if (result.Err == nil) != success || !slices.Equal(calls, tc.calls) {
				t.Fatalf("calls %v, error %v", calls, result.Err)
			}
			wantVersion, wantStatus := "2.0", "failed"
			if success {
				wantVersion, wantStatus = "1.0", "rolled_back"
			}
			for _, link := range []string{linked, opt} {
				if dest, err := filepath.EvalSymlinks(link); err != nil || filepath.Base(dest) != wantVersion {
					t.Errorf("expected %s to select %s, got %s: %v", link, wantVersion, dest, err)
				}
			}
			records := tx.Store.ListRollbacks()
			if len(records) != 1 || records[0].Status != wantStatus || (!success && records[0].Error == "") {
				t.Fatalf("lost rollback state: %+v", rec)
			}
			if _, err := tx.Store.LoadPlan(); (len(calls) > 0 && !os.IsNotExist(err)) || (len(calls) == 0 && err != nil) {
				t.Errorf("incorrect plan invalidation: %v", err)
			}
			if _, err := os.Stat(filepath.Join(rack, "1.0")); err != nil {
				t.Errorf("prior keg unavailable for retry: %v", err)
			}
			if tc.fault == "link" {
				retry := tx.Rollback(t.Context(), RollbackReq{Record: records[0]})
				recovered := tx.Store.ListRollbacks()
				if retry.Err != nil || len(recovered) != 1 || recovered[0].Status != "rolled_back" {
					t.Fatalf("recovery could not be retried: %v", retry.Err)
				}
			}
		})
	}
}
