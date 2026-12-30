package automate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestIsCloneUnsupportedOutputStrictClassification(t *testing.T) {
	t.Parallel()
	cases := []struct {
		out  string
		want bool
	}{
		{"cp: /Applications/Foo.app: clonefile failed: Operation not supported", true},
		{"cp: clonefile: ENOTSUP", true},
		{"cp: Cross-device link (EXDEV)", true},
		{"cp: /Applications/Foo.app: clonefile failed: No space left on device", false},
		{"cp: clonefile failed: ENOSPC", false},
		{"cp: clonefile failed: Permission denied", false},
		{"cp: clonefile failed: Input/output error", false},
		{"cp: clonefile timed out", false},
		{"cp: clonefile: Disk quota exceeded", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isCloneUnsupportedOutput(tc.out); got != tc.want {
			t.Errorf("isCloneUnsupportedOutput(%q) = %v, want %v", tc.out, got, tc.want)
		}
	}
}

func TestRollbackRecordIDSameMillisecondUniqueness(t *testing.T) {
	origStatfs := statfsFn
	t.Cleanup(func() { statfsFn = origStatfs })
	statfsFn = func(_ string, buf *syscall.Statfs_t) error {
		*buf = makeFakeStatfs(9, 1, "apfs", mntLocal)
		return nil
	}

	tmp := t.TempDir()
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	appDir := filepath.Join(tmp, "Applications")
	appPath := makeTestAppBundle(t, appDir, "Foo.app", "1.0")
	mr := realCopyRunner(nil)

	fixedNow := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	r1, err := BackupCaskCoW(context.Background(), mr, store, filepath.Join(tmp, "brew"), "foo", appPath, "1.0", "2.0", 7, fixedNow)
	if err != nil {
		t.Fatalf("first BackupCaskCoW failed: %v", err)
	}
	r2, err := BackupCaskCoW(context.Background(), mr, store, filepath.Join(tmp, "brew"), "foo", appPath, "1.0", "2.0", 7, fixedNow)
	if err != nil {
		t.Fatalf("second BackupCaskCoW failed: %v", err)
	}
	if r1.ID == r2.ID {
		t.Fatalf("same-ms cask backups collided on ID %q", r1.ID)
	}
	if got := len(store.ListRollbacks()); got != 2 {
		t.Fatalf("expected 2 distinct cask rollback manifests, got %d", got)
	}

	f1 := &state.RollbackRecord{Timestamp: fixedNow, Kind: "formula", Name: "jq", OldVer: "1.7", NewVer: "1.8", Status: "intent"}
	f2 := &state.RollbackRecord{Timestamp: fixedNow, Kind: "formula", Name: "jq", OldVer: "1.7", NewVer: "1.8", Status: "intent"}
	if err := store.SaveRollback(f1); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRollback(f2); err != nil {
		t.Fatal(err)
	}
	if f1.ID == f2.ID {
		t.Fatalf("same-ms formula rollbacks collided on ID %q", f1.ID)
	}
	if got := len(store.ListRollbacks()); got != 4 {
		t.Fatalf("expected 4 distinct rollback manifests, got %d", got)
	}
}

func TestThreePhaseENOSPCFaultInjectionAndRecovery(t *testing.T) {
	origStatfs := statfsFn
	t.Cleanup(func() { statfsFn = origStatfs })
	statfsFn = func(_ string, buf *syscall.Statfs_t) error {
		*buf = makeFakeStatfs(11, 2, "apfs", mntLocal)
		return nil
	}

	tmp := t.TempDir()
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	brewPrefix := filepath.Join(tmp, "homebrew")
	appDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appDir, "Focus.app")
	exePath := filepath.Join(appPath, "Contents", "MacOS", "Focus")
	if err := os.MkdirAll(filepath.Dir(exePath), 0o755); err != nil {
		t.Fatal(err)
	}
	plistData := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>Focus</string>
<key>CFBundleIdentifier</key><string>com.example.focus</string>
<key>CFBundleShortVersionString</key><string>1.0</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(plistData), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\necho v1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 10, 12, 30, 0, 0, time.UTC)
	ds := state.NewDaemonState()
	sc := state.StagedCask{
		Token:   "focus",
		AppName: "Focus.app",
		OldVer:  "1.0",
		NewVer:  "2.0",
	}
	ds.StagedCasks["focus"] = sc

	// Phase 1: Post-preflight ENOSPC during /bin/cp -cRp after partial files are written.
	brewRan := false
	enospcRunner := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		switch spec.Name {
		case "/bin/ps":
			return runner.Result{ExitCode: 0, Output: "100 /usr/sbin/syslogd\n"}
		case "/bin/cp":
			dst := spec.Args[len(spec.Args)-1]
			_ = os.MkdirAll(filepath.Join(dst, "Contents"), 0o755)
			_ = os.WriteFile(filepath.Join(dst, "Contents", "partial"), []byte("x"), 0o644)
			return runner.Result{
				ExitCode: 1,
				Output:   "cp: /Applications/Focus.app: clonefile failed: No space left on device",
			}
		case "/opt/homebrew/bin/brew":
			brewRan = true
			return runner.Result{ExitCode: 0}
		default:
			return runner.Result{ExitCode: 0}
		}
	}}

	applied, rolledBack, err := ApplyStagedCask(context.Background(), enospcRunner, store, brewPrefix, "/opt/homebrew/bin/brew", appDir, sc, 7, ds, now)
	if err == nil || applied || rolledBack {
		t.Fatalf("Phase 1 expected ENOSPC failure before brew: applied=%v rolledBack=%v err=%v", applied, rolledBack, err)
	}
	if errors.Is(err, ErrCoWUnavailable) {
		t.Fatalf("Phase 1 MUST NOT misclassify ENOSPC as ErrCoWUnavailable: %v", err)
	}
	if brewRan {
		t.Fatalf("Phase 1 MUST NOT execute brew upgrade after CoW backup failure")
	}
	if _, statErr := os.Stat(exePath); statErr != nil {
		t.Fatalf("Phase 1 original .app must stay intact: %v", statErr)
	}
	if _, stillStaged := ds.StagedCasks["focus"]; stillStaged {
		t.Fatalf("Phase 1 must evict failed staged cask immediately")
	}
	if q := ds.Quarantine[state.RuleKey("cask", "focus")]; q.FailCount != 1 || q.Quarantined {
		t.Fatalf("Phase 1 expected 1 bounded non-quarantined strike on ENOSPC, got %+v", q)
	}
	if rbs := store.ListRollbacks(); len(rbs) != 0 {
		t.Fatalf("Phase 1 must leave zero rollback manifests, got %d", len(rbs))
	}
	if entries, _ := os.ReadDir(store.RollbacksDir()); len(entries) != 0 {
		t.Fatalf("Phase 1 must leave zero partial cow-* dirs, got %d entries", len(entries))
	}

	// Phase 2 + 3: Disk space recovers; re-stage and apply cleanly, asserting prior strike clears.
	ds.StagedCasks["focus"] = sc
	recoveryRunner := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		switch spec.Name {
		case "/bin/ps":
			return runner.Result{ExitCode: 0, Output: "100 /usr/sbin/syslogd\n"}
		case "/bin/cp":
			dst := spec.Args[len(spec.Args)-1]
			_ = os.MkdirAll(filepath.Join(dst, "Contents", "MacOS"), 0o755)
			_ = os.WriteFile(filepath.Join(dst, "Contents", "Info.plist"), []byte(plistData), 0o644)
			_ = os.WriteFile(filepath.Join(dst, "Contents", "MacOS", "Focus"), []byte("#!/bin/sh\necho v1\n"), 0o755)
			return runner.Result{ExitCode: 0}
		case "/opt/homebrew/bin/brew":
			_ = os.WriteFile(exePath, []byte("#!/bin/sh\necho v2\n"), 0o755)
			return runner.Result{ExitCode: 0}
		case "/usr/bin/codesign":
			return runner.Result{ExitCode: 0, Output: "Identifier=com.example.focus\nTeamIdentifier=ABC1234567\n"}
		case "/usr/sbin/spctl":
			return runner.Result{ExitCode: 0}
		default:
			return runner.Result{ExitCode: 0}
		}
	}}

	applied, rolledBack, err = ApplyStagedCask(context.Background(), recoveryRunner, store, brewPrefix, "/opt/homebrew/bin/brew", appDir, sc, 7, ds, now.Add(time.Minute))
	if err != nil || !applied || rolledBack {
		t.Fatalf("Phase 3 recovery apply failed: applied=%v rolledBack=%v err=%v", applied, rolledBack, err)
	}
	if _, exists := ds.Quarantine[state.RuleKey("cask", "focus")]; exists {
		t.Fatalf("Phase 3 clean apply must clear prior ENOSPC quarantine strike, still have %+v", ds.Quarantine)
	}
	if _, stillStaged := ds.StagedCasks["focus"]; stillStaged {
		t.Fatalf("Phase 3 must evict applied staged cask")
	}
	rbs := store.ListRollbacks()
	if len(rbs) != 1 || rbs[0].Status != "active" {
		t.Fatalf("Phase 3 expected 1 active rollback record, got %+v", rbs)
	}
	if !strings.HasPrefix(rbs[0].ID, "20261210-123100.000-focus-") {
		t.Fatalf("Phase 3 expected random-suffixed RollbackRecord.ID, got %q", rbs[0].ID)
	}
}

func newFaultCaskTx(t *testing.T) (*TxManager, string) {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appDir, "Demo.app")
	writeTxTestApp(t, appPath, "Demo", "com.example.demo", "1.0")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appDir)
	return &TxManager{
		Store:       state.NewStore(filepath.Join(tmp, "state"), tmp, 10, 10),
		BrewPrefix:  filepath.Join(tmp, "brew"),
		DaemonState: state.NewDaemonState(),
		Runner:      realCopyRunner(nil),
		// Newer than the installed 1.0, so forced replacement is allowed.
		LookupCask: func(string) (CaskMeta, bool) { return CaskMeta{Version: "2.0"}, true },
	}, appPath
}

func TestStagedCaskProcessProbeFailureDefers(t *testing.T) {
	for _, ps := range []runner.Result{{ExitCode: 1}, {TimedOut: true}, {Err: syscall.EIO}} {
		tx, app := newFaultCaskTx(t)
		tx.DaemonState.StagedCasks["demo"] = state.StagedCask{Token: "demo", ClosedSince: time.Now()}
		tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			if spec.Name != "/bin/ps" {
				t.Fatalf("unexpected command %s after failed process check", spec.Name)
			}
			return ps
		}}
		res := tx.UpgradeCask(context.Background(), CaskUpgradeReq{
			Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
			CheckRunningBeforeUpgrade: true, RequireCoWBackup: true, EvictStaged: true,
		})
		staged, ok := tx.DaemonState.StagedCasks["demo"]
		if !res.Deferred || res.Err == nil || !ok || !staged.ClosedSince.IsZero() || len(tx.DaemonState.Quarantine) != 0 {
			t.Fatalf("expected deferral with fresh grace period for %+v, got %+v and staged=%+v", ps, res, staged)
		}
	}
}

func TestCaskCancellationDuringBackup(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tx.Runner = realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/bin/cp" {
			cancel()
			return runner.Result{ExitCode: 130, Output: "interrupted"}, true
		}
		return runner.Result{}, false
	})
	res := tx.UpgradeCask(ctx, CaskUpgradeReq{
		Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), RequireCoWBackup: true,
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			t.Fatal("brew ran after canceled backup")
			return "", 0, false
		},
	})
	if !errors.Is(res.Err, context.Canceled) || len(tx.DaemonState.Quarantine) != 0 || len(tx.Store.ListRollbacks()) != 0 || !IsAppBundleIntact(app) {
		t.Fatalf("canceled backup changed app or state: %+v, quarantine=%v", res, tx.DaemonState.Quarantine)
	}
}

func TestInterruptedCaskDoesNotStrikeOrReusePlan(t *testing.T) {
	for _, tc := range []struct {
		name             string
		exit             int
		timedOut, broken bool
		want             error
	}{
		{"interrupted", 130, false, false, context.Canceled},
		{"killed by signal", -1, false, false, context.Canceled},
		{"interrupted after removal", 130, false, true, context.Canceled},
		{"timeout after removal", 0, true, true, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			if err := tx.Store.SavePlan(&state.PrefetchPlan{GeneratedAt: time.Now()}); err != nil {
				t.Fatal(err)
			}
			got := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
				Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0", RequireCoWBackup: true,
				BrewExec: func(context.Context, []string, []string) (string, int, bool) {
					if _, err := tx.Store.LoadPlan(); !os.IsNotExist(err) {
						t.Errorf("cached plan still valid during mutation: %v", err)
					}
					if tc.broken {
						if err := os.Remove(filepath.Join(app, "Contents", "Info.plist")); err != nil {
							t.Fatal(err)
						}
					} else {
						writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
					}
					return "interrupted", tc.exit, tc.timedOut
				},
			})
			if !errors.Is(got.Err, tc.want) || got.Upgraded || got.RolledBack != tc.broken || len(tx.DaemonState.Quarantine) > 0 || !IsAppBundleIntact(app) {
				t.Fatalf("interrupted mutation: %+v, quarantine=%v", got, tx.DaemonState.Quarantine)
			}
			if !tc.broken {
				records := tx.Store.ListRollbacks()
				if len(records) != 1 || records[0].Status != "intent" || records[0].Error == "" {
					t.Fatalf("expected intact interrupted backup kept as intent with error, got %+v", records)
				}
			}
		})
	}
}

func TestInterruptedCaskRestoreFailureIsRetryable(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tx.Runner = realCopyRunner(func(restoreCtx context.Context, spec runner.CmdSpec) (runner.Result, bool) {
		if spec.Name == "/bin/cp" && ctx.Err() != nil {
			if restoreCtx.Err() != nil {
				t.Fatal("restore inherited canceled context")
			}
			return runner.Result{ExitCode: 1, Output: "No space left on device"}, true
		}
		return runner.Result{}, false
	})
	res := tx.UpgradeCask(ctx, CaskUpgradeReq{
		Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), RequireCoWBackup: true,
		OldVer: "1.0", NewVer: "2.0",
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			if err := os.Remove(filepath.Join(app, "Contents", "Info.plist")); err != nil {
				t.Fatal(err)
			}
			cancel()
			return "interrupted", 130, false
		},
	})
	if !errors.Is(res.Err, context.Canceled) || res.RolledBack || !strings.Contains(res.RollbackNote, "No space left") || len(tx.DaemonState.Quarantine) != 0 {
		t.Fatalf("expected cancellation and explicit failed restore without strikes, got %+v", res)
	}
	records := tx.Store.ListRollbacks()
	if len(records) != 1 || records[0].Status != "failed" || IsAppBundleIntact(app) {
		t.Fatalf("expected one retryable backup, got %+v", records)
	}
	if err := os.WriteFile(tx.Store.RulesPath(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	tx.Runner = realCopyRunner(nil)
	retry := tx.Rollback(ctx, RollbackReq{Record: records[0], SnoozeCask: true})
	if retry.Err != nil || !IsAppBundleIntact(app) || retry.SnoozedCask {
		t.Fatalf("retry failed or replaced unreadable rules: %+v", retry)
	}
	if data, err := os.ReadFile(tx.Store.RulesPath()); err != nil || string(data) != "{" {
		t.Fatalf("retry clobbered existing rules: %q, %v", data, err)
	}
}

func TestForcedAdoptionMissingBundleRestoresBackup(t *testing.T) {
	tx, app := newFaultCaskTx(t)
	tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
	res := tx.AdoptCask(context.Background(), AdoptReq{
		Token: "demo", AppName: "Demo.app", AppPath: app, Force: true,
		BrewExec: func(context.Context, []string, []string) (string, int, bool) {
			if err := os.RemoveAll(app); err != nil {
				t.Fatal(err)
			}
			return "", 0, false
		},
	})
	if res.Status != "failed" || !res.RolledBack || !IsAppBundleIntact(app) {
		t.Fatalf("expected missing bundle to trigger recovery: %+v", res)
	}
}

func TestCaskroomFailuresKeepAppAndMetadataTogether(t *testing.T) {
	ctx := context.Background()
	for _, fault := range []string{"backup", "restore", "rename", "rename-without-runner"} {
		t.Run(fault, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			cr := filepath.Join(tx.BrewPrefix, "Caskroom", "demo")
			if err := os.MkdirAll(cr, 0o700); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(cr, "version")
			writeMarker := func(value string) {
				if err := os.WriteFile(marker, []byte(value), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			writeMarker("1.0")
			copier := realCopyRunner(func(_ context.Context, spec runner.CmdSpec) (runner.Result, bool) {
				if spec.Name == "/bin/cp" && strings.Contains(spec.Args[2], "/Caskroom/") {
					if err := os.MkdirAll(spec.Args[3], 0o700); err != nil {
						t.Fatal(err)
					}
					return runner.Result{ExitCode: 1, Output: "No space left on device"}, true
				}
				return runner.Result{}, false
			})
			if fault == "backup" {
				tx.Runner = copier
			}
			rec, err := BackupCaskCoW(ctx, tx.Runner, tx.Store, tx.BrewPrefix, "demo", app, "1.0", "2.0", 7, time.Now())
			if fault == "backup" {
				if err == nil || rec != nil || len(mustReadDir(t, tx.Store.RollbacksDir())) != 0 {
					t.Fatalf("incomplete backup published: %+v, %v", rec, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
			writeMarker("2.0")
			orig := renameFn
			var restoreRunner runner.Runner = copier
			if fault != "restore" {
				restoreRunner = tx.Runner
				if fault == "rename-without-runner" {
					restoreRunner = nil
				}
				t.Cleanup(func() { renameFn = orig })
				renameFn = func(from, to string) error {
					if to == cr && strings.Contains(filepath.Base(from), ".macup-restore-") {
						return syscall.EIO
					}
					return orig(from, to)
				}
			}
			checkVersions := func(want string) {
				t.Helper()
				if data, err := os.ReadFile(marker); err != nil || string(data) != want {
					t.Fatalf("expected Caskroom %s, got %q (%v)", want, data, err)
				}
				if data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist")); err != nil || !strings.Contains(string(data), "<string>"+want+"</string>") {
					t.Fatalf("expected app %s, got %q (%v)", want, data, err)
				}
			}
			if err := RollbackCask(ctx, restoreRunner, tx.Store, tx.BrewPrefix, "", rec, true); err == nil || rec.Status != "intent" {
				t.Fatalf("expected retryable failure, got %v status=%s", err, rec.Status)
			}
			checkVersions("2.0")
			for _, dir := range []string{filepath.Dir(app), filepath.Dir(cr)} {
				for _, entry := range mustReadDir(t, dir) {
					if strings.Contains(entry.Name(), ".macup-") {
						t.Fatalf("orphan stage %s", entry.Name())
					}
				}
			}
			renameFn = orig
			if err := RollbackCask(ctx, tx.Runner, tx.Store, tx.BrewPrefix, "", rec, true); err != nil {
				t.Fatalf("retry failed: %v", err)
			}
			checkVersions("1.0")
		})
	}
}

func TestBundleIntegrityRequiresRunnableFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mode    os.FileMode
		content string
	}{
		{"empty", 0o755, ""},
		{"missing execute bit", 0o644, "Demo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, app := newFaultCaskTx(t)
			exe := filepath.Join(app, "Contents", "MacOS", "Demo")
			if err := os.WriteFile(exe, []byte(tc.content), tc.mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(exe, tc.mode); err != nil {
				t.Fatal(err)
			}
			if IsAppBundleIntact(app) {
				t.Fatal("unusable executable treated as intact")
			}
		})
	}
}

func TestBundleIntegrityRequiresExecutableInsideBundle(t *testing.T) {
	_, app := newFaultCaskTx(t)
	exe := filepath.Join(app, "Contents", "MacOS", "Demo")
	outside := filepath.Join(filepath.Dir(app), "outside")
	if err := os.Rename(exe, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, exe); err != nil {
		t.Fatal(err)
	}
	if IsAppBundleIntact(app) {
		t.Fatal("external executable treated as intact")
	}
	plist := []byte("<plist><dict><key>CFBundleIdentifier</key><string>com.example.demo</string></dict></plist>")
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), plist, 0o644); err != nil {
		t.Fatal(err)
	}
	if IsAppBundleIntact(app) {
		t.Fatal("missing executable declaration treated as intact")
	}
}

func TestUpgradeCaskTransientFailureWithCorruptBundleRestoresWithoutQuarantine(t *testing.T) {
	cases := []struct {
		name           string
		output         string
		netAborted     bool
		wantQuarantine bool
	}{
		{
			name:           "transient network output",
			output:         "curl: (56) Recv failure: Connection reset by peer",
			wantQuarantine: false,
		},
		{
			name:           "network aborted callback",
			output:         "Error: download interrupted",
			netAborted:     true,
			wantQuarantine: false,
		},
		{
			name:           "non-transient checksum failure",
			output:         "Error: SHA256 mismatch",
			wantQuarantine: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			tx.DaemonState.StagedCasks["demo"] = state.StagedCask{Token: "demo", AppName: "Demo.app", OldVer: "1.0", NewVer: "2.0"}
			res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
				Token:            "demo",
				AppName:          "Demo.app",
				AppDir:           filepath.Dir(app),
				OldVer:           "1.0",
				NewVer:           "2.0",
				RequireCoWBackup: true,
				EvictStaged:      true,
				IsNetworkAborted: func() bool { return tc.netAborted },
				BrewExec: func(context.Context, []string, []string) (string, int, bool) {
					if err := os.Remove(filepath.Join(app, "Contents", "Info.plist")); err != nil {
						t.Fatal(err)
					}
					return tc.output, 1, false
				},
			})
			if !res.RolledBack || res.Err == nil || !IsAppBundleIntact(app) {
				t.Fatalf("expected bundle restored via CoW, got %+v intact=%v", res, IsAppBundleIntact(app))
			}
			if _, stillStaged := tx.DaemonState.StagedCasks["demo"]; stillStaged {
				t.Fatal("expected staged cask evicted after failed apply")
			}
			gotQuarantined := tx.DaemonState.IsQuarantined(state.RuleKey("cask", "demo"), "2.0")
			if gotQuarantined != tc.wantQuarantine {
				t.Fatalf("quarantined=%v, want %v (state=%+v)", gotQuarantined, tc.wantQuarantine, tx.DaemonState.Quarantine)
			}
			if !tc.wantQuarantine && len(tx.DaemonState.Quarantine) != 0 {
				t.Fatalf("transient failure must record zero strikes, got %+v", tx.DaemonState.Quarantine)
			}
		})
	}
}

func TestUpgradeCaskEvictsStagedOnSaveRollbackTimeoutAndFailedApply(t *testing.T) {
	t.Run("save rollback error evicts staged", func(t *testing.T) {
		tx, app := newFaultCaskTx(t)
		tx.DaemonState.StagedCasks["demo"] = state.StagedCask{Token: "demo", AppName: "Demo.app", OldVer: "1.0", NewVer: "2.0"}
		rbDir := tx.Store.RollbacksDir()
		if err := os.MkdirAll(rbDir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(rbDir, 0o700) })
		baseCopy := realCopyRunner(nil)
		tx.Runner = &txMockRunner{runFn: func(ctx context.Context, spec runner.CmdSpec) runner.Result {
			res := baseCopy.Run(ctx, spec)
			if spec.Name == "/bin/cp" {
				_ = os.Chmod(rbDir, 0o500)
			}
			return res
		}}
		res := tx.UpgradeCask(t.Context(), CaskUpgradeReq{
			Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
			RequireCoWBackup: true, EvictStaged: true,
			BrewExec: func(context.Context, []string, []string) (string, int, bool) {
				t.Fatal("brew must not run when SaveRollback fails")
				return "", 0, false
			},
		})
		if res.Err == nil {
			t.Fatal("expected SaveRollback error")
		}
		if _, stillStaged := tx.DaemonState.StagedCasks["demo"]; stillStaged {
			t.Fatal("expected staged cask evicted when SaveRollback fails")
		}
	})

	for _, tc := range []struct {
		name      string
		exitCode  int
		timedOut  bool
		cancelCtx bool
		wantEvict bool
	}{
		{"subprocess timeout live ctx evicts", 0, true, false, true},
		{"subprocess signal live ctx evicts", -1, false, false, true},
		{"caller cancelled intact bundle keeps staged", 130, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, app := newFaultCaskTx(t)
			tx.DaemonState.StagedCasks["demo"] = state.StagedCask{Token: "demo", AppName: "Demo.app", OldVer: "1.0", NewVer: "2.0"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			res := tx.UpgradeCask(ctx, CaskUpgradeReq{
				Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
				RequireCoWBackup: true, EvictStaged: true,
				BrewExec: func(context.Context, []string, []string) (string, int, bool) {
					if tc.cancelCtx {
						cancel()
					}
					return "interrupted", tc.exitCode, tc.timedOut
				},
			})
			_, stillStaged := tx.DaemonState.StagedCasks["demo"]
			if res.Err == nil || res.RolledBack || stillStaged == tc.wantEvict || len(tx.DaemonState.Quarantine) != 0 {
				t.Fatalf("res=%+v stillStaged=%v wantEvict=%v quarantine=%+v", res, stillStaged, tc.wantEvict, tx.DaemonState.Quarantine)
			}
		})
	}

	t.Run("failed apply evicts on transient and strikes 1-2 while tracking non-transient strikes", func(t *testing.T) {
		tx, app := newFaultCaskTx(t)
		req := CaskUpgradeReq{
			Token: "demo", AppName: "Demo.app", AppDir: filepath.Dir(app), OldVer: "1.0", NewVer: "2.0",
			RequireCoWBackup: true, EvictStaged: true,
		}
		// Transient failure: evicts staged, records 0 strikes.
		tx.DaemonState.StagedCasks["demo"] = state.StagedCask{Token: "demo", AppName: "Demo.app", OldVer: "1.0", NewVer: "2.0"}
		req.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
			return "curl: (56) Recv failure: Connection reset by peer", 1, false
		}
		res := tx.UpgradeCask(t.Context(), req)
		if res.Err == nil || res.Upgraded {
			t.Fatalf("expected transient failure, got %+v", res)
		}
		if _, stillStaged := tx.DaemonState.StagedCasks["demo"]; stillStaged {
			t.Fatal("transient failure must evict staged cask")
		}
		if len(tx.DaemonState.Quarantine) != 0 {
			t.Fatalf("transient failure must not record strike: %+v", tx.DaemonState.Quarantine)
		}

		// Non-transient failures across 3 full scans: evicts on strikes 1, 2, 3 and quarantines on strike 3.
		req.BrewExec = func(context.Context, []string, []string) (string, int, bool) {
			return "Error: SHA256 mismatch", 1, false
		}
		for strike := 1; strike <= 3; strike++ {
			tx.DaemonState.StagedCasks["demo"] = state.StagedCask{Token: "demo", AppName: "Demo.app", OldVer: "1.0", NewVer: "2.0"}
			res = tx.UpgradeCask(t.Context(), req)
			if res.Err == nil || res.Upgraded {
				t.Fatalf("strike %d expected failure, got %+v", strike, res)
			}
			if _, stillStaged := tx.DaemonState.StagedCasks["demo"]; stillStaged {
				t.Fatalf("strike %d must evict staged cask", strike)
			}
			q := tx.DaemonState.Quarantine[state.RuleKey("cask", "demo")]
			if q.FailCount != strike || q.Quarantined != (strike == 3) {
				t.Fatalf("strike %d quarantine = %+v", strike, q)
			}
		}
	})
}

func TestVerifyReplacementTimeoutAndCancelledIntactKeepsIntent(t *testing.T) {
	t.Run("AdoptCask cancelled during verify skips restore and keeps intent", func(t *testing.T) {
		tx, app := newFaultCaskTx(t)
		tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		brewRan := false
		var verifyBudget time.Duration
		baseCopy := realCopyRunner(nil)
		tx.Runner = &txMockRunner{runFn: func(rctx context.Context, spec runner.CmdSpec) runner.Result {
			if brewRan && spec.Name == "/usr/bin/codesign" {
				if dl, ok := rctx.Deadline(); ok {
					verifyBudget = time.Until(dl)
				}
				cancel()
				return runner.Result{ExitCode: 0}
			}
			return baseCopy.Run(rctx, spec)
		}}
		res := tx.AdoptCask(ctx, AdoptReq{
			Token: "demo", AppName: "Demo.app", AppPath: app, Force: true,
			BrewExec: func(context.Context, []string, []string) (string, int, bool) {
				brewRan = true
				writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
				return "", 0, false
			},
		})
		if res.Status != "failed" || res.RolledBack {
			t.Fatalf("expected unverified failed without rollback, got %+v", res)
		}
		if verifyBudget < 45*time.Second {
			t.Fatalf("verifyReplacement timeout budget = %v, want >= 45s (50s configured)", verifyBudget)
		}
		if gotVer := readBundleVersion(app); gotVer != "2.0" {
			t.Fatalf("expected intact replaced bundle kept (2.0), got %q", gotVer)
		}
		rbs := tx.Store.ListRollbacks()
		if len(rbs) != 1 || rbs[0].Status != "intent" || rbs[0].Error == "" {
			t.Fatalf("expected rollback kept as intent with error, got %+v", rbs)
		}
	})

	t.Run("Migrate cancelled during verify skips restore and keeps intent", func(t *testing.T) {
		tx, app := newFaultCaskTx(t)
		tx.AppSys = &MacAppSystem{Runner: tx.Runner, AppRoots: []string{filepath.Dir(app)}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		brewInstalled := false
		baseCopy := realCopyRunner(nil)
		tx.Runner = &txMockRunner{runFn: func(rctx context.Context, spec runner.CmdSpec) runner.Result {
			if brewInstalled && spec.Name == "/usr/bin/codesign" {
				cancel()
				return runner.Result{ExitCode: 0}
			}
			return baseCopy.Run(rctx, spec)
		}}
		res := tx.Migrate(ctx, MigrateReq{
			OldPkg: "old-demo", Replacement: "new-demo", Kind: "cask",
			OldAppName: "Demo.app", NewAppName: "Demo.app",
			BrewExec: func(_ context.Context, args []string, _ []string) (string, int, bool) {
				if len(args) > 0 && args[0] == "install" {
					brewInstalled = true
					writeTxTestApp(t, app, "Demo", "com.example.demo", "2.0")
				}
				return "", 0, false
			},
		})
		if res.Migrated || res.RolledBack || !errors.Is(res.Err, context.Canceled) {
			t.Fatalf("expected cancelled unverified migrate without rollback, got %+v", res)
		}
		if gotVer := readBundleVersion(app); gotVer != "2.0" {
			t.Fatalf("expected intact replaced bundle kept (2.0), got %q", gotVer)
		}
		rbs := tx.Store.ListRollbacks()
		if len(rbs) != 1 || rbs[0].Status != "intent" || rbs[0].Error == "" {
			t.Fatalf("expected migrate rollback kept as intent with error, got %+v", rbs)
		}
	})
}

func TestFormulaQuarantineRefusesEmptyVersionAndFallsBackToActualVer(t *testing.T) {
	t.Run("failed single formula with empty NewVer records no quarantine", func(t *testing.T) {
		tx, _ := newFaultCaskTx(t)
		res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
			Targets: []FormulaTarget{{Name: "jq", OldVer: "1.7.0", NewVer: ""}},
			BrewExec: func(context.Context, []string, []string) (string, int, bool) {
				return "Error: SHA256 mismatch", 1, false
			},
		})
		if len(res.Outcomes) != 1 || res.Outcomes[0].Upgraded || res.Outcomes[0].Err == nil {
			t.Fatalf("unexpected outcome: %+v", res.Outcomes)
		}
		if len(tx.DaemonState.Quarantine) != 0 {
			t.Fatalf("empty NewVer must not record quarantine: %+v", tx.DaemonState.Quarantine)
		}
	})

	t.Run("verifyUpgradedFormula falls back to actualVer when NewVer is empty", func(t *testing.T) {
		tx, _ := newFaultCaskTx(t)
		oldKeg := filepath.Join(tx.BrewPrefix, "Cellar", "jq", "1.7.0", "bin")
		newKeg := filepath.Join(tx.BrewPrefix, "Cellar", "jq", "1.7.1", "bin")
		if err := os.MkdirAll(oldKeg, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(oldKeg, "jq"), []byte("#!/bin/sh\necho 1.7.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		optDir := filepath.Join(tx.BrewPrefix, "opt")
		if err := os.MkdirAll(optDir, 0o755); err != nil {
			t.Fatal(err)
		}
		optLink := filepath.Join(optDir, "jq")
		if err := os.Symlink("../Cellar/jq/1.7.0", optLink); err != nil {
			t.Fatal(err)
		}
		tx.BrewBin = "/fake/brew"
		tx.Runner = &txMockRunner{runFn: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			if spec.Name == "/fake/brew" && len(spec.Args) > 0 && (spec.Args[0] == "unlink" || spec.Args[0] == "link" || spec.Args[0] == "pin" || spec.Args[0] == "switch") {
				return runner.Result{ExitCode: 0}
			}
			return runner.Result{ExitCode: 1, Output: "dyld[123]: Library not loaded: /opt/homebrew/lib/libmissing.dylib"}
		}}
		res := tx.UpgradeFormulae(t.Context(), FormulaUpgradeReq{
			Targets: []FormulaTarget{{Name: "jq", OldVer: "1.7.0", NewVer: ""}},
			BrewExec: func(context.Context, []string, []string) (string, int, bool) {
				if err := os.MkdirAll(newKeg, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(newKeg, "jq"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				_ = os.Remove(optLink)
				_ = os.Symlink("../Cellar/jq/1.7.1", optLink)
				return "", 0, false
			},
		})
		if len(res.Outcomes) != 1 || res.Outcomes[0].Upgraded || res.Outcomes[0].Err == nil {
			t.Fatalf("expected hard-failure outcome, got %+v", res.Outcomes)
		}
		q := tx.DaemonState.Quarantine[state.RuleKey("formula", "jq")]
		if !q.Quarantined || q.BadVersion != "1.7.1" {
			t.Fatalf("expected quarantine keyed to actualVer 1.7.1, got %+v", q)
		}
	})
}
