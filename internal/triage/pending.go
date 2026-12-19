package triage

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// PendingOpts controls metadata preservation when serializing a Projection to PendingStatus.
type PendingOpts struct {
	Mode               string
	CheckedAt          time.Time
	Prev               *state.PendingStatus
	PreserveAutonomous bool
}

// FromPending reconstructs a live Projection from cached pending.json and rules.json.
// Supports both structured v2 Entries and legacy v0/v1 PendingStatus payloads.
func FromPending(p *state.PendingStatus, rules *state.RuleSet, now time.Time) *Projection {
	if now.IsZero() {
		now = time.Now()
	}
	pr := &Projection{Now: now}
	if p == nil {
		return pr
	}
	pr.Incomplete = p.Incomplete
	pr.SecurityChecksEnabled = p.SecurityChecksEnabled
	pr.PrefetchedCount = p.PrefetchedCount
	pr.DeprecatedCount = p.DeprecatedCount

	if len(p.Entries) > 0 {
		for _, e := range p.Entries {
			ruleTarget := e.Name
			if (e.Kind == KindMacOS || e.Kind == KindCLT) && strings.TrimSpace(e.Version) != "" {
				ruleTarget = e.Version
			}
			keys := CanonicalRuleKeys(e.Kind, ruleTarget, e.AltCask)
			snoozed, note, pol := CheckRule(rules, keys, e.Version, now)
			disp := DispActionable
			blocked, isMDM, mismatch := brewRestrictions(e.RiskTags)
			if blocked {
				disp = DispBlocked
			} else if snoozed {
				disp = DispSnoozed
			}
			var kevIDs []string
			if e.Kind == KindMacOS && e.HasKEV && p.Security != nil && len(p.Security.MacOSKEVs) > 0 {
				kevIDs = sanitizeSlice(p.Security.MacOSKEVs)
			}
			pr.Items = append(pr.Items, Item{
				Disposition:           disp,
				Kind:                  state.ToASCIIPlain(e.Kind),
				Name:                  state.ToASCIIPlain(e.Name),
				AltCask:               state.ToASCIIPlain(e.AltCask),
				OldVer:                state.ToASCIIPlain(e.OldVer),
				NewVer:                state.ToASCIIPlain(e.Version),
				Reason:                state.ToASCIIPlain(e.Reason),
				RuleKey:               firstKey(keys),
				RuleKeys:              keys,
				SnoozeNote:            note,
				SnoozedByRule:         snoozed,
				Policy:                pol,
				Critical:              e.Critical,
				Installable:           e.Installable && !blocked && !e.Pinned && !e.AdvisoryOnly,
				MDMManaged:            isMDM,
				BundleIDMismatch:      mismatch,
				AdvisoryOnly:          e.AdvisoryOnly,
				Pinned:                e.Pinned,
				Cached:                e.Cached,
				Major:                 e.Major,
				Running:               e.Running,
				RiskTier:              e.RiskTier,
				RiskTags:              slices.Clone(e.RiskTags),
				DependentsCount:       e.DependentsCount,
				Restart:               e.Restart,
				NeedsSudo:             e.NeedsSudo,
				HasHighCVE:            e.HighCVE,
				HasKEV:                e.HasKEV,
				KEVCount:              e.KEVCount,
				cachedKEVDigest:       state.ToASCIIPlain(e.KEVDigest),
				CVECount:              e.CVECount,
				ActivelyExploitedCVEs: kevIDs,
				IsCLT:                 e.Kind == KindCLT,
			})
		}
		return pr
	}

	// Legacy counts synthesize rows. Reject implausible counts before doing
	// arithmetic or allocating, even when the cache itself is only a few bytes.
	const maxLegacyCount = 10000
	for _, count := range []int{p.TotalPending, p.SparkleUpdates, p.MASUpdates, p.MacOSUpdates, p.CLTUpdates, p.DeprecatedCount} {
		if count < 0 || count > maxLegacyCount {
			pr.Incomplete = true
			return pr
		}
	}
	// Legacy v0/v1 PendingStatus fallback (zero Entries slice).
	majorSet := make(map[string]bool, len(p.MajorBumps))
	for _, m := range p.MajorBumps {
		majorSet[strings.ToLower(m)] = true
	}
	runSet := make(map[string]bool, len(p.DeferredRunning))
	for _, r := range p.DeferredRunning {
		runSet[strings.ToLower(r)] = true
	}
	secFormulaSet := make(map[string]bool)
	if p.Security != nil {
		for _, f := range p.Security.HighFormulae {
			secFormulaSet[NormalizeFormulaKey(f)] = true
		}
	}
	seenFormula := make(map[string]bool, len(p.OutdatedFormulae))

	appendBrew := func(kind, defaultReason string, names []string) {
		for _, rawName := range names {
			name := state.ToASCIIPlain(rawName)
			low := NormalizeFormulaKey(name)
			if kind == KindFormula {
				seenFormula[low] = true
			}
			keys := CanonicalRuleKeys(kind, name, "")
			snoozed, note, pol := CheckRule(rules, keys, "", now)
			disp := DispActionable
			if snoozed {
				disp = DispSnoozed
			}
			isSec := kind == KindFormula && secFormulaSet[low]
			isMaj := majorSet[strings.ToLower(name)] || majorSet[low]
			isRun := runSet[strings.ToLower(name)] || runSet[low]
			reason := defaultReason
			if isSec {
				reason = "HIGH/CRITICAL security fix"
			} else if isMaj {
				reason = "major bump"
			}
			pr.Items = append(pr.Items, Item{
				Disposition:   disp,
				Kind:          kind,
				Name:          name,
				Reason:        reason,
				RuleKey:       firstKey(keys),
				RuleKeys:      keys,
				SnoozeNote:    note,
				SnoozedByRule: snoozed,
				Policy:        pol,
				Critical:      isSec || isMaj,
				Installable:   true,
				HasHighCVE:    isSec,
				Major:         isMaj,
				Running:       isRun,
			})
		}
	}

	appendBrew(KindFormula, "outdated formula", p.OutdatedFormulae)

	pinnedSecCount := 0
	if p.Security != nil {
		for _, rawName := range p.Security.HighFormulae {
			name := state.ToASCIIPlain(rawName)
			low := NormalizeFormulaKey(name)
			if seenFormula[low] {
				continue
			}
			pinnedSecCount++
			keys := CanonicalRuleKeys(KindFormula, name, "")
			snoozed, note, pol := CheckRule(rules, keys, "", now)
			disp := DispActionable
			if snoozed {
				disp = DispSnoozed
			}
			pr.Items = append(pr.Items, Item{
				Disposition:   disp,
				Kind:          KindFormula,
				Name:          name,
				Reason:        "HIGH/CRITICAL security fix",
				RuleKey:       firstKey(keys),
				RuleKeys:      keys,
				SnoozeNote:    note,
				SnoozedByRule: snoozed,
				Policy:        pol,
				Critical:      true,
				Installable:   false,
				Pinned:        true,
				HasHighCVE:    true,
			})
		}
	}

	appendBrew(KindCask, "outdated cask", p.OutdatedCasks)

	// Unnamed Sparkle updates preserve zero synthetic placeholder names ("app-1" never invented).
	for i := 0; i < p.SparkleUpdates; i++ {
		pr.Items = append(pr.Items, Item{
			Disposition: DispActionable,
			Kind:        KindApp,
			Name:        "",
			Reason:      "unmanaged app update",
			Installable: true,
		})
	}

	hasMacOSKEV := p.Security != nil && len(p.Security.MacOSKEVs) > 0
	mdmKEVCount := 0
	if p.MacOSUpdates > 0 {
		reason := "macOS update available"
		var kevs []string
		cveN := 0
		if hasMacOSKEV {
			kevs = sanitizeSlice(p.Security.MacOSKEVs)
			reason = fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", len(kevs))
		}
		if p.Security != nil && p.Security.MacOSCVECount > 0 {
			cveN = p.Security.MacOSCVECount
			if !hasMacOSKEV {
				reason = fmt.Sprintf("macOS security update (%d CVEs)", cveN)
			}
		}
		pr.Items = append(pr.Items, Item{
			Disposition:           DispActionable,
			Kind:                  KindMacOS,
			Name:                  "macOS",
			Reason:                reason,
			Critical:              true,
			Installable:           true,
			HasKEV:                hasMacOSKEV,
			HasHighCVE:            cveN > 0,
			KEVCount:              len(kevs),
			CVECount:              cveN,
			ActivelyExploitedCVEs: kevs,
		})
	} else if hasMacOSKEV {
		mdmKEVCount = 1
		ver := state.ToASCIIPlain(p.Security.MacOSLatest)
		kevs := sanitizeSlice(p.Security.MacOSKEVs)
		keys := CanonicalRuleKeys(KindMacOS, ver, "")
		snoozed, note, pol := CheckRule(rules, keys, ver, now)
		disp := DispActionable
		if snoozed {
			disp = DispSnoozed
		}
		pr.Items = append(pr.Items, Item{
			Disposition:           disp,
			Kind:                  KindMacOS,
			Name:                  "macOS",
			NewVer:                ver,
			Reason:                fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", len(kevs)),
			RuleKey:               firstKey(keys),
			RuleKeys:              keys,
			SnoozeNote:            note,
			SnoozedByRule:         snoozed,
			Policy:                pol,
			Critical:              true,
			Installable:           false,
			AdvisoryOnly:          true,
			HasKEV:                true,
			HasHighCVE:            p.Security.MacOSCVECount > 0,
			KEVCount:              len(kevs),
			CVECount:              p.Security.MacOSCVECount,
			ActivelyExploitedCVEs: kevs,
		})
	}

	if p.CLTUpdates > 0 {
		pr.Items = append(pr.Items, Item{
			Disposition: DispActionable,
			Kind:        KindCLT,
			Name:        "Command Line Tools",
			Reason:      "CLT update available",
			Installable: true,
			IsCLT:       true,
		})
	}

	for i := 0; i < p.MASUpdates; i++ {
		pr.Items = append(pr.Items, Item{
			Disposition: DispActionable,
			Kind:        KindMAS,
			Name:        "",
			Reason:      "App Store update",
			Installable: true,
		})
	}

	if p.DeprecatedCount > 0 {
		pr.Items = append(pr.Items, Item{
			Disposition: DispActionable,
			Kind:        KindDeprecated,
			Name:        "homebrew",
			Reason:      "deprecated package",
			Installable: false,
		})
	}

	// Preserve legacy v0/v1 residual App Store / other count (e.g. TotalPending: 2 with empty slices).
	if p.TotalPending > 0 {
		known := len(p.OutdatedFormulae) + len(p.OutdatedCasks) + p.SparkleUpdates + p.MacOSUpdates + p.CLTUpdates + p.MASUpdates + pinnedSecCount + mdmKEVCount
		if extra := p.TotalPending - known; extra > 0 {
			for i := 0; i < extra; i++ {
				pr.Items = append(pr.Items, Item{
					Disposition: DispActionable,
					Kind:        KindOther,
					Name:        "",
					Reason:      "App Store/other update",
					Installable: true,
				})
			}
		}
	}

	return pr
}

// RemoveAppliedCasks removes installed targets from a cached projection. Keep
// other versions and packages of a different kind, even with the same name.
func (p *Projection) RemoveAppliedCasks(applied []state.Change) bool {
	if p == nil || len(applied) == 0 {
		return false
	}
	targets := make(map[string]string, len(applied))
	for _, change := range applied {
		if key := NormalizeFormulaKey(change.Name); key != "" {
			targets[key] = change.New
		}
	}
	before := len(p.Items)
	p.Items = slices.DeleteFunc(p.Items, func(it Item) bool {
		version, found := targets[NormalizeFormulaKey(it.Name)]
		if it.Kind != KindCask || !found || (it.NewVer != "" && it.NewVer != version) {
			return false
		}
		// Legacy cask lists carry neither versions nor per-item cache flags.
		if (it.Cached || it.NewVer == "") && p.PrefetchedCount > 0 {
			p.PrefetchedCount--
		}
		return true
	})
	return len(p.Items) != before
}

// ToPendingStatus serializes a Projection into a backward-compatible PendingStatus
// with both v1 summary fields and v2 structured Entries.
func (p *Projection) ToPendingStatus(opts PendingOpts) *state.PendingStatus {
	checkedAt := opts.CheckedAt
	if checkedAt.IsZero() {
		if p != nil && !p.Now.IsZero() {
			checkedAt = p.Now
		} else {
			checkedAt = time.Now()
		}
	}
	mode := opts.Mode
	if mode == "" && opts.Prev != nil && opts.Prev.Mode != "" {
		mode = opts.Prev.Mode
	}
	out := &state.PendingStatus{
		CheckedAt: checkedAt,
		Mode:      mode,
	}
	if opts.PreserveAutonomous && opts.Prev != nil {
		out.AutoAppliedRecent = append([]state.Change(nil), opts.Prev.AutoAppliedRecent...)
		out.LastAutonomousAt = opts.Prev.LastAutonomousAt
		out.StagedReady = append([]string(nil), opts.Prev.StagedReady...)
		out.LastRollbackNote = opts.Prev.LastRollbackNote
	}
	if p == nil {
		return out
	}

	out.Incomplete = p.Incomplete
	out.SecurityChecksEnabled = p.SecurityChecksEnabled
	seenF := make(map[string]bool)
	seenC := make(map[string]bool)
	seenMaj := make(map[string]bool)
	seenRun := make(map[string]bool)
	extraPending := 0

	for _, it := range p.Items {
		if it.Disposition == DispBlocked || it.Disposition == DispDiagnostic {
			continue
		}
		if it.Disposition == DispSnoozed {
			out.SnoozedCount++
			if !it.SnoozedByRule {
				continue
			}
		}

		// Record structured v2 entry for Actionable and rule-snoozed items.
		if it.Kind == KindOther && it.Name == "" {
			it.Name = it.StepName
		}
		out.Entries = append(out.Entries, state.PendingEntry{
			Kind:            it.Kind,
			Name:            it.Name,
			AltCask:         it.AltCask,
			OldVer:          it.OldVer,
			Version:         it.NewVer,
			Reason:          it.Reason,
			Critical:        it.Critical,
			AdvisoryOnly:    it.AdvisoryOnly,
			Pinned:          it.Pinned,
			Cached:          it.Cached,
			Major:           it.Major,
			Running:         it.Running,
			RiskTier:        it.RiskTier,
			RiskTags:        slices.Clone(it.RiskTags),
			DependentsCount: it.DependentsCount,
			Restart:         it.Restart,
			NeedsSudo:       it.NeedsSudo,
			Installable:     it.Installable,
			HighCVE:         it.HasHighCVE,
			HasKEV:          it.HasKEV,
			KEVCount:        it.KEVCount,
			KEVDigest:       it.kevDigest(),
			CVECount:        it.CVECount,
		})

		if it.Disposition != DispActionable {
			continue
		}

		switch it.Kind {
		case KindFormula:
			if !it.Pinned {
				k := NormalizeFormulaKey(it.Name)
				if it.Name != "" && !seenF[k] {
					seenF[k] = true
					out.OutdatedFormulae = append(out.OutdatedFormulae, it.Name)
				}
			}
		case KindCask:
			k := NormalizeFormulaKey(it.Name)
			if it.Name != "" && !seenC[k] {
				seenC[k] = true
				out.OutdatedCasks = append(out.OutdatedCasks, it.Name)
			}
		case KindApp:
			out.SparkleUpdates++
		case KindMacOS:
			if !it.AdvisoryOnly {
				out.MacOSUpdates++
			}
		case KindCLT:
			out.CLTUpdates++
		case KindMAS:
			out.MASUpdates++
			extraPending++
		case KindDeprecated:
			out.DeprecatedCount++
		default:
			extraPending++
		}

		if it.Cached {
			out.PrefetchedCount++
		}
		if it.Major && it.Name != "" {
			k := strings.ToLower(it.Name)
			if !seenMaj[k] {
				seenMaj[k] = true
				out.MajorBumps = append(out.MajorBumps, it.Name)
			}
		}
		if it.Running && it.Name != "" {
			k := strings.ToLower(it.Name)
			if !seenRun[k] {
				seenRun[k] = true
				out.DeferredRunning = append(out.DeferredRunning, it.Name)
			}
		}
	}

	if p.PrefetchedCount > out.PrefetchedCount {
		out.PrefetchedCount = p.PrefetchedCount
	}
	if p.DeprecatedCount > out.DeprecatedCount {
		out.DeprecatedCount = p.DeprecatedCount
	}

	// Preserve snoozed advisories for live rule changes and fleet counts.
	out.Security = p.pendingSecurity(true)
	out.TotalPending = len(p.Actionable())
	out.EstApplySec = len(out.OutdatedCasks)*5 + len(out.OutdatedFormulae)*3 + extraPending*5
	if out.TotalPending > 0 && out.EstApplySec == 0 {
		out.EstApplySec = 5
	}
	return out
}
