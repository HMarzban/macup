package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func runTaskToOutcome(
	t *testing.T,
	starter func(context.Context, ui.TaskRequest) (*ui.TaskHandle, error),
	ctx context.Context,
	req ui.TaskRequest,
) (*ui.TaskOutcome, []ui.TaskEvent, string) {
	t.Helper()
	if ctx == nil {
		ctx = context.Background()
	}
	handle, err := starter(ctx, req)
	if err != nil {
		t.Fatalf("StartTask(%s) err: %v", req.Kind, err)
	}
	var (
		events  []ui.TaskEvent
		logs    []string
		outcome *ui.TaskOutcome
	)
	for ev := range handle.Events {
		events = append(events, ev)
		logs = append(logs, ev.LogLines...)
		if ev.Done != nil {
			outCopy := *ev.Done
			outcome = &outCopy
		}
	}
	select {
	case <-handle.Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("TaskHandle.Done did not close after Events closed")
	}
	if outcome == nil {
		t.Fatalf("expected final TaskOutcome on Events channel")
	}
	return outcome, events, strings.Join(logs, "\n")
}

func TestNeedsSudoForTaskGate(t *testing.T) {
	writableDir := t.TempDir()
	roDir := filepath.Join(t.TempDir(), "readonly")
	if err := os.MkdirAll(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+writableDir)

	cat := &providers.Brew7Catalog{
		Casks: map[string]providers.Brew7CaskMeta{
			"iterm2": {Token: "iterm2", PureAppSafe: true, NeedsSudo: false},
			"zoom":   {Token: "zoom", PureAppSafe: false, NeedsSudo: true},
		},
	}
	brew := &providers.BrewEnv{Bin: "/opt/homebrew/bin/brew", Prefix: "/opt/homebrew"}

	// Formula upgrade, formula/cask rollback, formula migrate, dry-run retry, and unpin never need sudo.
	noSudoReqs := []struct {
		name string
		req  ui.TaskRequest
	}{
		{"formula_upgrade", ui.TaskRequest{Kind: ui.TaskUpgrade, CachedTargets: []ui.CachedUpgradeTarget{{Kind: "formula", Name: "jq"}}}},
		{"formula_rollback", ui.TaskRequest{Kind: ui.TaskRollback, RollbackRec: &state.RollbackRecord{Kind: "formula", Name: "jq"}}},
		{"cask_rollback", ui.TaskRequest{Kind: ui.TaskRollback, RollbackRec: &state.RollbackRecord{Kind: "cask", Name: "zoom"}}},
		{"unpin", ui.TaskRequest{Kind: ui.TaskUnpin, UnpinTokens: []string{"ada-url", "node"}}},
		{"formula_migrate", ui.TaskRequest{Kind: ui.TaskMigrate, PkgKind: "formula", OldPkg: "old", Replacement: "new"}},
		{"default_empty_pkgkind_migrate", ui.TaskRequest{Kind: ui.TaskMigrate, PkgKind: "", OldPkg: "zoom", Replacement: "zoom"}},
		{"dry_run_retry", ui.TaskRequest{Kind: ui.TaskRetry, StepIDs: []string{"brew-upgrade"}, DryRun: true}},
		{"pure_app_upgrade_writable", ui.TaskRequest{Kind: ui.TaskUpgrade, CachedTargets: []ui.CachedUpgradeTarget{{Kind: "cask", Name: "iterm2"}}}},
		{"pure_app_adopt_writable", ui.TaskRequest{Kind: ui.TaskAdopt, Targets: []ui.AdoptTarget{{Cask: "iterm2", Path: filepath.Join(writableDir, "iTerm.app")}}}},
	}
	for _, tc := range noSudoReqs {
		if needsSudoForTask(tc.req, cat, brew) {
			t.Errorf("%s: needsSudoForTask = true, want false", tc.name)
		}
	}

	// NeedsSudo: true cask (and non-writable target dir) must require sudo.
	sudoReqs := []struct {
		name string
		req  ui.TaskRequest
	}{
		{"sudo_cask_upgrade", ui.TaskRequest{Kind: ui.TaskUpgrade, CachedTargets: []ui.CachedUpgradeTarget{{Kind: "cask", Name: "zoom"}}}},
		{"sudo_cask_adopt", ui.TaskRequest{Kind: ui.TaskAdopt, Targets: []ui.AdoptTarget{{Cask: "zoom", Path: filepath.Join(writableDir, "zoom.us.app")}}}},
		{"sudo_cask_migrate", ui.TaskRequest{Kind: ui.TaskMigrate, PkgKind: "cask", OldPkg: "iterm2", Replacement: "zoom"}},
		{"pure_app_readonly_dir", ui.TaskRequest{Kind: ui.TaskAdopt, Targets: []ui.AdoptTarget{{Cask: "iterm2", Path: filepath.Join(roDir, "iTerm.app")}}}},
	}
	for _, tc := range sudoReqs {
		if !needsSudoForTask(tc.req, cat, brew) {
			t.Errorf("%s: needsSudoForTask = false, want true", tc.name)
		}
	}
}

func writeFakeSudoScript(t *testing.T, body string) (sudoBin, callsLog string) {
	t.Helper()
	tmp := t.TempDir()
	sudoBin = filepath.Join(tmp, "fake-sudo")
	callsLog = filepath.Join(tmp, "sudo-calls.log")
	script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\n%s\n", callsLog, body)
	if err := os.WriteFile(sudoBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake sudo: %v", err)
	}
	return sudoBin, callsLog
}

func TestTaskAuthUpfrontLockReleaseReacquireAndSingleProcess(t *testing.T) {
	t.Run("cold_ticket_releases_lock_strictly_before_item1_single_process_morph_and_clears_pw", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		ticketFile := filepath.Join(t.TempDir(), "ticket")
		authStartedFile := filepath.Join(t.TempDir(), "auth-started")
		lockWasFreeDuringAuthFile := filepath.Join(t.TempDir(), "lock-free")
		brewBin, brewCalls := writeFakeBrew(t, "echo '==> Installed zoom'; exit 0")
		brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}

		// Fake sudo:
		// - `-n true` succeeds only after ticketFile exists.
		// - `-S -p ... -v` emits sentinel twice (rejects "wrong", accepts "right") in ONE process.
		fakeSudo, sudoCalls := writeFakeSudoScript(t, fmt.Sprintf(`
if [ "$1" = "-n" ]; then
  [ -f %q ] && exit 0
  exit 1
fi
echo 1 > %q
printf "%s\n" >&2
IFS= read -r pw1 || exit 1
if [ "$pw1" = "right" ]; then
  touch %q
  exit 0
fi
printf "%s\n" >&2
IFS= read -r pw2 || exit 1
if [ "$pw2" = "right" ]; then
  touch %q
  exit 0
fi
exit 1
`, ticketFile, authStartedFile, runner.SudoAuthSentinel, ticketFile, runner.SudoAuthSentinel, ticketFile))

		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		sudoMgr.SetExecPathForTesting(fakeSudo)
		defer sudoMgr.Stop()

		cat := &providers.Brew7Catalog{
			Casks: map[string]providers.Brew7CaskMeta{
				"zoom": {Token: "zoom", NeedsSudo: true, PureAppSafe: false},
			},
		}

		// Spy on appSys to verify QuitAndVerify / DetectRunningApps runs strictly AFTER auth + lock re-acquire.
		var lockHeldBeforeWork bool
		var authCompletedBeforeWork bool
		sys := newStubAppSystem(t, func(ops *stubAppOpts) {
			ops.psComm = func(context.Context) (string, error) {
				if _, err := os.Stat(ticketFile); err == nil {
					authCompletedBeforeWork = true
				}
				if lk, err := store.AcquireLock(); err != nil {
					lockHeldBeforeWork = true
				} else {
					lk.Release()
				}
				return "", nil
			}
		})

		base := execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:     sys,
			brew:       brew,
			sudoMgr:    sudoMgr,
			catalog:    cat,
		}
		starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))
		handle, err := starter(context.Background(), ui.TaskRequest{
			Kind:    ui.TaskAdopt,
			Title:   "Adopt Zoom",
			Targets: []ui.AdoptTarget{{AppName: "Zoom", Cask: "zoom"}},
		})
		if err != nil {
			t.Fatalf("StartTask err: %v", err)
		}

		pw1 := []byte("wrong")
		pw2 := []byte("right")
		var promptsSeen []int
		var outcome *ui.TaskOutcome
		for ev := range handle.Events {
			if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
				promptsSeen = append(promptsSeen, ev.NeedAuth.Attempt)
				if ev.NeedAuth.Attempt == 1 {
					// Confirm macup.lock is FREE during upfront auth!
					if lk, lerr := store.AcquireLock(); lerr == nil {
						_ = os.WriteFile(lockWasFreeDuringAuthFile, []byte("yes"), 0o600)
						lk.Release()
					}
					handle.SendAuth(ui.AuthResponse{Password: pw1})
				} else if ev.NeedAuth.Attempt == 2 {
					handle.SendAuth(ui.AuthResponse{Password: pw2})
				}
			}
			if ev.Done != nil {
				outCopy := *ev.Done
				outcome = &outCopy
			}
		}
		<-handle.Done

		if outcome == nil || outcome.Err != nil {
			t.Fatalf("expected clean adopt outcome, got %+v", outcome)
		}
		if len(promptsSeen) != 2 || promptsSeen[0] != 1 || promptsSeen[1] != 2 {
			t.Fatalf("expected password attempts [1 2], got %v", promptsSeen)
		}
		if readFileText(lockWasFreeDuringAuthFile) != "yes" {
			t.Fatal("expected macup.lock to be released during upfront auth")
		}
		if !authCompletedBeforeWork || !lockHeldBeforeWork {
			t.Fatalf("expected auth completed & lock re-acquired before item 1 (auth=%v lock=%v)", authCompletedBeforeWork, lockHeldBeforeWork)
		}
		// Verify SINGLE open-pipe sudo -S -p process (no Double Touch ID loop).
		var authSpawns int
		for _, ln := range strings.Split(strings.TrimSpace(readFileText(sudoCalls)), "\n") {
			if strings.Contains(ln, "-S -p") {
				authSpawns++
			}
		}
		if authSpawns != 1 {
			t.Fatalf("expected exactly 1 open-pipe sudo -S -p spawn, got %d:\n%s", authSpawns, readFileText(sudoCalls))
		}
		// Verify both password slices were zeroed in place.
		for i, b := range pw1 {
			if b != 0 {
				t.Fatalf("pw1[%d] = %d, want 0 (cleared)", i, b)
			}
		}
		for i, b := range pw2 {
			if b != 0 {
				t.Fatalf("pw2[%d] = %d, want 0 (cleared)", i, b)
			}
		}
		if !strings.Contains(readFileText(brewCalls), "zoom") {
			t.Fatalf("expected brew to run for zoom after auth, calls=%q", readFileText(brewCalls))
		}
		assertLockFree(t, store, "after task completion")
	})

	t.Run("contention_on_reacquire_aborts_cleanly_before_work", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		ticketFile := filepath.Join(t.TempDir(), "ticket")
		brewBin, brewCalls := writeFakeBrew(t, "exit 0")
		brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}

		fakeSudo, _ := writeFakeSudoScript(t, fmt.Sprintf(`
if [ "$1" = "-n" ]; then
  [ -f %q ] && exit 0
  exit 1
fi
printf "%s\n" >&2
IFS= read -r pw || exit 1
touch %q
exit 0
`, ticketFile, runner.SudoAuthSentinel, ticketFile))

		sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		sudoMgr.SetExecPathForTesting(fakeSudo)
		defer sudoMgr.Stop()

		cat := &providers.Brew7Catalog{
			Casks: map[string]providers.Brew7CaskMeta{
				"zoom": {Token: "zoom", NeedsSudo: true},
			},
		}
		base := execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:     newStubAppSystem(t, nil),
			brew:       brew,
			sudoMgr:    sudoMgr,
			catalog:    cat,
		}
		starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))
		handle, err := starter(context.Background(), ui.TaskRequest{
			Kind:          ui.TaskUpgrade,
			Title:         "Upgrade zoom",
			PkgKind:       "cask",
			CachedTargets: []ui.CachedUpgradeTarget{{Kind: "cask", Name: "zoom"}},
		})
		if err != nil {
			t.Fatal(err)
		}

		var competitor *state.Lock
		t.Cleanup(func() {
			if competitor != nil {
				competitor.Release()
			}
		})
		var outcome *ui.TaskOutcome
		for ev := range handle.Events {
			if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
				// Competitor grabs lock while upfront auth is paused.
				var lerr error
				competitor, lerr = store.AcquireLock()
				if lerr != nil {
					t.Fatalf("competitor AcquireLock failed: %v", lerr)
				}
				handle.SendAuth(ui.AuthResponse{Password: []byte("ok")})
			}
			if ev.Done != nil {
				c := *ev.Done
				outcome = &c
			}
		}
		<-handle.Done

		if outcome == nil || outcome.Err == nil || !strings.Contains(outcome.Err.Error(), "already running") {
			t.Fatalf("expected lock contention error, got %+v", outcome)
		}
		if readFileText(brewCalls) != "" {
			t.Fatalf("brew must NEVER execute on re-acquire contention, got %q", readFileText(brewCalls))
		}
	})

	t.Run("brew_sudo_reset_fails_closed_without_spawning_sudo", func(t *testing.T) {
		cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
		fakeSudo, sudoCalls := writeFakeSudoScript(t, "exit 0")
		sudoMgr := runner.NewSudoManager(cfg.PAMDir, true, false, true) // BrewSudoReset = true
		sudoMgr.SetExecPathForTesting(fakeSudo)
		defer sudoMgr.Stop()

		var lk lockHolder
		if err := lk.acquire(store); err != nil {
			t.Fatal(err)
		}
		defer lk.releaseActive()

		err := runUpfrontTaskAuth(context.Background(), sudoMgr, &lk, store, "test", nil, nil)
		if err == nil || !strings.Contains(err.Error(), "brew_sudo_reset") {
			t.Fatalf("expected errBrewSudoReset fail-closed error, got %v", err)
		}
		if readFileText(sudoCalls) != "" {
			t.Fatalf("must not spawn sudo when BrewSudoReset=true, calls=%q", readFileText(sudoCalls))
		}
		_ = brew
	})
}

func TestTaskRunnerCoalescingPumpNoiseFoldingAndSetpgidCancel(t *testing.T) {
	t.Run("coalesces_500_cr_redraws_folds_untrusted_tap_warnings_and_redacts_secrets", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		ghTok := "ghp_1234567890abcdefghijklmnop123456"
		brewBin, _ := writeFakeBrew(t, fmt.Sprintf(`
printf 'Warning: The following taps are not trusted:\n  meta/fb\n  corp/internal\nTo trust them, run: brew tap\n\n'
printf '==> Fetching anydesk\n'
i=1
while [ "$i" -le 500 ]; do
  printf '######## 42.5%%%%\r'
  i=$((i + 1))
done
printf '\n==> Downloading with token %s\n'
printf '==> Installing anydesk\n'
exit 0
`, ghTok))
		brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}

		base := execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:     newStubAppSystem(t, nil),
			brew:       brew,
		}
		starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))
		outcome, events, joinedLogs := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:        ui.TaskUnpin,
			UnpinTokens: []string{"anydesk"},
		})
		if outcome.Err != nil {
			t.Fatalf("unexpected err: %v", outcome.Err)
		}
		if len(events) >= 100 {
			t.Fatalf("expected coalesced batches (<< 500 events), got %d events", len(events))
		}
		totalFolded := 0
		for _, ev := range events {
			totalFolded += ev.NoiseFolded
			if strings.Contains(ev.StatusLine, "####") || strings.Contains(ev.StatusLine, "42.5%") {
				t.Fatalf("progress redraw leaked into StatusLine: %q", ev.StatusLine)
			}
		}
		if totalFolded < 2 {
			t.Fatalf("expected NoiseFolded >= 2 for 2 untrusted taps, got %d", totalFolded)
		}
		if strings.Contains(joinedLogs, "The following taps are not trusted") || strings.Contains(joinedLogs, "meta/fb") {
			t.Fatalf("untrusted-tap boilerplate leaked into LogLines:\n%s", joinedLogs)
		}
		if strings.Contains(joinedLogs, "42.5%") {
			t.Fatalf("curl \\r redraw leaked into LogLines:\n%s", joinedLogs)
		}
		if strings.Contains(joinedLogs, ghTok) {
			t.Fatalf("secret leaked into LogLines:\n%s", joinedLogs)
		}
		if !strings.Contains(joinedLogs, "Fetching anydesk") {
			t.Fatalf("expected Fetching anydesk in LogLines:\n%s", joinedLogs)
		}
	})

	t.Run("cancel_kills_process_group_and_closes_done_after_cleanup", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		childPIDFile := filepath.Join(t.TempDir(), "grandchild.pid")
		brewBin, _ := writeFakeBrew(t, fmt.Sprintf(`
/bin/sleep 30 &
echo $! > %q
echo "==> Fetching slow-pkg"
wait
`, childPIDFile))
		brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}

		base := execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			brew:       brew,
		}
		starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))
		handle, err := starter(context.Background(), ui.TaskRequest{
			Kind:        ui.TaskUnpin,
			UnpinTokens: []string{"slow-pkg"},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Wait until grandchild PID file is written, then cancel!
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if strings.TrimSpace(readFileText(childPIDFile)) != "" {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if strings.TrimSpace(readFileText(childPIDFile)) == "" {
			t.Fatal("grandchild PID file never written")
		}

		handle.Cancel()
		var gotOutcome *ui.TaskOutcome
		for ev := range handle.Events {
			if ev.Done != nil {
				c := *ev.Done
				gotOutcome = &c
			}
		}
		select {
		case <-handle.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TaskHandle.Done did not close after Cancel()")
		}
		if gotOutcome == nil || gotOutcome.Err == nil {
			t.Fatalf("expected cancelled outcome with Err, got %+v", gotOutcome)
		}
		// Immediately after <-handle.Done, macup.lock MUST be free.
		assertLockFree(t, store, "immediately after Cancel and <-handle.Done")
	})
}

func TestTaskRunnerRollbackSetsUninterruptibleAndDirectPendingReconcile(t *testing.T) {
	t.Run("rollback_sets_uninterruptible_and_completes_under_without_cancel", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		brewPrefix := t.TempDir()
		if err := os.MkdirAll(filepath.Join(brewPrefix, "Cellar", "jq", "1.7"), 0o755); err != nil {
			t.Fatal(err)
		}
		// Fake brew sleeps briefly on unlink/link/pin so Cancel() arrives mid-rollback!
		brewBin, _ := writeFakeBrew(t, `sleep 0.05; echo "brew $*"; exit 0`)
		brew := &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix}

		rec := &state.RollbackRecord{
			ID:        "rb-jq-1",
			Kind:      "formula",
			Name:      "jq",
			OldVer:    "1.7",
			NewVer:    "1.8",
			Status:    "active",
			Timestamp: time.Now(),
			ExpiresAt: time.Now().Add(24 * time.Hour),
		}
		if err := store.SaveRollback(rec); err != nil {
			t.Fatal(err)
		}

		base := execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			brew:       brew,
		}
		starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))
		handle, err := starter(context.Background(), ui.TaskRequest{
			Kind:        ui.TaskRollback,
			Title:       "Rollback jq",
			RollbackRec: rec,
		})
		if err != nil {
			t.Fatal(err)
		}

		sawUninterruptible := false
		cancelledOnce := false
		var outcome *ui.TaskOutcome
		for ev := range handle.Events {
			if ev.Uninterruptible {
				sawUninterruptible = true
				if !cancelledOnce {
					cancelledOnce = true
					handle.Cancel()
				}
			}
			if ev.Done != nil {
				c := *ev.Done
				outcome = &c
			}
		}
		<-handle.Done

		if !sawUninterruptible {
			t.Fatal("expected TaskRollback to emit Uninterruptible=true")
		}
		if outcome == nil || outcome.Err != nil {
			t.Fatalf("expected rollback to finish cleanly under WithoutCancel despite Cancel(), got %+v", outcome)
		}
		if rec.Status != "rolled_back" {
			t.Fatalf("expected rollback record status rolled_back, got %q", rec.Status)
		}
		assertLockFree(t, store, "after rollback Done")
	})

	t.Run("direct_pending_reconcile_under_lock_for_upgrade_and_autopilot_flush", func(t *testing.T) {
		cfg, store, _, _ := newIsolatedRuntimeFixture(t)
		brewPrefix := t.TempDir()
		if err := os.MkdirAll(filepath.Join(brewPrefix, "Cellar", "jq", "1.7"), 0o755); err != nil {
			t.Fatal(err)
		}
		brewBin, _ := writeFakeBrew(t, fmt.Sprintf(`mkdir -p %q; echo "==> Upgrading"; exit 0`, filepath.Join(brewPrefix, "Cellar", "jq", "1.8")))
		brew := &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix}

		checkedAt := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
		initialPending := &state.PendingStatus{
			CheckedAt:        checkedAt,
			Mode:             "prefetch",
			OutdatedCasks:    []string{"iterm2"},
			OutdatedFormulae: []string{"jq"},
			StagedReady:      []string{"iterm2"},
			PrefetchedCount:  2,
			TotalPending:     2,
			Entries: []state.PendingEntry{
				{Kind: "cask", Name: "iterm2", OldVer: "3.5.0", Version: "3.5.1", Cached: true, Installable: true},
				{Kind: "formula", Name: "jq", OldVer: "1.7", Version: "1.8", Cached: true, Installable: true},
			},
		}
		if err := store.SavePending(initialPending); err != nil {
			t.Fatal(err)
		}
		if err := store.SavePlan(&state.PrefetchPlan{
			SchemaVersion: 1,
			GeneratedAt:   checkedAt,
			Fetched:       map[string]bool{"formula:jq": true},
		}); err != nil {
			t.Fatal(err)
		}

		// 1. Single cask upgrade directly reconciles pending.json (removing iterm2, preserving jq & CheckedAt).
		base := execActionBase{
			cfg:        cfg,
			store:      store,
			execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
			appSys:     newStubAppSystem(t, nil),
			brew:       brew,
		}
		starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))
		outcome, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:          ui.TaskUpgrade,
			PkgKind:       "cask",
			CachedTargets: []ui.CachedUpgradeTarget{{Kind: "cask", Name: "iterm2", AppName: "iTerm"}},
		})
		if outcome.Err != nil {
			t.Fatalf("single upgrade err: %v", outcome.Err)
		}
		pAfter, err := store.LoadPending()
		if err != nil {
			t.Fatalf("LoadPending: %v", err)
		}
		if !pAfter.CheckedAt.Equal(checkedAt) {
			t.Fatalf("CheckedAt mutated: got %v, want %v", pAfter.CheckedAt, checkedAt)
		}
		if len(pAfter.StagedReady) != 0 {
			t.Fatalf("expected iterm2 removed from StagedReady, got %v", pAfter.StagedReady)
		}
		if pAfter.TotalPending != 1 || len(pAfter.Entries) != 1 || pAfter.Entries[0].Name != "jq" {
			t.Fatalf("expected only jq left in pending.json, got total=%d entries=%+v", pAfter.TotalPending, pAfter.Entries)
		}

		// 2. Standalone startAutopilotFlushTask flushes remaining cached formula jq and reconciles pending.json to 0.
		if err := store.SavePlan(&state.PrefetchPlan{
			SchemaVersion: 1,
			GeneratedAt:   checkedAt,
			Fetched:       map[string]bool{"formula:jq": true},
		}); err != nil {
			t.Fatal(err)
		}
		flushFn := startAutopilotFlushTask(context.Background(), cfg, store, runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), brew, nil)
		handle, err := flushFn(context.Background(), collectCachedTargetsFromStore(store, brew))
		if err != nil {
			t.Fatalf("startAutopilotFlushTask err: %v", err)
		}
		var flushOut *ui.TaskOutcome
		for ev := range handle.Events {
			if ev.Done != nil {
				c := *ev.Done
				flushOut = &c
			}
		}
		<-handle.Done
		if flushOut == nil || flushOut.Err != nil || flushOut.BatchCached == nil || len(flushOut.BatchCached.Upgraded) != 1 {
			t.Fatalf("expected flush to upgrade jq, got %+v", flushOut)
		}
		pFinal, err := store.LoadPending()
		if err != nil {
			t.Fatalf("LoadPending final: %v", err)
		}
		if pFinal.TotalPending != 0 || len(pFinal.Entries) != 0 {
			t.Fatalf("expected pending.json fully reconciled after flush, got total=%d entries=%+v", pFinal.TotalPending, pFinal.Entries)
		}
	})
}

func TestTaskRunnerUnpinValidatesTokensFailClosed(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	envLog := filepath.Join(t.TempDir(), "env.log")
	brewBin, callsLog := writeFakeBrew(t, fmt.Sprintf(`
echo "HINTS=$HOMEBREW_NO_ENV_HINTS AUTO=$HOMEBREW_NO_AUTO_UPDATE NONINT=$NONINTERACTIVE ASKPASS=$SUDO_ASKPASS" > %q
echo "Unpinned $*"
exit 0
`, envLog))
	brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}

	base := execActionBase{
		cfg:        cfg,
		store:      store,
		execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
		brew:       brew,
	}
	starter := startReportTask(base, nil, ui.NewTheme(ui.ModeASCII))

	// Invalid tokens MUST fail closed without ever spawning brew.
	invalidCases := [][]string{
		nil,
		{""},
		{"-rf"},
		{"a;b"},
		{"../etc"},
		{"ada-url", ";rm"},
	}
	for _, toks := range invalidCases {
		out, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
			Kind:        ui.TaskUnpin,
			UnpinTokens: toks,
		})
		if out.Err == nil {
			t.Fatalf("expected error for invalid tokens %v, got nil", toks)
		}
	}
	if calls := readFileText(callsLog); calls != "" {
		t.Fatalf("brew must NEVER spawn on invalid tokens, got %q", calls)
	}

	// Valid tokens execute `brew unpin -- ada-url node` with mandatory non-interactive env.
	out, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
		Kind:        ui.TaskUnpin,
		UnpinTokens: []string{"ada-url", "node"},
		StepIDs:     []string{"brew-upgrade"},
	})
	if out.Err != nil {
		t.Fatalf("expected valid unpin to succeed, got %v", out.Err)
	}
	if strings.Join(out.Unpinned, ",") != "ada-url,node" || out.RetryStepID != "brew-upgrade" {
		t.Fatalf("unexpected unpin outcome: %+v", out)
	}
	if calls := readFileText(callsLog); !strings.Contains(calls, "ARGS=unpin -- ada-url node") {
		t.Fatalf("unexpected brew unpin args: %q", calls)
	}
	wantEnv := "HINTS=1 AUTO=1 NONINT=1 ASKPASS=/usr/bin/false"
	if gotEnv := strings.TrimSpace(readFileText(envLog)); gotEnv != wantEnv {
		t.Fatalf("brew unpin env = %q, want %q", gotEnv, wantEnv)
	}

	// Guard against concurrent SendAuth race if called after Done.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		h, err := starter(context.Background(), ui.TaskRequest{Kind: ui.TaskUnpin, UnpinTokens: []string{"jq"}})
		if err != nil {
			return
		}
		for range h.Events {
		}
		<-h.Done
		pw := []byte("secret")
		h.SendAuth(ui.AuthResponse{Password: pw})
		for _, b := range pw {
			if b != 0 {
				t.Errorf("dropped SendAuth password was not zeroed")
			}
		}
	}()
	wg.Wait()
}

func TestTaskRetryInTUIModeNeverCallsWithTTY(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	fakeSudo, _ := writeFakeSudoScript(t, "exit 1")

	// Construct an IsTTY()-true SudoManager via a macOS PTY slave (restoring stdio immediately).
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	defer ptmx.Close()
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCPTYGRANT, 0); e != 0 {
		t.Fatalf("TIOCPTYGRANT: %v", e)
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCPTYUNLK, 0); e != 0 {
		t.Fatalf("TIOCPTYUNLK: %v", e)
	}
	var nameBuf [128]byte
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), syscall.TIOCPTYGNAME, uintptr(unsafe.Pointer(&nameBuf[0]))); e != 0 {
		t.Fatalf("TIOCPTYGNAME: %v", e)
	}
	slave, err := os.OpenFile(string(nameBuf[:bytes.IndexByte(nameBuf[:], 0)]), os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open pty slave: %v", err)
	}
	defer slave.Close()
	origIn, origOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = slave, slave
	sudoMgr := runner.NewSudoManager(cfg.PAMDir, false, false, true)
	os.Stdin, os.Stdout = origIn, origOut
	if !sudoMgr.IsTTY() {
		t.Fatal("expected IsTTY() == true on PTY-backed SudoManager")
	}
	sudoMgr.SetExecPathForTesting(fakeSudo)
	defer sudoMgr.Stop()

	var withTTYCalled, sawInTUI atomic.Bool
	sudoMgr.SetTUIHooks(func() { withTTYCalled.Store(true) }, func() {})

	step := &engine.Step{
		ID:        "custom-retry",
		ShortName: "Custom",
		Name:      "Custom retry step",
		Lane:      state.LaneBrew,
		NeedsSudo: false, // Reach engine.Execute with cold ticket to verify RefreshIfNeeded never calls WithTTY.
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.Sudo != nil && sc.Sudo.InTUIMode() {
				sawInTUI.Store(true)
			}
			if sc.Sudo != nil && sc.Sudo.RefreshIfNeeded(ctx, io.Discard) {
				sc.Fail("expected fail-closed RefreshIfNeeded")
				return
			}
			sc.OK("checked")
		},
	}

	starter := startReportTask(execActionBase{cfg: cfg, store: store, sudoMgr: sudoMgr}, []*engine.Step{step}, ui.NewTheme(ui.ModeASCII))
	out, _, _ := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{
		Kind:    ui.TaskRetry,
		StepIDs: []string{"custom-retry"},
	})
	if out.Err != nil {
		t.Fatalf("TaskRetry err: %v", out.Err)
	}
	if !sawInTUI.Load() {
		t.Fatal("expected SudoManager.InTUIMode() == true inside runTaskRetry")
	}
	if withTTYCalled.Load() {
		t.Fatal("TaskRetry MUST NEVER invoke WithTTY over active alt-screen Bubble Tea")
	}
	if sudoMgr.InTUIMode() {
		t.Fatal("expected runTaskRetry defer to restore SudoManager.InTUIMode() to false")
	}
}

func TestDrainTaskHandleAndHostCtxCancelDuringUpfrontAuth(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	brewBin, _ := writeFakeBrew(t, "exit 0")
	brew := &providers.BrewEnv{Bin: brewBin, Prefix: filepath.Dir(brewBin)}
	// Fake sudo: cold ticket, emits sentinel then blocks waiting for password until EOF.
	fakeSudo, _ := writeFakeSudoScript(t, fmt.Sprintf(`
if [ "$1" = "-n" ]; then exit 1; fi
printf "%s\n" >&2
IFS= read -r _ || exit 1
exit 1
`, runner.SudoAuthSentinel))

	cat := &providers.Brew7Catalog{Casks: map[string]providers.Brew7CaskMeta{"zoom": {Token: "zoom", NeedsSudo: true}}}
	newMgr := func() *runner.SudoManager {
		sm := runner.NewSudoManager(cfg.PAMDir, false, false, true)
		sm.SetExecPathForTesting(fakeSudo)
		return sm
	}

	// 1. drainTaskHandle cancels and unblocks a task waiting in runUpfrontTaskAuth.
	sm1 := newMgr()
	defer sm1.Stop()
	starter := startReportTask(execActionBase{cfg: cfg, store: store, execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), appSys: newStubAppSystem(t, nil), brew: brew, sudoMgr: sm1, catalog: cat}, nil, ui.NewTheme(ui.ModeASCII))
	h1, err := starter(context.Background(), ui.TaskRequest{Kind: ui.TaskAdopt, Targets: []ui.AdoptTarget{{Cask: "zoom"}}})
	if err != nil {
		t.Fatal(err)
	}
	for ev := range h1.Events {
		if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
			break
		}
	}
	drained := make(chan struct{})
	go func() {
		drainTaskHandle(h1)
		close(drained)
	}()
	select {
	case <-drained:
	case <-time.After(4 * time.Second):
		t.Fatal("drainTaskHandle deadlocked while task was waiting in runUpfrontTaskAuth")
	}
	assertLockFree(t, store, "after drainTaskHandle during upfront auth")

	// 2. Cancelling hostCtx unblocks wrapped StartTask even when UI passed context.Background().
	sm2 := newMgr()
	defer sm2.Stop()
	hostCtx, cancelHost := context.WithCancel(context.Background())
	defer cancelHost()
	wrapped := wrapTaskStarterWithHostCtx(hostCtx, startReportTask(execActionBase{cfg: cfg, store: store, execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), appSys: newStubAppSystem(t, nil), brew: brew, sudoMgr: sm2, catalog: cat}, nil, ui.NewTheme(ui.ModeASCII)))
	h2, err := wrapped(context.Background(), ui.TaskRequest{Kind: ui.TaskAdopt, Targets: []ui.AdoptTarget{{Cask: "zoom"}}})
	if err != nil {
		t.Fatal(err)
	}
	for ev := range h2.Events {
		if ev.NeedAuth != nil && ev.NeedAuth.Mode == ui.AuthPassword {
			cancelHost()
			break
		}
	}
	for range h2.Events {
	}
	select {
	case <-h2.Done:
	case <-time.After(4 * time.Second):
		t.Fatal("hostCtx cancel did not unblock task waiting in runUpfrontTaskAuth")
	}
}

func TestPartialBatchUpgradeCancelReconcilesSucceededItems(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	brewPrefix := t.TempDir()
	if err := os.MkdirAll(filepath.Join(brewPrefix, "Cellar", "jq", "1.7"), 0o755); err != nil {
		t.Fatal(err)
	}
	firstDone := filepath.Join(t.TempDir(), "first-done")
	brewBin, _ := writeFakeBrew(t, fmt.Sprintf(`
case "$*" in *--dry-run*) exit 0 ;; esac
mkdir -p %q
if [ ! -f %q ]; then : > %q; exit 0; fi
sleep 5
`, filepath.Join(brewPrefix, "Cellar", "jq", "1.8"), firstDone, firstDone))
	brew := &providers.BrewEnv{Bin: brewBin, Prefix: brewPrefix}

	checkedAt := time.Now().Add(-5 * time.Minute).Truncate(time.Second)
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt: checkedAt, Mode: "prefetch", OutdatedFormulae: []string{"jq", "rg"}, TotalPending: 2,
		Entries: []state.PendingEntry{
			{Kind: "formula", Name: "jq", OldVer: "1.7", Version: "1.8", Cached: true, Installable: true},
			{Kind: "formula", Name: "rg", OldVer: "14.0", Version: "14.1", Cached: true, Installable: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePlan(&state.PrefetchPlan{SchemaVersion: 1, GeneratedAt: checkedAt, Fetched: map[string]bool{"formula:jq": true}}); err != nil {
		t.Fatal(err)
	}

	starter := startReportTask(execActionBase{cfg: cfg, store: store, execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), brew: brew}, nil, ui.NewTheme(ui.ModeASCII))
	handle, err := starter(context.Background(), ui.TaskRequest{
		Kind: ui.TaskUpgrade,
		CachedTargets: []ui.CachedUpgradeTarget{
			{Kind: "formula", Name: "jq"},
			{Kind: "formula", Name: "rg"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range 300 {
			if _, serr := os.Stat(firstDone); serr == nil {
				time.Sleep(40 * time.Millisecond)
				handle.Cancel()
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	for range handle.Events {
	}
	<-handle.Done

	pAfter, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	if pAfter.TotalPending != 1 || len(pAfter.Entries) != 1 || pAfter.Entries[0].Name != "rg" {
		t.Fatalf("expected partial batch cancel to reconcile jq out of pending.json, got total=%d entries=%+v", pAfter.TotalPending, pAfter.Entries)
	}
	if plan, _ := store.LoadPlan(); plan != nil && len(plan.Fetched) > 0 {
		t.Fatalf("expected plan invalidated after partial batch upgrade, got %+v", plan)
	}
}
