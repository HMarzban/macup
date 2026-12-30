package providers

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func mkSparseFile(t *testing.T, path string, sizeBytes int64) {
	t.Helper()
	mkDir(t, filepath.Dir(path))
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create sparse file %s: %v", path, err)
	}
	if err := f.Truncate(sizeBytes); err != nil {
		_ = f.Close()
		t.Fatalf("truncate sparse file %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close sparse file %s: %v", path, err)
	}
}

func TestEcosystemProviderEdgeCases(t *testing.T) {
	t.Run("pixi-pre-030-fallback-and-neutral-dir", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		brewPrefix := filepath.Join(home, "brew")
		pixiBin := filepath.Join(brewPrefix, "bin", "pixi")
		mkExec(t, pixiBin)
		mkDir(t, filepath.Join(home, ".pixi", "envs", "bat"))

		r := fnRunner("pixi", pixiBin, func(spec runner.CmdSpec) runner.Result {
			if reflect.DeepEqual(spec.Args, []string{"global", "update"}) {
				return runner.Result{Output: "error: unrecognized subcommand 'update'\n", ExitCode: 2}
			}
			if reflect.DeepEqual(spec.Args, []string{"global", "upgrade-all"}) {
				return runner.Result{Output: "Upgraded bat\n"}
			}
			return runner.Result{Output: "pixi 0.28.0\n"}
		})
		st := pixiStep(&BrewEnv{Prefix: brewPrefix})
		sr := execStepWithNeutralDir(t, st, nil, r, false, neutralDir)
		if sr.Status != state.StatusOK || !strings.Contains(sr.Summary, "globals updated") {
			t.Fatalf("pixi <0.30 fallback failed: status=%s summary=%q", sr.Status, sr.Summary)
		}
		specs := r.recordedSpecs()
		if len(specs) != 3 || !reflect.DeepEqual(specs[2].Args, []string{"global", "upgrade-all"}) || specs[2].Dir != neutralDir {
			t.Fatalf("pixi fallback must run global upgrade-all in neutralDir, got %+v", specs)
		}

		// When fallback also fails, fix hint references pixi global upgrade-all.
		failR := fnRunner("pixi", pixiBin, func(spec runner.CmdSpec) runner.Result {
			if reflect.DeepEqual(spec.Args, []string{"global", "update"}) {
				return runner.Result{Output: "error: unrecognized subcommand 'update'\n", ExitCode: 2}
			}
			if reflect.DeepEqual(spec.Args, []string{"global", "upgrade-all"}) {
				return runner.Result{Output: "error: solver failed\n", ExitCode: 1}
			}
			return runner.Result{Output: "pixi 0.28.0\n"}
		})
		fsr := execStepWithNeutralDir(t, st, nil, failR, false, neutralDir)
		if fsr.Status != state.StatusWarn || !strings.Contains(strings.Join(fsr.FixHints, "\n"), "pixi global upgrade-all") {
			t.Fatalf("pixi fallback failure must warn with upgrade-all fix hint: status=%s fixes=%v", fsr.Status, fsr.FixHints)
		}
	})

	t.Run("conda-mamba-v2-root-prefix-and-base-conda-presence", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		prefix := filepath.Join(home, "miniforge3")
		mambaBin := filepath.Join(prefix, "bin", "mamba")
		mkExec(t, mambaBin)
		mkDir(t, filepath.Join(prefix, "conda-meta"))

		st := condaStep(nil)

		// 1. Mamba v2 WITHOUT conda package in conda-meta -> requests ONLY "mamba" + MAMBA_ROOT_PREFIX.
		rNoConda := fnRunner("mamba", mambaBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				return runner.Result{Output: "mamba 2.0.5\n"}
			}
			return runner.Result{}
		})
		sr1 := execStepWithNeutralDir(t, st, nil, rNoConda, false, neutralDir)
		if sr1.Status != state.StatusOK {
			t.Fatalf("mamba v2 without conda failed: %+v", sr1)
		}
		specs1 := rNoConda.recordedSpecs()
		wantNoConda := []string{"update", "--name", "base", "--yes", "--quiet", "mamba"}
		if len(specs1) != 3 || !reflect.DeepEqual(specs1[1].Args, wantNoConda) || specs1[1].Dir != neutralDir {
			t.Fatalf("mamba v2 without conda args/dir = %+v, want %v in %q", specs1, wantNoConda, neutralDir)
		}
		assertEnvContains(t, specs1[1].Env, "MAMBA_ROOT_PREFIX=")

		// 2. Add conda-*.json to conda-meta -> requests BOTH "mamba" and "conda".
		mkFile(t, filepath.Join(prefix, "conda-meta", "conda-24.9.0-py312_0.json"), `{}`, 0o644)
		rWithConda := fnRunner("mamba", mambaBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "--version" {
				return runner.Result{Output: "mamba 2.0.5\n"}
			}
			return runner.Result{}
		})
		sr2 := execStepWithNeutralDir(t, st, nil, rWithConda, false, neutralDir)
		if sr2.Status != state.StatusOK {
			t.Fatalf("mamba v2 with conda failed: %+v", sr2)
		}
		specs2 := rWithConda.recordedSpecs()
		wantWithConda := []string{"update", "--name", "base", "--yes", "--quiet", "mamba", "conda"}
		if len(specs2) != 3 || !reflect.DeepEqual(specs2[1].Args, wantWithConda) || specs2[1].Dir != neutralDir {
			t.Fatalf("mamba v2 with conda args/dir = %+v, want %v in %q", specs2, wantWithConda, neutralDir)
		}
		assertEnvContains(t, specs2[1].Env, "MAMBA_ROOT_PREFIX=")
	})

	t.Run("jbang-jdk-guard", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		jbBin := filepath.Join(home, ".jbang", "bin", "jbang")
		mkExec(t, jbBin)
		st := findStepByID(t, jvmEcosystemSteps(nil), "jbang")

		// Stub java to Apple's SIP stub /usr/bin/java (must NOT count as usable JDK).
		sipJavaR := &ecoMockRunner{paths: map[string]string{"jbang": jbBin, "java": "/usr/bin/java"}}
		if !hasNonHiddenSubdir("/Library/Java/JavaVirtualMachines") {
			if st.Detect(context.Background(), sipJavaR, cfg) {
				t.Fatal("jbang Detect must stay dormant when only /usr/bin/java SIP stub exists")
			}
			sr := execStep(t, st, sipJavaR, false)
			if len(sipJavaR.recordedSpecs()) != 0 || !strings.Contains(sr.Summary, "no Java runtime") {
				t.Fatalf("jbang Run must bail out without forking when no JDK exists: specs=%d summary=%q", len(sipJavaR.recordedSpecs()), sr.Summary)
			}
		}

		// Providing a real user JAVA_HOME activates jbang.
		jdkDir := filepath.Join(home, "jdk-21")
		mkDir(t, jdkDir)
		t.Setenv("JAVA_HOME", jdkDir)
		if !st.Detect(context.Background(), sipJavaR, cfg) {
			t.Fatal("jbang Detect must activate when user JAVA_HOME directory exists")
		}
	})

	t.Run("opam-nothing-to-do-noop", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		opamBin := filepath.Join(home, "bin", "opam")
		mkExec(t, opamBin)
		mkDir(t, filepath.Join(home, ".opam", "default"))

		r := fnRunner("opam", opamBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "upgrade" {
				return runner.Result{Output: "Already up-to-date.\nNothing to do.\n"}
			}
			return runner.Result{}
		})
		sr := execStepWithNeutralDir(t, findStepByID(t, systemsLangEcosystemSteps(nil), "opam"), nil, r, false, neutralDir)
		if sr.Status != state.StatusOK || sr.Summary != "all current" || len(sr.Current) != 1 {
			t.Fatalf("opam no-op expected all current + AddCurrent, got status=%s summary=%q current=%+v", sr.Status, sr.Summary, sr.Current)
		}
	})

	t.Run("macports-optin-dryrun-and-root-guard", func(t *testing.T) {
		isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		st := findStepByID(t, devopsEcosystemSteps(nil), "macports")

		// Opt-in false + SafeMode -> skipped with 0 commands.
		if !st.NeedsSudo || st.Autonomy != engine.AutonomyInteractiveOnly {
			t.Fatalf("macports NeedsSudo=%v Autonomy=%v, want true / InteractiveOnly", st.NeedsSudo, st.Autonomy)
		}
		cfgOff := testIsolatedConfig(t)
		if cfgOff.UpdateMacPorts {
			t.Fatal("UpdateMacPorts must default to false")
		}
		spy := &ecoMockRunner{}
		srOff := execStepWithNeutralDir(t, st, cfgOff, spy, false, neutralDir)
		if srOff.Status != state.StatusSkip || spy.callCount() != 0 || srOff.Summary != "disabled (opt-in)" {
			t.Fatalf("macports default off failed: status=%s calls=%d summary=%q", srOff.Status, spy.callCount(), srOff.Summary)
		}

		// Dry-run: up-to-date vs outdated vs error.
		cfgOn := testIsolatedConfig(t)
		cfgOn.UpdateMacPorts = true
		srSafe := engine.Execute(context.Background(), engine.Options{
			Steps: []*engine.Step{st}, Runner: spy, Config: cfgOn, SafeMode: true,
		}).Steps[0]
		if srSafe.Status != state.StatusSkip || spy.callCount() != 0 {
			t.Fatalf("macports must skip with 0 calls in SafeMode even with UpdateMacPorts=true, got status=%s calls=%d", srSafe.Status, spy.callCount())
		}
		srCurrent := execStepWithNeutralDir(t, st, cfgOn, fnRunner("", "", func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "No installed ports are outdated.\n"}
		}), true, neutralDir)
		if srCurrent.Status != state.StatusOK || srCurrent.PendingUpdates != 0 || srCurrent.Summary != "up to date (dry-run)" {
			t.Fatalf("macports dry-run up-to-date failed: %+v", srCurrent)
		}

		srOutdated := execStepWithNeutralDir(t, st, cfgOn, fnRunner("", "", func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "The following installed ports are outdated:\nzlib 1.3 < 1.3.1\ncurl 8.10 < 8.11\n"}
		}), true, neutralDir)
		if srOutdated.Status != state.StatusOK || srOutdated.PendingUpdates != 2 || srOutdated.Summary != "2 outdated (dry-run)" {
			t.Fatalf("macports dry-run outdated failed: %+v", srOutdated)
		}

		srErr := execStepWithNeutralDir(t, st, cfgOn, fnRunner("", "", func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "Error: port index corrupt\n", ExitCode: 1}
		}), true, neutralDir)
		if srErr.Status != state.StatusWarn || !strings.Contains(strings.Join(srErr.FixHints, "\n"), "port outdated") {
			t.Fatalf("macports dry-run error failed: %+v", srErr)
		}

		// Live run on non-MacPorts host refuses sudo execution via isRootOwnedSafeBinary.
		if !isRootOwnedSafeBinary(macPortsBin, "/opt/local", "/opt/local/bin") {
			liveSpy := &ecoMockRunner{}
			srUnsafe := execStepWithNeutralDir(t, st, cfgOn, liveSpy, false, neutralDir)
			if srUnsafe.Status != state.StatusWarn || liveSpy.callCount() != 0 || !strings.Contains(srUnsafe.Summary, "unsafe permissions") {
				t.Fatalf("macports live unsafe-perms guard failed: status=%s calls=%d summary=%q", srUnsafe.Status, liveSpy.callCount(), srUnsafe.Summary)
			}
		}

		// Unit-test isRootOwnedSafeBinary directly.
		if !isRootOwnedSafeBinary("/usr/bin/env", "/usr", "/usr/bin") {
			t.Error("isRootOwnedSafeBinary(/usr/bin/env, /usr, /usr/bin) = false, want true")
		}
		tmpDir := t.TempDir()
		userBin := filepath.Join(tmpDir, "port")
		mkExec(t, userBin)
		if isRootOwnedSafeBinary(userBin, tmpDir) {
			t.Error("isRootOwnedSafeBinary must reject user-owned binary")
		}
		symBin := filepath.Join(tmpDir, "port-link")
		if err := os.Symlink("/usr/bin/env", symBin); err == nil && isRootOwnedSafeBinary(symBin, tmpDir) {
			t.Error("isRootOwnedSafeBinary must reject symlink binary")
		}
	})
}

func TestHousekeepingEcosystemCachesAndPodman(t *testing.T) {
	t.Run("pnpm-conda-bun-yarn-npm-without-brew", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		cfg := testIsolatedConfig(t)
		cfg.SkipDocker = true

		// 1. pnpm store
		pnpmBin := filepath.Join(home, "bin", "pnpm")
		mkExec(t, pnpmBin)
		mkDir(t, filepath.Join(home, "Library", "pnpm", "store"))

		// 2. conda (miniforge3/bin/mamba + conda-meta + pkgs)
		mfPrefix := filepath.Join(home, "miniforge3")
		mambaBin := filepath.Join(mfPrefix, "bin", "mamba")
		mkExec(t, mambaBin)
		mkDir(t, filepath.Join(mfPrefix, "conda-meta"))
		condaTarball := filepath.Join(mfPrefix, "pkgs", "pkg.tar.bz2")
		mkSparseFile(t, condaTarball, 10*1024*1024)

		// 3. bun cache >= 256 MiB (sparse file, zero real disk blocks)
		bunBin := filepath.Join(home, ".bun", "bin", "bun")
		mkExec(t, bunBin)
		bunCacheFile := filepath.Join(home, ".bun", "install", "cache", "blob.bin")
		mkSparseFile(t, bunCacheFile, 260*1024*1024)

		// 4. yarn v1 cache >= 256 MiB
		yarnBin := filepath.Join(home, "bin", "yarn")
		mkExec(t, yarnBin)
		yarnCacheFile := filepath.Join(home, "Library", "Caches", "Yarn", "blob.bin")
		mkSparseFile(t, yarnCacheFile, 260*1024*1024)

		// 5. npm without brew (via ~/.volta/bin/npm) + ~/.npm/_cacache >= 256 MiB
		voltaNPM := filepath.Join(home, ".volta", "bin", "npm")
		mkExec(t, voltaNPM)
		npmCacheFile := filepath.Join(home, ".npm", "_cacache", "blob.bin")
		mkSparseFile(t, npmCacheFile, 260*1024*1024)

		var mu sync.Mutex
		seenCmds := make(map[string]runner.CmdSpec)
		r := &ecoMockRunner{
			paths: map[string]string{
				"pnpm":  pnpmBin,
				"mamba": mambaBin,
				"bun":   bunBin,
				"yarn":  yarnBin,
			},
			runFn: func(spec runner.CmdSpec) runner.Result {
				key := filepath.Base(spec.Name) + " " + strings.Join(spec.Args, " ")
				mu.Lock()
				seenCmds[key] = spec
				mu.Unlock()
				switch {
				case filepath.Base(spec.Name) == "pnpm" && reflect.DeepEqual(spec.Args, []string{"store", "prune"}):
					return runner.Result{Output: "Reclaimed: 12 MB\n"}
				case filepath.Base(spec.Name) == "mamba" && len(spec.Args) > 0 && spec.Args[0] == "clean":
					_ = os.Remove(condaTarball)
					return runner.Result{}
				case filepath.Base(spec.Name) == "bun" && reflect.DeepEqual(spec.Args, []string{"pm", "cache", "rm"}):
					_ = os.Remove(bunCacheFile)
					return runner.Result{}
				case filepath.Base(spec.Name) == "yarn" && reflect.DeepEqual(spec.Args, []string{"--version"}):
					return runner.Result{Output: "1.22.22\n"}
				case filepath.Base(spec.Name) == "yarn" && reflect.DeepEqual(spec.Args, []string{"cache", "clean"}):
					_ = os.Remove(yarnCacheFile)
					return runner.Result{}
				case filepath.Base(spec.Name) == "npm" && reflect.DeepEqual(spec.Args, []string{"cache", "clean", "--force"}):
					_ = os.Remove(npmCacheFile)
					return runner.Result{}
				default:
					return runner.Result{}
				}
			},
		}

		sr := execStepWithNeutralDir(t, housekeepingStep(nil, nil), cfg, r, false, neutralDir)
		if sr.Status != state.StatusOK {
			t.Fatalf("housekeeping failed: %+v", sr)
		}
		for _, wantCmd := range []string{
			"pnpm store prune",
			"mamba clean --tarballs --yes --quiet",
			"bun pm cache rm",
			"yarn cache clean",
			"npm cache clean --force",
		} {
			sp, ok := seenCmds[wantCmd]
			if !ok {
				t.Errorf("housekeeping did not run %q; ran=%v", wantCmd, slices.Sorted(maps.Keys(seenCmds)))
				continue
			}
			if sp.Dir != neutralDir {
				t.Errorf("housekeeping %q Dir = %q, want neutralDir %q", wantCmd, sp.Dir, neutralDir)
			}
		}
		if sp, ok := seenCmds["mamba clean --tarballs --yes --quiet"]; ok {
			assertEnvContains(t, sp.Env, "MAMBA_ROOT_PREFIX=")
			assertEnvContains(t, sp.Env, "CONDA_ALWAYS_YES=true")
		}
	})

	t.Run("conda-brew-caskroom-writable", func(t *testing.T) {
		isolateEcosystemEnv(t)
		brewPrefix := filepath.Join(t.TempDir(), "brew")
		caskBase := filepath.Join(brewPrefix, "Caskroom", "miniforge", "base")
		caskMamba := filepath.Join(caskBase, "bin", "mamba")
		mkExec(t, caskMamba)
		mkDir(t, filepath.Join(caskBase, "conda-meta"))
		mkDir(t, filepath.Join(caskBase, "pkgs"))
		if inst, ok := detectCondaInstall(emptyRunner(), &BrewEnv{Prefix: brewPrefix}, true); !ok || inst.binPath != caskMamba || inst.pkgsDir == "" {
			t.Errorf("detectCondaInstall(Caskroom miniforge, writable) = (%+v, %v), want %q", inst, ok, caskMamba)
		}
	})

	t.Run("npm-without-brew-nvm-and-fnm", func(t *testing.T) {
		for _, mode := range []string{"nvm", "fnm"} {
			t.Run(mode, func(t *testing.T) {
				home := isolateEcosystemEnv(t)
				neutralDir := t.TempDir()
				cfg := testIsolatedConfig(t)
				cfg.SkipDocker = true

				var npmBin string
				paths := map[string]string{}
				if mode == "nvm" {
					mkFile(t, filepath.Join(cfg.NVMDir, "alias", "default"), "v22.13.0\n", 0o644)
					npmBin = filepath.Join(cfg.NVMDir, "versions", "node", "v22.13.0", "bin", "npm")
					mkExec(t, npmBin)
				} else {
					npmBin = filepath.Join(home, ".local", "share", "fnm", "node-versions", "v22.13.0", "installation", "bin", "npm")
					mkExec(t, npmBin)
					paths["npm"] = npmBin
				}
				cacheFile := filepath.Join(home, ".npm", "_cacache", "blob.bin")
				mkSparseFile(t, cacheFile, 260*1024*1024)

				cleaned := false
				r := &ecoMockRunner{
					paths: paths,
					runFn: func(spec runner.CmdSpec) runner.Result {
						if spec.Name == npmBin && reflect.DeepEqual(spec.Args, []string{"cache", "clean", "--force"}) {
							if spec.Dir != neutralDir {
								t.Errorf("%s npm cache clean Dir = %q, want %q", mode, spec.Dir, neutralDir)
							}
							cleaned = true
							_ = os.Remove(cacheFile)
						}
						return runner.Result{}
					},
				}
				sr := execStepWithNeutralDir(t, housekeepingStep(nil, nil), cfg, r, false, neutralDir)
				if sr.Status != state.StatusOK || !cleaned {
					t.Fatalf("%s npm-without-brew housekeeping failed: status=%s cleaned=%v", mode, sr.Status, cleaned)
				}
			})
		}
	})

	t.Run("size-gates-keep-warm-caches-and-skip-yarn-berry", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		cfg := testIsolatedConfig(t)
		cfg.SkipDocker = true

		// Below-256MiB bun & npm caches must stay warm; Yarn Berry (>=256MiB) must NOT run yarn cache clean.
		bunBin := filepath.Join(home, ".bun", "bin", "bun")
		mkExec(t, bunBin)
		mkSparseFile(t, filepath.Join(home, ".bun", "install", "cache", "small.bin"), 10*1024*1024)

		yarnBin := filepath.Join(home, "bin", "yarn")
		mkExec(t, yarnBin)
		mkSparseFile(t, filepath.Join(home, "Library", "Caches", "Yarn", "big.bin"), 260*1024*1024)

		voltaNPM := filepath.Join(home, ".volta", "bin", "npm")
		mkExec(t, voltaNPM)
		mkSparseFile(t, filepath.Join(home, ".npm", "_cacache", "small.bin"), 10*1024*1024)

		r := &ecoMockRunner{
			paths: map[string]string{"bun": bunBin, "yarn": yarnBin},
			runFn: func(spec runner.CmdSpec) runner.Result {
				if filepath.Base(spec.Name) == "yarn" && reflect.DeepEqual(spec.Args, []string{"--version"}) {
					return runner.Result{Output: "4.5.1\n"}
				}
				if filepath.Base(spec.Name) == "bun" || filepath.Base(spec.Name) == "npm" ||
					(filepath.Base(spec.Name) == "yarn" && len(spec.Args) > 0 && spec.Args[0] == "cache") {
					t.Errorf("should not clean warm/Berry cache: %s %v", spec.Name, spec.Args)
				}
				return runner.Result{}
			},
		}
		sr := execStepWithNeutralDir(t, housekeepingStep(nil, nil), cfg, r, false, neutralDir)
		if sr.Status != state.StatusOK {
			t.Fatalf("housekeeping warm-cache run failed: %+v", sr)
		}
		notes := strings.Join(sr.Notes, "\n")
		if !strings.Contains(notes, "bun cache") || !strings.Contains(notes, "npm cache") {
			t.Errorf("expected warm-cache notes for bun & npm, got %v", sr.Notes)
		}
	})

	t.Run("podman-skips-builder-prune-while-docker-runs-both", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		cfg := testIsolatedConfig(t)
		cfg.SkipDocker = false

		podmanBin := filepath.Join(home, "bin", "podman")
		mkExec(t, podmanBin)
		t.Setenv("DOCKER_CONTEXT", "podman")

		var podmanCmds []string
		podR := &ecoMockRunner{
			paths: map[string]string{"podman": podmanBin},
			runFn: func(spec runner.CmdSpec) runner.Result {
				if spec.Name == "podman" && len(spec.Args) > 0 && spec.Args[0] == "system" {
					return runner.Result{Stdout: "[]"}
				}
				if spec.Name == "podman" {
					podmanCmds = append(podmanCmds, strings.Join(spec.Args, " "))
					if len(spec.Args) > 0 && spec.Args[0] == "builder" {
						t.Errorf("housekeeping must NEVER run podman builder prune, got %v", spec.Args)
					}
					if len(spec.Args) > 0 && spec.Args[0] == "image" && spec.Dir != neutralDir {
						t.Errorf("podman image prune Dir = %q, want %q", spec.Dir, neutralDir)
					}
					return runner.Result{Output: "Total reclaimed space: 50MB\n"}
				}
				return runner.Result{}
			},
		}
		srPod := execStepWithNeutralDir(t, housekeepingStep(nil, nil), cfg, podR, false, neutralDir)
		if srPod.Status != state.StatusOK {
			t.Fatalf("podman housekeeping failed: %+v", srPod)
		}
		if !strings.Contains(strings.Join(podmanCmds, "\n"), "image prune -f --filter until=168h") {
			t.Errorf("expected podman image prune, got %v", podmanCmds)
		}

		// Colima/Docker runs BOTH image prune and builder prune.
		colimaBin := filepath.Join(home, "bin", "colima")
		dockerBin := filepath.Join(home, "bin", "docker")
		mkExec(t, colimaBin)
		mkExec(t, dockerBin)
		t.Setenv("DOCKER_CONTEXT", "colima")
		var dockerCmds []string
		var dMu sync.Mutex
		docR := &ecoMockRunner{
			paths: map[string]string{"colima": colimaBin, "docker": dockerBin},
			runFn: func(spec runner.CmdSpec) runner.Result {
				if spec.Name == "docker" && len(spec.Args) > 0 && spec.Args[0] == "context" {
					return runner.Result{Stdout: "unix:///var/run/docker.sock\n"}
				}
				if spec.Name == "docker" {
					dMu.Lock()
					dockerCmds = append(dockerCmds, strings.Join(spec.Args, " "))
					dMu.Unlock()
					return runner.Result{Output: "Total reclaimed space: 20MB\n"}
				}
				return runner.Result{}
			},
		}
		srDoc := execStepWithNeutralDir(t, housekeepingStep(nil, nil), cfg, docR, false, neutralDir)
		if srDoc.Status != state.StatusOK {
			t.Fatalf("docker housekeeping failed: %+v", srDoc)
		}
		joined := strings.Join(dockerCmds, "\n")
		if !strings.Contains(joined, "image prune") || !strings.Contains(joined, "builder prune") {
			t.Errorf("expected docker image prune AND builder prune, got %v", dockerCmds)
		}
	})
}

func TestShellPluginsPreztoAndOMF(t *testing.T) {
	t.Run("prezto-dryrun-success-fail-and-neutral-dir", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		cfg := testIsolatedConfig(t)
		gitBin := filepath.Join(home, "bin", "git")
		mkExec(t, gitBin)
		preztoDir := filepath.Join(home, ".zprezto")
		refPath := makeFakeGitRepo(t, preztoDir, "1234567abcdef0")

		st := shellPluginsStep()
		if !hasAnyShellPluginManager(binRunner("git", gitBin), cfg) {
			t.Fatal("hasAnyShellPluginManager must detect Prezto (~/.zprezto/.git)")
		}

		drySR := execStepWithNeutralDir(t, st, cfg, binRunner("git", gitBin), true, neutralDir)
		if drySR.Status != state.StatusOK || !strings.Contains(drySR.Summary, "prezto 1234567") {
			t.Fatalf("prezto dry-run failed: status=%s summary=%q", drySR.Status, drySR.Summary)
		}

		okR := fnRunner("git", gitBin, func(spec runner.CmdSpec) runner.Result {
			mkFile(t, refPath, "7654321fedcba0\n", 0o644)
			return runner.Result{}
		})
		okSR := execStepWithNeutralDir(t, st, cfg, okR, false, neutralDir)
		if okSR.Status != state.StatusOK || len(okSR.Changes) != 1 || okSR.Changes[0].Display != ".zprezto 1234567 -> 7654321" {
			t.Fatalf("prezto live update failed: status=%s changes=%+v summary=%q", okSR.Status, okSR.Changes, okSR.Summary)
		}
		if specs := okR.recordedSpecs(); len(specs) != 1 || specs[0].Dir != neutralDir {
			t.Fatalf("prezto git pull must use neutralDir, got %+v", specs)
		}

		failR := fnRunner("git", gitBin, func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "fatal: unable to fast-forward\n", ExitCode: 1}
		})
		failSR := execStepWithNeutralDir(t, st, cfg, failR, false, neutralDir)
		if failSR.Status != state.StatusWarn || !strings.Contains(failSR.Summary, "prezto failed") || !strings.Contains(strings.Join(failSR.FixHints, "\n"), "pull --ff-only") {
			t.Fatalf("prezto failure failed: status=%s summary=%q fixes=%v", failSR.Status, failSR.Summary, failSR.FixHints)
		}
	})

	t.Run("omf-requires-confd-file-and-updates", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		cfg := testIsolatedConfig(t)
		fishBin := filepath.Join(home, "bin", "fish")
		mkExec(t, fishBin)
		mkDir(t, filepath.Join(home, ".local", "share", "omf"))

		// Without ~/.config/fish/conf.d/omf.fish, omf must stay dormant.
		if hasAnyShellPluginManager(binRunner("fish", fishBin), cfg) {
			t.Fatal("omf must remain dormant without ~/.config/fish/conf.d/omf.fish")
		}

		mkFile(t, filepath.Join(home, ".config", "fish", "conf.d", "omf.fish"), "# omf init\n", 0o644)
		if !hasAnyShellPluginManager(binRunner("fish", fishBin), cfg) {
			t.Fatal("omf must activate once ~/.local/share/omf AND ~/.config/fish/conf.d/omf.fish exist")
		}

		st := shellPluginsStep()
		drySR := execStepWithNeutralDir(t, st, cfg, binRunner("fish", fishBin), true, neutralDir)
		if drySR.Status != state.StatusOK || !strings.Contains(drySR.Summary, "omf (dry-run)") {
			t.Fatalf("omf dry-run failed: status=%s summary=%q", drySR.Status, drySR.Summary)
		}

		okR := binRunner("fish", fishBin)
		okSR := execStepWithNeutralDir(t, st, cfg, okR, false, neutralDir)
		if okSR.Status != state.StatusOK || !strings.Contains(okSR.Summary, "omf updated") {
			t.Fatalf("omf live update failed: status=%s summary=%q", okSR.Status, okSR.Summary)
		}
		if specs := okR.recordedSpecs(); len(specs) != 1 || !reflect.DeepEqual(specs[0].Args, []string{"-c", "omf update"}) || specs[0].Dir != neutralDir {
			t.Fatalf("omf live command mismatch: %+v", specs)
		}

		failR := fnRunner("fish", fishBin, func(runner.CmdSpec) runner.Result {
			return runner.Result{Output: "error: omf unreachable\n", ExitCode: 1}
		})
		failSR := execStepWithNeutralDir(t, st, cfg, failR, false, neutralDir)
		if failSR.Status != state.StatusWarn || !strings.Contains(strings.Join(failSR.FixHints, "\n"), `fish -c "omf update"`) {
			t.Fatalf("omf failure failed: status=%s fixes=%v", failSR.Status, failSR.FixHints)
		}
	})
}

func TestIsMacPortsUpgradeNoOp(t *testing.T) {
	noOps := []string{
		"Nothing to upgrade.",
		"--->  Scanning binaries for linking errors\nNone of the specified ports are outdated.\n",
		"Error: No ports matched the given expression",
	}
	for _, out := range noOps {
		if !isMacPortsUpgradeNoOp(out) {
			t.Errorf("expected no-op for %q", out)
		}
	}
	if isMacPortsUpgradeNoOp("--->  Computing dependencies for git\n--->  Activating git @2.48.0_0\n") {
		t.Error("actual upgrade output should not classify as no-op")
	}
}

func TestEcosystemProvidersTransientRetryRecovery(t *testing.T) {
	t.Run("recovers-across-ecosystems-in-parallel", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()
		cfg := testIsolatedConfig(t)

		denoBin := filepath.Join(home, ".deno", "bin", "deno")
		voltaBin := filepath.Join(home, ".volta", "bin", "volta")
		poetryBin := filepath.Join(home, ".local", "bin", "poetry")
		gitBin := filepath.Join(home, "bin", "git")
		ghcupBin := filepath.Join(home, ".ghcup", "bin", "ghcup")
		tldrBin := filepath.Join(home, "bin", "tldr")
		for _, p := range []string{denoBin, voltaBin, poetryBin, gitBin, ghcupBin, tldrBin} {
			mkExec(t, p)
		}

		voltaPkg := filepath.Join(home, ".volta", "tools", "user", "packages", "eslint.json")
		mkFile(t, voltaPkg, `{"name":"eslint","version":"9.14.0"}`, 0o644)
		pyenvRef := makeFakeGitRepo(t, filepath.Join(home, ".pyenv"), "1111111aaaaaaa")
		mkDir(t, filepath.Join(home, ".cache", "tldr"))

		var mu sync.Mutex
		attempts := map[string]int{}
		upgraded := map[string]bool{}

		r := &ecoMockRunner{
			paths: map[string]string{
				"deno":   denoBin,
				"volta":  voltaBin,
				"poetry": poetryBin,
				"git":    gitBin,
				"ghcup":  ghcupBin,
				"tldr":   tldrBin,
			},
			runFn: func(spec runner.CmdSpec) runner.Result {
				base := filepath.Base(spec.Name)
				mu.Lock()
				defer mu.Unlock()
				switch base {
				case "deno":
					if len(spec.Args) == 1 && spec.Args[0] == "upgrade" {
						attempts["deno"]++
						if attempts["deno"] == 1 {
							return runner.Result{Output: "error: 502 Bad Gateway\n", ExitCode: 1}
						}
						upgraded["deno"] = true
						return runner.Result{Output: "Upgraded successfully to 1.46.0\n"}
					}
					if upgraded["deno"] {
						return runner.Result{Output: "deno 1.46.0\n"}
					}
					return runner.Result{Output: "deno 1.45.0\n"}
				case "volta":
					attempts["volta"]++
					if attempts["volta"] == 1 {
						return runner.Result{Output: "error: TLS handshake timeout\n", ExitCode: 1}
					}
					mkFile(t, voltaPkg, `{"name":"eslint","version":"9.15.0"}`, 0o644)
					return runner.Result{}
				case "poetry":
					if len(spec.Args) >= 2 && spec.Args[0] == "self" && spec.Args[1] == "update" {
						attempts["poetry"]++
						if attempts["poetry"] == 1 {
							return runner.Result{Output: "curl: (6) Could not resolve host: pypi.org\n", ExitCode: 1}
						}
						upgraded["poetry"] = true
						return runner.Result{Output: "Updating Poetry version 1.8.3 to 1.8.4\n"}
					}
					if upgraded["poetry"] {
						return runner.Result{Output: "Poetry (version 1.8.4)\n"}
					}
					return runner.Result{Output: "Poetry (version 1.8.3)\n"}
				case "git":
					attempts["pyenv"]++
					if attempts["pyenv"] == 1 {
						return runner.Result{Output: "fatal: unable to access repo: Connection reset by peer\n", ExitCode: 128}
					}
					mkFile(t, pyenvRef, "2222222bbbbbbb\n", 0o644)
					return runner.Result{}
				case "ghcup":
					if len(spec.Args) == 1 && spec.Args[0] == "upgrade" {
						attempts["ghcup"]++
						if attempts["ghcup"] == 1 {
							return runner.Result{Output: "HTTP 503 Service Unavailable\n", ExitCode: 1}
						}
						upgraded["ghcup"] = true
						return runner.Result{}
					}
					if upgraded["ghcup"] {
						return runner.Result{Output: "0.1.30\n"}
					}
					return runner.Result{Output: "0.1.22\n"}
				case "tldr":
					attempts["tldr"]++
					if attempts["tldr"] == 1 {
						return runner.Result{Output: "error: 504 Gateway Timeout\n", ExitCode: 1}
					}
					return runner.Result{Output: "Successfully updated cache.\n"}
				default:
					return runner.Result{}
				}
			},
		}

		steps := []*engine.Step{
			findStepByID(t, autoDiscoveredEcosystemSteps(nil), "deno-self"),
			voltaStep(),
			findStepByID(t, pythonEcosystemSteps(nil), "poetry"),
			pyenvStep(),
			findStepByID(t, systemsLangEcosystemSteps(nil), "ghcup"),
			findStepByID(t, devopsEcosystemSteps(nil), "tldr"),
		}
		rec := engine.Execute(context.Background(), engine.Options{
			Steps:      steps,
			Runner:     r,
			Config:     cfg,
			Parallel:   true,
			MaxWorkers: 6,
			NeutralDir: neutralDir,
		})

		wantChanges := map[string]string{
			"deno-self": "1.45.0 -> 1.46.0",
			"volta":     "eslint 9.14.0 -> 9.15.0",
			"poetry":    "1.8.3 -> 1.8.4",
			"pyenv":     ".pyenv 1111111 -> 2222222",
			"ghcup":     "0.1.22 -> 0.1.30",
		}
		byID := map[string]state.StepRecord{}
		for _, sr := range rec.Steps {
			byID[sr.ID] = sr
		}
		for _, id := range []string{"deno-self", "volta", "poetry", "pyenv", "ghcup", "tldr"} {
			sr, ok := byID[id]
			if !ok {
				t.Fatalf("missing step record for %s", id)
			}
			if sr.Status != state.StatusOK {
				t.Errorf("%s failed to recover on transient retry: status=%s summary=%q problems=%+v", id, sr.Status, sr.Summary, sr.Problems)
			}
			if wantDisp, hasChange := wantChanges[id]; hasChange {
				if len(sr.Changes) != 1 || sr.Changes[0].Display != wantDisp {
					t.Errorf("%s changes = %+v, want %q", id, sr.Changes, wantDisp)
				}
			} else if sr.Summary != "cache updated" {
				t.Errorf("tldr summary = %q, want cache updated", sr.Summary)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for _, key := range []string{"deno", "volta", "poetry", "pyenv", "ghcup", "tldr"} {
			if attempts[key] != 2 {
				t.Errorf("%s upgrade attempts = %d, want 2 (1 transient failure + 1 retry)", key, attempts[key])
			}
		}
	})

	t.Run("respects-disabled-auto-retry-and-non-transient-errors", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		neutralDir := t.TempDir()

		tldrBin := filepath.Join(home, "bin", "tldr")
		mkExec(t, tldrBin)
		mkDir(t, filepath.Join(home, ".cache", "tldr"))

		cfgNoRetry := testIsolatedConfig(t)
		cfgNoRetry.AutoRetryTransient = false
		tldrCalls := 0
		tldrR := fnRunner("tldr", tldrBin, func(runner.CmdSpec) runner.Result {
			tldrCalls++
			return runner.Result{Output: "error: 502 Bad Gateway\n", ExitCode: 1}
		})
		srNoRetry := execStepWithNeutralDir(t, findStepByID(t, devopsEcosystemSteps(nil), "tldr"), cfgNoRetry, tldrR, false, neutralDir)
		if srNoRetry.Status != state.StatusWarn || tldrCalls != 1 {
			t.Fatalf("AutoRetryTransient=false must not retry: status=%s calls=%d", srNoRetry.Status, tldrCalls)
		}

		poetryBin := filepath.Join(home, ".local", "bin", "poetry")
		mkExec(t, poetryBin)
		selfCalls := 0
		poetryR := fnRunner("poetry", poetryBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) >= 2 && spec.Args[0] == "self" && spec.Args[1] == "update" {
				selfCalls++
				return runner.Result{Output: "error: checksum mismatch\n", ExitCode: 1}
			}
			return runner.Result{Output: "Poetry (version 1.8.3)\n"}
		})
		srNonTrans := execStepWithNeutralDir(t, findStepByID(t, pythonEcosystemSteps(nil), "poetry"), nil, poetryR, false, neutralDir)
		if srNonTrans.Status != state.StatusWarn || selfCalls != 1 {
			t.Fatalf("non-transient error must not retry: status=%s selfCalls=%d", srNonTrans.Status, selfCalls)
		}
	})
}
