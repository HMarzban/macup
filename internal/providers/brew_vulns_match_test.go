package providers

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func scanOne(t *testing.T, name, installed, target, stdout string) ([]state.FormulaVuln, *vulnsStubRunner) {
	t.Helper()
	stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Stdout: stdout}
	}}
	out := []BrewOutdatedFormula{{Name: name, InstalledVersions: []string{installed}, CurrentVersion: target}}
	got, _, _, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, out, nil, "/", nil)
	return got, stub
}

func findCVE(t *testing.T, fv state.FormulaVuln, cve string) state.VulnEntry {
	t.Helper()
	var hits []state.VulnEntry
	for _, v := range fv.Vulnerabilities {
		if v.CVE == cve {
			hits = append(hits, v)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("%s: want exactly one merged entry, got %d in %+v", cve, len(hits), fv.Vulnerabilities)
	}
	return hits[0]
}

// testdata is `brew vulns --json -- curl` (Homebrew 7.0.24) on a curl 8.3.0 keg.
func TestBrewVulnsRealCurlOutput(t *testing.T) {
	data, err := os.ReadFile("testdata/brew_vulns_curl_8.3.0.json")
	if err != nil {
		t.Fatal(err)
	}
	got, stub := scanOne(t, "curl", "8.3.0", "8.17.0", string(data))
	if args := strings.Join(stub.calls[0].Args, " "); strings.Contains(args, "fix-available") {
		t.Errorf("--fix-available drops the NVD records: %q", args)
	}
	if len(got) != 1 {
		t.Fatalf("want one curl finding, got %+v", got)
	}
	fv := got[0]
	if !fv.HasHighOrCriticalFix() || fv.MaxSeverity != state.SeverityHigh {
		t.Fatalf("curl 8.3.0 -> 8.17.0 fixes HIGH advisories, got max=%s fixable=%v", fv.MaxSeverity, fv.FixAvailable)
	}
	// Six CRITICAL advisories are only fixed from 8.21.0: reported, not credited.
	if !fv.UnverifiedHighOrCritical() || len(fv.Vulnerabilities) != brewVulnsDetailLimit ||
		!slices.ContainsFunc(fv.Vulnerabilities, func(v state.VulnEntry) bool { return v.FixUnverified && v.Severity == state.SeverityCritical }) {
		t.Errorf("unverified CRITICAL advisories must survive the display limit: %+v", fv.Vulnerabilities)
	}
	later, _ := scanOne(t, "curl", "8.3.0", "8.22.0", string(data))
	if len(later) != 1 || later[0].MaxSeverity != state.SeverityCritical || !later[0].HasHighOrCriticalFix() {
		t.Errorf("8.22.0 fixes the CRITICAL advisories too: %+v", later)
	}
	socks := findCVE(t, fv, "CVE-2023-38545")
	if socks.FixUnverified || !socks.Severity.IsHighOrCritical() || !slices.Equal(socks.FixedVersions, []string{"8.4.0"}) {
		t.Errorf("CVE-2023-38545 must be verified as fixed by 8.4.0 with no commit SHAs, got %+v", socks)
	}
	seen := map[string]bool{}
	for _, v := range fv.Vulnerabilities {
		if seen[v.CVE] && v.CVE != "" {
			t.Errorf("%s listed twice", v.CVE)
		}
		seen[v.CVE] = true
	}
}

func TestBrewVulnsFixMatching(t *testing.T) {
	sha := "172e54cda18412da73fd8eb4e444e8a5b371ca59"
	tests := []struct {
		name, installed, target, fixes string
		verified                       bool
	}{
		{"commit SHA beside a release", "8.3.0", "8.5.0", `["8.4.0","` + sha + `"]`, true},
		{"minor jump over the fix", "3.3.1", "3.4.0", `["3.3.2"]`, true},
		{"letter release", "3.5", "3.5a", `["3.5a"]`, true},
		{"letter release not reached", "3.5", "3.5a", `["3.5b"]`, false},
		{"portable release", "9.9p1", "10.0p2", `["10.0"]`, true},
		{"target past every branch", "8.3.0", "8.17.0", `["7.88.2","8.4.0"]`, true},
		{"release candidate of the fix", "1.0", "2.0rc1", `["2.0"]`, false},
		{"commit SHA only", "8.3.0", "8.17.0", `["` + sha + `"]`, false},
		{"no fix recorded", "8.3.0", "8.17.0", `[]`, false},
		{"revision-only bump", "8.3.0", "8.3.0_1", `["8.4.0"]`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := scanOne(t, "jq", tc.installed, tc.target, fmt.Sprintf(
				`{"checked":1,"complete":true,"findings":[{"formula":"jq","vulnerabilities":[{"id":"CVE-2026-2525","severity":"CRITICAL","fixed_versions":%s}]}]}`, tc.fixes))
			if len(got) != 1 {
				t.Fatalf("an open advisory must never be dropped, got %+v", got)
			}
			e := findCVE(t, got[0], "CVE-2026-2525")
			if e.FixUnverified == tc.verified || got[0].HasHighOrCriticalFix() != tc.verified {
				t.Errorf("verified=%v want %v (%+v)", !e.FixUnverified, tc.verified, e)
			}
		})
	}
}

func TestBrewVulnsMergesTwinRecordsTakingHighestSeverity(t *testing.T) {
	got, _ := scanOne(t, "jq", "8.3.0", "8.17.0", `{"checked":1,"complete":true,"findings":[{"formula":"jq","vulnerabilities":[
		{"id":"CURL-CVE-2026-1","severity":"MEDIUM","summary":"overflow","aliases":["CVE-2026-1000"],"fixed_versions":["8.4.0"]},
		{"id":"CVE-2026-1000","severity":"CRITICAL","aliases":["CURL-CVE-2026-1"],"fixed_versions":["172e54cda18412da73fd8eb4e444e8a5b371ca59"]}]}]}`)
	e := findCVE(t, got[0], "CVE-2026-1000")
	if e.Severity != state.SeverityCritical || e.FixUnverified || e.Summary != "overflow" || got[0].MaxSeverity != state.SeverityCritical {
		t.Errorf("merged entry wrong: %+v", e)
	}
}

func TestBrewVulnsUnverifiedIsNotClaimedAsFixed(t *testing.T) {
	got, _ := scanOne(t, "jq", "1.7", "1.8", `{"checked":1,"complete":true,"findings":[{"formula":"jq","vulnerabilities":[
		{"id":"CVE-2026-1111","severity":"LOW","fixed_versions":["1.8"]},
		{"id":"CVE-2026-2222","severity":"CRITICAL","fixed_versions":["1.9"]}]}]}`)
	fv := got[0]
	if fv.MaxSeverity != state.SeverityLow || fv.HasHighOrCriticalFix() {
		t.Errorf("severity of the offered fix must not borrow an unverified CRITICAL: %+v", fv)
	}
	if ids := fv.CVEs(); !slices.Equal(ids, []string{"CVE-2026-1111"}) {
		t.Errorf("CVEs() feeds the fixed list, got %v", ids)
	}
	if !fv.UnverifiedHighOrCritical() {
		t.Error("the unverified CRITICAL must still be reported")
	}
}
