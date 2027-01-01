package providers

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// What `brew vulns --json -- lz4 node@24` prints when it has no source for node@24.
const skippedNodeJSON = `{"findings":[],"skipped_formulae":["node@24"],"checked":1,"complete":false,"outdated_without_sbom":[],"unscanned_formulae":{}}`

func nodeAndLZ4() []BrewOutdatedFormula {
	return []BrewOutdatedFormula{
		{Name: "lz4", InstalledVersions: []string{"1.9"}, CurrentVersion: "1.10"},
		{Name: "node@24", InstalledVersions: []string{"24.1"}, CurrentVersion: "24.2"},
	}
}

func TestBrewVulnsSkippedFormulaIsUncoveredNotFailed(t *testing.T) {
	asked := 0
	stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
		asked++
		return runner.Result{Stdout: skippedNodeJSON}
	}}
	dir, brew := t.TempDir(), &BrewEnv{Bin: "/fake/brew"}
	// The second pass answers from the cache, which must not turn "no source"
	// into "no advisories".
	for pass := 1; pass <= 2; pass++ {
		got, uncovered, failed, _ := scanBrewFormulaVulns(t.Context(), stub, brew, nodeAndLZ4(), nil, "/", newVulnsCache(dir, false))
		if failed || len(got) != 0 || !slices.Equal(uncovered, []string{"node@24"}) {
			t.Fatalf("pass %d: failed=%v uncovered=%q findings=%+v", pass, failed, uncovered, got)
		}
	}
	if asked != 1 {
		t.Fatalf("asked %d times, want the cached answer", asked)
	}
}

func TestBrewVulnsOtherIncompletenessStillFails(t *testing.T) {
	const open = `{"formula":"node@24","vulnerabilities":[{"id":"CVE-2026-1111","severity":"HIGH","fixed_versions":["24.2"]}]}`
	for name, out := range map[string]string{
		"no reason given":       `{"findings":[],"checked":1,"complete":false}`,
		"installed unknown":     `{"findings":[],"skipped_formulae":["node@24"],"checked":1,"complete":false,"outdated_without_sbom":["lz4"]}`,
		"unresolved formula":    `{"findings":[],"skipped_formulae":["node@24"],"checked":1,"complete":false,"unscanned_formulae":{"lz4":"resolution_error"}}`,
		"unasked skip":          `{"findings":[],"skipped_formulae":["curl"],"checked":1,"complete":false}`,
		"count too low":         `{"findings":[],"skipped_formulae":["node@24"],"checked":0,"complete":false}`,
		"skipped yet complete":  `{"findings":[],"skipped_formulae":["node@24"],"checked":1,"complete":true}`,
		"finding for a skipped": `{"findings":[` + open + `],"skipped_formulae":["node@24"],"checked":1,"complete":false}`,
		"findings not a list":   `{"findings":null,"skipped_formulae":["node@24"],"checked":1,"complete":false}`,
	} {
		stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
			return runner.Result{Stdout: out}
		}}
		if strings.Contains(out, open) {
			stub.handler = func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1, Stdout: out} }
		}
		_, _, failed, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, nodeAndLZ4(), nil, "/", nil)
		if !failed {
			t.Errorf("%s: must read as a failed check", name)
		}
	}
}

func TestBrewUpgradeStepListsUncoveredFormulae(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = true
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	stub := &vulnsStubRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 {
			switch spec.Args[0] {
			case "outdated":
				return runner.Result{Output: `{"formulae":[{"name":"lz4","installed_versions":["1.9"],"current_version":"1.10"},{"name":"node@24","installed_versions":["24.1"],"current_version":"24.2"}],"casks":[]}`}
			case "vulns":
				return runner.Result{Stdout: skippedNodeJSON}
			}
		}
		return runner.Result{}
	}}
	rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{brewUpgradeStep(brew)}, Runner: stub, Config: cfg, DryRun: true})
	step := rec.Steps[0]
	if step.Incomplete || step.Advisory == nil || step.Advisory.State != state.SourceOK {
		t.Fatalf("a formula brew vulns has no source for is not a failure: incomplete=%v advisory=%+v", step.Incomplete, step.Advisory)
	}
	if !slices.Equal(step.Advisory.Uncovered, []string{"node@24"}) {
		t.Fatalf("uncovered = %q", step.Advisory.Uncovered)
	}
	want := "1 formula is not covered by the CVE check: node@24"
	if !slices.Contains(step.Notes, want) {
		t.Fatalf("notes %q lack %q", step.Notes, want)
	}
}
