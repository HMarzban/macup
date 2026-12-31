package providers

import (
	"fmt"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestBrewVulnsCoverageAndPatchedFormulae(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		incomplete   bool
	}{
		{"missing findings", `{"checked":1,"complete":true}`, true},
		{"null findings", `{"checked":1,"complete":true,"findings":null}`, true},
		{"missing open list", `{"checked":1,"complete":true,"findings":[{"formula":"jq","patched":[{"id":"CVE-2026-2525"}]}]}`, true},
		{"already patched", `{"checked":1,"complete":true,"findings":[{"formula":"jq","vulnerabilities":[],"patched":[{"id":"CVE-2026-2525"}]}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
				return runner.Result{Stdout: tc.output}
			}}
			out := []BrewOutdatedFormula{{Name: "jq", InstalledVersions: []string{"1.7"}, CurrentVersion: "1.8"}}
			got, _, partial, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, out, nil, "/", nil)
			if partial != tc.incomplete || len(got) != 0 {
				t.Fatalf("incomplete=%v findings=%+v", partial, got)
			}
		})
	}
}

func TestBrewVulnsOnlyCreditsFixesInOfferedVersion(t *testing.T) {
	for _, tc := range []struct {
		name, target, fixed string
		covered             bool
	}{
		{"upstream ahead", "1.8", `["1.9"]`, false},
		{"fix on older branch", "1.8", `["1.6.1","1.9"]`, false},
		{"unrecognized fix", "1.8", `["unknown"]`, false},
		{"no target", "", `["1.8"]`, false},
		{"downgrade", "1.6", `["1.6"]`, false},
		{"ambiguous branches", "1.9.1", `["1.8","2.1"]`, false},
		{"past every fixed branch", "3.0", `["1.8","2.1"]`, true},
		{"same branch patch among branches", "1.8.1", `["1.8","2.1"]`, true},
		{"same branch multi-branch fix", "1.8.5", `["1.6.9","1.8.4","2.1.0"]`, true},
		{"same branch requires later fix", "1.8.1", `["1.8.0","1.8.2"]`, false},
		{"exact match plus later same-branch fix", "1.8.1", `["1.8.1","1.8.2"]`, false},
		{"same branch future fix only", "1.8.1", `["1.6.9","1.8.2","2.1.0"]`, false},
		{"different upstream revision", "1.8_2", `["1.8_3"]`, false},
		{"merged versions", "1.8", `["1.8,2.0"]`, false},
		{"exact match among branches", "2.1", `["1.8","v2.1"]`, true},
		{"brew revision", "1.8_2", `["v1.8","2.1"]`, true},
		{"later patch", "1.8.1", `["1.8"]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
				return runner.Result{ExitCode: 1, Stdout: fmt.Sprintf(`{"checked":1,"complete":true,"findings":[{"formula":"jq","version":"1.7","vulnerabilities":[
					{"id":"CVE-2026-2525","severity":"CRITICAL","fixed_versions":%s}]}]}`, tc.fixed)}
			}}
			out := []BrewOutdatedFormula{{Name: "jq", InstalledVersions: []string{"1.7_1"}, CurrentVersion: tc.target}}
			got, _, partial, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, out, nil, "/", nil)
			credited := len(got) == 1 && got[0].HasHighOrCriticalFix()
			if partial == tc.covered || credited != tc.covered || !listedAsUnverified(got, tc.covered) {
				t.Fatalf("incomplete=%v findings=%+v", partial, got)
			}
		})
	}
}

func TestBrewUpgradeOnlyResolvesIncludedCVEs(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = true
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	stub := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 {
			switch spec.Args[0] {
			case "outdated":
				return runner.Result{Output: `{"formulae":[{"name":"jq","installed_versions":["1.7"],"current_version":"1.8"}],"casks":[]}`}
			case "vulns":
				return runner.Result{ExitCode: 1, Stdout: `{"checked":1,"complete":true,"findings":[{"formula":"jq","version":"1.7","vulnerabilities":[
					{"id":"CVE-2026-1111","severity":"HIGH","fixed_versions":["1.8"]},
					{"id":"CVE-2026-2222","severity":"CRITICAL","fixed_versions":["1.9"]}]}]}`}
			}
		}
		return runner.Result{}
	}}
	rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{brewUpgradeStep(brew)}, Runner: stub, Config: cfg})
	step := rec.Steps[0]
	if !step.Incomplete || len(step.FormulaVulns) != 1 || !step.FormulaVulns[0].ResolvedInRun || len(step.Changes) != 1 {
		t.Fatalf("expected partial coverage and one upgrade: %+v", step)
	}
	ch := step.Changes[0]
	if !ch.SecurityFix || len(ch.FixedCVEs) != 1 || ch.FixedCVEs[0] != "CVE-2026-1111" {
		t.Fatalf("incorrect fixed CVEs: %+v", ch)
	}
}

func TestBrewVulnsUnknownInstalledVersionConsistency(t *testing.T) {
	for _, tc := range []struct {
		name, target, fixed string
		covered             bool
	}{
		{"single fix later patch", "1.8.1", `["1.8"]`, true},
		{"single fix ahead of target", "1.8", `["1.9"]`, false},
		{"multi-branch same branch patch", "3.3.5", `["3.2.4","3.3.4","3.4.1"]`, true},
		{"multi-branch same branch ahead", "3.3.3", `["3.2.4","3.3.4","3.4.1"]`, false},
		{"multi-branch later fix on same branch", "3.3.5", `["3.3.4","3.3.6"]`, false},
		{"non-numeric exact match", "2026a", `["2026a"]`, true},
		{"non-numeric mismatch", "2026a", `["2026b"]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
				return runner.Result{ExitCode: 1, Stdout: fmt.Sprintf(`{"checked":1,"complete":true,"findings":[{"formula":"openssl@3","vulnerabilities":[
					{"id":"CVE-2026-2525","severity":"CRITICAL","fixed_versions":%s}]}]}`, tc.fixed)}
			}}
			out := []BrewOutdatedFormula{{Name: "openssl@3", CurrentVersion: tc.target}}
			got, _, partial, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, out, nil, "/", nil)
			credited := len(got) == 1 && got[0].HasHighOrCriticalFix()
			if partial == tc.covered || credited != tc.covered || !listedAsUnverified(got, tc.covered) {
				t.Fatalf("incomplete=%v findings=%+v", partial, got)
			}
		})
	}
}

// listedAsUnverified: an advisory that cannot be credited stays listed, marked.
func listedAsUnverified(got []state.FormulaVuln, covered bool) bool {
	if len(got) != 1 || len(got[0].Vulnerabilities) != 1 {
		return false
	}
	return got[0].Vulnerabilities[0].FixUnverified == !covered
}
