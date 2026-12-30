package triage

import (
	"slices"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// UnverifiedAdvisory is a formula with a HIGH/CRITICAL advisory that no offered
// upgrade is known to fix. It is a warning, never a pending update.
type UnverifiedAdvisory struct {
	Name    string
	Snoozed bool
}

func (p *Projection) addUnverified(name string, rules *state.RuleSet, now time.Time) {
	name = state.ToASCIIPlain(name)
	key := NormalizeFormulaKey(name)
	if key == "" || slices.ContainsFunc(p.Unverified, func(u UnverifiedAdvisory) bool { return NormalizeFormulaKey(u.Name) == key }) {
		return
	}
	snoozed, _, _ := CheckRule(rules, CanonicalRuleKeys(KindFormula, name, ""), "", now)
	p.Unverified = append(p.Unverified, UnverifiedAdvisory{Name: name, Snoozed: snoozed})
}

// unverifiedNames lists them sorted, leaving out snoozed ones unless asked.
func (p *Projection) unverifiedNames(includeSnoozed bool) []string {
	var out []string
	for _, u := range p.Unverified {
		if includeSnoozed || !u.Snoozed {
			out = append(out, u.Name)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), securitySampleLimit)]
}

// mergeUnverified keeps the advisories of the last lookup that completed.
func mergeUnverified(merged, old, fresh *state.PendingStatus, lookup state.SourceStatus) {
	from := fresh.Security
	if lookup.State != state.SourceOK {
		from = old.Security
	}
	var names []string
	if from != nil && (fresh.SecurityChecksEnabled || lookup.State != "") {
		names = slices.Clone(from.UnverifiedFormulae)
	}
	if merged.Security == nil && len(names) == 0 {
		return
	}
	var sec state.PendingSecurity
	if merged.Security != nil {
		sec = *merged.Security
	}
	sec.UnverifiedFormulae = names
	merged.Security = &sec
}
