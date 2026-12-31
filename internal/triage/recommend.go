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

type recSignals struct {
	bump        state.VersionBumpKind
	major       bool
	downgrade   bool
	running     bool
	admin       bool
	blocked     bool
	quarantined bool
	failed      bool // the last attempt did not work
	tags        []state.RiskTag
}

func (s recSignals) has(tag state.RiskTag) bool {
	return slices.Contains(s.tags, tag)
}

func extractRecSignals(it Item, ds *state.DaemonState) recSignals {
	sig := recSignals{tags: it.RiskTags}
	sig.quarantined = sig.has(state.TagQuarantined)
	sig.failed = it.Failed
	for _, key := range it.RuleKeys {
		if ds.IsQuarantined(key, it.NewVer) {
			sig.quarantined = true
			break
		}
	}
	sig.bump = state.ClassifyVersionBump(it.OldVer, it.NewVer)
	sig.major = it.Major || sig.bump == state.BumpMajor
	sig.downgrade = sig.bump == state.BumpUnknown && state.IsVersionDowngrade(it.OldVer, it.NewVer)
	sig.running = it.Running || sig.has(state.TagRunningApp)
	sig.admin = it.NeedsSudo || sig.has(state.TagNeedsSudo)
	blocked, _, _ := brewRestrictions(it.RiskTags)
	sig.blocked = blocked || it.Disposition == DispBlocked || it.BundleIDMismatch || it.MDMManaged || it.MinMacOS != ""
	return sig
}

// Recommend keeps security urgency independent of upgrade risk and recovery coverage.
func Recommend(it Item, ds *state.DaemonState) Recommendation {
	name := state.ToASCIIPlain(it.Name)
	if name == "" {
		name = state.ToASCIIPlain(it.StepName)
	}
	if name == "" {
		name = "Pending update"
	}
	sig := extractRecSignals(it, ds)
	rollback := "No macup rollback"
	switch it.Kind {
	case KindFormula:
		rollback = "Requires the previous Homebrew version on disk"
	case KindCask:
		if !sig.admin {
			rollback = "Requires an eligible app and an APFS backup"
		}
	}
	risk := assessRecRisk(it, sig)
	return Recommendation{
		Kind:     state.ToASCIIPlain(it.Kind),
		Name:     name,
		From:     state.ToASCIIPlain(it.OldVer),
		To:       state.ToASCIIPlain(it.NewVer),
		Priority: chooseRecPriority(it, sig, risk),
		Advice:   chooseRecAdvice(it, sig, risk),
		Risk:     risk,
		Impact:   buildRecImpact(it, sig),
		Rollback: rollback,
	}
}

func assessRecRisk(it Item, sig recSignals) string {
	risk := "unknown"
	if it.Kind == KindFormula || it.Kind == KindCask {
		switch it.RiskTier {
		case state.RiskHigh, state.RiskMedium, state.RiskLow:
			risk = string(it.RiskTier)
		default:
			if sig.bump != state.BumpUnknown || sig.running || sig.admin || it.DependentsCount > 0 {
				assessment := state.AssessRisk(state.RiskInput{
					Name: NormalizeFormulaKey(it.Name), Kind: it.Kind, OldVer: it.OldVer, NewVer: it.NewVer,
					NeedsSudo: sig.admin, RunningApp: sig.running, DependentsCount: it.DependentsCount,
				})
				risk = string(assessment.Tier)
			}
		}
	}
	if sig.downgrade && risk != "high" {
		risk = "medium"
	}
	if sig.major || sig.admin || sig.quarantined || sig.failed || sig.blocked {
		risk = "high"
	}
	return risk
}

func buildRecImpact(it Item, sig recSignals) string {
	var impact []string
	if it.HasKEV {
		impact = append(impact, "actively exploited macOS issue")
	} else if it.HasHighCVE && it.Kind == KindFormula {
		impact = append(impact, "high or critical security fix")
	} else if it.CVECount > 0 {
		impact = append(impact, "security fixes")
	}
	if sig.downgrade {
		impact = append(impact, "version downgrade")
	} else if sig.major {
		impact = append(impact, "major version change")
	} else {
		switch sig.bump {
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
	if sig.has(state.TagCriticalRuntime) || it.Kind == KindFormula && state.IsCriticalRuntime(NormalizeFormulaKey(it.Name)) {
		impact = append(impact, "core developer tool")
	}
	if it.DependentsCount > 0 {
		impact = append(impact, fmt.Sprintf("dependent packages: %d", it.DependentsCount))
	}
	if sig.running {
		impact = append(impact, "app in use")
	}
	if sig.admin {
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
	if sig.has(state.TagHeldDependency) {
		impact = append(impact, "needs a held package")
	}
	if sig.quarantined {
		impact = append(impact, "version quarantined")
	} else if sig.failed {
		impact = append(impact, "last upgrade failed")
	}
	if len(impact) == 0 {
		if reason := state.ToASCIIPlain(it.Reason); reason != "" {
			impact = append(impact, reason)
		} else {
			impact = append(impact, "unknown")
		}
	}
	return strings.Join(impact, ", ")
}

func chooseRecPriority(it Item, sig recSignals, risk string) string {
	switch {
	case it.HasKEV || it.HasHighCVE && it.Kind == KindFormula:
		return "security"
	case risk == "high" || risk == "medium" || risk == "unknown" && (it.Kind == KindFormula || it.Kind == KindCask) || sig.running || it.Restart || it.DependentsCount > 0 ||
		sig.has(state.TagHeldDependency) || it.Policy == state.PolicyManualOnly || it.AdvisoryOnly || it.Kind == KindDeprecated:
		return "review"
	default:
		return "routine"
	}
}

func chooseRecAdvice(it Item, sig recSignals, risk string) string {
	switch {
	case it.Disposition == DispSnoozed:
		return "Keep snoozed"
	case sig.blocked:
		return "Leave blocked and review the restriction"
	case sig.quarantined || sig.failed:
		return "Review the failed version before retrying"
	case it.Pinned:
		return "Review the pin with the package owner"
	case it.AdvisoryOnly:
		return "Check with your Mac administrator"
	case sig.downgrade:
		return "Verify the lower target version before continuing"
	case it.Kind == KindMacOS || it.Kind == KindCLT:
		if it.Restart {
			return "Save work and schedule a restart"
		}
		return "Review in Software Update"
	case it.Kind == KindApp:
		return "Check the app's own updater"
	case it.Kind == KindMAS:
		return "Review in the App Store"
	case sig.running:
		return "Save work and quit the app before updating"
	case sig.has(state.TagDeprecated) || it.Kind == KindDeprecated:
		return "Check the replacement before migrating"
	case sig.has(state.TagHeldDependency):
		return "Update it with the held package; automatic runs skip it"
	case sig.admin || it.Policy == state.PolicyManualOnly:
		return "Review manually before updating"
	case it.Kind == KindFormula && it.Installable && it.HasHighCVE:
		return "Prioritize this fix and verify dependent tools"
	case sig.major || risk == "high" || it.DependentsCount > 0:
		return "Check compatibility before updating"
	case it.Kind == KindCask:
		return "Review the release notes and backup eligibility"
	case it.Kind == KindFormula && it.Installable && risk == "low" && sig.bump != state.BumpUnknown:
		return "Include in the next update"
	default:
		return "Review the update"
	}
}

// FoldUnnamed lists the updates a step counted but could not name as one entry
// that gives their number, instead of one identical row each. It is for lists:
// counts still come from the unfolded items.
func FoldUnnamed(items []Item) []Item {
	var out []Item
	var counts []int
	at := make(map[string]int)
	for _, it := range items {
		if it.Kind == KindOther && it.OldVer == "" && it.NewVer == "" && !it.Failed {
			key := it.Source + "\x00" + it.Name + "\x00" + it.Reason
			if i, ok := at[key]; ok {
				counts[i]++
				continue
			}
			at[key] = len(out)
		}
		out = append(out, it)
		counts = append(counts, 1)
	}
	for i, n := range counts {
		if n > 1 {
			out[i].Reason = fmt.Sprintf("%d pending updates", n)
		}
	}
	return out
}

func (p *Projection) Recommendations(ds *state.DaemonState) []Recommendation {
	if p == nil {
		return []Recommendation{}
	}
	out := make([]Recommendation, 0, len(p.Items))
	for _, it := range FoldUnnamed(p.Actionable()) {
		out = append(out, Recommend(it, ds))
	}
	rank := map[string]int{"security": 0, "review": 1, "routine": 2}
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Priority] < rank[out[j].Priority] })
	return out
}
