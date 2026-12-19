package providers

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

func TestCheckPrefetchRecommendationParity(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AuditUnmanagedApps, cfg.ReportMacOS, cfg.CheckSecurityAdvisories = false, false, true
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(home, "brew")}
	seedTempBrew7Catalog(t, home, []map[string]any{{"token": "disabled-app", "disabled": true}})
	formulae, err := json.Marshal(map[string]string{"payload": `[{"name":"curl"},{"name":"lib"},{"name":"disabled-tool","disabled":true}]`})
	if err != nil {
		t.Fatal(err)
	}
	mkFile(t, filepath.Join(home, "Library", "Caches", "Homebrew", "api", "formula.jws.json"), string(formulae), 0o600)
	mkFile(t, filepath.Join(brew.Prefix, "Cellar", "client", "1.0", "INSTALL_RECEIPT.json"), `{"runtime_dependencies":[{"full_name":"curl"}]}`, 0o600)

	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "formula:curl", IgnoreVersion: "1.1"})
	stub := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) == 0 {
			return runner.Result{}
		}
		switch spec.Args[0] {
		case "outdated":
			return runner.Result{Output: `{"formulae":[
				{"name":"curl","installed_versions":["1.0"],"current_version":"1.1"},
				{"name":"lib","installed_versions":["1.0"],"current_version":"1.1","pinned":true},
				{"name":"disabled-tool","installed_versions":["1.0"],"current_version":"1.1"}],
				"casks":[{"name":"disabled-app","installed_versions":["1.0"],"current_version":"1.1"}]}`}
		case "vulns":
			return runner.Result{ExitCode: 1, Stdout: `{"checked":3,"complete":true,"findings":[
				{"formula":"curl","vulnerabilities":[{"id":"CVE-2026-1234","severity":"HIGH","fixed_versions":["1.1"]}]},
				{"formula":"lib","vulnerabilities":[{"id":"CVE-2026-1235","severity":"CRITICAL","fixed_versions":["1.1"]}]}
			]}`}
		case "fetch":
			if spec.Args[len(spec.Args)-1] != "curl" {
				t.Errorf("fetched pinned or disabled package: %v", spec.Args)
			}
		}
		return runner.Result{}
	}}
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{brewUpgradeStep(brew)}, Config: cfg, Runner: stub, Rules: rules, DryRun: true})
	check := triage.FromRun(rec, rules, now).ToPendingStatus(triage.PendingOpts{Mode: "check"})
	pf, plan := RunPrefetchPlan(t.Context(), cfg, stub, brew, rules)
	if !plan.Fetched["formula:curl"] || len(plan.Fetched) != 1 {
		t.Fatalf("unexpected fetched packages: %+v", plan.Fetched)
	}
	for _, p := range []*state.PendingStatus{check, pf} {
		// This fixture disables macOS, so the fleet check cannot count both sources.
		if p.SecurityChecksEnabled || p.Incomplete || p.TotalPending != 1 || p.SnoozedCount != 1 || len(p.Entries) != 2 {
			t.Fatalf("%s: wrong scan metadata %+v", p.Mode, p)
		}
		pr := triage.FromPending(p, rules, now)
		got := pr.Recommendations(nil)
		if len(got) != 1 || got[0].Name != "lib" || got[0].Priority != "security" || !strings.Contains(got[0].Advice, "pin") || pr.FleetSecurityFindings() != 2 || pr.HasInstallableUpdates(false) {
			t.Errorf("%s: wrong advice or finding count: %+v", p.Mode, got)
		}
		got = triage.FromPending(p, nil, now).Recommendations(nil)
		if len(got) != 2 || got[0].Name != "curl" || !strings.Contains(got[0].Impact, "dependent packages: 1") {
			t.Errorf("%s: missing dependent after unsnooze: %+v", p.Mode, got)
		}
	}
}

func TestIncompleteBrewScans(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AuditUnmanagedApps, cfg.ReportMacOS, cfg.CheckSecurityAdvisories = false, false, true
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	for _, tc := range []struct {
		name                      string
		outdated                  runner.Result
		updateFailed, wantPartial bool
	}{
		{"empty inventory", runner.Result{Output: `{"formulae":[],"casks":[]}`}, false, false},
		{"failed update", runner.Result{Output: `{"formulae":[],"casks":[]}`}, true, false},
		{"unusable response", runner.Result{Output: "Warning: no usable response"}, false, true},
		{"failed command", runner.Result{ExitCode: 1, Output: "Error: stale metadata"}, false, true},
		{"invalid empty object", runner.Result{Output: "{}"}, false, true},
		{"partial advisory scan", runner.Result{Output: `{"formulae":[{"name":"foo","current_version":"1.1"}],"casks":[]}`}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
				if spec.Name == "/usr/sbin/scutil" {
					return runner.Result{Output: "IPv4 network interface information\n   en0 : flags      : 0x5 (IPv4,DNS)\n   REACH : 0x00000002 (Reachable)\n"}
				}
				if len(spec.Args) > 0 {
					switch spec.Args[0] {
					case "update":
						if tc.updateFailed {
							return runner.Result{ExitCode: 1, Output: "brew update failed"}
						}
					case "outdated":
						return tc.outdated
					case "vulns":
						return runner.Result{Stdout: `{"findings":[],"complete":false}`}
					}
				}
				return runner.Result{}
			}}
			rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{brewUpgradeStep(brew)}, Config: cfg, Runner: stub, DryRun: true})
			if p := triage.FromRun(rec, nil, time.Time{}); p.Incomplete != tc.wantPartial {
				t.Errorf("check incomplete = %v, want %v", p.Incomplete, tc.wantPartial)
			}
			p, plan := RunPrefetchPlan(t.Context(), cfg, stub, brew, nil)
			if p.Incomplete != (tc.updateFailed || tc.wantPartial) || tc.updateFailed && len(plan.BrewOutdated) > 0 {
				t.Errorf("unexpected prefetch incomplete=%v, reusable inventory=%s", p.Incomplete, plan.BrewOutdated)
			}
		})
	}
}

func TestMacOSCheckAndPrefetchFailureParity(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AuditUnmanagedApps, cfg.ReportMacOS, cfg.CheckSecurityAdvisories = false, true, false
	for _, tc := range []struct {
		result  runner.Result
		partial bool
	}{
		{runner.Result{Output: "No new software available."}, false},
		{runner.Result{Output: "Unrecognized output"}, true},
		{runner.Result{TimedOut: true, Output: "No new software available."}, true},
	} {
		stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result { return tc.result }}
		check := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{macOSStep(cfg, false)}, Config: cfg, Runner: stub, DryRun: true})
		p, plan := RunPrefetchPlan(t.Context(), cfg, stub, nil, nil)
		if check.Steps[0].Incomplete != tc.partial || p.Incomplete != tc.partial || plan.MacOSChecked == tc.partial {
			t.Errorf("unexpected scan result for %+v: check partial=%v, prefetch partial=%v, reusable=%v", tc.result, check.Steps[0].Incomplete, p.Incomplete, plan.MacOSChecked)
		}
	}
}
