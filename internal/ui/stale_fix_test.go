package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// Once a package is upgraded, nothing may still offer to upgrade it.
func TestUpgradingAPackageDropsItsFixCommand(t *testing.T) {
	record := func() *state.RunRecord {
		return &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{
			ID: "brew-upgrade", ShortName: "Homebrew upgrade", Status: state.StatusWarn,
			DeferredCasks: []state.DeferredCask{{Cask: "maccy", Kind: "cask", Old: "2.0", New: "2.8"}},
			Problems:      []state.Problem{{Severity: state.StatusWarn, Message: "Couldn't check Homebrew vulnerabilities"}},
			FixHints: []string{
				"brew upgrade --cask maccy",
				"brew upgrade --cask maccy-nightly",
				"brew upgrade --formula maccy",
				"brew upgrade --dry-run --formula lab/tap/held",
				"brew update && brew upgrade --formula jq",
			},
		}}}
	}
	for _, tc := range []struct{ kind, name, gone string }{
		{"cask", "maccy", "brew upgrade --cask maccy"},
		{"formula", "held", "brew upgrade --dry-run --formula lab/tap/held"},
		{"formula", "jq", "brew update && brew upgrade --formula jq"},
	} {
		rec := record()
		markPackageResolvedOnRecord(rec, tc.kind, tc.name)
		want := slices.DeleteFunc(record().Steps[0].FixHints, func(h string) bool { return h == tc.gone })
		if !slices.Equal(rec.Steps[0].FixHints, want) {
			t.Errorf("%s %s: hints = %q", tc.kind, tc.name, rec.Steps[0].FixHints)
		}
	}

	rec := record()
	m := ReportModel{rec: rec, digest: DigestRunWithRules(rec, nil, time.Time{})}
	m.markPackageResolved("cask", "maccy", "")
	for _, it := range m.digest.AttentionItems {
		if !it.Resolved && slices.Contains(it.FixCommands, "brew upgrade --cask maccy") {
			t.Errorf("open report still offers it on %q: %s", it.Title, strings.Join(it.FixCommands, "; "))
		}
	}
	if slices.Contains(rec.Steps[0].FixHints, "brew upgrade --cask maccy") {
		t.Errorf("record keeps the hint: %q", rec.Steps[0].FixHints)
	}
}
