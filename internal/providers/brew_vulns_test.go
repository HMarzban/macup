package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type vulnsStubRunner struct {
	mu      sync.Mutex
	calls   []runner.CmdSpec
	handler func(spec runner.CmdSpec) runner.Result
}

func (s *vulnsStubRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	s.mu.Lock()
	s.calls = append(s.calls, spec)
	h := s.handler
	s.mu.Unlock()
	if h != nil {
		return h(spec)
	}
	return runner.Result{}
}

func (s *vulnsStubRunner) LookPath(file string) (string, error) {
	return "/opt/homebrew/bin/" + file, nil
}
func (s *vulnsStubRunner) BaseEnv() []string { return nil }

func TestBrewVulnsExitCode1WithNoisyStderrAndTokenHygiene(t *testing.T) {
	stub := &vulnsStubRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			if !spec.SeparateStreams || !spec.DisableStall {
				t.Errorf("expected SeparateStreams=true and DisableStall=true, got %+v", spec)
			}
			// Verify `--` precedes formula operands and tap/invalid tokens were stripped.
			argsStr := strings.Join(spec.Args, " ")
			if !strings.Contains(argsStr, "vulns --json -- curl openssl@3") {
				t.Errorf("unexpected args: %q", argsStr)
			}
			return runner.Result{
				ExitCode: 1,
				Stderr:   "Warning: 1 installed keg from an untrusted tap not scanned\n",
				Stdout: `{
  "findings": [
    {
      "formula": "homebrew/core/curl",
      "version": "8.11.0",
      "repo_url": "https://github.com/curl/curl",
      "vulnerabilities": [
        {
          "id": "CURL-CVE-2026-1234",
          "severity": "CRITICAL",
          "summary": "HTTP/3\u001b[31m heap overflow",
          "aliases": ["CVE-2026-1234"],
          "fixed_versions": ["8.12.1"]
        },
        {
          "id": "CURL-LOW-1",
          "severity": "LOW",
          "summary": "minor issue",
          "aliases": [],
          "fixed_versions": ["8.12.1"]
        }
      ]
    }
  ],
  "checked": 2,
  "complete": true
}`,
			}
		},
	}

	brew := &BrewEnv{Bin: "/opt/homebrew/bin/brew", Prefix: "/opt/homebrew"}
	cat := &Brew7Catalog{Formulae: map[string]Brew7FormulaMeta{
		"curl":      {},
		"openssl@3": {},
	}}
	outdated := []BrewOutdatedFormula{
		{Name: "curl", InstalledVersions: []string{"8.11.0"}, CurrentVersion: "8.12.1", Pinned: true},
		{Name: "openssl@3", InstalledVersions: []string{"3.4.0"}, CurrentVersion: "3.4.1"},
		{Name: "thirdparty/tap/foo", InstalledVersions: []string{"1.0"}, CurrentVersion: "2.0"},
		{Name: "-evil-flag", InstalledVersions: []string{"1.0"}, CurrentVersion: "2.0"},
	}

	vulns, _, unavail, _ := scanBrewFormulaVulns(context.Background(), stub, brew, outdated, cat, t.TempDir(), nil)
	if unavail {
		t.Fatalf("expected unavailable=false on valid rc=1 JSON")
	}
	if len(vulns) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(vulns))
	}
	fv := vulns[0]
	if fv.Formula != "curl" || fv.MaxSeverity != state.SeverityCritical || !fv.FixAvailable || !fv.Pinned || fv.FixedInVersion != "8.12.1" {
		t.Fatalf("unexpected FormulaVuln: %+v", fv)
	}
	if fv.AdvisoryURL != "https://nvd.nist.gov/vuln/detail/CVE-2026-1234" {
		t.Fatalf("unexpected AdvisoryURL: %q", fv.AdvisoryURL)
	}
	if strings.Contains(fv.Vulnerabilities[0].Summary, "\x1b") {
		t.Fatalf("ANSI escape leaked into summary: %q", fv.Vulnerabilities[0].Summary)
	}
}

func TestBrewVulnsExitCode0CleanAndMissingSubcommandSentinel(t *testing.T) {
	calls := 0
	stub := &vulnsStubRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			calls++
			return runner.Result{ExitCode: 0, Stdout: `{"findings":[],"checked":1,"complete":true}`}
		},
	}
	brew := &BrewEnv{Bin: "/opt/homebrew/bin/brew"}
	outdated := []BrewOutdatedFormula{{Name: "jq", InstalledVersions: []string{"1.7"}, CurrentVersion: "1.8"}}
	vulns, _, unavail, _ := scanBrewFormulaVulns(context.Background(), stub, brew, outdated, nil, "/", nil)
	if unavail || len(vulns) != 0 {
		t.Fatalf("expected clean scan, got vulns=%v unavail=%v", vulns, unavail)
	}

	// Now test older Homebrew missing `brew vulns` subcommand -> memoized on *BrewEnv!
	calls2 := 0
	stub2 := &vulnsStubRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			calls2++
			return runner.Result{ExitCode: 2, Stderr: "Error: Unknown command: brew vulns\n"}
		},
	}
	brewOld := &BrewEnv{Bin: "/opt/homebrew/bin/brew"}
	_, _, u1, _ := scanBrewFormulaVulns(context.Background(), stub2, brewOld, outdated, nil, "/", nil)
	_, _, u2, _ := scanBrewFormulaVulns(context.Background(), stub2, brewOld, outdated, nil, "/", nil)
	if !u1 || !u2 {
		t.Fatalf("expected unavailable=true on missing subcommand")
	}
	if calls2 != 1 {
		t.Fatalf("expected memoized sentinel to skip 2nd invocation, got calls=%d", calls2)
	}
}

func TestBrewVulnsRetainsHighestFixableAdvisories(t *testing.T) {
	low := brewVulnsItem{ID: "CVE-2026-1111", Severity: "LOW", FixedVersions: []string{"1.8"}}
	critical := brewVulnsItem{ID: "CVE-2026-2222", Severity: "CRITICAL", FixedVersions: []string{"1.8"}}
	many := make([]brewVulnsItem, 25)
	for i := range many {
		many[i] = low
		many[i].ID = fmt.Sprintf("CVE-2026-%d", 3000+i)
	}
	for _, tc := range []struct {
		name       string
		rows       [][]brewVulnsItem
		count      int
		severity   state.VulnSeverity
		incomplete bool
	}{
		{"critical after display limit", [][]brewVulnsItem{append(many, critical)}, 25, state.SeverityCritical, false},
		{"critical in later row", [][]brewVulnsItem{{low}, {critical}}, 2, state.SeverityCritical, false},
		{"low fix and unfixed critical", [][]brewVulnsItem{{low, {ID: critical.ID, Severity: critical.Severity}}}, 2, state.SeverityLow, true},
		{"blank fix version", [][]brewVulnsItem{{{ID: critical.ID, Severity: critical.Severity, FixedVersions: []string{" "}}, low}}, 2, state.SeverityLow, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := brewVulnsJSON{Checked: 1, Complete: true}
			for _, items := range tc.rows {
				resp.Findings = append(resp.Findings, brewVulnsFinding{Formula: "jq", Vulnerabilities: items})
			}
			data, err := json.Marshal(resp)
			if err != nil {
				t.Fatal(err)
			}
			stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1, Stdout: string(data)} }}
			v, _, incomplete, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, []BrewOutdatedFormula{{Name: "jq", CurrentVersion: "1.8"}}, nil, t.TempDir(), nil)
			if incomplete != tc.incomplete || len(v) != 1 || len(v[0].Vulnerabilities) != tc.count ||
				v[0].MaxSeverity != tc.severity || v[0].HasHighOrCriticalFix() != tc.severity.IsHighOrCritical() {
				t.Fatalf("findings=%+v incomplete=%v", v, incomplete)
			}
			first := v[0].Vulnerabilities[0]
			if first.CVE == "" || first.Severity != tc.severity || !strings.HasSuffix(v[0].AdvisoryURL, first.CVE) {
				t.Fatalf("wrong priority or advisory link: %+v", v[0])
			}
		})
	}
}

func TestBrewVulnsPreservesEarlierChunksOnPolicyFailure(t *testing.T) {
	outdated := make([]BrewOutdatedFormula, brewVulnsChunkSize+1)
	for i := range outdated {
		outdated[i] = BrewOutdatedFormula{Name: fmt.Sprintf("pkg%03d", i), CurrentVersion: "1.8"}
	}
	stub := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) < 4 || spec.Args[3] != "pkg000" {
			return runner.Result{ExitCode: 2, Stderr: "Workbrew policy blocked"}
		}
		return runner.Result{ExitCode: 1, Stdout: fmt.Sprintf(`{"checked":%d,"complete":true,"findings":[{"formula":"pkg000","vulnerabilities":[{"id":"CVE-2026-3333","severity":"HIGH","fixed_versions":["1.8"]}]}]}`, brewVulnsChunkSize)}
	}}
	v, _, incomplete, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, outdated, nil, t.TempDir(), nil)
	if !incomplete || len(stub.calls) != 2 || len(v) != 1 || v[0].Formula != "pkg000" || !v[0].HasHighOrCriticalFix() {
		t.Fatalf("findings=%+v incomplete=%v calls=%d", v, incomplete, len(stub.calls))
	}
}

func TestBrewVulnsRejectsRC1EmptyFindingsAndMalformedJSON(t *testing.T) {
	outdated := []BrewOutdatedFormula{{Name: "jq", InstalledVersions: []string{"1.7"}, CurrentVersion: "1.8"}}
	for name, res := range map[string]runner.Result{
		"rc1_empty_findings": {ExitCode: 1, Stdout: `{"findings":[],"checked":1,"complete":true}`, Stderr: "Error: API error"},
		"malformed_json":     {ExitCode: 1, Stdout: `{not-json`},
		"unrelated_tap":      {ExitCode: 1, Stdout: `{"complete":true,"checked":1,"findings":[{"formula":"other/tap/jq","vulnerabilities":[{"id":"CVE-2026-1111","severity":"HIGH","fixed_versions":["1.8"]}]}]}`},
		"unexpected_formula": {ExitCode: 1, Stdout: `{"complete":true,"checked":1,"findings":[{"formula":"other","vulnerabilities":[{"id":"CVE-2026-1111","severity":"HIGH","fixed_versions":["1.8"]}]}]}`},
		"timed_out":          {ExitCode: 124, TimedOut: true},
	} {
		t.Run(name, func(t *testing.T) {
			stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result { return res }}
			brew := &BrewEnv{Bin: "/opt/homebrew/bin/brew"}
			vulns, _, unavail, _ := scanBrewFormulaVulns(context.Background(), stub, brew, outdated, nil, "/", nil)
			if !unavail || len(vulns) != 0 {
				t.Fatalf("%s: expected unavailable=true & 0 findings, got unavail=%v len=%d", name, unavail, len(vulns))
			}
		})
	}
}

func TestBrewUpgradeRunsVulnsOnDryRunAndLiveRunWithDisabledConfigGate(t *testing.T) {
	isolateEcosystemEnv(t)
	outdatedJSON := `{"formulae":[{"name":"curl","installed_versions":["8.11.0"],"current_version":"8.12.1","pinned":false},{"name":"openssl@3","installed_versions":["3.4.0"],"current_version":"3.4.1","pinned":true}],"casks":[]}`
	vulnsJSON := `{"findings":[{"formula":"curl","version":"8.11.0","vulnerabilities":[{"id":"CVE-2026-1111","severity":"HIGH","summary":"fixed in upgrade","aliases":["CVE-2026-1111"],"fixed_versions":["8.12.1"]}]},{"formula":"openssl@3","version":"3.4.0","vulnerabilities":[{"id":"CVE-2026-2222","severity":"CRITICAL","summary":"still pinned","aliases":["CVE-2026-2222"],"fixed_versions":["3.4.1"]}]}],"checked":2,"complete":true}`

	// 1. Check disabled flag -> 0 brew vulns calls.
	vulnsCalls := 0
	stub := &vulnsStubRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
				return runner.Result{ExitCode: 0, Stdout: outdatedJSON, Output: outdatedJSON}
			}
			if len(spec.Args) > 0 && spec.Args[0] == "vulns" {
				vulnsCalls++
				return runner.Result{ExitCode: 1, Stdout: vulnsJSON}
			}
			if res, ok := dryRunPlanReply(spec, nil); ok {
				return res
			}
			return runner.Result{ExitCode: 0}
		},
	}

	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.CheckSecurityAdvisories = false
	brew := &BrewEnv{Bin: "/opt/homebrew/bin/brew", Prefix: tmp}
	_ = os.MkdirAll(filepath.Join(tmp, "Cellar"), 0o700)

	st := brewUpgradeStep(brew)
	recOff := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{st},
		DryRun: true,
		Config: cfg,
		Runner: stub,
	})
	if vulnsCalls != 0 {
		t.Fatalf("expected 0 brew vulns calls when check_security_advisories=false, got %d", vulnsCalls)
	}
	if len(recOff.Steps[0].FormulaVulns) != 0 {
		t.Fatalf("expected no FormulaVulns when disabled")
	}

	// 2. DryRun (`macup check`) enabled -> captures both outdated and pinned formula vulns!
	cfg.CheckSecurityAdvisories = true
	recDry := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(brew)},
		DryRun: true,
		Config: cfg,
		Runner: stub,
	})
	if vulnsCalls != 1 {
		t.Fatalf("expected 1 brew vulns call on dry-run, got %d", vulnsCalls)
	}
	if got := recDry.Steps[0].BrewImpact["formula:curl"]; got.RiskTier != state.RiskLow || len(got.RiskTags) != 1 || got.RiskTags[0] != state.TagSafeMinor {
		t.Fatalf("check changed the classifier's risk assessment: %+v", got)
	}
	sumDry := state.BuildSecuritySummary(recDry.Steps)
	if sumDry == nil || sumDry.HighFixableFormulae != 2 {
		t.Fatalf("expected 2 HighFixableFormulae on dry-run, got %+v", sumDry)
	}

	// 3. Live run -> `curl` upgrades cleanly (ResolvedInRun=true, Change.SecurityFix=true);
	// pinned `openssl@3` stays unresolved (HighFixableFormulae=1)!
	recLive := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(brew)},
		DryRun: false,
		Config: cfg,
		Runner: stub,
	})
	if recLive.Steps[0].Status != state.StatusOK {
		t.Fatalf("expected StatusOK, got %s (%v)", recLive.Steps[0].Status, recLive.Steps[0].Problems)
	}
	foundSecChange := false
	for _, ch := range recLive.Steps[0].Changes {
		if ch.Name == "curl" && ch.SecurityFix && len(ch.FixedCVEs) == 1 && ch.FixedCVEs[0] == "CVE-2026-1111" {
			foundSecChange = true
		}
	}
	if !foundSecChange {
		raw, _ := json.Marshal(recLive.Steps[0].Changes)
		t.Fatalf("expected curl Change with SecurityFix=true and CVE-2026-1111, got %s", raw)
	}
	ps := state.BuildPendingSecurity(recLive.Steps)
	if ps == nil || len(ps.HighFormulae) != 1 || ps.HighFormulae[0] != "openssl@3" {
		t.Fatalf("expected only unresolved pinned openssl@3 in PendingSecurity, got %+v", ps)
	}
}
