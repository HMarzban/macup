package providers

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const unconfirmedFinding = `"findings":[{"formula":"openssl@3","vulnerabilities":[{"id":"CVE-2026-1111","severity":"HIGH"}]}]`

// Both update paths must say why the lookup is not trusted: only an unconfirmed
// fix, or also something that did not finish.
func TestBrewVulnsSaysWhenOnlyTheFixIsUnconfirmed(t *testing.T) {
	for name, tc := range map[string]struct {
		outdated, vulns, reason string
		unconfirmed             []string
	}{
		"unconfirmed fix only": {
			outdated:    `{"name":"openssl@3","installed_versions":["3.0"],"current_version":"3.1","pinned":true}`,
			vulns:       `{` + unconfirmedFinding + `,"checked":1,"complete":true}`,
			reason:      "fix not confirmed for openssl@3",
			unconfirmed: []string{"openssl@3"},
		},
		"and a formula brew vulns could not resolve": {
			outdated: `{"name":"lz4","installed_versions":["1.9"],"current_version":"1.10"},{"name":"openssl@3","installed_versions":["3.0"],"current_version":"3.1","pinned":true}`,
			vulns:    `{` + unconfirmedFinding + `,"checked":1,"complete":false,"unscanned_formulae":{"lz4":"resolution_error"}}`,
			reason:   "brew vulns did not finish",
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolateEcosystemEnv(t)
			cfg := testIsolatedConfig(t)
			cfg.CheckSecurityAdvisories, cfg.AuditUnmanagedApps, cfg.ReportMacOS = true, false, false
			brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
			stub := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
				if len(spec.Args) > 0 {
					switch spec.Args[0] {
					case "outdated":
						out := `{"formulae":[` + tc.outdated + `],"casks":[]}`
						return runner.Result{Output: out, Stdout: out}
					case "vulns":
						return runner.Result{ExitCode: 1, Stdout: tc.vulns}
					}
				}
				return runner.Result{}
			}}
			check := func(path string, got state.SourceStatus) {
				t.Helper()
				if got.State != state.SourceFailed || got.Reason != tc.reason || !slices.Equal(got.Unconfirmed, tc.unconfirmed) {
					t.Errorf("%s: %+v", path, got)
				}
			}

			rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{brewUpgradeStep(brew)}, Runner: stub, Config: cfg, DryRun: true})
			step := rec.Steps[0]
			if step.Advisory == nil || !step.Incomplete {
				t.Fatalf("the step must stay incomplete: %+v", step)
			}
			check("step", *step.Advisory)
			i := slices.IndexFunc(step.Problems, func(p state.Problem) bool { return strings.Contains(p.Message, tc.reason) })
			if i < 0 {
				t.Fatalf("no warning says %q: %+v", tc.reason, step.Problems)
			}
			// Another run cannot confirm a fix, but it can finish a lookup.
			if got := step.Problems[i].Category == state.ProblemNoRetry; got != (tc.unconfirmed != nil) {
				t.Errorf("no-retry = %v for %q", got, tc.reason)
			}

			p, _ := RunPrefetchPlan(t.Context(), cfg, stub, brew, nil)
			check("prefetch", p.Sources[state.SourceHomebrewSecurity])
			if p.Security == nil || !slices.Equal(p.Security.UnverifiedFormulae, []string{"openssl@3"}) {
				t.Errorf("prefetch security = %+v", p.Security)
			}
		})
	}
}

func TestPrefetchSaysHomebrewHasNoVulnsCommand(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testFetchCfg(t, 1)
	cfg.AuditUnmanagedApps, cfg.ReportMacOS, cfg.CheckSecurityAdvisories = false, false, true
	r := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
		switch {
		case len(spec.Args) > 0 && spec.Args[0] == "outdated":
			out := `{"formulae":[{"name":"jq","installed_versions":["1.0"],"current_version":"2.0"}],"casks":[]}`
			return runner.Result{Output: out, Stdout: out}
		case len(spec.Args) > 0 && spec.Args[0] == "vulns":
			return runner.Result{ExitCode: 1, Stderr: "Error: Unknown command: vulns"}
		}
		return runner.Result{}
	}}
	p, _ := RunPrefetchPlan(t.Context(), cfg, r, &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}, nil)
	if got := p.Sources[state.SourceHomebrewSecurity]; got.Reason != "this Homebrew has no vulns command" {
		t.Fatalf("security source = %+v", got)
	}
}
