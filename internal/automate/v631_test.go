package automate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestMoveDirCrossFSSiblingTrashRollbackAndSuccess(t *testing.T) {
	origRename := renameFn
	t.Cleanup(func() { renameFn = origRename })

	t.Run("trash_rename_failure_preserves_src_and_removes_dst", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "cellar")
		dstDir := filepath.Join(tmp, "quarantine")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(srcDir, "2.0.0")
		dst := filepath.Join(dstDir, "2.0.0")
		if err := os.MkdirAll(filepath.Join(src, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "bin", "tool"), []byte("v2"), 0o755); err != nil {
			t.Fatal(err)
		}

		var trashAttempted string
		renameFn = func(oldpath, newpath string) error {
			if oldpath == src && newpath == dst {
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
			}
			if oldpath == src && strings.Contains(filepath.Base(newpath), ".macup-trash-") {
				trashAttempted = newpath
				return syscall.EACCES
			}
			return os.Rename(oldpath, newpath)
		}

		err := moveDirCrossFS(t.Context(), realCopyRunner(nil), src, dst)
		if !errors.Is(err, syscall.EACCES) {
			t.Fatalf("expected EACCES from trash rename failure, got %v", err)
		}
		if trashAttempted == "" || filepath.Dir(trashAttempted) != srcDir || !strings.HasPrefix(filepath.Base(trashAttempted), ".") {
			t.Fatalf("expected hidden sibling trash rename in %s, got %q", srcDir, trashAttempted)
		}
		// src MUST remain completely untouched.
		got, rerr := os.ReadFile(filepath.Join(src, "bin", "tool"))
		if rerr != nil || string(got) != "v2" {
			t.Fatalf("src was damaged on trash rename failure: content=%q err=%v", got, rerr)
		}
		// dst MUST have been cleaned up (zero split-brain).
		if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
			t.Fatalf("dst must be removed when trash rename fails, stat err=%v", statErr)
		}
		for _, dir := range []string{srcDir, dstDir} {
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if strings.Contains(e.Name(), ".macup-move-") || strings.Contains(e.Name(), ".macup-trash-") {
					t.Errorf("leftover debris %s in %s", e.Name(), dir)
				}
			}
		}
	})

	t.Run("success_uses_hidden_sibling_trash_with_zero_debris", func(t *testing.T) {
		tmp := t.TempDir()
		srcDir := filepath.Join(tmp, "cellar")
		dstDir := filepath.Join(tmp, "quarantine")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(srcDir, "3.0.0")
		dst := filepath.Join(dstDir, "3.0.0")
		if err := os.MkdirAll(filepath.Join(src, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, "bin", "tool"), []byte("v3"), 0o755); err != nil {
			t.Fatal(err)
		}

		var trashTarget string
		renameFn = func(oldpath, newpath string) error {
			if oldpath == src && newpath == dst {
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
			}
			if oldpath == src {
				trashTarget = newpath
			}
			return os.Rename(oldpath, newpath)
		}

		if err := moveDirCrossFS(t.Context(), realCopyRunner(nil), src, dst); err != nil {
			t.Fatalf("moveDirCrossFS success failed: %v", err)
		}
		if trashTarget == "" || filepath.Dir(trashTarget) != srcDir ||
			!strings.HasPrefix(filepath.Base(trashTarget), ".3.0.0.macup-trash-") {
			t.Fatalf("expected hidden sibling trash rename, got %q", trashTarget)
		}
		got, err := os.ReadFile(filepath.Join(dst, "bin", "tool"))
		if err != nil || string(got) != "v3" {
			t.Fatalf("dst missing copied file: content=%q err=%v", got, err)
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Fatalf("src should no longer exist after cross-FS move, stat err=%v", err)
		}
		if entries, err := os.ReadDir(srcDir); err != nil || len(entries) != 0 {
			t.Fatalf("expected zero debris in srcDir, got %v err=%v", entries, err)
		}
		if entries, err := os.ReadDir(dstDir); err != nil || len(entries) != 1 || entries[0].Name() != "3.0.0" {
			t.Fatalf("expected only dst in dstDir, got %v err=%v", entries, err)
		}
	})
}

func TestRollbackFormulaThreeKegsUnlinksIntermediateBeforeRestore(t *testing.T) {
	tx := newFormulaTx(t, "widget")
	installTestKeg(t, tx, "widget", "2.0")
	installTestKeg(t, tx, "widget", "3.0")

	rack := filepath.Join(tx.BrewPrefix, "Cellar", "widget")
	opt := filepath.Join(tx.BrewPrefix, "opt", "widget")
	linked := filepath.Join(tx.BrewPrefix, "var", "homebrew", "linked", "widget")
	if err := os.MkdirAll(filepath.Dir(linked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(rack, "3.0"), linked); err != nil {
		t.Fatal(err)
	}

	rec := &state.RollbackRecord{
		Kind:      "formula",
		Name:      "widget",
		OldVer:    "1.0",
		NewVer:    "3.0",
		WasLinked: true,
		Status:    "active",
	}
	if err := tx.Store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}

	var calls []string
	mr := &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
		if spec.Name != tx.BrewBin || len(spec.Args) < 3 || !slices.Equal(spec.Args[len(spec.Args)-2:], []string{"--", "widget"}) {
			t.Fatalf("unexpected brew invocation: %s %v", spec.Name, spec.Args)
		}
		op := spec.Args[0]
		calls = append(calls, op)
		switch op {
		case "unlink":
			_ = os.Remove(linked)
			_ = os.Remove(opt)
			return runner.Result{}
		case "link":
			// Mirror real Homebrew: linking while another keg is still linked fails!
			if isFormulaLinked(tx.BrewPrefix, "widget") {
				return runner.Result{ExitCode: 1, Output: "Error: Already linked: widget 2.0"}
			}
			// Pick highest version currently present in Cellar (3.0 -> 2.0 -> 1.0).
			var chosen string
			for _, ver := range []string{"3.0", "2.0", "1.0"} {
				if _, err := os.Stat(filepath.Join(rack, ver)); err == nil {
					chosen = ver
					break
				}
			}
			if chosen == "" {
				return runner.Result{ExitCode: 1, Output: "no kegs"}
			}
			if err := atomicRelinkOpt(tx.BrewPrefix, "widget", chosen); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(rack, chosen), linked); err != nil {
				t.Fatal(err)
			}
			return runner.Result{}
		default:
			t.Fatalf("unexpected brew op %q", op)
			return runner.Result{ExitCode: 1}
		}
	}}

	err := RollbackFormula(t.Context(), mr, tx.Store, tx.BrewPrefix, tx.BrewBin, rec, false)
	if err == nil || !strings.Contains(err.Error(), "did not select widget 1.0") {
		t.Fatalf("expected rollback rejection when intermediate 2.0 was selected, got %v", err)
	}
	if strings.Contains(err.Error(), "Already linked") || strings.Contains(err.Error(), "restore previous links") {
		t.Fatalf("restore failed to unlink intermediate keg before relinking 3.0: %v", err)
	}
	wantCalls := []string{"unlink", "link", "unlink", "link"}
	if !slices.Equal(calls, wantCalls) {
		t.Fatalf("brew call sequence = %v, want %v", calls, wantCalls)
	}
	// 3.0 must be restored back into Cellar and re-linked cleanly.
	if _, statErr := os.Stat(filepath.Join(rack, "3.0")); statErr != nil {
		t.Fatalf("expected 3.0 keg restored to Cellar: %v", statErr)
	}
	for _, p := range []string{opt, linked} {
		dest, rerr := filepath.EvalSymlinks(p)
		if rerr != nil || filepath.Base(dest) != "3.0" {
			t.Errorf("expected %s -> 3.0 after restore, got %q err=%v", p, dest, rerr)
		}
	}
	if rec.Status != "failed" {
		t.Fatalf("expected rec.Status=failed, got %q", rec.Status)
	}
}

func TestTxManagerCloneForTickDefaultsHooksNoMutationAndRace(t *testing.T) {
	root := t.TempDir()
	origStore := state.NewStore(filepath.Join(root, "orig-state"), filepath.Join(root, "orig-logs"), 5, 5)
	tickStore := state.NewStore(filepath.Join(root, "tick-state"), filepath.Join(root, "tick-logs"), 5, 5)
	origNow := func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	tickTime := time.Date(2026, 12, 24, 15, 30, 0, 0, time.UTC)
	tickNow := func() time.Time { return tickTime }
	depsRunner := &mockRunner{}
	origAppSys := &MacAppSystem{AppRoots: []string{filepath.Join(root, "Apps")}}
	origDS := state.NewDaemonState()
	tickDS := state.NewDaemonState()

	var lookupCalled, validateCaskCalled, validateAdoptCalled, brewExecCalled, statfsCalled, renameCalled bool
	base := &TxManager{
		Store:       origStore,
		AppSys:      origAppSys,
		DaemonState: origDS,
		TrustTeamID: true,
		LookupCask: func(token string) (CaskMeta, bool) {
			lookupCalled = true
			return CaskMeta{AppName: token + ".app"}, true
		},
		ValidateCask: func(_, _ string) error {
			validateCaskCalled = true
			return nil
		},
		ValidateAdopt: func(_, _ string) error {
			validateAdoptCalled = true
			return nil
		},
		BrewExec: func(_ context.Context, _ []string, _ []string) (string, int, bool) {
			brewExecCalled = true
			return "", 0, false
		},
		Now: origNow,
		statfs: func(_ string, _ *syscall.Statfs_t) error {
			statfsCalled = true
			return nil
		},
		rename: func(_, _ string) error {
			renameCalled = true
			return nil
		},
	}
	base.recordRolledBack("prior-pkg")

	cfg := config.Default()
	cfg.Schedule.RollbackRetentionDays = 14
	cfg.GreedyCasks = "all"
	deps := TickDeps{
		Config:     cfg,
		Store:      tickStore,
		Runner:     depsRunner,
		BrewPrefix: "/opt/homebrew",
		BrewBin:    "/opt/homebrew/bin/brew",
		Tx:         base,
	}

	cloned := base.cloneForTick(deps, cfg, tickDS, tickNow)

	// Tick-scoped fields bound to tick values.
	if cloned.Store != tickStore || cloned.DaemonState != tickDS || !cloned.Now().Equal(tickTime) {
		t.Fatalf("tick-scoped fields not bound: store=%v ds=%v now=%v", cloned.Store == tickStore, cloned.DaemonState == tickDS, cloned.Now())
	}
	// Zero defaults filled from deps/cfg.
	if cloned.Runner != depsRunner || cloned.BrewPrefix != "/opt/homebrew" ||
		cloned.BrewBin != "/opt/homebrew/bin/brew" || cloned.RetentionDays != 14 || cloned.GreedyCasks != "all" {
		t.Fatalf("defaults not filled: %+v", cloned)
	}
	// Hooks & flags preserved.
	if cloned.AppSys != origAppSys || !cloned.TrustTeamID || len(cloned.RolledBack()) != 0 {
		t.Fatalf("hooks/flags/rolledBack mismatch: appSys=%v trust=%v rolledBack=%v",
			cloned.AppSys == origAppSys, cloned.TrustTeamID, cloned.RolledBack())
	}
	_, _ = cloned.LookupCask("demo")
	_ = cloned.ValidateCask("demo", "/tmp/Demo.app")
	_ = cloned.ValidateAdopt("demo", "/tmp/Demo.app")
	_, _, _ = cloned.BrewExec(t.Context(), nil, nil)
	_ = cloned.statfs("", nil)
	_ = cloned.rename("", "")
	if !lookupCalled || !validateCaskCalled || !validateAdoptCalled || !brewExecCalled || !statfsCalled || !renameCalled {
		t.Fatalf("cloned hooks missing: lookup=%v valCask=%v valAdopt=%v brew=%v statfs=%v rename=%v",
			lookupCalled, validateCaskCalled, validateAdoptCalled, brewExecCalled, statfsCalled, renameCalled)
	}

	// Non-zero values on receiver MUST be preserved (not overwritten by deps/cfg defaults).
	customRunner := &mockRunner{}
	explicit := &TxManager{
		Runner:        customRunner,
		BrewPrefix:    "/custom/prefix",
		BrewBin:       "/custom/brew",
		RetentionDays: 30,
		GreedyCasks:   "none",
	}
	clonedExplicit := explicit.cloneForTick(deps, cfg, tickDS, tickNow)
	if clonedExplicit.Runner != customRunner || clonedExplicit.BrewPrefix != "/custom/prefix" ||
		clonedExplicit.BrewBin != "/custom/brew" || clonedExplicit.RetentionDays != 30 || clonedExplicit.GreedyCasks != "none" {
		t.Fatalf("explicit receiver fields were overwritten: %+v", clonedExplicit)
	}

	// Caller's base TxManager MUST remain completely unmutated.
	if base.Store != origStore || base.Runner != nil || base.BrewPrefix != "" || base.BrewBin != "" ||
		base.RetentionDays != 0 || base.GreedyCasks != "" || base.DaemonState != origDS ||
		!base.Now().Equal(origNow()) || !slices.Equal(base.RolledBack(), []string{"prior-pkg"}) {
		t.Fatalf("cloneForTick mutated receiver: %+v", base)
	}

	// Concurrent cloning + independent mutex mutations must pass cleanly under -race.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			localDS := state.NewDaemonState()
			c := base.cloneForTick(deps, cfg, localDS, tickNow)
			c.recordRolledBack("pkg")
			c.recordStrike("cask:demo", "2.0", "test", false)
			_ = c.RolledBack()
			if idx%2 == 0 {
				base.recordRolledBack("base-pkg")
			}
		}(i)
	}
	wg.Wait()
	if base.DaemonState != origDS || len(origDS.Quarantine) != 0 {
		t.Fatalf("concurrent clone strikes leaked into base DaemonState: %+v", origDS.Quarantine)
	}
}

func TestCoordinatorStagedCaskClonesDepsTxWithDefaultsAndNoMutation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	appDir := filepath.Join(root, "Applications")
	appPath := filepath.Join(appDir, "Demo.app")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appDir)
	writeTxTestApp(t, appPath, "Demo", "com.example.demo", "1.0")

	store := state.NewStore(filepath.Join(root, "state"), filepath.Join(root, "logs"), 10, 10)
	brewPrefix := filepath.Join(root, "homebrew")
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Caskroom", "demo", "1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 16, 0, 0, 0, time.UTC)

	ds := state.NewDaemonState()
	ds.LastScanAt = now.Add(-1 * time.Hour)
	ds.StagedCasks["demo"] = state.StagedCask{
		Token:       "demo",
		AppName:     "Demo.app",
		OldVer:      "1.0",
		NewVer:      "2.0",
		SafeAuto:    true,
		ClosedSince: now.Add(-10 * time.Minute),
	}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.LogDir = ""
	cfg.Schedule.Mode = "smart-apply"
	cfg.Schedule.IntervalHours = 6
	cfg.Schedule.NotifyPolicy = "off"
	cfg.Schedule.RollbackRetentionDays = 11
	cfg.GreedyCasks = "all"

	var sawGreedyFlag string
	var validatedPath string
	// Caller supplies a minimal deps.Tx with hooks only (zero Runner/BrewPrefix/BrewBin/RetentionDays/GreedyCasks).
	callerTx := &TxManager{
		AppSys: &MacAppSystem{AppRoots: []string{appDir}},
		ValidateCask: func(tok, path string) error {
			validatedPath = tok + ":" + path
			return nil
		},
		BrewExec: func(_ context.Context, args []string, _ []string) (string, int, bool) {
			for _, a := range args {
				if strings.HasPrefix(a, "--greedy") {
					sawGreedyFlag = a
				}
			}
			writeTxTestApp(t, appPath, "Demo", "com.example.demo", "2.0")
			return "upgraded", 0, false
		},
	}

	// Copy runner for CoW backup + empty ps output (app closed) + ok codesign.
	baseRunner := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		switch spec.Name {
		case "/bin/ps":
			return runner.Result{ExitCode: 0, Output: ""}, true
		case "/usr/bin/codesign", "codesign":
			return runner.Result{ExitCode: 0}, true
		default:
			return runner.Result{}, false
		}
	})

	res := RunTick(t.Context(), TickDeps{
		Config:     cfg,
		Store:      store,
		Tx:         callerTx,
		Runner:     baseRunner,
		BrewPrefix: brewPrefix,
		BrewBin:    "/fake/brew",
		Now:        func() time.Time { return now },
		EvalGuards: func(context.Context, runner.Runner, config.ScheduleConfig) GuardResult {
			return GuardResult{Allowed: true, Online: true, ApplyAllowed: true}
		},
	})
	if res.ExitCode != 0 || len(res.StagedApplied) != 1 || res.StagedApplied[0].Name != "demo" {
		t.Fatalf("expected staged cask applied via cloned TxManager, got %+v", res)
	}
	if validatedPath != "demo:"+appPath {
		t.Fatalf("ValidateCask hook was not preserved: got %q", validatedPath)
	}
	if sawGreedyFlag != "--greedy" {
		t.Fatalf("expected cfg.GreedyCasks=all default to pass --greedy, got %q", sawGreedyFlag)
	}
	// Verify RetentionDays default (11d) took effect on saved rollback record.
	rbs := store.ListRollbacks()
	if len(rbs) != 1 || !rbs[0].ExpiresAt.Equal(now.Add(11*24*time.Hour)) {
		t.Fatalf("expected rollback retention 11d from cfg default, got %+v", rbs)
	}
	// Caller's TxManager MUST NOT have been mutated.
	if callerTx.Store != nil || callerTx.Runner != nil || callerTx.BrewPrefix != "" ||
		callerTx.BrewBin != "" || callerTx.RetentionDays != 0 || callerTx.GreedyCasks != "" ||
		callerTx.DaemonState != nil || callerTx.Now != nil {
		t.Fatalf("RunTick mutated caller deps.Tx: %+v", callerTx)
	}
}
