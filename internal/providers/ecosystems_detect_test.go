package providers

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSmartDetectionPositiveAndNegative(t *testing.T) {
	ctx := context.Background()

	// 1. npm-global: ignores bundled npm/corepack everywhere, ignores @anthropic-ai/claude-code on Brew prefix,
	// and activates on real user packages (including @scope/pkg and non-Brew @anthropic-ai/claude-code).
	t.Run("npm-global", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		brewPrefix := filepath.Join(home, "brew")
		brewNM := filepath.Join(brewPrefix, "lib", "node_modules")
		mkFile(t, filepath.Join(brewNM, "npm", "package.json"), `{"version":"11.0.0"}`, 0o644)
		mkFile(t, filepath.Join(brewNM, "corepack", "package.json"), `{"version":"0.30.0"}`, 0o644)
		mkFile(t, filepath.Join(brewNM, "@anthropic-ai", "claude-code", "package.json"), `{"version":"2.1.0"}`, 0o644)
		brewNPM := filepath.Join(brewPrefix, "bin", "npm")
		mkExec(t, brewNPM)
		brew := &BrewEnv{Bin: filepath.Join(brewPrefix, "bin", "brew"), Prefix: brewPrefix, NPM: brewNPM}
		rBrew := binRunner("npm", brewNPM)
		stBrew := npmGlobalStep(brew)
		if stBrew.Detect(ctx, rBrew, cfg) {
			t.Fatal("npm-global must stay inactive for bundled/Brew-claude-code packages only")
		}

		prefix := filepath.Join(home, "npm-prefix")
		t.Setenv("NPM_CONFIG_PREFIX", prefix)
		nm := filepath.Join(prefix, "lib", "node_modules")
		mkFile(t, filepath.Join(nm, "npm", "package.json"), `{"version":"11.0.0"}`, 0o644)
		mkFile(t, filepath.Join(nm, "corepack", "package.json"), `{"version":"0.30.0"}`, 0o644)
		npmBin := filepath.Join(prefix, "bin", "npm")
		mkExec(t, npmBin)
		r := binRunner("npm", npmBin)
		st := npmGlobalStep(nil)
		if st.Detect(ctx, r, cfg) {
			t.Fatal("npm-global must stay inactive for bundled packages only")
		}
		tsDir := filepath.Join(nm, "typescript")
		mkFile(t, filepath.Join(tsDir, "package.json"), `{"version":"5.7.2"}`, 0o644)
		if !st.Detect(ctx, r, cfg) {
			t.Fatal("npm-global must activate on real user package")
		}
		_ = os.RemoveAll(tsDir)
		mkFile(t, filepath.Join(nm, "@scope", "pkg", "package.json"), `{"version":"1.2.3"}`, 0o644)
		if !st.Detect(ctx, r, cfg) {
			t.Fatal("npm-global must activate on scoped @scope/pkg")
		}
		if len(r.recordedSpecs()) != 0 {
			t.Fatal("npm-global Detect forked a subprocess")
		}
	})

	// 2. State-gated ecosystems: inactive with binary alone, active once state artifact exists.
	stateCases := []struct {
		id, bin, binRel, dirRel, fileRel, fileData string
		execFile                                   bool
	}{
		{id: "fnm", bin: "fnm", binRel: ".local/share/fnm/fnm", dirRel: ".local/share/fnm/node-versions/v22.13.0"},
		{id: "volta", bin: "volta", binRel: ".volta/bin/volta", fileRel: ".volta/tools/user/packages/eslint.json", fileData: `{"name":"eslint","version":"9.15.0"}`},
		{id: "pyenv", bin: "git", binRel: "bin/git", dirRel: ".pyenv/.git"},
		{id: "rbenv", bin: "git", binRel: "bin/git", dirRel: ".rbenv/plugins/ruby-build/.git"},
		{id: "dotnet-tools", bin: "dotnet", binRel: ".dotnet/dotnet", dirRel: ".dotnet/tools/.store/dotnet-ef"},
		{id: "coursier", bin: "cs", binRel: "bin/cs", fileRel: "Library/Application Support/Coursier/bin/scala-cli", execFile: true},
		{id: "elixir-mix", bin: "mix", binRel: "bin/mix", dirRel: ".mix/archives/hex-2.1.1"},
		{id: "opam", bin: "opam", binRel: "bin/opam", dirRel: ".opam/default"},
		{id: "elan", bin: "elan", binRel: ".elan/bin/elan", dirRel: ".elan/toolchains/lean4"},
		{id: "krew", bin: "kubectl", binRel: "bin/kubectl", fileRel: ".krew/bin/kubectl-krew", execFile: true},
		{id: "helm-plugins", bin: "helm", binRel: "bin/helm", dirRel: "Library/helm/plugins/helm-diff/.git"},
		{id: "azure-cli", bin: "az", binRel: "bin/az", dirRel: ".azure/cliextensions/containerapp"},
		{id: "cocoapods", bin: "pod", binRel: "bin/pod", dirRel: ".cocoapods/repos/trunk"},
		{id: "nix-profile", bin: "nix", binRel: ".nix-profile/bin/nix", fileRel: ".local/state/nix/profiles/profile/manifest.json", fileData: `{"elements":{"ripgrep":{}}}`},
		{id: "tldr", bin: "tldr", binRel: "bin/tldr", dirRel: "Library/Caches/tealdeer"},
		{id: "vim-plug", bin: "nvim", binRel: "bin/nvim", fileRel: ".local/share/nvim/site/autoload/plug.vim", fileData: `" plug`},
		{id: "mise", bin: "mise", binRel: "bin/mise", fileRel: ".config/mise/config.toml", fileData: "[tools]\n"},
	}
	for _, tc := range stateCases {
		t.Run("state-"+tc.id, func(t *testing.T) {
			home := isolateEcosystemEnv(t)
			cfg := testIsolatedConfig(t)
			st := findStepByID(t, optionalEcosystemSteps(&BrewEnv{Prefix: filepath.Join(t.TempDir(), "brew")}), tc.id)
			r := binRunner("", "")
			if tc.bin != "" {
				p := filepath.Join(home, filepath.FromSlash(tc.binRel))
				mkExec(t, p)
				r = binRunner(tc.bin, p)
			}
			if st.Detect(ctx, r, cfg) {
				t.Fatalf("%s must be inactive before state exists", tc.id)
			}
			switch {
			case tc.dirRel != "":
				mkDir(t, filepath.Join(home, filepath.FromSlash(tc.dirRel)))
			case tc.execFile:
				mkExec(t, filepath.Join(home, filepath.FromSlash(tc.fileRel)))
			default:
				mkFile(t, filepath.Join(home, filepath.FromSlash(tc.fileRel)), tc.fileData, 0o644)
			}
			if !st.Detect(ctx, r, cfg) {
				t.Fatalf("%s must activate once state exists", tc.id)
			}
			if len(r.recordedSpecs()) != 0 {
				t.Fatalf("%s Detect forked a subprocess", tc.id)
			}
		})
	}

	// 3. Ownership-gated ecosystems: uv-python, pixi, poetry, pdm, jbang, ghcup, zvm, proto, chezmoi-self, juliaup, conda.
	t.Run("ownership-and-wrappers", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		brewPrefix := filepath.Join(t.TempDir(), "brew")
		brew := &BrewEnv{Prefix: brewPrefix}
		steps := optionalEcosystemSteps(brew)

		// uv-python & pixi: standalone active, brew inactive without state, brew active WITH state.
		for _, tc := range []struct{ id, bin, userRel, stateRel string }{
			{"uv-python", "uv", ".local/bin/uv", ".local/share/uv/python/cpython-3.13"},
			{"pixi", "pixi", ".pixi/bin/pixi", ".pixi/envs/ripgrep"},
		} {
			st := findStepByID(t, steps, tc.id)
			uBin, bBin := filepath.Join(home, filepath.FromSlash(tc.userRel)), filepath.Join(brewPrefix, "bin", tc.bin)
			mkExec(t, uBin)
			mkExec(t, bBin)
			if !st.Detect(ctx, binRunner(tc.bin, uBin), cfg) || st.Detect(ctx, binRunner(tc.bin, bBin), cfg) {
				t.Fatalf("%s must activate standalone and skip brew-managed without state", tc.id)
			}
			mkDir(t, filepath.Join(home, filepath.FromSlash(tc.stateRel)))
			if !st.Detect(ctx, binRunner(tc.bin, bBin), cfg) {
				t.Fatalf("%s must activate for brew-managed once state exists", tc.id)
			}
		}

		// Standalone self-updaters skip Brew and parent tool wrappers (pipx / SDKMAN).
		mkDir(t, filepath.Join(home, ".jbang", "currentjdk"))
		for _, tc := range []struct {
			id, bin, userRel, wrapperRel string
		}{
			{"poetry", "poetry", ".local/bin/poetry", ".local/pipx/venvs/poetry/bin/poetry"},
			{"pdm", "pdm", ".local/bin/pdm", ".local/pipx/venvs/pdm/bin/pdm"},
			{"jbang", "jbang", ".jbang/bin/jbang", ".sdkman/candidates/jbang/current/bin/jbang"},
			{"ghcup", "ghcup", ".ghcup/bin/ghcup", ""},
			{"zvm", "zvm", ".zvm/self/zvm", ""},
			{"proto", "proto", ".proto/bin/proto", ""},
			{"chezmoi-self", "chezmoi", ".local/bin/chezmoi", ".local/pipx/venvs/chezmoi/bin/chezmoi"},
		} {
			st := findStepByID(t, steps, tc.id)
			uBin := filepath.Join(home, filepath.FromSlash(tc.userRel))
			bBin := filepath.Join(brewPrefix, "bin", tc.bin)
			mkExec(t, uBin)
			mkExec(t, bBin)
			if !st.Detect(ctx, binRunner(tc.bin, uBin), cfg) {
				t.Errorf("%s must activate standalone", tc.id)
			}
			if st.Detect(ctx, binRunner(tc.bin, bBin), cfg) {
				t.Errorf("%s must skip Brew-managed binary", tc.id)
			}
			if tc.wrapperRel != "" {
				wBin := filepath.Join(home, filepath.FromSlash(tc.wrapperRel))
				mkExec(t, wBin)
				if st.Detect(ctx, binRunner(tc.bin, wBin), cfg) {
					t.Errorf("%s must skip wrapper-managed binary %s", tc.id, tc.wrapperRel)
				}
			}
		}

		// juliaup & conda: reject SIP when absent from user space, then accept user-space binary with state.
		juliaSt := findStepByID(t, steps, "juliaup")
		if juliaSt.Detect(ctx, binRunner("juliaup", "/usr/bin/juliaup"), cfg) {
			t.Error("juliaup must reject SIP binary")
		}
		juliaBin := filepath.Join(home, ".juliaup/bin/juliaup")
		mkExec(t, juliaBin)
		mkFile(t, filepath.Join(home, ".julia", "juliaup", "juliaup.json"), `{"InstalledChannels":{"release":{}}}`, 0o644)
		if !juliaSt.Detect(ctx, binRunner("juliaup", juliaBin), cfg) {
			t.Error("juliaup must accept user binary with juliaup.json")
		}
		condaSt := findStepByID(t, steps, "conda")
		if condaSt.Detect(ctx, binRunner("conda", "/usr/bin/conda"), cfg) {
			t.Error("conda must reject SIP binary")
		}
		mambaBin := filepath.Join(home, "miniforge3/bin/mamba")
		mkExec(t, mambaBin)
		if condaSt.Detect(ctx, binRunner("mamba", mambaBin), cfg) {
			t.Error("conda must stay dormant without conda-meta base env")
		}
		mkDir(t, filepath.Join(home, "miniforge3/conda-meta"))
		if !condaSt.Detect(ctx, binRunner("mamba", mambaBin), cfg) {
			t.Error("conda must accept user-writable miniforge3/bin/mamba with conda-meta")
		}

		// flutter skips Brew Caskroom; gcloud supports Brew Caskroom unless disable_updater is true.
		flSt := findStepByID(t, steps, "flutter")
		flBin := filepath.Join(home, "sdks", "flutter", "bin", "flutter")
		mkExec(t, flBin)
		if !flSt.Detect(ctx, binRunner("flutter", flBin), cfg) {
			t.Error("flutter must activate standalone")
		}
		mkDir(t, filepath.Join(brewPrefix, "Caskroom", "flutter"))
		if flSt.Detect(ctx, binRunner("flutter", flBin), cfg) {
			t.Error("flutter must skip when Caskroom/flutter exists")
		}

		gcSt := findStepByID(t, steps, "gcloud")
		gcSDK := filepath.Join(home, "sdks", "gcloud")
		gcBin := filepath.Join(gcSDK, "bin", "gcloud")
		mkExec(t, gcBin)
		if !gcSt.Detect(ctx, binRunner("gcloud", gcBin), cfg) {
			t.Error("gcloud must activate when updater is enabled")
		}
		mkFile(t, filepath.Join(gcSDK, "lib", "googlecloudsdk", "core", "config.json"), `{"disable_updater": true}`, 0o644)
		if gcSt.Detect(ctx, binRunner("gcloud", gcBin), cfg) {
			t.Error("gcloud must skip when config.json disables updater")
		}
	})

	// 4. sdkman & ruby-gems strict security gates.
	t.Run("sdkman-and-ruby-gems-security", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		steps := jvmAndRubyEcosystemSteps(nil)

		sdkSt := findStepByID(t, steps, "sdkman")
		sdkInit := filepath.Join(home, ".sdkman", "bin", "sdkman-init.sh")
		mkFile(t, sdkInit, "#!/bin/bash\n", 0o644)
		if sdkSt.Detect(ctx, binRunner("", ""), cfg) {
			t.Error("sdkman must be inactive without candidates subdir")
		}
		mkDir(t, filepath.Join(home, ".sdkman", "candidates", "java"))
		if !sdkSt.Detect(ctx, binRunner("", ""), cfg) {
			t.Error("sdkman must activate with safe 0o644 init script + candidates subdir")
		}
		_ = os.Chmod(sdkInit, 0o666)
		if sdkSt.Detect(ctx, binRunner("", ""), cfg) {
			t.Error("sdkman must reject world-writable 0o666 sdkman-init.sh")
		}
		realInit := filepath.Join(t.TempDir(), "real.sh")
		mkFile(t, realInit, "#!/bin/bash\n", 0o644)
		_ = os.Remove(sdkInit)
		_ = os.Symlink(realInit, sdkInit)
		if sdkSt.Detect(ctx, binRunner("", ""), cfg) {
			t.Error("sdkman must reject symlinked sdkman-init.sh")
		}

		gemSt := findStepByID(t, steps, "ruby-gems")
		gemHome := filepath.Join(home, "gemhome")
		t.Setenv("GEM_HOME", gemHome)
		mkDir(t, filepath.Join(gemHome, "gems"))
		if gemSt.Detect(ctx, binRunner("gem", "/usr/bin/gem"), cfg) {
			t.Error("ruby-gems must strictly reject Apple SIP /usr/bin/gem")
		}
		mkExec(t, filepath.Join(home, ".rbenv", "shims", "gem"))
		mkDir(t, filepath.Join(home, ".rbenv", "versions", "3.4.1"))
		if gemSt.Detect(ctx, binRunner("gem", "/usr/bin/gem"), cfg) {
			t.Error("ruby-gems must reject rbenv shim when ~/.rbenv/version is missing (defaults to system)")
		}
		mkFile(t, filepath.Join(home, ".rbenv", "version"), "3.4.1\n", 0o644)
		if !gemSt.Detect(ctx, binRunner("gem", "/usr/bin/gem"), cfg) {
			t.Error("ruby-gems must activate for user-writable rbenv/GEM_HOME gem")
		}
	})
}

func TestUniversalEcosystemParsers(t *testing.T) {
	isolateEcosystemEnv(t)

	// 1. ReadNPMGlobalVersions
	nmDir := filepath.Join(t.TempDir(), "node_modules")
	mkFile(t, filepath.Join(nmDir, "npm", "package.json"), `{"version":"11.0.0"}`, 0o644)
	mkFile(t, filepath.Join(nmDir, "corepack", "package.json"), `{"version":"0.30.0"}`, 0o644)
	mkFile(t, filepath.Join(nmDir, "@anthropic-ai", "claude-code", "package.json"), `{"version":"2.1.0"}`, 0o644)
	mkFile(t, filepath.Join(nmDir, ".hidden", "package.json"), `{"version":"1.0.0"}`, 0o644)
	mkFile(t, filepath.Join(nmDir, "--evil", "package.json"), `{"version":"1.0.0"}`, 0o644)
	mkFile(t, filepath.Join(nmDir, "broken", "package.json"), `{not-json`, 0o644)
	mkFile(t, filepath.Join(nmDir, "typescript", "package.json"), `{"version":"5.7.2"}`, 0o644)
	mkFile(t, filepath.Join(nmDir, "@scope", "cli", "package.json"), `{"version":"\u001b[32m1.4.0\u001b[0m"}`, 0o644)
	if got, want := ReadNPMGlobalVersions(nmDir), map[string]string{"typescript": "5.7.2", "@scope/cli": "1.4.0"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ReadNPMGlobalVersions = %v, want %v", got, want)
	}

	// 2. ReadVoltaUserPackages
	vDir := t.TempDir()
	pkgsDir := filepath.Join(vDir, "tools", "user", "packages")
	mkFile(t, filepath.Join(pkgsDir, "eslint.json"), `{"name":"eslint","version":"9.15.0"}`, 0o644)
	mkFile(t, filepath.Join(pkgsDir, "@biomejs", "biome.json"), `{"name":"@biomejs/biome","version":"\u001b[1m1.9.4\u001b[0m"}`, 0o644)
	mkFile(t, filepath.Join(pkgsDir, "bad.json"), `{malformed`, 0o644)
	mkFile(t, filepath.Join(pkgsDir, "evil.json"), `{"name":"--evil","version":"1.0.0"}`, 0o644)
	mkFile(t, filepath.Join(pkgsDir, ".dot.json"), `{"name":"dotpkg","version":"1.0.0"}`, 0o644)
	if got, want := ReadVoltaUserPackages(vDir), map[string]string{"eslint": "9.15.0", "@biomejs/biome": "1.9.4"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ReadVoltaUserPackages = %v, want %v", got, want)
	}

	// 3. ParseUVPythonUpgrades
	uvChanges := ParseUVPythonUpgrades(strings.Join([]string{
		"\x1b[32mUpgraded Python 3.12 from 3.12.8 to 3.12.9\x1b[0m",
		"Upgraded Python 3.12 from 3.12.8 to 3.12.9",
		"Upgraded cpython-3.13.0-macos-aarch64-none to cpython-3.13.1-macos-aarch64-none",
		"Updated Python 3.11.9 -> 3.11.10",
		"malformed line with no upgrade",
	}, "\n"))
	if len(uvChanges) != 3 || uvChanges[0].Old != "3.12.8" || uvChanges[0].New != "3.12.9" ||
		uvChanges[1].Old != "3.13.0" || uvChanges[1].New != "3.13.1" ||
		uvChanges[2].Old != "3.11.9" || uvChanges[2].New != "3.11.10" {
		t.Fatalf("unexpected ParseUVPythonUpgrades: %+v", uvChanges)
	}

	// 4. ParseSDKManOutdated
	sdkItems := ParseSDKManOutdated(strings.Join([]string{
		"Outdated:",
		"\x1b[33mjava (17.0.10-tem -> 21.0.4-tem)\x1b[0m",
		"maven (3.9.6, 3.9.8 > 3.9.9)",
		"| gradle | 8.10 -> 8.11 |",
		"* sbt 1.10.2 -> 1.10.5",
		"--evil (1.0 -> 2.0)",
		"kotlin (2.0.0 -> 2.0.0)",
		"Error: 1.0 -> 2.0",
		"junk (abc -> def)",
	}, "\n"))
	wantSDK := []SDKManOutdated{
		{Candidate: "java", Old: "17.0.10-tem", New: "21.0.4-tem"},
		{Candidate: "maven", Old: "3.9.8", New: "3.9.9"},
		{Candidate: "gradle", Old: "8.10", New: "8.11"},
		{Candidate: "sbt", Old: "1.10.2", New: "1.10.5"},
	}
	if !reflect.DeepEqual(sdkItems, wantSDK) {
		t.Errorf("ParseSDKManOutdated = %+v, want %+v", sdkItems, wantSDK)
	}

	// 5. ParseGemOutdated
	gotGems := ParseGemOutdated(strings.Join([]string{
		"\x1b[36mrack (3.1.7, 3.0.1 < 3.1.8)\x1b[0m",
		"bundler (2.5.20 < 2.5.23)",
		"--evil (1.0 < 2.0)",
		"same (1.0 < 1.0)",
		"malformed without parens",
	}, "\n"))
	wantGems := map[string][2]string{"rack": {"3.1.7", "3.1.8"}, "bundler": {"2.5.20", "2.5.23"}}
	if !reflect.DeepEqual(gotGems, wantGems) {
		t.Errorf("ParseGemOutdated = %+v, want %+v", gotGems, wantGems)
	}

	// 6. ParseDotnetToolList
	gotDN := ParseDotnetToolList(strings.Join([]string{
		"Package Id      Version      Commands",
		"-------------------------------------",
		"\x1b[1mdotnet-ef\x1b[0m       9.0.0        dotnet-ef",
		"csharpier       0.30.3       dotnet-csharpier",
		"--bad-tool      1.0.0        bad",
		"nodigits        alpha        cmd",
	}, "\n"))
	if wantDN := map[string]string{"dotnet-ef": "9.0.0", "csharpier": "0.30.3"}; !reflect.DeepEqual(gotDN, wantDN) {
		t.Errorf("ParseDotnetToolList = %+v, want %+v", gotDN, wantDN)
	}
}
