package providers

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestEcosystemHardeningContracts(t *testing.T) {
	ctx := context.Background()

	t.Run("pdm-global-flag-order", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		pdmBin := filepath.Join(home, ".local", "bin", "pdm")
		mkExec(t, pdmBin)
		calls := 0
		r := fnRunner("pdm", pdmBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				calls++
				if calls == 1 {
					return runner.Result{Output: "PDM, version 2.21.0\n"}
				}
				return runner.Result{Output: "PDM, version 2.22.0\n"}
			}
			return runner.Result{}
		})
		st := findStepByID(t, pythonEcosystemSteps(nil), "pdm")
		sr := execStep(t, st, r, false)
		if sr.Status != state.StatusOK || len(sr.Changes) != 1 || sr.Changes[0].Display != "2.21.0 -> 2.22.0" {
			t.Fatalf("unexpected pdm result: status=%s changes=%+v", sr.Status, sr.Changes)
		}
		specs := r.recordedSpecs()
		if len(specs) != 3 || !reflect.DeepEqual(specs[1].Args, []string{"--non-interactive", "self", "update"}) {
			t.Fatalf("pdm must put --non-interactive before self update, got %+v", specs)
		}
	})

	t.Run("vim-plug-sync-and-e492-guard", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		mkFile(t, filepath.Join(home, ".local", "share", "nvim", "site", "autoload", "plug.vim"), `" plug`, 0o644)
		nvimBin := filepath.Join(home, "bin", "nvim")
		mkExec(t, nvimBin)

		okR := binRunner("nvim", nvimBin)
		sr := execStep(t, vimPlugStep(), okR, false)
		if sr.Status != state.StatusOK {
			t.Fatalf("vim-plug ok run failed: %+v", sr)
		}
		if specs := okR.recordedSpecs(); len(specs) != 1 || !reflect.DeepEqual(specs[0].Args, []string{"--headless", "+PlugUpdate --sync", "+qall"}) {
			t.Fatalf("vim-plug must pass +PlugUpdate --sync, got %+v", specs)
		}

		e492R := fnRunner("nvim", nvimBin, func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "E492: Not an editor command: PlugUpdate --sync\n", ExitCode: 0}
		})
		sr2 := execStep(t, vimPlugStep(), e492R, false)
		if sr2.Status != state.StatusWarn {
			t.Fatalf("vim-plug must warn on E492 even with exit 0, got status=%s summary=%q", sr2.Status, sr2.Summary)
		}
	})

	t.Run("helm-empty-repositories-yaml-stays-dormant", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		helmBin := filepath.Join(home, "bin", "helm")
		mkExec(t, helmBin)
		repoFile := filepath.Join(home, "helm-repos.yaml")
		mkFile(t, repoFile, "apiVersion: \"\"\nrepositories: []\n", 0o644)
		t.Setenv("HELM_REPOSITORY_CONFIG", repoFile)

		st := findStepByID(t, devopsEcosystemSteps(nil), "helm-plugins")
		if st.Detect(ctx, binRunner("helm", helmBin), cfg) {
			t.Fatal("helm-plugins must stay dormant when repositories.yaml has no url entries")
		}
		mkFile(t, repoFile, "repositories:\n- name: bitnami\n  url: https://charts.bitnami.com/bitnami\n", 0o644)
		if !st.Detect(ctx, binRunner("helm", helmBin), cfg) {
			t.Fatal("helm-plugins must activate when repositories.yaml defines a repo url")
		}
	})

	t.Run("ruby-gems-rejects-rbenv-system-version", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		rbenvRoot := filepath.Join(home, ".rbenv")
		gemShim := filepath.Join(rbenvRoot, "shims", "gem")
		mkExec(t, gemShim)
		mkDir(t, filepath.Join(rbenvRoot, "versions", "3.4.1"))
		mkFile(t, filepath.Join(rbenvRoot, "version"), "system\n", 0o644)

		st := findStepByID(t, jvmAndRubyEcosystemSteps(nil), "ruby-gems")
		if st.Detect(ctx, binRunner("gem", gemShim), cfg) {
			t.Fatal("ruby-gems must reject rbenv shim when global rbenv version is 'system'")
		}
		mkFile(t, filepath.Join(rbenvRoot, "version"), "3.4.1\n", 0o644)
		if !st.Detect(ctx, binRunner("gem", gemShim), cfg) {
			t.Fatal("ruby-gems must activate when rbenv version points to an installed user Ruby")
		}
	})

	t.Run("chezmoi-no-tty-and-nix-experimental-flags", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		chezBin := filepath.Join(home, ".local", "bin", "chezmoi")
		mkExec(t, chezBin)
		cCalls := 0
		chezR := fnRunner("chezmoi", chezBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				cCalls++
				if cCalls == 1 {
					return runner.Result{Output: "chezmoi version v2.58.0, commit abc, built at 2026-01-01\n"}
				}
				return runner.Result{Output: "chezmoi version v2.59.1, commit def, built at 2026-02-01\n"}
			}
			return runner.Result{}
		})
		csr := execStep(t, findStepByID(t, devopsEcosystemSteps(nil), "chezmoi-self"), chezR, false)
		if csr.Status != state.StatusOK || len(csr.Changes) != 1 || csr.Changes[0].Display != "v2.58.0 -> v2.59.1" {
			t.Fatalf("unexpected chezmoi change: status=%s changes=%+v", csr.Status, csr.Changes)
		}
		if specs := chezR.recordedSpecs(); len(specs) != 3 || !reflect.DeepEqual(specs[1].Args, []string{"upgrade", "--no-tty"}) {
			t.Fatalf("chezmoi must pass upgrade --no-tty, got %+v", specs)
		}

		nixBin := filepath.Join(home, ".nix-profile", "bin", "nix")
		mkExec(t, nixBin)
		mkFile(t, filepath.Join(home, ".nix-profile", "manifest.json"), `{"elements":{"ripgrep":{}}}`, 0o644)
		nixR := binRunner("nix", nixBin)
		nsr := execStep(t, findStepByID(t, devopsEcosystemSteps(nil), "nix-profile"), nixR, false)
		if nsr.Status != state.StatusOK {
			t.Fatalf("nix-profile failed: %+v", nsr)
		}
		wantNix := []string{"--extra-experimental-features", "nix-command flakes", "--option", "accept-flake-config", "false", "profile", "upgrade", "--all"}
		if specs := nixR.recordedSpecs(); len(specs) != 1 || !reflect.DeepEqual(specs[0].Args, wantNix) {
			t.Fatalf("nix-profile args = %+v, want %v", specs, wantNix)
		}
	})

	t.Run("sdkman-ignores-broadcast-and-mise-dryrun-warns-on-error", func(t *testing.T) {
		broadcast := "==== BROADCAST =================================================================\n" +
			"* 2026-11-30: Java 21 -> 22 is now available on SDKMAN!\n" +
			"================================================================================\n" +
			"Available:\n" +
			"gradle (8.10 -> 8.11)\n"
		got := ParseSDKManOutdated(broadcast)
		if len(got) != 1 || got[0].Candidate != "gradle" || got[0].Old != "8.10" || got[0].New != "8.11" {
			t.Fatalf("ParseSDKManOutdated must ignore broadcast lines, got %+v", got)
		}

		home := isolateEcosystemEnv(t)
		miseBin := filepath.Join(home, "bin", "mise")
		mkExec(t, miseBin)
		mkFile(t, filepath.Join(home, ".config", "mise", "config.toml"), "[tools]\n", 0o644)
		miseR := fnRunner("mise", miseBin, func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "error: offline", ExitCode: 1}
		})
		msr := execStep(t, findStepByID(t, autoDiscoveredEcosystemSteps(nil), "mise"), miseR, true)
		if msr.Status != state.StatusWarn || !strings.Contains(msr.Summary, "check failed") {
			t.Fatalf("mise dry-run must warn on non-zero exit, got status=%s summary=%q", msr.Status, msr.Summary)
		}
	})

	t.Run("uv-python-real-install-output-and-dir-diff", func(t *testing.T) {
		realOut := "Downloading cpython-3.10.22-macos-aarch64-none (download) (24.6MiB)\n" +
			" Downloaded cpython-3.10.22-macos-aarch64-none (download)\n" +
			"Installed Python 3.10.22 in 4.79s\n" +
			" + cpython-3.10.22-macos-aarch64-none\n"
		parsed := ParseUVPythonUpgrades(realOut)
		if len(parsed) != 1 || parsed[0].New != "3.10.22" || parsed[0].Name != "Python 3.10" {
			t.Fatalf("ParseUVPythonUpgrades missed real uv output: %+v", parsed)
		}

		home := isolateEcosystemEnv(t)
		pyDir := filepath.Join(home, ".local", "share", "uv", "python")
		mkDir(t, filepath.Join(pyDir, "cpython-3.10.20-macos-aarch64-none"))
		brewPrefix := filepath.Join(home, "brew")
		uvBin := filepath.Join(brewPrefix, "bin", "uv")
		mkExec(t, uvBin)
		brew := &BrewEnv{Bin: filepath.Join(brewPrefix, "bin", "brew"), Prefix: brewPrefix}

		r := fnRunner("uv", uvBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 2 && spec.Args[0] == "python" && spec.Args[1] == "upgrade" {
				mkDir(t, filepath.Join(pyDir, "cpython-3.10.22-macos-aarch64-none"))
				return runner.Result{Output: realOut}
			}
			return runner.Result{Output: "uv 0.13.10\n"}
		})
		sr := execStep(t, findStepByID(t, pythonEcosystemSteps(brew), "uv-python"), r, false)
		if sr.Status != state.StatusOK || len(sr.Changes) != 1 || sr.Changes[0].Display != "Python 3.10 3.10.20 -> 3.10.22" {
			t.Fatalf("uv-python must capture exact dir diff 3.10.20 -> 3.10.22, got status=%s changes=%+v summary=%q", sr.Status, sr.Changes, sr.Summary)
		}
	})
}

func TestParseDeduplicationOnMergedRetryStdout(t *testing.T) {
	t.Run("ParseCargoUpdates", func(t *testing.T) {
		merged := strings.Join([]string{
			"Package      Installed  Latest  Needs update",
			"ripgrep      v14.0.0    v14.1.0 Yes",
			"cargo-watch  v8.5.0     v8.5.2  Yes",
			"bat          v0.24.0    v0.24.0 No",
			"Package      Installed  Latest  Needs update",
			"ripgrep      v14.0.0    v14.1.0 Yes",
			"fd-find      v10.1.0    v10.2.0 Yes",
			"cargo-watch  v8.5.1     v8.5.2  Yes",
		}, "\n")
		got := ParseCargoUpdates(merged)
		want := []state.Change{
			{Group: "Cargo crates", Name: "ripgrep", Old: "14.0.0", New: "14.1.0"},
			{Group: "Cargo crates", Name: "cargo-watch", Old: "8.5.0", New: "8.5.2"},
			{Group: "Cargo crates", Name: "fd-find", Old: "10.1.0", New: "10.2.0"},
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ParseCargoUpdates deduplication mismatch:\n got: %+v\nwant: %+v", got, want)
		}
	})

	t.Run("ParseMacOSUpdates", func(t *testing.T) {
		merged := strings.Join([]string{
			"Software Update found the following new or updated software:",
			"* Label: Command Line Tools for Xcode-16.2",
			"\tTitle: Command Line Tools for Xcode, Version: 16.2, Size: 500000KiB, Recommended: YES,",
			"* Label: macOS Sequoia 15.4-24E248",
			"\tTitle: macOS Sequoia 15.4, Version: 15.4, Size: 2000000KiB, Recommended: YES, Action: restart,",
			"\tTitle: Safari, Version: 18.4, Size: 100000KiB, Recommended: YES,",
			"Software Update found the following new or updated software:",
			"* Label: Command Line Tools for Xcode-16.2",
			"\tTitle: Command Line Tools for Xcode, Version: 16.2, Size: 500000KiB, Recommended: YES,",
			"* Label: macOS Sequoia 15.4-24E248",
			"\tTitle: macOS Sequoia 15.4, Version: 15.4, Size: 2000000KiB, Recommended: YES, Action: restart,",
			"\tTitle: Safari, Version: 18.4, Size: 100000KiB, Recommended: YES,",
		}, "\n")
		got := ParseMacOSUpdates(merged)
		if len(got) != 3 {
			t.Fatalf("ParseMacOSUpdates expected 3 deduplicated entries, got %d: %+v", len(got), got)
		}
		if got[0].Label != "Command Line Tools for Xcode-16.2" || !got[0].IsCLT {
			t.Errorf("got[0] = %+v, want CLT update", got[0])
		}
		if got[1].Label != "macOS Sequoia 15.4-24E248" || !got[1].Restart {
			t.Errorf("got[1] = %+v, want Sequoia restart update", got[1])
		}
		if got[2].Label != "" || got[2].Name != "Safari" || got[2].Version != "18.4" {
			t.Errorf("got[2] = %+v, want label-less Safari 18.4", got[2])
		}
	})
}

func TestAppsAuditOfflineSkipsRemoteFeedsPreservesLocalScan(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AuditUnmanagedApps = true
	cfg.CheckSparkleUpdates = true

	appPlist := filepath.Join(home, "Applications", "MacupOfflineAuditTest.app", "Contents", "Info.plist")
	mkFile(t, appPlist, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
  <key>CFBundleIdentifier</key><string>com.example.macup.offlineaudit</string>
  <key>CFBundleShortVersionString</key><string>1.2.3</string>
  <key>SUFeedURL</key><string>https://example.com/sparkle/appcast.xml</string>
</dict></plist>`, 0o644)

	shared := engine.NewSharedState()
	shared.SetNetworkAborted(false)

	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{appsAuditStep(&BrewEnv{Prefix: filepath.Join(home, "brew")})},
		Config: cfg,
		Runner: binRunner("", ""),
		Shared: shared,
	})
	sr := rec.Steps[0]
	// Skipped feeds must not read as "this app is current".
	if sr.Scan == nil || sr.Scan.State != state.SourceFailed {
		t.Errorf("scan = %+v, want failed", sr.Scan)
	}

	foundNote := false
	for _, n := range sr.Notes {
		if strings.Contains(n, "Skipped remote Sparkle/Electron feed checks") {
			foundNote = true
			break
		}
	}
	if !foundNote {
		t.Fatalf("expected offline skipped-feeds note, got notes=%v summary=%q", sr.Notes, sr.Summary)
	}
	if !strings.Contains(sr.Summary, " (offline)") {
		t.Errorf("expected headline to end with (offline), got %q", sr.Summary)
	}

	var foundApp *state.UnmanagedApp
	for _, a := range shared.GetUnmanagedApps() {
		if a.Name == "MacupOfflineAuditTest" {
			cp := a
			foundApp = &cp
			break
		}
	}
	if foundApp == nil {
		t.Fatalf("expected local MacupOfflineAuditTest in Shared.GetUnmanagedApps(), got %d apps", len(shared.GetUnmanagedApps()))
	}
	if foundApp.BundleID != "com.example.macup.offlineaudit" || foundApp.Version != "1.2.3" || foundApp.Latest != "" {
		t.Errorf("unexpected offline app metadata (must skip remote Sparkle check): %+v", foundApp)
	}
	if _, err := os.Stat(filepath.Join(cfg.StateDir, "cache", "feeds.json")); err == nil {
		t.Errorf("feeds.json must not be written when checkSparkle is disabled offline")
	}
}

func makeFakeVersionedGoBinary(t *testing.T, dst string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("read test executable: %v", err)
	}
	magic := bytes.Join([][]byte{{0xff}, []byte(" Go buildinf:")}, nil)
	baseIdx := bytes.Index(data, magic)
	if baseIdx < 0 {
		t.Fatal("test executable missing Go buildinfo magic")
	}
	needle := bytes.Join([][]byte{[]byte("\t("), []byte("devel)\t")}, nil)
	repl := []byte("\tv1.2.34\t")
	relIdx := bytes.Index(data[baseIdx:], needle)
	if relIdx < 0 {
		t.Fatal("test executable missing buildinfo devel marker")
	}
	patched := append([]byte(nil), data...)
	copy(patched[baseIdx+relIdx:], repl)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(dst), err)
	}
	if err := os.WriteFile(dst, patched, 0o755); err != nil {
		t.Fatalf("write fake go tool: %v", err)
	}
	info, ok := ReadGoBinaryInfo(filepath.Base(dst), dst)
	if !ok || info.Version != "v1.2.34" {
		t.Fatalf("ReadGoBinaryInfo on patched binary failed: ok=%v info=%+v", ok, info)
	}
}

func TestDirectHTTPShortCircuitWhenNetworkAborted(t *testing.T) {
	var httpCalls atomic.Int32
	denyFeeds := runner.NewFeedClient(runner.FeedClientOptions{
		ReadOnly: true,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			httpCalls.Add(1)
			return nil, errors.New("unexpected remote HTTP call: " + req.URL.String())
		})},
	})

	runAborted := func(t *testing.T, step *engine.Step, cfg *config.Config, r runner.Runner, dryRun, captive bool) state.StepRecord {
		t.Helper()
		shared := engine.NewSharedState()
		shared.SetNetworkAborted(captive)
		return engine.Execute(context.Background(), engine.Options{
			Steps:  []*engine.Step{step},
			Config: cfg,
			Runner: r,
			Feeds:  denyFeeds,
			Shared: shared,
			DryRun: dryRun,
		}).Steps[0]
	}

	assertFastFailNet := func(t *testing.T, name string, sr state.StepRecord) {
		t.Helper()
		if httpCalls.Load() != 0 {
			t.Fatalf("%s made %d remote HTTP calls when NetworkAborted was set", name, httpCalls.Load())
		}
		if sr.Status != state.StatusWarn || len(sr.Problems) == 0 || sr.Problems[0].Category != "network" {
			t.Fatalf("%s expected network-categorized warning, got status=%s problems=%+v summary=%q", name, sr.Status, sr.Problems, sr.Summary)
		}
	}

	t.Run("nvm", func(t *testing.T) {
		httpCalls.Store(0)
		home := isolateEcosystemEnv(t)
		nvmDir := filepath.Join(home, ".nvm")
		mkFile(t, filepath.Join(nvmDir, "nvm.sh"), "#!/bin/bash\n", 0o644)
		mkFile(t, filepath.Join(nvmDir, "alias", "default"), "v22.14.0\n", 0o644)
		mkExec(t, filepath.Join(nvmDir, "versions", "node", "v22.14.0", "bin", "node"))
		cfg := testIsolatedConfig(t)
		cfg.NVMDir = nvmDir
		r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
			t.Errorf("nvm must not spawn bash when NetworkAborted, got %+v", spec)
			return runner.Result{ExitCode: 1}
		})
		sr := runAborted(t, nvmStep(), cfg, r, false, false)
		assertFastFailNet(t, "nvm", sr)
		if !strings.Contains(sr.Summary, "v22.14.0") {
			t.Errorf("nvm headline should retain local version v22.14.0, got %q", sr.Summary)
		}
	})

	t.Run("fnm", func(t *testing.T) {
		httpCalls.Store(0)
		home := isolateEcosystemEnv(t)
		fnmBin := filepath.Join(home, "bin", "fnm")
		mkExec(t, fnmBin)
		r := fnRunner("fnm", fnmBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "current" {
				return runner.Result{Output: "v22.14.0\n", Stdout: "v22.14.0\n"}
			}
			t.Errorf("fnm must not run remote command when NetworkAborted, got %+v", spec)
			return runner.Result{ExitCode: 1}
		})
		sr := runAborted(t, fnmStep(), testIsolatedConfig(t), r, false, false)
		assertFastFailNet(t, "fnm", sr)
		if len(r.recordedSpecs()) != 1 {
			t.Errorf("fnm expected only 1 local current probe, got %d", len(r.recordedSpecs()))
		}
	})

	t.Run("brew-npm", func(t *testing.T) {
		httpCalls.Store(0)
		home := isolateEcosystemEnv(t)
		brewPrefix := filepath.Join(home, "brew")
		brewNPM := filepath.Join(brewPrefix, "bin", "npm")
		mkExec(t, brewNPM)
		brew := &BrewEnv{Prefix: brewPrefix, NPM: brewNPM}
		r := fnRunner("npm", brewNPM, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "-v" {
				return runner.Result{Output: "11.1.0\n", Stdout: "11.1.0\n"}
			}
			t.Errorf("brew-npm must not invoke npm view/install when NetworkAborted, got %+v", spec)
			return runner.Result{ExitCode: 1}
		})
		sr := runAborted(t, brewNPMStep(brew), testIsolatedConfig(t), r, false, false)
		assertFastFailNet(t, "brew-npm", sr)
		if len(r.recordedSpecs()) != 1 {
			t.Errorf("brew-npm expected only 1 local npm -v probe, got %d", len(r.recordedSpecs()))
		}
	})

	t.Run("claude-code-npm", func(t *testing.T) {
		httpCalls.Store(0)
		home := isolateEcosystemEnv(t)
		brewPrefix := filepath.Join(home, "brew")
		brewNPM := filepath.Join(brewPrefix, "bin", "npm")
		brewClaude := filepath.Join(brewPrefix, "bin", "claude")
		mkExec(t, brewNPM)
		mkExec(t, brewClaude)
		brew := &BrewEnv{Prefix: brewPrefix, NPM: brewNPM, Claude: brewClaude}

		rOK := fnRunner("claude", brewClaude, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				return runner.Result{Output: "2.1.50 (Claude Code)\n", Stdout: "2.1.50 (Claude Code)\n"}
			}
			t.Errorf("claude-code npm path must not run npm view/install when NetworkAborted, got %+v", spec)
			return runner.Result{ExitCode: 1}
		})
		sr := runAborted(t, claudeStep(brew), testIsolatedConfig(t), rOK, false, false)
		assertFastFailNet(t, "claude-code", sr)
		if !strings.Contains(sr.Problems[0].Message, "2.1.50") || len(rOK.recordedSpecs()) != 1 {
			t.Errorf("unexpected claude-code healthy offline result: msg=%q specs=%d", sr.Problems[0].Message, len(rOK.recordedSpecs()))
		}

		rBroken := fnRunner("claude", brewClaude, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				return runner.Result{ExitCode: 1}
			}
			t.Errorf("broken claude-code npm path must not run npm view when NetworkAborted, got %+v", spec)
			return runner.Result{ExitCode: 1}
		})
		srBroken := runAborted(t, claudeStep(brew), testIsolatedConfig(t), rBroken, false, true)
		assertFastFailNet(t, "claude-code-broken", srBroken)
		if !strings.Contains(srBroken.Problems[0].Message, "broken") || !strings.Contains(srBroken.Problems[0].Message, "captive portal") {
			t.Errorf("expected broken + captive portal warning, got %q", srBroken.Problems[0].Message)
		}
	})

	t.Run("go-tools-dry-run-local-and-live-fast-fail", func(t *testing.T) {
		httpCalls.Store(0)
		home := isolateEcosystemEnv(t)
		gobin := filepath.Join(home, "go", "bin")
		goBin := filepath.Join(home, "bin", "go")
		mkExec(t, goBin)
		makeFakeVersionedGoBinary(t, filepath.Join(gobin, "mytool"))
		t.Setenv("GOBIN", gobin)

		cfg := testIsolatedConfig(t)
		cfg.UpdateGoTools = true
		r := fnRunner("go", goBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) >= 2 && spec.Args[0] == "env" && spec.Args[1] == "-json" {
				return runner.Result{Output: `{"GOBIN":"` + gobin + `","GOPROXY":"https://proxy.golang.org,direct"}`}
			}
			t.Errorf("go-tools must not invoke go install when NetworkAborted or dry-run, got %+v", spec)
			return runner.Result{ExitCode: 1}
		})

		// Dry-run stays 100% local and succeeds even when NetworkAborted is set.
		drySR := runAborted(t, goToolsStep(), cfg, r, true, false)
		if httpCalls.Load() != 0 || drySR.Status != state.StatusOK || len(drySR.Problems) != 0 || !strings.Contains(drySR.Summary, "1 discovered (dry-run)") {
			t.Fatalf("go-tools dry-run must succeed locally when NetworkAborted, got status=%s problems=%+v summary=%q http=%d",
				drySR.Status, drySR.Problems, drySR.Summary, httpCalls.Load())
		}

		// Live run fast-fails with network category and 0 remote proxy calls.
		liveSR := runAborted(t, goToolsStep(), cfg, r, false, false)
		assertFastFailNet(t, "go-tools", liveSR)
	})
}

func TestEditorExtensionsDisableStallAndSDKManStdinNonRetry(t *testing.T) {
	t.Run("editor-extensions-sets-disable-stall", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		cfg.UpdateEditorExtensions = true
		codeBin := filepath.Join(home, "bin", "code")
		mkExec(t, codeBin)
		mkFile(t, filepath.Join(home, ".vscode", "extensions", "extensions.json"),
			`[{"identifier":{"id":"ms-python.python"},"version":"1.0.0"}]`, 0o644)

		var sawUpdateNoStall bool
		r := fnRunner("code", codeBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--help" {
				return runner.Result{Output: "Usage: code --update-extensions\n"}
			}
			if len(spec.Args) == 1 && spec.Args[0] == "--update-extensions" {
				sawUpdateNoStall = spec.DisableStall
				return runner.Result{}
			}
			return runner.Result{}
		})
		sr := execStep(t, editorExtensionsStep(), r, false)
		if sr.Status != state.StatusOK || !sawUpdateNoStall {
			t.Fatalf("editor-extensions expected OK with DisableStall=true, got status=%s sawUpdateNoStall=%v", sr.Status, sawUpdateNoStall)
		}
	})

	t.Run("sdkman-stdin-check-not-retried-on-transient-error", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		sdkDir := filepath.Join(home, ".sdkman")
		mkFile(t, filepath.Join(sdkDir, "bin", "sdkman-init.sh"), "#!/bin/bash\n", 0o644)
		mkDir(t, filepath.Join(sdkDir, "candidates", "java"))
		t.Setenv("SDKMAN_DIR", sdkDir)

		checkCalls := 0
		r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
			if spec.Stdin != nil {
				checkCalls++
				return runner.Result{ExitCode: 1, Output: "curl: (56) Recv failure: Connection reset by peer"}
			}
			return runner.Result{}
		})
		cfg := testIsolatedConfig(t)
		cfg.AutoRetryTransient = true
		st := findStepByID(t, jvmAndRubyEcosystemSteps(nil), "sdkman")
		_ = engine.Execute(context.Background(), engine.Options{
			Steps: []*engine.Step{st}, Config: cfg, Runner: r, DryRun: false,
		})
		if checkCalls != 1 {
			t.Fatalf("sdkman stdin-backed check must NOT retry (single-use io.Reader); got %d calls, want 1", checkCalls)
		}
	})
}
