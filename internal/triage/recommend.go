package triage

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// Recommendation describes a cached finding. It never authorizes an installation.
type Recommendation struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Priority string `json:"priority"`
	Advice   string `json:"advice"`
	Risk     string `json:"risk"`
	Impact   string `json:"impact"`
	Rollback string `json:"rollback"`
}

// Recommend keeps security urgency independent of upgrade risk and recovery coverage.
func Recommend(it Item, ds *state.DaemonState) Recommendation {
	r := Recommendation{
		Kind: state.ToASCIIPlain(it.Kind), Name: state.ToASCIIPlain(it.Name),
		From: state.ToASCIIPlain(it.OldVer), To: state.ToASCIIPlain(it.NewVer),
		Priority: "routine", Risk: "unknown", Advice: "Review the update",
		Rollback: "No macup rollback",
	}
	if r.Name == "" {
		r.Name = state.ToASCIIPlain(it.StepName)
	}
	if r.Name == "" {
		r.Name = "Pending update"
	}
	tags := it.RiskTags
	has := func(tag state.RiskTag) bool { return slices.Contains(tags, tag) }
	quarantined := has(state.TagQuarantined)
	for _, key := range it.RuleKeys {
		if ds.IsQuarantined(key, it.NewVer) {
			quarantined = true
		}
	}
	bump := state.ClassifyVersionBump(it.OldVer, it.NewVer)
	major := it.Major || bump == state.BumpMajor
	downgrade := bump == state.BumpUnknown && state.IsVersionDowngrade(it.OldVer, it.NewVer)
	running := it.Running || has(state.TagRunningApp)
	admin := it.NeedsSudo || has(state.TagNeedsSudo)
	blocked, _, _ := brewRestrictions(tags)
	blocked = blocked || it.Disposition == DispBlocked || it.BundleIDMismatch || it.MDMManaged || it.MinMacOS != ""
	switch it.Kind {
	case KindFormula:
		r.Rollback = "Requires the previous Homebrew version on disk"
	case KindCask:
		if !admin {
			r.Rollback = "Requires an eligible app and an APFS backup"
		}
	}
	if it.Kind == KindFormula || it.Kind == KindCask {
		switch it.RiskTier {
		case state.RiskHigh, state.RiskMedium, state.RiskLow:
			r.Risk = string(it.RiskTier)
		default:
			if bump != state.BumpUnknown || running || admin || it.DependentsCount > 0 {
				assessment := state.AssessRisk(state.RiskInput{
					Name: NormalizeFormulaKey(it.Name), Kind: it.Kind, OldVer: it.OldVer, NewVer: it.NewVer,
					NeedsSudo: admin, RunningApp: running, DependentsCount: it.DependentsCount,
				})
				r.Risk = string(assessment.Tier)
			}
		}
	}
	if downgrade && r.Risk != "high" {
		r.Risk = "medium"
	}
	if major || admin || quarantined || blocked {
		r.Risk = "high"
	}
	var impact []string
	if it.HasKEV {
		impact = append(impact, "actively exploited macOS issue")
	} else if it.HasHighCVE && it.Kind == KindFormula {
		impact = append(impact, "high or critical security fix")
	} else if it.CVECount > 0 {
		impact = append(impact, "security fixes")
	}
	if downgrade {
		impact = append(impact, "version downgrade")
	} else if major {
		impact = append(impact, "major version change")
	} else {
		switch bump {
		case state.BumpPatch:
			impact = append(impact, "patch release")
		case state.BumpMinor:
			impact = append(impact, "minor version change")
		case state.BumpPre10Minor:
			impact = append(impact, "pre-1.0 version change")
		case state.BumpCalVer:
			impact = append(impact, "calendar version change")
		}
	}
	if has(state.TagCriticalRuntime) || it.Kind == KindFormula && state.IsCriticalRuntime(NormalizeFormulaKey(it.Name)) {
		impact = append(impact, "core developer tool")
	}
	if it.DependentsCount > 0 {
		impact = append(impact, fmt.Sprintf("dependent packages: %d", it.DependentsCount))
	}
	if running {
		impact = append(impact, "app in use")
	}
	if admin {
		impact = append(impact, "admin approval needed")
	}
	if it.Restart {
		impact = append(impact, "restart required")
	}
	if it.Policy == state.PolicyManualOnly {
		impact = append(impact, "manual approval rule")
	}
	if it.Cached {
		impact = append(impact, "download cached")
	}
	if quarantined {
		impact = append(impact, "version quarantined")
	}
	if len(impact) == 0 {
		if reason := state.ToASCIIPlain(it.Reason); reason != "" {
			impact = append(impact, reason)
		} else {
			impact = append(impact, "unknown")
		}
	}
	r.Impact = strings.Join(impact, ", ")
	switch {
	case it.HasKEV || it.HasHighCVE && it.Kind == KindFormula:
		r.Priority = "security"
	case r.Risk == "high" || r.Risk == "medium" || running || it.Restart || it.DependentsCount > 0 ||
		it.Policy == state.PolicyManualOnly || it.AdvisoryOnly || it.Kind == KindDeprecated:
		r.Priority = "review"
	}
	switch {
	case it.Disposition == DispSnoozed:
		r.Advice = "Keep snoozed"
	case blocked:
		r.Advice = "Leave blocked and review the restriction"
	case quarantined:
		r.Advice = "Review the failed version before retrying"
	case it.Pinned:
		r.Advice = "Review the pin with the package owner"
	case it.AdvisoryOnly:
		r.Advice = "Check with your Mac administrator"
	case downgrade:
		r.Advice = "Verify the lower target version before continuing"
	case it.Kind == KindMacOS || it.Kind == KindCLT:
		r.Advice = "Review in Software Update"
		if it.Restart {
			r.Advice = "Save work and schedule a restart"
		}
	case it.Kind == KindApp:
		r.Advice = "Check the app's own updater"
	case it.Kind == KindMAS:
		r.Advice = "Review in the App Store"
	case running:
		r.Advice = "Save work and quit the app before updating"
	case has(state.TagDeprecated) || it.Kind == KindDeprecated:
		r.Advice = "Check the replacement before migrating"
	case admin || it.Policy == state.PolicyManualOnly:
		r.Advice = "Review manually before updating"
	case it.Kind == KindFormula && it.Installable && it.HasHighCVE:
		r.Advice = "Prioritize this fix and verify dependent tools"
	case major || r.Risk == "high" || it.DependentsCount > 0:
		r.Advice = "Check compatibility before updating"
	case it.Kind == KindCask:
		r.Advice = "Review the release notes and backup eligibility"
	case it.Kind == KindFormula && it.Installable && r.Risk == "low" && bump != state.BumpUnknown:
		r.Advice = "Include in the next update"
	}
	return r
}

func (p *Projection) Recommendations(ds *state.DaemonState) []Recommendation {
	if p == nil {
		return []Recommendation{}
	}
	out := make([]Recommendation, 0, len(p.Items))
	for _, it := range p.Items {
		if it.Disposition == DispActionable {
			out = append(out, Recommend(it, ds))
		}
	}
	rank := map[string]int{"security": 0, "review": 1, "routine": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Priority] < rank[out[j].Priority] })
	return out
}
