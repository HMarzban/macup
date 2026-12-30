package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/HMarzban/macup/internal/ui"
)

func TestOnlyFourTierMatchingAndDiagnostics(t *testing.T) {
	steps := []*engine.Step{
		{ID: "brew-update", Name: "Homebrew: update & plan", ShortName: "Homebrew update", Lane: state.LaneBrew},
		{ID: "brew-upgrade", Name: "Homebrew: upgrade formulae & casks", ShortName: "Homebrew upgrade", Lane: state.LaneBrew},
		{ID: "brew-cleanup", Name: "Homebrew: cleanup", ShortName: "Homebrew cleanup", Lane: state.LaneBrew},
		{ID: "brew-npm", Name: "Homebrew's npm", ShortName: "Homebrew npm", Lane: state.LaneBrew},
		{ID: "go-tools", Name: "Go tools (auto-discovered)", ShortName: "Go tools", Lane: state.LaneToolchains},
		{ID: "gcloud", Name: "Google Cloud SDK", ShortName: "gcloud", Lane: state.LaneToolchains},
		{ID: "rust", Name: "Rust & Cargo crates", ShortName: "Rust", Lane: state.LaneToolchains},
		{ID: "uv", Name: "uv tools", ShortName: "uv tools", Lane: state.LaneToolchains},
		{ID: "uv-python", Name: "uv self & managed Pythons", ShortName: "uv Python", Lane: state.LaneToolchains},
		{ID: "pipx", Name: "pipx packages", ShortName: "pipx", Lane: state.LaneToolchains},
		{ID: "poetry", Name: "Poetry (standalone)", ShortName: "Poetry", Lane: state.LaneToolchains},
		{ID: "pdm", Name: "PDM (standalone)", ShortName: "PDM", Lane: state.LaneToolchains},
		{ID: "pixi", Name: "Pixi & global tools", ShortName: "Pixi", Lane: state.LaneToolchains},
		{ID: "conda", Name: "Conda / Mamba (base)", ShortName: "Conda", Lane: state.LaneToolchains},
		{ID: "pyenv", Name: "pyenv & plugins", ShortName: "pyenv", Lane: state.LaneToolchains},
		{ID: "npm-global", Name: "npm global packages", ShortName: "npm global", Lane: state.LaneToolchains},
		{ID: "nvim-lazy", Name: "Neovim plugins (lazy.nvim)", ShortName: "Neovim plugins", Lane: state.LaneToolchains},
		{ID: "macos-updates", Name: "macOS updates (report only)", ShortName: "macOS updates", Lane: state.LaneSystem},
		{ID: "docker", Name: "OrbStack engine", ShortName: "OrbStack", Lane: state.LaneServices},
		{ID: "housekeeping", Name: "Housekeeping (parallel)", ShortName: "Housekeeping", Lane: state.LaneWrapup},
		{ID: "final-check", Name: "Final check", ShortName: "Final check", Lane: state.LaneWrapup},
	}

	catalog := []providers.ProviderInfo{
		{ID: "azure-cli", Name: "Azure CLI extensions", ShortName: "Azure CLI", Lane: state.LaneToolchains, Active: false, Disabled: false},
		{ID: "krew", Name: "kubectl krew plugins", ShortName: "kubectl krew", Lane: state.LaneToolchains, Active: false, Disabled: false},
		{ID: "helm-plugins", Name: "Helm repos & plugins", ShortName: "Helm", Lane: state.LaneToolchains, Active: false, Disabled: false},
		{ID: "macports", Name: "MacPorts", ShortName: "MacPorts", Lane: state.LaneSystem, Active: false, Disabled: true},
		{ID: "sdkman", Name: "SDKMAN! (Java / JVM)", ShortName: "SDKMAN!", Lane: state.LaneToolchains, Active: false, Disabled: true},
		{ID: "coursier", Name: "Coursier / Scala CLI (cs)", ShortName: "Coursier", Lane: state.LaneToolchains, Active: false, Disabled: true},
		{ID: "jbang", Name: "JBang (Java standalone)", ShortName: "JBang", Lane: state.LaneToolchains, Active: false, Disabled: true},
	}
	for _, st := range steps {
		catalog = append(catalog, providers.ProviderInfo{
			ID: st.ID, Name: st.Name, ShortName: st.ShortName, Lane: st.Lane, Active: true,
		})
	}
	theme := ui.NewTheme(ui.ModeASCII)

	cases := []struct {
		name string
		only string
		want []string
	}{
		{name: "tier1-single-index", only: "1", want: []string{"brew-update"}},
		{name: "tier1-multi-index", only: "1,5", want: []string{"brew-update", "go-tools"}},
		{name: "tier1-and-tier2-mixed", only: "1,rust", want: []string{"brew-update", "rust"}},
		{name: "tier2-exact-uv-not-uv-python", only: "uv", want: []string{"uv"}},
		{name: "tier2-exact-case-insensitive", only: "UV", want: []string{"uv"}},
		{name: "tier3-go-only-go-tools", only: "go", want: []string{"go-tools"}},
		{name: "tier3-golang-only-go-tools", only: "golang", want: []string{"go-tools"}},
		{name: "tier3-python-all-8", only: "python", want: []string{"uv", "uv-python", "pipx", "poetry", "pdm", "pixi", "conda", "pyenv"}},
		{name: "tier3-py-all-8", only: "py", want: []string{"uv", "uv-python", "pipx", "poetry", "pdm", "pixi", "conda", "pyenv"}},
		{name: "tier3-npm-group", only: "npm", want: []string{"brew-npm", "npm-global"}},
		{name: "tier3-brew-excludes-brew-npm", only: "brew", want: []string{"brew-update", "brew-upgrade", "brew-cleanup"}},
		{name: "tier3-clean-alias", only: "clean", want: []string{"brew-cleanup", "housekeeping"}},
		{name: "tier3-lane-system", only: "system", want: []string{"macos-updates"}},
		{name: "tier3-lane-services", only: "services", want: []string{"docker"}},
		{name: "tier3-lane-wrapup", only: "wrapup", want: []string{"housekeeping", "final-check"}},
		{name: "tier3-lane-wrap-up-alias", only: "wrap-up", want: []string{"housekeeping", "final-check"}},
		{name: "tier3-lane-toolchains", only: "toolchains", want: []string{"go-tools", "gcloud", "rust", "uv", "uv-python", "pipx", "poetry", "pdm", "pixi", "conda", "pyenv", "npm-global", "nvim-lazy"}},
		{name: "tier4-bounded-substring-id", only: "lazy", want: []string{"nvim-lazy"}},
		{name: "tier4-bounded-substring-shortname", only: "orb", want: []string{"docker"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel, err := selectSteps(steps, catalog, nil, "mac", "15.0", theme, cliFlags{only: tc.only})
			if err != nil {
				t.Fatalf("selectSteps(%q) unexpected error: %v", tc.only, err)
			}
			wantMap := make(map[string]bool, len(tc.want))
			for _, id := range tc.want {
				wantMap[id] = true
			}
			if !reflect.DeepEqual(sel, wantMap) {
				t.Fatalf("selectSteps(%q) = %v, want %v", tc.only, sel, wantMap)
			}
		})
	}

	errCases := []struct {
		name        string
		only        string
		wantSubstrs []string
	}{
		{name: "index-zero-out-of-range", only: "0", wantSubstrs: []string{"out of range", "1.."}},
		{name: "index-too-large", only: "99", wantSubstrs: []string{"out of range"}},
		{name: "single-char-blocked-from-tier4", only: "g", wantSubstrs: []string{"no step matches"}},
		{name: "name-only-not-matched-in-tier4", only: "google", wantSubstrs: []string{"no step matches"}},
		{name: "dormant-exact-id", only: "azure-cli", wantSubstrs: []string{"dormant/disabled", "macup providers"}},
		{name: "dormant-alias-az-never-matches-nvim-lazy", only: "az", wantSubstrs: []string{"dormant/disabled", "macup providers"}},
		{name: "dormant-alias-k8s", only: "k8s", wantSubstrs: []string{"dormant/disabled", "macup providers"}},
		{name: "disabled-exact-id", only: "macports", wantSubstrs: []string{"disabled on this Mac via config", "macup providers"}},
		{name: "disabled-alias-port", only: "port", wantSubstrs: []string{"disabled on this Mac via config", "macup providers"}},
		{name: "disabled-group-alias-jvm", only: "jvm", wantSubstrs: []string{"disabled on this Mac via config", "macup providers"}},
		{name: "unknown-lists-active-steps", only: "does-not-exist", wantSubstrs: []string{"no step matches", "brew-update"}},
		{name: "empty-csv", only: " ,  ", wantSubstrs: []string{"--only requires"}},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := selectSteps(steps, catalog, nil, "mac", "15.0", theme, cliFlags{only: tc.only})
			if err == nil {
				t.Fatalf("selectSteps(%q) succeeded, want error containing %v", tc.only, tc.wantSubstrs)
			}
			for _, sub := range tc.wantSubstrs {
				if !strings.Contains(err.Error(), sub) {
					t.Errorf("selectSteps(%q) err = %q, want substring %q", tc.only, err.Error(), sub)
				}
			}
		})
	}
}

func TestCmdProvidersFullCatalogSortDisableFlagsJSONMDAndPlainASCII(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := config.Default()
	cfg.StateDir = filepath.Join(home, "state")
	cfg.LogDir = filepath.Join(home, "logs")
	cfg.ConfigPath = filepath.Join(home, "config.toml")
	cfg.AutoDiscoverEcosystems = true
	cfg.DisableSteps = []string{"go-tools", "rust"}
	cfg.CustomSteps = []config.CustomStep{
		{ID: "my-custom", Name: "Custom | Step `alpha`", Lane: "toolchains", UpdateCmd: "true"},
	}

	brewDir := filepath.Join(home, "brew")
	brew := &providers.BrewEnv{
		Bin:    filepath.Join(brewDir, "bin", "brew"),
		Prefix: brewDir,
		NPM:    filepath.Join(brewDir, "bin", "npm"),
		Node:   filepath.Join(brewDir, "bin", "node"),
		Claude: filepath.Join(brewDir, "bin", "claude"),
	}
	_, catalog := providers.BuildSteps(context.Background(), cfg, &fakeEmptyRunner{}, brew)
	if len(catalog) < 50 {
		t.Fatalf("expected full universal catalog (>= 50 providers), got %d", len(catalog))
	}

	// Verify deterministic active-first -> lane -> ID ordering even when input slice is reversed.
	rev := make([]providers.ProviderInfo, len(catalog))
	for i := range catalog {
		rev[i] = catalog[len(catalog)-1-i]
	}

	code1, jsonOut1 := captureStdout(t, func() int {
		return cmdProviders(cfg, catalog, cliFlags{subcmd: "providers", jsonOut: true})
	})
	code2, jsonOut2 := captureStdout(t, func() int {
		return cmdProviders(cfg, rev, cliFlags{subcmd: "providers", jsonOut: true})
	})
	if code1 != 0 || code2 != 0 || jsonOut1 != jsonOut2 {
		t.Fatalf("cmdProviders --json ordering not deterministic: code1=%d code2=%d equal=%v", code1, code2, jsonOut1 == jsonOut2)
	}

	var rows []map[string]any
	if err := json.Unmarshal([]byte(jsonOut1), &rows); err != nil {
		t.Fatalf("invalid JSON array from cmdProviders: %v", err)
	}
	if len(rows) != len(catalog) {
		t.Fatalf("expected %d JSON rows (matching catalog), got %d", len(catalog), len(rows))
	}

	wantKeys := []string{"id", "name", "lane", "status", "active", "disabled", "auto_discovered", "autonomy", "origin"}
	statusOrder := map[string]int{"active": 0, "dormant": 1, "disabled": 2}
	laneOrder := make(map[string]int, len(state.LaneOrder))
	for i, l := range state.LaneOrder {
		laneOrder[string(l)] = i
	}
	byID := make(map[string]map[string]any, len(rows))
	for i, row := range rows {
		for _, k := range wantKeys {
			if _, ok := row[k]; !ok {
				t.Errorf("row[%d] missing expected snake_case key %q", i, k)
			}
		}
		id, _ := row["id"].(string)
		byID[id] = row
		aut, _ := row["autonomy"].(string)
		if aut != "safe" && aut != "idle-only" && aut != "interactive" {
			t.Errorf("row %q invalid autonomy %q", id, aut)
		}
		if i > 0 {
			prev := rows[i-1]
			ps, cs := statusOrder[prev["status"].(string)], statusOrder[row["status"].(string)]
			if ps > cs {
				t.Errorf("status order violated at %d: %v before %v", i, prev["id"], row["id"])
			}
			if ps == cs {
				pl, cl := laneOrder[prev["lane"].(string)], laneOrder[row["lane"].(string)]
				if pl > cl {
					t.Errorf("lane order violated at %d: %v (%v) before %v (%v)", i, prev["id"], prev["lane"], row["id"], row["lane"])
				}
				if pl == cl && strings.ToLower(prev["id"].(string)) > strings.ToLower(id) {
					t.Errorf("ID alphabetical order violated at %d: %v before %v", i, prev["id"], id)
				}
			}
		}
	}

	// Verify core built-in, disabled, and custom providers appear with expected metadata.
	for _, coreID := range []string{"brew-update", "final-check"} {
		if byID[coreID] == nil {
			t.Errorf("expected core provider %q in catalog JSON", coreID)
		}
	}
	for _, disID := range []string{"go-tools", "rust", "macports"} {
		row := byID[disID]
		if row == nil || row["status"] != "disabled" || row["disabled"] != true || row["active"] != false {
			t.Errorf("provider %q expected disabled status, got %+v", disID, row)
		}
	}
	if cust := byID["my-custom"]; cust == nil || cust["origin"] != "config.toml" || cust["autonomy"] != "interactive" {
		t.Errorf("custom provider JSON mismatch: %+v", cust)
	}

	// Unknown flag exits 2.
	if code := cmdProviders(cfg, catalog, cliFlags{subcmd: "providers", subArgs: []string{"--bogus"}}); code != 2 {
		t.Fatalf("expected exit 2 for unknown providers flag, got %d", code)
	}

	// --active filters out BOTH dormant and disabled providers.
	codeAct, actJSON := captureStdout(t, func() int {
		return cmdProviders(cfg, catalog, cliFlags{subcmd: "providers", subArgs: []string{"--active"}, jsonOut: true})
	})
	if codeAct != 0 {
		t.Fatalf("cmdProviders --active --json exited %d", codeAct)
	}
	var actRows []map[string]any
	if err := json.Unmarshal([]byte(actJSON), &actRows); err != nil || len(actRows) == 0 {
		t.Fatalf("expected non-empty active JSON rows, len=%d err=%v", len(actRows), err)
	}
	for _, r := range actRows {
		if r["status"] != "active" || r["active"] != true || r["disabled"] != false {
			t.Errorf("--active included non-active row: %+v", r)
		}
	}

	// --active with zero active providers returns [] in JSON and helpful message in plain ASCII.
	onlyInactive := []providers.ProviderInfo{
		{ID: "macports", Name: "MacPorts", Lane: state.LaneSystem, Active: false, Disabled: true},
	}
	codeEmpty, emptyJSON := captureStdout(t, func() int {
		return cmdProviders(cfg, onlyInactive, cliFlags{subcmd: "providers", subArgs: []string{"--active"}, jsonOut: true})
	})
	if codeEmpty != 0 || strings.TrimSpace(emptyJSON) != "[]" {
		t.Fatalf("--active with 0 active expected [], got code=%d out=%q", codeEmpty, emptyJSON)
	}
	codeEmptyPlain, emptyPlain := captureStdout(t, func() int {
		return cmdProviders(cfg, onlyInactive, cliFlags{subcmd: "providers", subArgs: []string{"--active"}, plain: true})
	})
	if codeEmptyPlain != 0 || !strings.Contains(emptyPlain, "No active providers") {
		t.Fatalf("--active --plain with 0 active failed: code=%d out=%q", codeEmptyPlain, emptyPlain)
	}
	assertPure7BitASCII(t, "providers --active --plain (empty)", emptyPlain)

	// --md escapes pipes & backticks in Name cleanly.
	codeMD, mdOut := captureStdout(t, func() int {
		return cmdProviders(cfg, catalog, cliFlags{subcmd: "providers", md: true})
	})
	if codeMD != 0 || !strings.Contains(mdOut, `Custom \| Step`) || !strings.Contains(mdOut, "| ID | Status | Autonomy | Origin | Name |") {
		t.Fatalf("cmdProviders --md escaping/table failed (code=%d):\n%s", codeMD, mdOut)
	}

	// --plain across the full catalog contains ZERO ANSI escapes and ZERO non-ASCII bytes (> 0x7F).
	codePlain, plainOut := captureStdout(t, func() int {
		return cmdProviders(cfg, catalog, cliFlags{subcmd: "providers", plain: true})
	})
	if codePlain != 0 {
		t.Fatalf("cmdProviders --plain exited %d", codePlain)
	}
	assertPure7BitASCII(t, "providers --plain (full catalog)", plainOut)
	for _, want := range []string{"safe", "idle-only", "interactive", "active", "dormant", "disabled", "go-tools", "macports", "disable_steps"} {
		if !strings.Contains(plainOut, want) {
			t.Errorf("providers --plain missing %q", want)
		}
	}

	// --help exits 0 and is pure 7-bit ASCII with --plain.
	codeHelp, helpOut := captureStdout(t, func() int {
		return cmdProviders(cfg, catalog, cliFlags{subcmd: "providers", subArgs: []string{"--help"}, plain: true})
	})
	if codeHelp != 0 || !strings.Contains(helpOut, "--active") {
		t.Fatalf("providers --help failed: code=%d out=%q", codeHelp, helpOut)
	}
	assertPure7BitASCII(t, "providers --help --plain", helpOut)
}

// Keep config.Load and runMain confined to the fixture's paths and settings.
func isolatedCLIHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", filepath.Join(home, "Library", "LaunchAgents"))
	for _, key := range []string{
		"MACUP_CONFIG", "MACUP_STATE_DIR", "MACUP_LOG_DIR", "MACUP_BREW",
		"MACUP_THEME", "MACUP_ICONS", "MACUP_DENSITY", "MACUP_SCHEDULE_MODE",
		"MACUP_BRAND_ICON", "MACUP_MAX_WIDTH", "MACUP_JOBS",
		"MACUP_CHECK_SECURITY", "REPORT_MACOS",
	} {
		t.Setenv(key, "")
	}
	return home
}

func hasPendingDryRunUpdates(rec *state.RunRecord) bool {
	return hasPendingDryRunUpdatesWithRules(rec, nil, false)
}

func TestCheckExitCodeUnitAndEndToEnd(t *testing.T) {
	t.Run("apps-audit-adoptable-details-stay-exit-0", func(t *testing.T) {
		rec := &state.RunRecord{
			DryRun: true,
			Result: "ok",
			Steps: []state.StepRecord{
				{
					ID:             "apps-audit",
					Status:         state.StatusOK,
					PendingUpdates: 0,
					Details: []string{
						"3 unmanaged apps have Homebrew casks — run 'macup adopt' to let macup update them automatically",
					},
				},
			},
		}
		if hasPendingDryRunUpdates(rec) {
			t.Fatal("apps-audit with adoptable Details and PendingUpdates=0 must NOT trigger exit 10")
		}
		if p := triage.FromRun(rec, nil, time.Now()).ToPendingStatus(triage.PendingOpts{Mode: "check"}); p.TotalPending != 0 {
			t.Fatalf("apps-audit adoptable Details must produce TotalPending=0, got %+v", p)
		}
	})

	t.Run("pending-updates-nonzero-across-brew-and-nonbrew-steps", func(t *testing.T) {
		for _, id := range []string{"brew-upgrade", "mas", "fnm", "ruby-gems", "sdkman", "mise", "macports", "nvm", "rust", "brew-npm", "claude-code", "macos-updates", "apps-audit"} {
			rec := &state.RunRecord{
				DryRun: true,
				Result: "ok",
				Steps: []state.StepRecord{
					{ID: id, Status: state.StatusOK, PendingUpdates: 1},
				},
			}
			if !hasPendingDryRunUpdates(rec) {
				t.Errorf("step %q with PendingUpdates=1 must trigger hasPendingDryRunUpdates=true", id)
			}
		}
	})

	t.Run("end-to-end-runMain-check-exit-codes-0-10-and-1", func(t *testing.T) {
		setupIsolatedCLI := func(t *testing.T, brewOutdatedJSON, extraTOML string) (fakeBin, home string) {
			t.Helper()
			home = isolatedCLIHome(t)
			for _, k := range []string{
				"MACUP_VERBOSE", "MACUP_PARALLEL", "MACUP_NOTIFY", "UPDATE_MAS",
				"MACUP_SKIP_DOCKER", "CONTAINER_FILTER", "EXPECTED_CONTAINERS",
				"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG",
				"RBENV_VERSION", "RBENV_ROOT", "GEM_HOME",
				"HOMEBREW_FORCE_BREW_WRAPPER", "NO_COLOR",
			} {
				t.Setenv(k, "")
			}

			fakeBin = filepath.Join(home, "fakebin")
			brewPrefix := filepath.Join(home, "brew")
			if err := os.MkdirAll(fakeBin, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(brewPrefix, "Cellar"), 0o755); err != nil {
				t.Fatal(err)
			}
			brewScript := fmt.Sprintf(`#!/bin/sh
case "$1" in
  --prefix) echo %q ;;
  outdated) printf '%%s\n' '%s' ;;
  *) exit 0 ;;
esac
`, brewPrefix, brewOutdatedJSON)
			brewBin := filepath.Join(fakeBin, "brew")
			if err := os.WriteFile(brewBin, []byte(brewScript), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", fakeBin)

			cfgPath := filepath.Join(home, "config.toml")
			cfgBody := fmt.Sprintf(`brew_bin = %q
report_macos = false
audit_unmanaged_apps = false
notify = false
auto_snapshot = false
%s`, brewBin, extraTOML)
			if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("MACUP_CONFIG", cfgPath)
			return fakeBin, home
		}

		t.Run("exit-0-clean-brew", func(t *testing.T) {
			setupIsolatedCLI(t, `{"formulae":[],"casks":[]}`, "auto_discover_ecosystems = false\nskip_docker = true\n")
			code, out := captureStdout(t, func() int {
				return runMain([]string{"check", "--exit-code", "--plain", "--only", "brew-upgrade"})
			})
			if code != 0 {
				t.Fatalf("expected exit 0 on clean brew check, got %d:\n%s", code, out)
			}
			assertPure7BitASCII(t, "check --exit-code --plain (exit 0)", out)
		})

		t.Run("exit-1-invalid-brew-inventory", func(t *testing.T) {
			setupIsolatedCLI(t, `{}`, "auto_discover_ecosystems = false\nskip_docker = true\n")
			code, out := captureStdout(t, func() int {
				return runMain([]string{"check", "--exit-code", "--json", "--only", "brew-upgrade"})
			})
			var rec state.RunRecord
			if err := json.Unmarshal([]byte(out), &rec); err != nil || code != 1 {
				t.Fatalf("invalid inventory: exit %d, %v, %s", code, err, out)
			}
			for _, step := range rec.Steps {
				if step.ID == "brew-upgrade" && step.Incomplete && step.Status == state.StatusWarn && strings.Contains(step.Summary, "missing Homebrew formulae and casks") {
					return
				}
			}
			t.Fatalf("missing incomplete inventory warning: %s", out)
		})

		t.Run("exit-10-brew-pending", func(t *testing.T) {
			setupIsolatedCLI(t, `{"formulae":[{"name":"jq","installed_versions":["1.7.0"],"current_version":"1.7.1","pinned":false}],"casks":[]}`, "auto_discover_ecosystems = false\nskip_docker = true\n")
			code, out := captureStdout(t, func() int {
				return runMain([]string{"check", "--exit-code", "--plain", "--only", "brew-upgrade"})
			})
			if code != 10 {
				t.Fatalf("expected exit 10 on outdated brew check, got %d:\n%s", code, out)
			}
		})

		t.Run("exit-10-mas-pending", func(t *testing.T) {
			fakeBin, _ := setupIsolatedCLI(t, `{"formulae":[],"casks":[]}`, "auto_discover_ecosystems = false\nskip_docker = true\nupdate_mas = true\n")
			masScript := "#!/bin/sh\necho ' 425264550  Disk Speed Test  (3.4.2 -> 3.4.3)'\n"
			if err := os.WriteFile(filepath.Join(fakeBin, "mas"), []byte(masScript), 0o755); err != nil {
				t.Fatal(err)
			}
			code, out := captureStdout(t, func() int {
				return runMain([]string{"check", "--exit-code", "--plain", "--only", "mas"})
			})
			if code != 10 {
				t.Fatalf("expected exit 10 on outdated mas check, got %d:\n%s", code, out)
			}
		})

		t.Run("exit-10-ruby-gems-pending", func(t *testing.T) {
			_, home := setupIsolatedCLI(t, `{"formulae":[],"casks":[]}`, "auto_discover_ecosystems = true\nskip_docker = true\n")
			rbenvRoot := filepath.Join(home, ".rbenv")
			if err := os.MkdirAll(filepath.Join(rbenvRoot, "shims"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(rbenvRoot, "versions", "3.4.1"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(rbenvRoot, "version"), []byte("3.4.1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gemScript := "#!/bin/sh\necho 'rack (3.1.7 < 3.1.8)'\n"
			if err := os.WriteFile(filepath.Join(rbenvRoot, "shims", "gem"), []byte(gemScript), 0o755); err != nil {
				t.Fatal(err)
			}
			code, out := captureStdout(t, func() int {
				return runMain([]string{"check", "--exit-code", "--plain", "--only", "ruby-gems"})
			})
			if code != 10 {
				t.Fatalf("expected exit 10 on outdated ruby-gems check, got %d:\n%s", code, out)
			}
		})

		t.Run("exit-1-on-step-failure", func(t *testing.T) {
			fakeBin, _ := setupIsolatedCLI(t, `{"formulae":[],"casks":[]}`, "auto_discover_ecosystems = false\nskip_docker = false\ncontainer_filter = \"missing-svc\"\n")
			t.Setenv("DOCKER_CONTEXT", "colima")
			if err := os.WriteFile(filepath.Join(fakeBin, "colima"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			dockerScript := `#!/bin/sh
case "$1" in
  context) echo unix:///var/run/docker.sock ;;
  info) exit 0 ;;
  ps) exit 0 ;;
  *) exit 0 ;;
esac
`
			if err := os.WriteFile(filepath.Join(fakeBin, "docker"), []byte(dockerScript), 0o755); err != nil {
				t.Fatal(err)
			}
			code, out := captureStdout(t, func() int {
				return runMain([]string{"check", "--exit-code", "--plain", "--only", "containers"})
			})
			if code != 1 {
				t.Fatalf("expected exit 1 on failing step in check --exit-code, got %d:\n%s", code, out)
			}
		})
	})

	t.Run("buildPendingFromRun-no-double-count-macos-updates", func(t *testing.T) {
		rec := &state.RunRecord{
			DryRun: true,
			Steps: []state.StepRecord{
				{
					ID:             "macos-updates",
					Status:         state.StatusOK,
					PendingUpdates: 2,
					MacOSUpdates: []state.MacOSUpdate{
						{Label: "macOS Sequoia 15.4", Name: "macOS Sequoia 15.4"},
						{Label: "Command Line Tools", Name: "Command Line Tools", IsCLT: true},
					},
				},
				{
					ID:             "mas",
					Status:         state.StatusOK,
					PendingUpdates: 1,
					Details:        []string{"Xcode (16.2 -> 16.3)"},
				},
			},
		}
		p := triage.FromRun(rec, nil, time.Now()).ToPendingStatus(triage.PendingOpts{Mode: "check"})
		if p.MacOSUpdates != 1 || p.CLTUpdates != 1 {
			t.Fatalf("expected 1 macOS + 1 CLT update, got macos=%d clt=%d", p.MacOSUpdates, p.CLTUpdates)
		}
		if p.TotalPending != 3 {
			t.Fatalf("expected TotalPending=3 (1 macOS + 1 CLT + 1 mas, zero double-count), got %d", p.TotalPending)
		}
	})
}

type scutilDoctorRunner struct {
	out      string
	exitCode int
}

func (s scutilDoctorRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	if spec.Name == "/usr/sbin/scutil" && len(spec.Args) == 1 && spec.Args[0] == "--proxy" {
		return runner.Result{ExitCode: s.exitCode, Output: s.out}
	}
	return runner.Result{ExitCode: 1}
}
func (scutilDoctorRunner) LookPath(file string) (string, error) { return "", os.ErrNotExist }
func (scutilDoctorRunner) BaseEnv() []string                    { return nil }

func TestDoctorCorporateTLSPACAutoProxy(t *testing.T) {
	// Isolate proxy/CA env vars and host VPN agents so Check #12 stays deterministic and zero-network.
	for _, k := range []string{
		"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy",
		"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "UV_NATIVE_TLS",
	} {
		t.Setenv(k, "")
	}
	origAgents := corpNetAgents
	corpNetAgents = nil
	t.Cleanup(func() { corpNetAgents = origAgents })

	t.Run("active_pac_surfaces_sanitized_url_and_hint", func(t *testing.T) {
		mr := scutilDoctorRunner{
			out: `<dictionary> {
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : https://user:secret@pac.corp.internal/proxy.pac?token=abc
}`,
		}
		chk := diagnoseCorporateTLS(context.Background(), mr)
		if chk.Name != "Corporate TLS / Proxy" {
			t.Fatalf("Name = %q, want Corporate TLS / Proxy", chk.Name)
		}
		if chk.Status != state.StatusWarn {
			t.Fatalf("Status = %q, want warn (detail=%q)", chk.Status, chk.Detail)
		}
		if !strings.Contains(chk.Detail, "macOS PAC auto-proxy active (https://pac.corp.internal/proxy.pac)") {
			t.Fatalf("Detail missing sanitized PAC URL: %q", chk.Detail)
		}
		if !strings.Contains(chk.Detail, ".pac") || !strings.Contains(chk.Fix, "HTTPS_PROXY") {
			t.Fatalf("expected actionable .pac / HTTPS_PROXY guidance, detail=%q fix=%q", chk.Detail, chk.Fix)
		}
		for _, leak := range []string{"user", "secret", "token", "abc"} {
			if strings.Contains(chk.Detail, leak) || strings.Contains(chk.Fix, leak) {
				t.Errorf("PAC doctor check leaked %q: detail=%q fix=%q", leak, chk.Detail, chk.Fix)
			}
		}
		rendered := ui.RenderDoctorCard(ui.DoctorReport{Checks: []ui.DoctorCheck{chk}, Warnings: 1}, 88, ui.NewTheme(ui.ModeASCII))
		assertPure7BitASCII(t, "doctor Check #12 PAC --plain", rendered)
	})

	t.Run("active_pac_with_malformed_url_uses_safe_placeholder", func(t *testing.T) {
		mr := scutilDoctorRunner{
			out: "<dictionary> {\n  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : file:///etc/proxy.pac\n}",
		}
		chk := diagnoseCorporateTLS(context.Background(), mr)
		if chk.Status != state.StatusWarn || !strings.Contains(chk.Detail, "macOS PAC auto-proxy active (configured)") {
			t.Fatalf("expected warn with safe placeholder, got status=%q detail=%q", chk.Status, chk.Detail)
		}
		if strings.Contains(chk.Detail, "/etc/proxy.pac") {
			t.Fatalf("raw non-http PAC URL leaked into detail: %q", chk.Detail)
		}
	})

	t.Run("disabled_pac_keeps_clean_no_corporate_proxy_status", func(t *testing.T) {
		mr := scutilDoctorRunner{
			out: "<dictionary> {\n  ProxyAutoConfigEnable : 0\n  ProxyAutoConfigURLString : https://pac.corp.internal/proxy.pac\n}",
		}
		chk := diagnoseCorporateTLS(context.Background(), mr)
		want := "No corporate proxy or TLS-intercepting agent detected (standard macOS roots)"
		if chk.Status != state.StatusOK || chk.Detail != want || chk.Fix != "" {
			t.Fatalf("disabled PAC check = %+v, want OK %q with empty Fix", chk, want)
		}
	})

	t.Run("scutil_failure_and_nil_runner_stay_clean_ok", func(t *testing.T) {
		want := "No corporate proxy or TLS-intercepting agent detected (standard macOS roots)"
		for _, r := range []runner.Runner{nil, scutilDoctorRunner{exitCode: 1}} {
			chk := diagnoseCorporateTLS(context.Background(), r)
			if chk.Status != state.StatusOK || chk.Detail != want {
				t.Fatalf("check(%T) = %+v, want OK %q", r, chk, want)
			}
		}
	})
}
