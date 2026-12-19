package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type scriptedRunner struct {
	fn    func(spec runner.CmdSpec) runner.Result
	calls []runner.CmdSpec
}

func (s *scriptedRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	s.calls = append(s.calls, spec)
	if s.fn != nil {
		return s.fn(spec)
	}
	return runner.Result{ExitCode: 0}
}

func (s *scriptedRunner) LookPath(name string) (string, error) { return name, nil }
func (s *scriptedRunner) BaseEnv() []string                    { return nil }

func makeReliabilityTestApp(t *testing.T, appPath, execName, bundleID, ver string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(appPath, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>` + execName + `</string>
  <key>CFBundleIdentifier</key><string>` + bundleID + `</string>
  <key>CFBundleShortVersionString</key><string>` + ver + `</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "MacOS", execName), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyCaskGatekeeperRegressionAndTimeouts(t *testing.T) {
	tmp := t.TempDir()
	appPath := filepath.Join(tmp, "Sample.app")
	makeReliabilityTestApp(t, appPath, "Sample", "com.example.sample", "1.2.0")

	t.Run("spctl rejection on previously Gatekeeper-trusted bundle is HardFailure", func(t *testing.T) {
		r := &scriptedRunner{fn: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/sbin/spctl" {
				return runner.Result{ExitCode: 3, Output: "Sample.app: rejected (the code is valid but does not seem to be an app)"}
			}
			return runner.Result{ExitCode: 0}
		}}
		v := VerifyCaskWithIdentity(context.Background(), r, appPath, AppSigInfo{Valid: true, GatekeeperOK: true, BundleID: "com.example.sample"})
		if !v.HardFailure || !strings.Contains(v.FailureReason, "Gatekeeper rejected") {
			t.Fatalf("expected Gatekeeper regression HardFailure, got %+v", v)
		}
	})

	t.Run("spctl rejection on pre-existing unnotarized app warns without HardFailure", func(t *testing.T) {
		r := &scriptedRunner{fn: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/sbin/spctl" {
				return runner.Result{ExitCode: 3, Output: "Sample.app: rejected"}
			}
			return runner.Result{ExitCode: 0}
		}}
		v := VerifyCaskWithIdentity(context.Background(), r, appPath, AppSigInfo{Valid: true, GatekeeperOK: false, BundleID: "com.example.sample"})
		if v.HardFailure {
			t.Fatalf("expected non-hard warning for pre-existing unnotarized app, got %+v", v)
		}
	})

	t.Run("spctl timeout warns without HardFailure", func(t *testing.T) {
		r := &scriptedRunner{fn: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/sbin/spctl" {
				return runner.Result{ExitCode: -1, TimedOut: true}
			}
			return runner.Result{ExitCode: 0}
		}}
		v := VerifyCaskWithIdentity(context.Background(), r, appPath, AppSigInfo{Valid: true, GatekeeperOK: true, BundleID: "com.example.sample"})
		if v.HardFailure {
			t.Fatalf("expected non-hard warning on spctl timeout, got %+v", v)
		}
	})

	t.Run("codesign --verify timeout warns without HardFailure", func(t *testing.T) {
		r := &scriptedRunner{fn: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/bin/codesign" && len(spec.Args) > 0 && spec.Args[0] == "--verify" {
				return runner.Result{ExitCode: -1, TimedOut: true}
			}
			return runner.Result{ExitCode: 0}
		}}
		v := VerifyCaskWithIdentity(context.Background(), r, appPath, AppSigInfo{Valid: true, GatekeeperOK: true, BundleID: "com.example.sample"})
		if v.HardFailure {
			t.Fatalf("expected non-hard warning on codesign timeout (large bundle scanning), got %+v", v)
		}
	})
}

func TestParseRunningAppNamesSkipsPlugInsAndXPCServices(t *testing.T) {
	psOut := strings.Join([]string{
		"/Applications/Discord.app/Contents/MacOS/Discord",
		"/Applications/Slack.app/Contents/PlugIns/SlackWidget.appex/Contents/MacOS/SlackWidget",
		"/Applications/1Password.app/Contents/XPCServices/Helper.xpc/Contents/MacOS/Helper",
		"/Applications/Notes.app/Contents/MacOS/Notes",
	}, "\n")
	got := ParseRunningApps(psOut)
	if !got.IsRunning("Discord.app") || !got.IsRunning("Notes") {
		t.Fatalf("expected Discord.app and Notes.app running, got %+v", got)
	}
	if got.IsRunning("Slack.app") || got.IsRunning("1Password.app") {
		t.Fatalf("expected PlugIns/XPCServices helpers to be ignored, got %+v", got)
	}
}

func TestResolveInstalledCaskPathUsesSymlinkAndMetadataConfig(t *testing.T) {
	tmp := t.TempDir()
	brewPrefix := filepath.Join(tmp, "brew")
	userApps := filepath.Join(tmp, "UserApps")
	plexApp := filepath.Join(userApps, "Plex Media Server.app")
	makeReliabilityTestApp(t, plexApp, "Plex", "com.plexapp.plexmediaserver", "1.43.6")

	// 1. Authoritative Caskroom symlink wins over default /Applications.
	crVer := filepath.Join(brewPrefix, "Caskroom", "plex-media-server", "1.43.6")
	if err := os.MkdirAll(crVer, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(plexApp, filepath.Join(crVer, "Plex Media Server.app")); err != nil {
		t.Fatal(err)
	}
	dir, path := ResolveInstalledCaskPath(brewPrefix, "plex-media-server", "Plex Media Server.app", "")
	if dir != userApps || path != plexApp {
		t.Fatalf("expected (%q, %q) from Caskroom symlink, got (%q, %q)", userApps, plexApp, dir, path)
	}

	// 2. Falls back to .metadata/config.json explicit.appdir when symlink is absent.
	metaApps := filepath.Join(tmp, "MetaApps")
	metaApp := filepath.Join(metaApps, "MetaApp.app")
	makeReliabilityTestApp(t, metaApp, "MetaApp", "com.example.meta", "1.0")
	metaDir := filepath.Join(brewPrefix, "Caskroom", "metaapp", ".metadata")
	if err := os.MkdirAll(metaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgJSON := `{"explicit":{"appdir":"` + metaApps + `"}}`
	if err := os.WriteFile(filepath.Join(metaDir, "config.json"), []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	dir2, path2 := ResolveInstalledCaskPath(brewPrefix, "metaapp", "MetaApp.app", "")
	if dir2 != metaApps || path2 != metaApp {
		t.Fatalf("expected (%q, %q) from metadata config.json, got (%q, %q)", metaApps, metaApp, dir2, path2)
	}
}

func TestApplyStagedCaskOnDiskDowngradeSkipReopenDeferAndLatestExclusion(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	appsDir := filepath.Join(tmp, "Applications")
	appPath := filepath.Join(appsDir, "SelfUp.app")
	makeReliabilityTestApp(t, appPath, "SelfUp", "com.example.selfup", "2.5.0")

	// SyncStagedFromDeferred must skip :latest casks.
	ds := state.NewDaemonState()
	SyncStagedFromDeferred(ds, []state.DeferredCask{
		{Cask: "rolling-app", Kind: "cask", AppName: "Rolling", New: "latest", SafeAutoApply: true, Cached: true},
		{Cask: "selfup", Kind: "cask", AppName: "SelfUp", Old: "1.0.0", New: "2.4.0", SafeAutoApply: true, Cached: true},
	}, time.Now(), nil, nil)
	if _, ok := ds.StagedCasks["rolling-app"]; ok {
		t.Fatalf("expected :latest cask to be excluded from StagedCasks")
	}
	if _, ok := ds.StagedCasks["selfup"]; !ok {
		t.Fatalf("expected normal versioned cask to be staged")
	}

	// 1. On-disk 2.5.0 >= staged NewVer 2.4.0 -> must skip without running brew and evict StagedCasks.
	r := &scriptedRunner{}
	applied, rb, err := ApplyStagedCask(context.Background(), r, store, filepath.Join(tmp, "brew"), "/usr/bin/brew", appsDir, ds.StagedCasks["selfup"], 7, ds, time.Now())
	if applied || rb || err == nil || !strings.Contains(err.Error(), "avoid downgrade") {
		t.Fatalf("expected downgrade skip error, got applied=%v rb=%v err=%v", applied, rb, err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("expected zero subprocesses when skipping on-disk newer bundle, got %+v", r.calls)
	}
	if _, exists := ds.StagedCasks["selfup"]; exists {
		t.Fatalf("expected already-current staged cask to be evicted from StagedCasks")
	}

	// 2. When staged NewVer is newer (3.0.0) but app reopened right before apply -> defer & reset ClosedSince.
	ds.StagedCasks["selfup"] = state.StagedCask{
		Token:       "selfup",
		AppName:     "SelfUp.app",
		OldVer:      "2.5.0",
		NewVer:      "3.0.0",
		SafeAuto:    true,
		ClosedSince: time.Now().Add(-10 * time.Minute),
	}
	r2 := &scriptedRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/ps" {
			return runner.Result{ExitCode: 0, Output: appPath + "/Contents/MacOS/SelfUp\n"}
		}
		return runner.Result{ExitCode: 0}
	}}
	applied2, rb2, err2 := ApplyStagedCask(context.Background(), r2, store, filepath.Join(tmp, "brew"), "/usr/bin/brew", appsDir, ds.StagedCasks["selfup"], 7, ds, time.Now())
	if applied2 || rb2 || err2 == nil || !strings.Contains(err2.Error(), "reopened") {
		t.Fatalf("expected reopened-before-apply deferral, got applied=%v rb=%v err=%v", applied2, rb2, err2)
	}
	if !ds.StagedCasks["selfup"].ClosedSince.IsZero() {
		t.Fatalf("expected ClosedSince reset to zero when reopened mid-tick")
	}
}

func TestApplyStagedCaskEvictsVanishedAppWithoutLoop(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	appsDir := filepath.Join(tmp, "Applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	ds := state.NewDaemonState()
	sc := state.StagedCask{Token: "trashed", AppName: "Trashed.app", OldVer: "1.0", NewVer: "2.0", SafeAuto: true}
	ds.StagedCasks["trashed"] = sc

	r := &scriptedRunner{}
	applied, rb, err := ApplyStagedCask(context.Background(), r, store, filepath.Join(tmp, "brew"), "/usr/bin/brew", appsDir, sc, 7, ds, time.Now())
	if applied || rb || err == nil {
		t.Fatalf("expected failure for missing app, got applied=%v rb=%v err=%v", applied, rb, err)
	}
	if _, exists := ds.StagedCasks["trashed"]; exists {
		t.Fatalf("expected vanished app evicted immediately from StagedCasks (no 15m wake loop)")
	}
	if len(r.calls) != 0 {
		t.Fatalf("expected zero subprocesses for vanished app, got %+v", r.calls)
	}
	if len(ds.Quarantine) != 0 {
		t.Fatalf("expected zero quarantine strikes for vanished app, got %+v", ds.Quarantine)
	}
}

func TestVerifyCaskCancelledContextDoesNotHardFailOrQuarantine(t *testing.T) {
	tmp := t.TempDir()
	appPath := filepath.Join(tmp, "Sample.app")
	makeReliabilityTestApp(t, appPath, "Sample", "com.example.sample", "1.2.0")

	ctx, cancel := context.WithCancel(context.Background())
	r := &scriptedRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/usr/bin/codesign" {
			cancel()
			return runner.Result{ExitCode: -1, Output: "signal: killed"}
		}
		return runner.Result{ExitCode: 0}
	}}
	v := VerifyCaskWithIdentity(ctx, r, appPath, AppSigInfo{Valid: true, GatekeeperOK: true, TeamID: "TEAM123", BundleID: "com.example.sample"})
	if v.HardFailure {
		t.Fatalf("cancelled ctx (Ctrl+C) during codesign must NOT trigger HardFailure/quarantine, got %+v", v)
	}
}
