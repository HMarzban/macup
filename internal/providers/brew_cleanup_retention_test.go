package providers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

func TestBrewCleanupStopsOnUnreadableInventory(t *testing.T) {
	home := isolateEcosystemEnv(t)
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(home, "brew")}
	mkDir(t, filepath.Join(brew.Prefix, "Cellar", "gh", "1"))
	for _, tc := range []struct{ name, content string }{
		{"broken", "{"}, {"null", "null"}, {"missing fields", `{"name":"gh"}`},
		{"unknown status", `{"kind":"formula","name":"gh","status":"unknown"}`},
		{"symlink", ""}, {"directory unreadable", ""}, {"unrelated", "not a manifest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testIsolatedConfig(t)
			store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
			mkDir(t, cfg.StateDir)
			path := store.RollbackPath("legacy")
			if tc.name == "directory unreadable" {
				path = store.RollbacksDir()
			} else {
				mkDir(t, store.RollbacksDir())
			}
			if tc.name == "unrelated" {
				path = filepath.Join(store.RollbacksDir(), "readme.json")
			}
			if tc.name == "symlink" {
				if err := os.Symlink("missing", path); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, preview := range []bool{true, false} {
				r := &mockStepRunner{}
				rec := engine.Execute(context.Background(), engine.Options{
					Steps: []*engine.Step{brewCleanupStep(brew)}, DryRun: preview,
					Config: cfg, Store: store, Runner: r, Shared: engine.NewSharedState(),
				})
				if tc.name == "unrelated" {
					if len(r.calls) != 1 {
						t.Fatalf("unrelated file prevented cleanup")
					}
				} else if len(r.calls) != 0 || rec.Steps[0].Status != state.StatusWarn {
					t.Errorf("unsafe cleanup: preview=%v, calls=%d, status=%v", preview, len(r.calls), rec.Steps[0].Status)
				}
			}
		})
	}
}

func TestBrewCleanupExcludesSharedStagedAndDeferredTokens(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(home, "brew")}
	for _, token := range []string{"editor", "chat", "runtime", "other"} {
		for _, dir := range []string{"Cellar", "Caskroom"} {
			mkDir(t, filepath.Join(brew.Prefix, dir, token, "1"))
		}
	}
	ds := state.NewDaemonState()
	ds.StagedCasks["vendor/apps/editor"] = state.StagedCask{Token: "vendor/apps/editor"}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{true, false} {
		shared := engine.NewSharedState()
		shared.MarkDeferred("cask", "vendor/apps/chat")
		shared.MarkDeferred("formula", "vendor/tap/runtime")
		r := &mockStepRunner{}
		engine.Execute(context.Background(), engine.Options{
			Steps: []*engine.Step{brewCleanupStep(brew)}, DryRun: preview,
			Config: cfg, Store: store, Runner: r, Shared: shared,
		})
		if len(r.calls) != 1 {
			t.Fatalf("expected one scoped cleanup call, got %d", len(r.calls))
		}
		args := r.calls[0].Args
		if i := slices.Index(args, "--"); i < 1 || !slices.Equal(args[i+1:], []string{"other"}) {
			t.Errorf("shared name escaped protection, preview=%v: %v", preview, args)
		}
	}
}

func TestBrewCleanupRetainsExpiredFailedKegsEvenInPreview(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(home, "brew")}
	mkDir(t, filepath.Join(brew.Prefix, "Cellar", "jq", "1"))
	mkDir(t, filepath.Join(brew.Prefix, "Caskroom", "jq", "2"))
	if err := store.SaveRollback(&state.RollbackRecord{
		Kind: "formula", Name: "homebrew/core/jq", OldVer: "1", NewVer: "2",
		Status: "failed", ExpiresAt: time.Now().Add(-24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	protected := store.ProtectedRollbackFormulae(time.Now())
	if !protected["homebrew/core/jq"] || !protected["jq"] {
		t.Errorf("missing full or short formula name: %v", protected)
	}
	for _, other := range []bool{false, true} {
		if other {
			mkDir(t, filepath.Join(brew.Prefix, "Cellar", "gh", "1"))
		}
		for _, preview := range []bool{true, false} {
			r := &mockStepRunner{}
			engine.Execute(context.Background(), engine.Options{
				Steps: []*engine.Step{brewCleanupStep(brew)}, DryRun: preview,
				Config: cfg, Store: store, Runner: r, Shared: engine.NewSharedState(),
			})
			if !other {
				if len(r.calls) != 0 {
					t.Errorf("no safe targets, preview=%v: %v", preview, r.calls[0].Args)
				}
				continue
			}
			if len(r.calls) != 1 {
				t.Fatalf("expected one cleanup, got %d", len(r.calls))
			}
			args := r.calls[0].Args
			stop := slices.Index(args, "--")
			if stop < 1 || !slices.Equal(args[stop+1:], []string{"gh"}) || slices.Contains(args, "-n") != preview || !slices.Contains(args, "--prune=7") {
				t.Errorf("unsafe cleanup, preview=%v: %v", preview, args)
			}
		}
	}
}
