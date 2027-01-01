package providers

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// backlog is n outdated formulae and a `brew vulns` stub that reports one open
// advisory for each requested name and records the names it was asked about.
func backlog(n int, slow string) ([]BrewOutdatedFormula, *vulnsStubRunner, func() [][]string) {
	var out []BrewOutdatedFormula
	for i := range n {
		out = append(out, BrewOutdatedFormula{Name: fmt.Sprintf("pkg%02d", i), InstalledVersions: []string{"1.0"}, CurrentVersion: "2.0"})
	}
	var mu sync.Mutex
	var asked [][]string
	stub := &vulnsStubRunner{}
	stub.handler = func(spec runner.CmdSpec) runner.Result {
		names := spec.Args[slices.Index(spec.Args, "--")+1:]
		mu.Lock()
		asked = append(asked, slices.Clone(names))
		mu.Unlock()
		if slices.Contains(names, slow) {
			return runner.Result{ExitCode: -1, TimedOut: true}
		}
		doc := brewVulnsJSON{Checked: len(names), Complete: true}
		for _, name := range names {
			doc.Findings = append(doc.Findings, brewVulnsFinding{Formula: name, Version: "1.0", Vulnerabilities: []brewVulnsItem{
				{ID: "CVE-2026-1000", Severity: "HIGH", FixedVersions: []string{"2.0"}},
			}})
		}
		body, _ := json.Marshal(doc)
		return runner.Result{Stdout: string(body), ExitCode: 1}
	}
	return out, stub, func() [][]string { mu.Lock(); defer mu.Unlock(); return slices.Clone(asked) }
}

func TestCVEScanKeepsWhatItCheckedWhenOneFormulaIsSlow(t *testing.T) {
	out, stub, asked := backlog(20, "pkg06")
	got, _, partial, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, out, nil, "/", nil)
	for _, names := range asked() {
		if len(names) > 4 {
			t.Errorf("chunk of %d formulae", len(names))
		}
	}
	if !partial {
		t.Error("a skipped chunk must mark the scan incomplete")
	}
	if len(got) != 16 {
		t.Errorf("%d formulae reported, want the 16 outside the slow chunk", len(got))
	}
}

func TestCVEScanReusesResultsPerInstalledVersion(t *testing.T) {
	dir := t.TempDir()
	out, stub, asked := backlog(6, "")
	brew := &BrewEnv{Bin: "/fake/brew"}
	first, _, _, _ := scanBrewFormulaVulns(t.Context(), stub, brew, out, nil, "/", newVulnsCache(dir, false))
	calls := len(asked())

	again, _, partial, _ := scanBrewFormulaVulns(t.Context(), stub, brew, out, nil, "/", newVulnsCache(dir, false))
	if len(asked()) != calls || partial || len(again) != len(first) {
		t.Errorf("second scan asked brew again: %v, partial=%v, %d/%d rows", asked()[calls:], partial, len(again), len(first))
	}

	// A new installed version is a different question.
	out[0].InstalledVersions = []string{"1.5"}
	scanBrewFormulaVulns(t.Context(), stub, brew, out, nil, "/", newVulnsCache(dir, false))
	fresh := asked()[calls:]
	if len(fresh) != 1 || strings.Join(fresh[0], " ") != "pkg00" {
		t.Errorf("want only pkg00 rescanned, asked %v", fresh)
	}
}

func TestCVEScanCacheIsNotWrittenWhenReadOnly(t *testing.T) {
	dir := t.TempDir()
	out, stub, asked := backlog(2, "")
	brew := &BrewEnv{Bin: "/fake/brew"}
	scanBrewFormulaVulns(t.Context(), stub, brew, out, nil, "/", newVulnsCache(dir, true))
	scanBrewFormulaVulns(t.Context(), stub, brew, out, nil, "/", newVulnsCache(dir, true))
	if len(asked()) != 2 {
		t.Errorf("a read-only run must not persist results: %v", asked())
	}
}

// Homebrew can report one formula in several rows; a cached answer must be the
// same as the first one.
func TestCVEScanCacheKeepsEveryRowOfAFormula(t *testing.T) {
	dir := t.TempDir()
	doc := brewVulnsJSON{Checked: 1, Complete: true}
	for _, item := range []brewVulnsItem{
		{ID: "CVE-2026-1000", Severity: "CRITICAL", FixedVersions: []string{"2.0"}},
		{ID: "CVE-2026-1001", Severity: "LOW", FixedVersions: []string{"2.0"}},
	} {
		doc.Findings = append(doc.Findings, brewVulnsFinding{Formula: "jq", Version: "1.0", Vulnerabilities: []brewVulnsItem{item}})
	}
	body, _ := json.Marshal(doc)
	stub := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{Stdout: string(body), ExitCode: 1}
	}}
	out := []BrewOutdatedFormula{{Name: "jq", InstalledVersions: []string{"1.0"}, CurrentVersion: "2.0"}}
	for _, run := range []string{"first", "cached"} {
		got, _, _, _ := scanBrewFormulaVulns(t.Context(), stub, &BrewEnv{Bin: "/fake/brew"}, out, nil, "/", newVulnsCache(dir, false))
		if len(got) != 1 || got[0].MaxSeverity != state.SeverityCritical || len(got[0].Vulnerabilities) != 2 {
			t.Errorf("%s run: %+v, want both advisories, CRITICAL first", run, got)
		}
	}
}
