package providers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestSDKManExecutionSafeModeAndPositionalArgs(t *testing.T) {
	home := isolateEcosystemEnv(t)
	sdkDir := filepath.Join(home, "my sdk", "sdkman")
	initSh := filepath.Join(sdkDir, "bin", "sdkman-init.sh")
	mkFile(t, initSh, "#!/bin/bash\n", 0o644)
	mkDir(t, filepath.Join(sdkDir, "candidates", "java"))
	t.Setenv("SDKMAN_DIR", sdkDir)

	outdatedText := "java (17.0.10-tem -> 21.0.4-tem)\nmaven (3.9.8, 3.9.6 -> 3.9.9)\nkotlin (21-tem -> 22-tem)\nscala (21.0.4-zulu -> 21.0.5-tem)\ngroovy (4.0.22 -> 4.0.20)\n"
	st := findStepByID(t, jvmAndRubyEcosystemSteps(nil), "sdkman")

	// Dry-run executes only sdk upgrade with sdkman_auto_answer=false + repeated "n\n" stdin and records PendingUpdates.
	dryRunner := fnRunner("", "", func(runner.CmdSpec) runner.Result { return runner.Result{Output: outdatedText} })
	drySR := execStep(t, st, dryRunner, true)
	if drySR.Status != state.StatusOK || !strings.Contains(drySR.Summary, "5 candidates outdated (dry-run)") || drySR.PendingUpdates != 5 || len(dryRunner.recordedSpecs()) != 1 {
		t.Fatalf("unexpected sdkman dry-run: status=%s summary=%q pending=%d cmds=%d", drySR.Status, drySR.Summary, drySR.PendingUpdates, len(dryRunner.recordedSpecs()))
	}
	drySp := dryRunner.recordedSpecs()[0]
	if drySp.Stdin == nil || !strings.Contains(drySp.Args[1], "sdkman_auto_answer=false") ||
		!strings.Contains(drySp.Args[1], "sdkman_auto_env=false") ||
		!strings.Contains(drySp.Args[1], "sdkman_selfupdate_feature=false") ||
		!strings.Contains(drySp.Args[1], "sdkman_auto_selfupdate=false") {
		t.Fatalf("sdkman dry-run missing safety exports or stdin: %+v", drySp)
	}
	stdinBytes, _ := io.ReadAll(drySp.Stdin)
	if string(stdinBytes) != strings.Repeat("n\n", 32) {
		t.Fatalf("sdkman check stdin = %q, want 32x 'n\\n'", string(stdinBytes))
	}

	// Live SafeMode: major (semver + dotless), vendor switch, and downgrade deferred; patch maven applied (highest old ver 3.9.8).
	cfg := testIsolatedConfig(t)
	cfg.Schedule.AutoApplyMajor = false
	var upgradedCands []string
	liveRunner := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
		script := ""
		if len(spec.Args) > 1 {
			script = spec.Args[1]
		}
		switch {
		case strings.Contains(script, "sdk selfupdate"):
			return runner.Result{Output: "Selfupdate is disabled", ExitCode: 1}
		case strings.Contains(script, "sdkman_auto_answer=false") && strings.Contains(script, "sdk upgrade"):
			return runner.Result{Output: outdatedText}
		case strings.Contains(script, `sdk upgrade "$3"`):
			if len(spec.Args) > 5 {
				upgradedCands = append(upgradedCands, spec.Args[5])
			}
			return runner.Result{}
		default:
			return runner.Result{}
		}
	})
	sr := engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{st}, Runner: liveRunner, Config: cfg,
		SafeMode: true, MinAutonomy: engine.AutonomyIdleOnly,
	}).Steps[0]

	if sr.Status != state.StatusOK || !reflect.DeepEqual(upgradedCands, []string{"maven"}) {
		t.Fatalf("expected ONLY maven upgraded in SafeMode, got status=%s upgraded=%v summary=%q", sr.Status, upgradedCands, sr.Summary)
	}
	if len(sr.Changes) != 1 || sr.Changes[0].Display != "maven 3.9.8 -> 3.9.9" || !strings.Contains(sr.Summary, "4 deferred (major)") {
		t.Fatalf("unexpected sdkman SafeMode changes/summary: changes=%+v summary=%q", sr.Changes, sr.Summary)
	}

	specs := liveRunner.recordedSpecs()
	if len(specs) != 3 {
		t.Fatalf("expected 3 bash commands, got %d", len(specs))
	}
	for i, sp := range specs {
		if sp.Name != "/bin/bash" || len(sp.Args) < 5 || sp.Args[0] != "-c" || sp.Args[2] != "_" || sp.Args[3] != sdkDir || sp.Args[4] != initSh {
			t.Errorf("spec[%d] positional bash contract broken: name=%q args=%v", i, sp.Name, sp.Args)
		}
		if strings.Contains(sp.Args[1], sdkDir) || strings.Contains(sp.Args[1], initSh) {
			t.Errorf("spec[%d] interpolated path into bash -c script: %q", i, sp.Args[1])
		}
		srcIdx := strings.Index(sp.Args[1], `. "$2"`)
		ansIdx := strings.Index(sp.Args[1], "sdkman_auto_answer=")
		if srcIdx < 0 || ansIdx < srcIdx {
			t.Errorf("spec[%d] must set sdkman_auto_answer AFTER sourcing init script: %q", i, sp.Args[1])
		}
		if !strings.Contains(sp.Args[1], "sdkman_auto_env=false") || !strings.Contains(sp.Args[1], "sdkman_selfupdate_feature=false") {
			t.Errorf("spec[%d] missing sdkman_auto_env/selfupdate safety exports: %q", i, sp.Args[1])
		}
		if !sp.DisableStall || sp.Timeout <= 0 {
			t.Errorf("spec[%d] missing stall/timeout safety flags: %+v", i, sp)
		}
		if i == 1 {
			if sp.Stdin == nil || !strings.Contains(sp.Args[1], "sdkman_auto_answer=false") {
				t.Errorf("spec[1] outdated check must decline prompt via stdin: %+v", sp)
			}
		} else if !strings.Contains(sp.Args[1], "sdkman_auto_answer=true") || sp.Stdin != nil {
			t.Errorf("spec[%d] mutating sdk command must use sdkman_auto_answer=true and nil stdin: %+v", i, sp)
		}
	}

	// isSafeUserDirTree guard rejects world-writable optional ext directory.
	extDir := filepath.Join(sdkDir, "ext")
	mkDir(t, extDir)
	if err := os.Chmod(extDir, 0o777); err != nil {
		t.Fatalf("chmod ext: %v", err)
	}
	if st.Detect(context.Background(), binRunner("", ""), cfg) {
		t.Fatal("sdkman Detect must reject world-writable $SDKMAN_DIR/ext via isSafeUserDirTree")
	}
}

func TestFNMSafeModeMajorDeferralAndOfflineHTTP(t *testing.T) {
	home := isolateEcosystemEnv(t)
	t.Setenv("NVM_NODEJS_ORG_MIRROR", "")
	t.Setenv("FNM_NODE_DIST_MIRROR", "")
	fnmBin := filepath.Join(home, ".local", "share", "fnm", "fnm")
	mkExec(t, fnmBin)
	mkDir(t, filepath.Join(home, ".local", "share", "fnm", "node-versions", "v20.18.1"))

	// 1. Offline in-memory Node index -> SafeMode defers major v20 -> v22 bump, DryRun records PendingUpdates.
	nodeFeeds := runner.NewFeedClient(runner.FeedClientOptions{
		ReadOnly: true,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`[{"version":"v22.13.0","lts":"Jod"}]`)),
			}, nil
		})},
	})
	cfg := testIsolatedConfig(t)
	cfg.NodeChannel = "lts"
	cfg.Schedule.AutoApplyMajor = false
	defer nodeFeeds.CloseIdleConnections()

	current := runner.Result{Output: "* v22.13.0 default", Stdout: "* v22.13.0 default"}
	failed := runner.Result{ExitCode: 1, Output: "v22.13.0", Stdout: "v22.13.0"}
	for _, tc := range []struct {
		name          string
		current, list runner.Result
		partial       bool
		pending       int
	}{
		{"current fails but list works", failed, current, false, 0},
		{"failed version ignored", failed, runner.Result{Output: "* v22.12.0 default", Stdout: "* v22.12.0 default"}, false, 1},
		{"both probes fail", runner.Result{ExitCode: 1}, runner.Result{ExitCode: 1}, true, 0},
		{"failed probes emit versions", failed, failed, true, 0},
		{"timeout and stall", runner.Result{TimedOut: true, Stdout: "v22.13.0"}, runner.Result{Stalled: true, Stdout: "* v22.13.0 default"}, true, 0},
		{"diagnostics only", runner.Result{Output: "system", Stdout: "system"}, runner.Result{Output: "warning v22.13.0", Stderr: "warning v22.13.0"}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := fnRunner("fnm", fnmBin, func(spec runner.CmdSpec) runner.Result {
				if !spec.SeparateStreams {
					t.Error("fnm version probes must separate stdout from diagnostics")
				}
				switch strings.Join(spec.Args, " ") {
				case "current":
					return tc.current
				case "list":
					return tc.list
				}
				t.Errorf("unexpected command %v", spec.Args)
				return runner.Result{ExitCode: 1}
			})
			rec := engine.Execute(t.Context(), engine.Options{
				Steps: []*engine.Step{fnmStep()}, Runner: r, Feeds: nodeFeeds, Config: cfg, DryRun: true,
			})
			assertCheckCoverage(t, rec, tc.partial, tc.pending)
			if r.callCount() != 2 || (!tc.partial && rec.Steps[0].Status != state.StatusOK) {
				t.Errorf("expected list fallback, got %d commands and %s", r.callCount(), rec.Steps[0].Status)
			}
		})
	}

	installCalled := false
	r1 := fnRunner("fnm", fnmBin, func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "current" {
			return runner.Result{Output: "v20.18.1\n", Stdout: "v20.18.1\n"}
		}
		if len(spec.Args) > 0 && spec.Args[0] == "install" {
			installCalled = true
		}
		return runner.Result{}
	})
	drySR := engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{fnmStep()}, Runner: r1, Feeds: nodeFeeds, Config: cfg, DryRun: true,
	}).Steps[0]
	if drySR.Status != state.StatusOK || drySR.PendingUpdates != 1 {
		t.Fatalf("fnm dry-run must record PendingUpdates=1 when outdated, got status=%s pending=%d", drySR.Status, drySR.PendingUpdates)
	}
	sr1 := engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{fnmStep()}, Runner: r1, Feeds: nodeFeeds, Config: cfg,
		SafeMode: true, MinAutonomy: engine.AutonomyIdleOnly,
	}).Steps[0]
	if installCalled || sr1.Status != state.StatusSkip || len(sr1.Changes) != 0 || !strings.Contains(sr1.Summary, "v20.18.1 -> v22.13.0 deferred (major)") {
		t.Fatalf("fnm SafeMode deferral failed: installCalled=%v status=%s summary=%q", installCalled, sr1.Status, sr1.Summary)
	}

	// 1b. SafeMode fails closed when fnm current returns "none" / "system" and list has no version.
	rNone := fnRunner("fnm", fnmBin, func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "current" {
			return runner.Result{Output: "system\n", Stdout: "system\n"}
		}
		return runner.Result{}
	})
	srNone := engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{fnmStep()}, Runner: rNone, Feeds: nodeFeeds, Config: cfg,
		SafeMode: true, MinAutonomy: engine.AutonomyIdleOnly,
	}).Steps[0]
	if srNone.Status != state.StatusSkip || !strings.Contains(srNone.Summary, "current version unknown") {
		t.Fatalf("fnm SafeMode must fail closed when before==\"\", got status=%s summary=%q", srNone.Status, srNone.Summary)
	}

	// 2. Strictly offline HTTP error -> graceful fallback without network calls.
	offlineFeeds := runner.NewFeedClient(runner.FeedClientOptions{
		ReadOnly: true,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("offline test transport")
		})},
	})
	upgraded := false
	r2 := fnRunner("fnm", fnmBin, func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) == 0 {
			return runner.Result{}
		}
		switch spec.Args[0] {
		case "current":
			if upgraded {
				return runner.Result{Output: "v22.13.1\n", Stdout: "v22.13.1\n"}
			}
			return runner.Result{Output: "v22.13.0\n", Stdout: "v22.13.0\n"}
		case "install":
			upgraded = true
			return runner.Result{Output: "Installing Node v22.13.1\n"}
		default:
			return runner.Result{}
		}
	})
	sr2 := engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{fnmStep()}, Runner: r2, Feeds: offlineFeeds, Config: cfg,
	}).Steps[0]
	if sr2.Status != state.StatusOK || len(sr2.Changes) != 1 || sr2.Changes[0].Display != "v22.13.0 -> v22.13.1" {
		t.Fatalf("unexpected fnm offline fallback result: %+v", sr2)
	}
}

func TestHelmAndAzureRejectMaliciousNames(t *testing.T) {
	home := isolateEcosystemEnv(t)
	root := t.TempDir()
	helmPluginsDir := filepath.Join(root, "sub", "helm-plugins")
	azExtDir := filepath.Join(root, "sub", "az-exts")

	for _, base := range []string{helmPluginsDir, azExtDir} {
		for _, name := range []string{"--evil", "$(id)", "../escape", "..escape", "valid-plugin"} {
			mkDir(t, filepath.Join(base, name))
		}
	}
	// Helm requires git-backed non-symlink plugins; add .git to valid-plugin, plus non-git & symlink decoys.
	mkDir(t, filepath.Join(helmPluginsDir, "valid-plugin", ".git"))
	mkDir(t, filepath.Join(helmPluginsDir, "nongit-plugin"))
	symlinkTarget := filepath.Join(root, "linked-plugin")
	mkDir(t, filepath.Join(symlinkTarget, ".git"))
	if err := os.Symlink(symlinkTarget, filepath.Join(helmPluginsDir, "linked-plugin")); err != nil {
		t.Fatalf("symlink helm plugin: %v", err)
	}
	// Azure CLI must skip __pycache__.
	mkDir(t, filepath.Join(azExtDir, "__pycache__"))

	if isValidToolName("../escape") {
		t.Fatal("isValidToolName must reject ../escape")
	}

	t.Setenv("HELM_PLUGINS", helmPluginsDir)
	t.Setenv("AZURE_EXTENSION_DIR", azExtDir)

	helmBin := filepath.Join(home, "bin", "helm")
	azBin := filepath.Join(home, "bin", "az")
	mkExec(t, helmBin)
	mkExec(t, azBin)
	steps := devopsEcosystemSteps(nil)

	helmRunner := binRunner("helm", helmBin)
	if sr := execStep(t, findStepByID(t, steps, "helm-plugins"), helmRunner, false); sr.Status != state.StatusOK {
		t.Fatalf("helm-plugins failed: %+v", sr)
	}
	if specs := helmRunner.recordedSpecs(); len(specs) != 1 || !reflect.DeepEqual(specs[0].Args, []string{"plugin", "update", "--", "valid-plugin"}) || !specs[0].DisableStall {
		t.Fatalf("helm executed unexpected commands: %+v", specs)
	}

	azRunner := fnRunner("az", azBin, func(runner.CmdSpec) runner.Result {
		return runner.Result{Output: "Latest version of 'valid-plugin' is already installed.\n"}
	})
	azSR := execStep(t, findStepByID(t, steps, "azure-cli"), azRunner, false)
	if azSR.Status != state.StatusOK || len(azSR.Changes) != 0 || len(azSR.Current) != 1 || !strings.Contains(azSR.Summary, "1 current") {
		t.Fatalf("azure-cli must record AddCurrent when already installed, got %+v", azSR)
	}
	if specs := azRunner.recordedSpecs(); len(specs) != 1 || !reflect.DeepEqual(specs[0].Args, []string{"extension", "update", "--name", "valid-plugin"}) || !specs[0].DisableStall {
		t.Fatalf("azure-cli executed unexpected commands: %+v", specs)
	}
}

func TestAutonomyTiersAndPackageLifecycles(t *testing.T) {
	home := isolateEcosystemEnv(t)

	assertLifecycle := func(st *engine.Step, wantAutonomy engine.Autonomy, drySubstr, wantChange, wantFix string, dryR, liveR, failR runner.Runner) {
		t.Helper()
		if st.Autonomy != wantAutonomy {
			t.Errorf("%s Autonomy = %v, want %v", st.ID, st.Autonomy, wantAutonomy)
		}
		want := state.StatusOK
		if strings.HasPrefix(drySubstr, "not checked") {
			want = state.StatusSkip
		}
		if sr := execStep(t, st, dryR, true); sr.Status != want || !strings.Contains(sr.Summary, drySubstr) {
			t.Fatalf("%s dry-run failed: status=%s summary=%q", st.ID, sr.Status, sr.Summary)
		}
		if sr := execStep(t, st, liveR, false); sr.Status != state.StatusOK || len(sr.Changes) != 1 || sr.Changes[0].Display != wantChange {
			t.Fatalf("%s live diff failed: status=%s changes=%+v", st.ID, sr.Status, sr.Changes)
		}
		if sr := execStep(t, st, failR, false); sr.Status != state.StatusWarn || !strings.Contains(strings.Join(sr.FixHints, "\n"), wantFix) {
			t.Fatalf("%s failure handling failed: status=%s fixes=%v", st.ID, sr.Status, sr.FixHints)
		}
	}

	// 1. dotnet-tools (AutonomyInteractiveOnly)
	dnBin := filepath.Join(home, ".dotnet", "dotnet")
	mkExec(t, dnBin)
	dnBefore := "Package Id   Version   Commands\n-------------------------------\ndotnet-ef    8.0.0     dotnet-ef\n"
	dnAfter := "Package Id   Version   Commands\n-------------------------------\ndotnet-ef    9.0.0     dotnet-ef\n"
	dnUpdated := false
	assertLifecycle(
		findStepByID(t, jvmAndRubyEcosystemSteps(nil), "dotnet-tools"), engine.AutonomyInteractiveOnly,
		"not checked · 1 tool", "dotnet-ef 8.0.0 -> 9.0.0", "dotnet tool update --global --all",
		fnRunner("dotnet", dnBin, func(runner.CmdSpec) runner.Result { return runner.Result{Output: dnBefore} }),
		fnRunner("dotnet", dnBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) >= 2 && spec.Args[1] == "update" {
				dnUpdated = true
				return runner.Result{}
			}
			if dnUpdated {
				return runner.Result{Output: dnAfter}
			}
			return runner.Result{Output: dnBefore}
		}),
		fnRunner("dotnet", dnBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) >= 2 && spec.Args[1] == "update" {
				return runner.Result{Output: "error: feed unreachable", ExitCode: 1}
			}
			return runner.Result{Output: dnBefore}
		}),
	)

	// 2. ruby-gems (AutonomyInteractiveOnly)
	gemBin := filepath.Join(home, ".rbenv", "shims", "gem")
	mkExec(t, gemBin)
	mkDir(t, filepath.Join(home, ".rbenv", "versions", "3.4.1"))
	mkFile(t, filepath.Join(home, ".rbenv", "version"), "3.4.1\n", 0o644)
	gemUpdated := false
	assertLifecycle(
		findStepByID(t, jvmAndRubyEcosystemSteps(nil), "ruby-gems"), engine.AutonomyInteractiveOnly,
		"1 gem outdated (dry-run)", "rack 3.1.7 -> 3.1.8", "gem update --no-document",
		fnRunner("gem", gemBin, func(runner.CmdSpec) runner.Result { return runner.Result{Output: "rack (3.1.7 < 3.1.8)\n"} }),
		fnRunner("gem", gemBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "update" {
				gemUpdated = true
				return runner.Result{}
			}
			if gemUpdated {
				return runner.Result{}
			}
			return runner.Result{Output: "rack (3.1.7 < 3.1.8)\n"}
		}),
		fnRunner("gem", gemBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "update" {
				return runner.Result{Output: "ERROR: network timeout", ExitCode: 1}
			}
			return runner.Result{Output: "rack (3.1.7 < 3.1.8)\n"}
		}),
	)

	// 3. npm-global (AutonomyInteractiveOnly) + skips npm link symlinks
	npmPrefix := filepath.Join(home, "npm-run")
	t.Setenv("NPM_CONFIG_PREFIX", npmPrefix)
	npmBin := filepath.Join(npmPrefix, "bin", "npm")
	mkExec(t, npmBin)
	tsPkg := filepath.Join(npmPrefix, "lib", "node_modules", "typescript", "package.json")
	mkFile(t, tsPkg, `{"version":"5.6.0"}`, 0o644)
	linkedDir := filepath.Join(home, "local-dev-pkg")
	mkFile(t, filepath.Join(linkedDir, "package.json"), `{"version":"0.1.0"}`, 0o644)
	if err := os.Symlink(linkedDir, filepath.Join(npmPrefix, "lib", "node_modules", "local-dev-pkg")); err != nil {
		t.Fatalf("symlink npm link pkg: %v", err)
	}
	npmLiveRunner := fnRunner("npm", npmBin, func(spec runner.CmdSpec) runner.Result {
		if !reflect.DeepEqual(spec.Args, []string{"update", "-g", "--", "typescript"}) || !spec.DisableStall {
			t.Errorf("npm-global must target explicit non-linked packages with DisableStall, got args=%v stall=%v", spec.Args, spec.DisableStall)
		}
		mkFile(t, tsPkg, `{"version":"5.7.2"}`, 0o644)
		return runner.Result{}
	})
	assertLifecycle(
		npmGlobalStep(nil), engine.AutonomyInteractiveOnly,
		"not checked · 1 package", "typescript 5.6.0 -> 5.7.2", "npm update -g",
		binRunner("npm", npmBin),
		npmLiveRunner,
		fnRunner("npm", npmBin, func(runner.CmdSpec) runner.Result { return runner.Result{Output: "npm error EACCES", ExitCode: 1} }),
	)

	// 4. volta (AutonomyInteractiveOnly) + passes -- separator
	vHome := filepath.Join(home, "volta-run")
	t.Setenv("VOLTA_HOME", vHome)
	vBin := filepath.Join(vHome, "bin", "volta")
	mkExec(t, vBin)
	vPkg := filepath.Join(vHome, "tools", "user", "packages", "eslint.json")
	mkFile(t, vPkg, `{"name":"eslint","version":"9.14.0"}`, 0o644)
	assertLifecycle(
		voltaStep(), engine.AutonomyInteractiveOnly,
		"not checked · 1 package", "eslint 9.14.0 -> 9.15.0", "volta install -- eslint@latest",
		binRunner("volta", vBin),
		fnRunner("volta", vBin, func(spec runner.CmdSpec) runner.Result {
			if !reflect.DeepEqual(spec.Args, []string{"install", "--", "eslint@latest"}) || !spec.DisableStall {
				t.Errorf("volta must pass -- and DisableStall, got args=%v stall=%v", spec.Args, spec.DisableStall)
			}
			mkFile(t, vPkg, `{"name":"eslint","version":"9.15.0"}`, 0o644)
			return runner.Result{}
		}),
		fnRunner("volta", vBin, func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "error: could not install", ExitCode: 1}
		}),
	)
}

func TestEcosystemEdgeCases(t *testing.T) {
	ctx := context.Background()
	if uvPy := findStepByID(t, optionalEcosystemSteps(nil), "uv-python"); len(uvPy.DependsOn) != 0 {
		t.Errorf("uv-python must not depend on uv, got DependsOn=%v", uvPy.DependsOn)
	}

	t.Run("yarn-berry-skips-gracefully", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		yarnBin := filepath.Join(home, "bin", "yarn")
		mkExec(t, yarnBin)
		r := fnRunner("yarn", yarnBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				return runner.Result{Output: "4.5.1\n"}
			}
			t.Errorf("Yarn Berry must not run yarn global upgrade, got %v", spec.Args)
			return runner.Result{ExitCode: 1}
		})
		sr := execStep(t, findStepByID(t, autoDiscoveredEcosystemSteps(nil), "yarn-global"), r, false)
		if sr.Status != state.StatusSkip || !strings.Contains(strings.Join(sr.Notes, "\n"), "Yarn Berry detected") {
			t.Fatalf("expected Yarn Berry graceful skip, got status=%s notes=%v", sr.Status, sr.Notes)
		}
	})

	t.Run("mise-dryrun-parses-table-and-pending", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		miseBin := filepath.Join(home, ".local", "bin", "mise")
		mkExec(t, miseBin)
		r := fnRunner("mise", miseBin, func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "Tool   Requested  Current  Latest\nnode   22         22.11.0  22.12.0\npython 3.12       3.12.7   3.12.8\n"}
		})
		sr := execStep(t, findStepByID(t, autoDiscoveredEcosystemSteps(nil), "mise"), r, true)
		if sr.Status != state.StatusOK || sr.PendingUpdates != 2 {
			t.Fatalf("mise dry-run must count 2 tools skipping Tool header, got status=%s pending=%d summary=%q", sr.Status, sr.PendingUpdates, sr.Summary)
		}
	})

	t.Run("gcloud-cask-allowed-unless-updater-disabled", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		brewPrefix := filepath.Join(home, "brew")
		mkDir(t, filepath.Join(brewPrefix, "Caskroom", "gcloud-cli"))
		gBin := filepath.Join(brewPrefix, "share", "google-cloud-sdk", "bin", "gcloud")
		mkExec(t, gBin)
		st := findStepByID(t, autoDiscoveredEcosystemSteps(&BrewEnv{Prefix: brewPrefix}), "gcloud")
		if !st.Detect(ctx, binRunner("gcloud", gBin), cfg) {
			t.Fatal("gcloud must allow Homebrew Cask gcloud-cli when disable_updater is not true")
		}
		mkFile(t, filepath.Join(brewPrefix, "share", "google-cloud-sdk", "lib", "googlecloudsdk", "core", "config.json"), `{"disable_updater":true}`, 0o644)
		if st.Detect(ctx, binRunner("gcloud", gBin), cfg) {
			t.Fatal("gcloud must skip when config.json sets disable_updater: true")
		}
	})

	t.Run("uv-python-freethreaded-and-old-uv", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		pyDir := filepath.Join(home, ".local", "share", "uv", "python")
		mkDir(t, filepath.Join(pyDir, "cpython-3.13.1-macos-aarch64-none"))
		mkDir(t, filepath.Join(pyDir, "cpython-3.13.2+freethreaded-macos-aarch64-none"))
		snap := readUVManagedPythons(pyDir)
		if snap["Python 3.13"] != "3.13.1" || snap["Python 3.13+freethreaded"] != "3.13.2" {
			t.Fatalf("readUVManagedPythons must separate +freethreaded keys, got %v", snap)
		}
		uvBin := filepath.Join(home, "brew", "bin", "uv")
		mkExec(t, uvBin)
		r := fnRunner("uv", uvBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 2 && spec.Args[0] == "python" {
				return runner.Result{Output: "error: unrecognized subcommand 'upgrade'\n", ExitCode: 2}
			}
			return runner.Result{Output: "uv 0.7.0\n"}
		})
		sr := execStep(t, uvPythonStep(&BrewEnv{Prefix: filepath.Join(home, "brew")}), r, false)
		if sr.Status == state.StatusWarn || !strings.Contains(strings.Join(sr.Notes, "\n"), "uv 0.8+") {
			t.Fatalf("uv-python must handle uv <0.8 gracefully with Note, got status=%s notes=%v", sr.Status, sr.Notes)
		}
	})

	t.Run("nix-fallback-and-ruby-heldback", func(t *testing.T) {
		home := isolateEcosystemEnv(t)

		// Nix --option accept-flake-config false + fallback to .*
		nixBin := filepath.Join(home, ".nix-profile", "bin", "nix")
		mkExec(t, nixBin)
		mkFile(t, filepath.Join(home, ".nix-profile", "manifest.json"), `{"elements":{"hello":{}}}`, 0o644)
		var nixArgs [][]string
		nixR := fnRunner("nix", nixBin, func(spec runner.CmdSpec) runner.Result {
			nixArgs = append(nixArgs, spec.Args)
			if len(spec.Args) > 0 && spec.Args[len(spec.Args)-1] == "--all" {
				return runner.Result{Output: "error: unrecognised flag '--all'", ExitCode: 1}
			}
			return runner.Result{}
		})
		nsr := execStep(t, findStepByID(t, devopsEcosystemSteps(nil), "nix-profile"), nixR, false)
		if nsr.Status != state.StatusOK || len(nixArgs) != 2 || nixArgs[1][len(nixArgs[1])-1] != ".*" {
			t.Fatalf("nix-profile must pass accept-flake-config=false and fallback to '.*', status=%s args=%v", nsr.Status, nixArgs)
		}

		// RubyGems held-back reporting
		gemBin := filepath.Join(home, ".rbenv", "shims", "gem")
		mkExec(t, gemBin)
		mkDir(t, filepath.Join(home, ".rbenv", "versions", "3.4.1"))
		mkFile(t, filepath.Join(home, ".rbenv", "version"), "3.4.1\n", 0o644)
		gemR := fnRunner("gem", gemBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
				return runner.Result{Output: "rack (3.1.7 < 3.1.8)\n"}
			}
			return runner.Result{}
		})
		gsr := execStep(t, findStepByID(t, jvmAndRubyEcosystemSteps(nil), "ruby-gems"), gemR, false)
		if !strings.Contains(gsr.Summary, "held back") || strings.Contains(gsr.Summary, "all gems current") {
			t.Fatalf("ruby-gems must report held-back gems honestly, got summary=%q", gsr.Summary)
		}
	})
}
