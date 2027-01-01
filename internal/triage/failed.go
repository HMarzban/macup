package triage

import (
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// ApplyQuarantine marks pending versions that automatic runs no longer attempt,
// so they read like any other version that did not install.
func (p *Projection) ApplyQuarantine(ds *state.DaemonState) {
	if p == nil {
		return
	}
	for i := range p.Items {
		it := &p.Items[i]
		if it.Disposition != DispActionable {
			continue
		}
		if isQuarantined(*it, ds) {
			it.Failed = true
		}
	}
}

// isQuarantined reports that automatic runs no longer attempt this version.
func isQuarantined(it Item, ds *state.DaemonState) bool {
	return slices.Contains(it.RiskTags, state.TagQuarantined) ||
		slices.ContainsFunc(it.RuleKeys, func(key string) bool { return ds.IsQuarantined(key, it.NewVer) })
}

// failedLabel names a version that did not install.
func failedLabel(it Item) string {
	return strings.TrimSpace(it.Name + " " + it.NewVer)
}
