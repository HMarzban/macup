package providers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func writeClassifyTestBundle(t *testing.T, appPath, execName, bundleID, ver string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(appPath, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plistBody := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleExecutable</key><string>` + execName + `</string>
  <key>CFBundleIdentifier</key><string>` + bundleID + `</string>
  <key>CFBundleShortVersionString</key><string>` + ver + `</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "Info.plist"), []byte(plistBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appPath, "Contents", "MacOS", execName), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestBrewClassifyExplainPrefetchUpgradeParity(t *testing.T) {
	home := isolateEcosystemEnv(t)
	tmp := t.TempDir()
	if real, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = real
	}
	appsDir := filepath.Join(tmp, "Applications")
	brewPrefix := filepath.Join(tmp, "brew")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	// 1. mismatchapp: installed bundle ID does NOT match catalog KnownBundleIDs -> BundleIDMismatch!
	mismatchPath := filepath.Join(appsDir, "Mismatch.app")
	writeClassifyTestBundle(t, mismatchPath, "Mismatch", "com.evil.other", "1.0.0")
	// 2. selfupapp: AutoUpdates=true and on-disk version 3.0.0 >= Homebrew 2.0.0 -> OnDiskNewer!
	selfUpPath := filepath.Join(appsDir, "SelfUp.app")
	writeClassifyTestBundle(t, selfUpPath, "SelfUp", "com.example.selfup", "3.0.0")
	// 3. goodapp: clean eligible pure-.app cask!
	goodPath := filepath.Join(appsDir, "GoodApp.app")
	writeClassifyTestBundle(t, goodPath, "GoodApp", "com.example.good", "1.0.0")
	// 4. minosapp: requires macOS 99.0 -> MinMacOS blocked!
	minOSPath := filepath.Join(appsDir, "MinOS.app")
	writeClassifyTestBundle(t, minOSPath, "MinOS", "com.example.minos", "1.0.0")

	seedTempBrew7Catalog(t, home, []map[string]any{
		{
			"token":        "mismatchapp",
			"version":      "2.0.0",
			"auto_updates": false,
			"artifacts":    []any{map[string]any{"app": []any{"Mismatch.app"}}, map[string]any{"uninstall": []any{map[string]any{"quit": "com.vendor.legit"}}}},
		},
		{
			"token":        "selfupapp",
			"version":      "2.0.0",
			"auto_updates": true,
			"artifacts":    []any{map[string]any{"app": []any{"SelfUp.app"}}, map[string]any{"uninstall": []any{map[string]any{"quit": "com.example.selfup"}}}},
		},
		{
			"token":        "goodapp",
			"version":      "1.1.0",
			"auto_updates": false,
			"artifacts":    []any{map[string]any{"app": []any{"GoodApp.app"}}, map[string]any{"uninstall": []any{map[string]any{"quit": "com.example.good"}}}},
		},
		{
			"token":      "minosapp",
			"version":    "2.0.0",
			"depends_on": map[string]any{"macos": map[string]any{">=": []any{"99.0"}}},
			"artifacts":  []any{map[string]any{"app": []any{"MinOS.app"}}},
		},
		{
			"token":     "ignoredapp",
			"version":   "2.0.0",
			"artifacts": []any{map[string]any{"app": []any{"Ignored.app"}}},
		},
	})

	outdatedJSON := `{
		"formulae": [
			{"name":"jq","installed_versions":["1.7.1"],"current_version":"1.7.2","pinned":false},
			{"name":"pinned-tool","installed_versions":["1.0.0"],"current_version":"2.0.0","pinned":true,"pinned_version":"1.0.0"}
		],
		"casks": [
			{"name":"mismatchapp","installed_versions":["1.0.0"],"current_version":"2.0.0"},
			{"name":"selfupapp","installed_versions":["1.0.0"],"current_version":"2.0.0"},
			{"name":"goodapp","installed_versions":["1.0.0"],"current_version":"1.1.0"},
			{"name":"minosapp","installed_versions":["1.0.0"],"current_version":"2.0.0"},
			{"name":"ignoredapp","installed_versions":["1.0.0"],"current_version":"2.0.0"}
		]
	}`

	cfg := testIsolatedConfig(t)
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.IgnoreCasks = []string{"ignoredapp"}
	cfg.ReportMacOS = false
	cfg.AuditUnmanagedApps = false
	cfg.CheckSparkleUpdates = false
	cfg.CheckSecurityAdvisories = false
	cfg.DeferRunningApps = false
	cfg.Schedule.Mode = "smart-apply"

	brew := &BrewEnv{Bin: "/fake/brew", Prefix: brewPrefix}
	st := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Now()

	var fetchedCasks []string
	var upgradedCasks []string
	r := &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/cp" {
			return runner.Result{Err: os.CopyFS(spec.Args[3], os.DirFS(spec.Args[2]))}
		}
		if spec.Name == "/usr/bin/sw_vers" {
			return runner.Result{ExitCode: 0, Output: "15.3\n"}
		}
		if len(spec.Args) == 0 {
			return runner.Result{ExitCode: 0}
		}
		switch spec.Args[0] {
		case "outdated":
			return runner.Result{ExitCode: 0, Output: outdatedJSON}
		case "fetch":
			if slices.Contains(spec.Args, "--cask") {
				fetchedCasks = append(fetchedCasks, spec.Args[len(spec.Args)-1])
			}
		case "upgrade":
			if slices.Contains(spec.Args, "--cask") {
				upgradedCasks = append(upgradedCasks, spec.Args[len(spec.Args)-1])
			} else {
				_ = os.MkdirAll(filepath.Join(brewPrefix, "Cellar", "jq", "1.7.2"), 0o755)
			}
		}
		return runner.Result{ExitCode: 0}
	}}

	// 1. ExplainBrewPolicy parity
	decs, err := ExplainBrewPolicy(context.Background(), cfg, st, r, brew, nil, nil, now)
	if err != nil {
		t.Fatalf("ExplainBrewPolicy error: %v", err)
	}
	byName := make(map[string]automate.PolicyDecision, len(decs))
	for _, d := range decs {
		byName[d.Name] = d
	}
	if _, ok := byName["pinned-tool"]; ok {
		t.Fatal("explain must omit pinned formula")
	}
	if _, ok := byName["ignoredapp"]; ok {
		t.Fatal("explain must omit ignored cask")
	}
	if _, ok := byName["selfupapp"]; ok {
		t.Fatal("explain must omit on-disk self-updated cask")
	}
	if d, ok := byName["mismatchapp"]; !ok || d.Action != automate.ActionDefer || !slices.Contains(d.Assessment.Tags, state.TagBundleIDMismatch) {
		t.Fatalf("explain must defer mismatchapp with TagBundleIDMismatch, got %+v (ok=%v)", d, ok)
	}
	if d, ok := byName["minosapp"]; !ok || d.Action != automate.ActionDefer || !slices.Contains(d.Assessment.Tags, state.TagMinMacOS) {
		t.Fatalf("explain must defer minosapp with TagMinMacOS, got %+v (ok=%v)", d, ok)
	}
	if _, ok := byName["goodapp"]; !ok {
		t.Fatalf("explain must include goodapp, got %+v", byName)
	}

	// 2. RunPrefetchPlan parity (closes prefetch.go:201 BundleIDMismatch & on-disk gap!)
	pfPending, _ := RunPrefetchPlan(context.Background(), cfg, r, brew, nil)
	if !slices.Equal(pfPending.OutdatedFormulae, []string{"jq"}) {
		t.Fatalf("prefetch formulae = %v, want [jq]", pfPending.OutdatedFormulae)
	}
	if !slices.Equal(pfPending.OutdatedCasks, []string{"goodapp"}) {
		t.Fatalf("prefetch casks = %v, want [goodapp] (mismatchapp, selfupapp, minosapp, ignoredapp must be excluded)", pfPending.OutdatedCasks)
	}
	if slices.Contains(fetchedCasks, "mismatchapp") || slices.Contains(fetchedCasks, "selfupapp") || slices.Contains(fetchedCasks, "minosapp") {
		t.Fatalf("prefetch must NOT fetch blocked/on-disk-newer casks, fetched=%v", fetchedCasks)
	}

	// 3. brew-upgrade step parity
	fetchedCasks = nil
	upgradedCasks = nil
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(brew)},
		Config: cfg,
		Runner: r,
		Store:  st,
	})
	if !slices.Equal(upgradedCasks, []string{"goodapp"}) {
		t.Fatalf("brew-upgrade upgraded casks = %v, want [goodapp]", upgradedCasks)
	}
	if slices.Contains(fetchedCasks, "selfupapp") || slices.Contains(fetchedCasks, "mismatchapp") || slices.Contains(fetchedCasks, "minosapp") {
		t.Fatalf("brew-upgrade must NOT fetch selfupapp/mismatchapp/minosapp, fetched=%v", fetchedCasks)
	}
	var gotMismatchDef, gotMinOSDef bool
	for _, dc := range rec.Steps[0].DeferredCasks {
		if dc.Cask == "mismatchapp" && slices.Contains(dc.RiskTags, state.TagBundleIDMismatch) {
			gotMismatchDef = true
		}
		if dc.Cask == "minosapp" && slices.Contains(dc.RiskTags, state.TagMinMacOS) {
			gotMinOSDef = true
		}
	}
	if !gotMismatchDef || !gotMinOSDef {
		t.Fatalf("expected mismatchapp & minosapp in DeferredCasks, got %+v", rec.Steps[0].DeferredCasks)
	}

	// 4. ValidateStagedCaskPolicy rejects BundleIDMismatch & manual-only rules.
	cat := LoadBrew7Catalog()
	if ok, _ := ValidateStagedCaskPolicy(cfg, brew, cat, state.StagedCask{Token: "mismatchapp", AppName: "Mismatch.app", OldVer: "1.0.0", NewVer: "2.0.0"}, nil, nil, now); ok {
		t.Fatal("ValidateStagedCaskPolicy must reject BundleIDMismatch cask")
	}
	rules := state.NewRuleSet()
	rules.SetPolicy(state.RuleKey("cask", "goodapp"), state.PolicyManualOnly)
	if ok, _ := ValidateStagedCaskPolicy(cfg, brew, cat, state.StagedCask{Token: "goodapp", AppName: "GoodApp.app", OldVer: "1.0.0", NewVer: "1.1.0"}, rules, nil, now); ok {
		t.Fatal("ValidateStagedCaskPolicy must reject manual-only cask")
	}
}
