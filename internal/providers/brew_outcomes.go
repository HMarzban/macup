package providers

import (
	"fmt"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

func failedBrewPkg(p brewPkg, reason string) state.FailedPackage {
	oldV, newV, _ := FormatBrewVersionBump(p.Installed, p.Current)
	return state.FailedPackage{Kind: p.Kind, Name: p.Name, OldVer: oldV, NewVer: newV, Reason: reason}
}

// vulnScannable reports whether `brew vulns` is asked about a formula. Invalid
// and tap-prefixed tokens would abort the scan, and only core formulae have data.
func vulnScannable(tok string, cat *Brew7Catalog) bool {
	if !IsValidBrewToken(tok) || strings.Contains(tok, "/") {
		return false
	}
	if cat == nil || len(cat.Formulae) == 0 {
		return true
	}
	if _, ok := cat.Formulae[tok]; ok {
		return true
	}
	_, ok := cat.Formulae[normalizeBrewFormulaName(tok)]
	return ok
}

func unscannableFormulae(outdated []BrewOutdatedFormula, cat *Brew7Catalog) int {
	n := 0
	for _, f := range outdated {
		if !vulnScannable(strings.TrimSpace(f.Name), cat) {
			n++
		}
	}
	return n
}

const vulnsUnsupportedReason = "this Homebrew has no vulns command"

// reportVulnScan states what the CVE lookup covered, and says why when it failed.
func reportVulnScan(sc *engine.StepContext, brew *BrewEnv, outdated []BrewOutdatedFormula, cat *Brew7Catalog, uncovered []string, unavailable bool, unconfirmed []string) {
	skipped := unscannableFormulae(outdated, cat)
	if note := state.UncoveredCVENote(uncovered); note != "" {
		sc.Note(note)
	}
	if !unavailable {
		sc.SetAdvisory(state.SourceStatus{State: state.SourceOK, Skipped: skipped, Uncovered: uncovered})
		return
	}
	// A missing command is permanent, so it is noted rather than warned about.
	reason, report, lead := "brew vulns did not finish", sc.Warn, "Couldn't check Homebrew vulnerabilities: "
	switch {
	case brew.vulnsUnsupported.Load():
		reason, report = vulnsUnsupportedReason, sc.Note
	case len(unconfirmed) > 0:
		// The lookup finished, so another run would answer the same.
		reason, lead, report = unconfirmedFixReason(unconfirmed), "Homebrew CVE check: ", sc.WarnNoRetry
	}
	sc.SetAdvisory(state.SourceStatus{State: state.SourceFailed, Reason: reason, Skipped: skipped, Uncovered: uncovered, Unconfirmed: unconfirmed})
	report(lead + reason)
}

// warnFetchRetries names the downloads that failed first and went on to the
// install. A package that then failed is reported by its own error instead.
func warnFetchRetries(sc *engine.StepContext, timedOut, failed, reported []string) {
	left := func(names []string) string {
		return strings.Join(slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(reported, n) }), ", ")
	}
	if names := left(timedOut); names != "" {
		sc.Warn(fmt.Sprintf("Download timed out after %ds for %s; retried during install", sc.Config.FetchTimeoutSec, names))
	}
	if names := left(failed); names != "" {
		sc.Warn(fmt.Sprintf("Download failed for %s; retried during install", names))
	}
}
