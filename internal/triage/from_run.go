package triage

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// CheckIncomplete reports missing results from selected steps. A deliberate
// --only selection has narrower scope, but can still finish successfully.
func CheckIncomplete(rec *state.RunRecord) bool {
	if rec == nil || rec.Result == "interrupted" || rec.Result == "failed" || len(rec.Failures) > 0 {
		return true
	}
	for i := range rec.Steps {
		if rec.Steps[i].Incomplete || rec.Steps[i].Status == state.StatusFail {
			return true
		}
	}
	return false
}

// SystemUpdateIdentity keeps macOS and Command Line Tools snoozes separate
// even when the two updates have the same version.
func SystemUpdateIdentity(u state.MacOSUpdate) (kind, target string) {
	kind = KindMacOS
	if u.IsCLT || strings.Contains(strings.ToLower(u.Name+" "+u.Label), "command line tools") {
		kind = KindCLT
	}
	return kind, strings.TrimSpace(fallback(u.Version, u.Name))
}

// DeferredWithImpact restores classification details that a dry-run snooze
// stores separately. Preserve restrictions already attached to the package.
func DeferredWithImpact(dc state.DeferredCask, impacts map[string]state.BrewImpact) state.DeferredCask {
	if impact, ok := impacts[state.RuleKey(dc.EffectiveKind(), dc.Cask)]; ok {
		dc.RiskTier, dc.DependentsCount = impact.RiskTier, impact.DependentsCount
		dc.RiskTags = slices.Concat(dc.RiskTags, impact.RiskTags)
	}
	dc.NeedsSudo = dc.NeedsSudo || slices.Contains(dc.RiskTags, state.TagNeedsSudo)
	return dc
}

type runProjector struct {
	rec         *state.RunRecord
	rules       *state.RuleSet
	now         time.Time
	pr          *Projection
	formulaIdx  map[string][]int
	seenCask    map[string]bool
	latestAdv   *state.MacOSSecurityAdvisory
	advStepID   string
	advStepName string
}

func applyRule(it *Item, rules *state.RuleSet, now time.Time, kind, target, altCask, version string, blocked, extraSnoozed bool) {
	keys := CanonicalRuleKeys(kind, target, altCask)
	snoozed, note, pol := CheckRule(rules, keys, version, now)
	it.RuleKey = firstKey(keys)
	it.RuleKeys = keys
	it.SnoozeNote = note
	it.SnoozedByRule = snoozed
	it.Policy = pol
	switch {
	case blocked:
		it.Disposition = DispBlocked
	case snoozed || extraSnoozed:
		it.Disposition = DispSnoozed
	default:
		it.Disposition = DispActionable
	}
}

func (p *runProjector) appendWithRule(it Item, kind, target, altCask, version string, blocked, extraSnoozed bool) int {
	applyRule(&it, p.rules, p.now, kind, target, altCask, version, blocked, extraSnoozed)
	idx := len(p.pr.Items)
	p.pr.Items = append(p.pr.Items, it)
	return idx
}

// FromRun constructs a unified Projection from a completed RunRecord and active Smart Rules.
func FromRun(rec *state.RunRecord, rules *state.RuleSet, now time.Time) *Projection {
	if now.IsZero() {
		now = time.Now()
	}
	pr := &Projection{Now: now}
	if rec == nil {
		return pr
	}

	pr.SecurityChecksEnabled = rec.SecurityChecksEnabled
	pr.Incomplete = rec.SelectedSteps < rec.TotalSteps || CheckIncomplete(rec)
	if msg := state.ToASCIIPlain(rec.RebootNotice); msg != "" {
		pr.Items = append(pr.Items, Item{
			Disposition: DispDiagnostic,
			Kind:        KindReboot,
			Name:        "macOS",
			StepName:    "Restart needed",
			Reason:      msg,
		})
	}

	p := &runProjector{
		rec:        rec,
		rules:      rules,
		now:        now,
		pr:         pr,
		formulaIdx: make(map[string][]int),
		seenCask:   make(map[string]bool),
	}
	for _, st := range rec.Steps {
		p.collectStep(st)
	}
	p.collectFormulaVulns()
	p.collectAdvisoryOnlyMacOS()
	pr.Sources = sourcesFromRun(rec, now)
	pr.stampItems()
	return pr
}

// stampItems records which source reported each item and when.
func (p *Projection) stampItems() {
	for i := range p.Items {
		it := &p.Items[i]
		if it.Disposition == DispDiagnostic {
			continue
		}
		if it.Source == "" {
			it.Source = SourceForStep(it.StepID)
		}
		if it.Source == "" {
			it.Source = sourceForKind(it.Kind)
		}
		if it.SeenAt.IsZero() {
			it.SeenAt = p.Sources[it.Source].CheckedAt
		}
		if it.SeenAt.IsZero() {
			it.SeenAt = p.Now
		}
	}
}

func (p *runProjector) collectStep(st state.StepRecord) {
	stepName := state.ToASCIIPlain(st.ShortName)
	if st.MacOSAdvisory != nil && (st.MacOSAdvisory.HasKEV() || st.MacOSAdvisory.UniqueCVECount > 0) {
		advCopy := *st.MacOSAdvisory
		p.latestAdv = &advCopy
		p.advStepID = st.ID
		p.advStepName = stepName
	}

	emitted := 0
	emitted += p.collectMacOS(st, stepName)
	emitted += p.collectSparkle(st, stepName)
	emitted += p.collectDeferred(st, stepName)
	if p.rec.DryRun && st.ID == "brew-upgrade" {
		emitted += p.collectDryRunBrewDetails(st, stepName)
	}
	emitted += p.collectMAS(st, stepName)
	emitted += p.collectFailed(st, stepName)
	p.collectPendingFallback(st, stepName, emitted)
	p.collectStepDiagnostics(st, stepName)
}

func (p *runProjector) collectMacOS(st state.StepRecord, stepName string) int {
	for _, u := range st.MacOSUpdates {
		kind, ruleTarget := SystemUpdateIdentity(u)
		isCLT := kind == KindCLT
		name := "macOS"
		reason := "macOS update available"
		critical := true
		if isCLT {
			name = "Command Line Tools"
			reason = "CLT update available"
			critical = false
		}
		if len(u.ActivelyExploitedCVEs) > 0 {
			reason = fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", len(u.ActivelyExploitedCVEs))
			critical = true
		} else if u.CVECount > 0 && !isCLT {
			reason = fmt.Sprintf("macOS security update (%d CVEs)", u.CVECount)
		}
		if strings.TrimSpace(u.Version) == "" && ruleTarget != "" {
			name = state.ToASCIIPlain(ruleTarget)
		}
		p.appendWithRule(Item{
			Kind:                  kind,
			Name:                  name,
			StepID:                st.ID,
			StepName:              stepName,
			NewVer:                state.ToASCIIPlain(u.Version),
			Reason:                state.ToASCIIPlain(reason),
			Critical:              critical,
			Installable:           true,
			HasKEV:                len(u.ActivelyExploitedCVEs) > 0,
			HasHighCVE:            u.CVECount > 0,
			KEVCount:              len(u.ActivelyExploitedCVEs),
			CVECount:              u.CVECount,
			ActivelyExploitedCVEs: sanitizeSlice(u.ActivelyExploitedCVEs),
			AdvisoryURL:           safeAdvisoryURL(u.AdvisoryURL),
			ReleaseDate:           state.ToASCIIPlain(u.ReleaseDate),
			SizeKiB:               u.SizeKiB,
			Restart:               u.Restart,
			IsBSI:                 u.IsBSI,
			IsCLT:                 isCLT,
			Label:                 state.ToASCIIPlain(u.Label),
			AppName:               state.ToASCIIPlain(u.Name),
		}, kind, ruleTarget, "", u.Version, false, false)
	}
	return len(st.MacOSUpdates)
}

func (p *runProjector) collectSparkle(st state.StepRecord, stepName string) int {
	for _, sp := range st.SparkleUpdates {
		p.appendWithRule(Item{
			Kind:            KindApp,
			Name:            state.ToASCIIPlain(sp.AppName),
			AltCask:         state.ToASCIIPlain(sp.HomebrewCask),
			StepID:          st.ID,
			StepName:        stepName,
			OldVer:          state.ToASCIIPlain(sp.Current),
			NewVer:          state.ToASCIIPlain(sp.Latest),
			Reason:          "unmanaged app update",
			Installable:     true,
			AppName:         state.ToASCIIPlain(sp.AppName),
			AppPath:         state.ToASCIIPlain(sp.AppPath),
			FeedURL:         safeAdvisoryURL(sp.FeedURL),
			ReleaseNotesURL: safeAdvisoryURL(sp.ReleaseNotesURL),
			DownloadURL:     safeAdvisoryURL(sp.DownloadURL),
		}, KindApp, sp.AppName, sp.HomebrewCask, sp.Latest, false, false)
	}
	return len(st.SparkleUpdates)
}

func (p *runProjector) collectDeferred(st state.StepRecord, stepName string) int {
	emitted := 0
	for _, dc := range st.DeferredCasks {
		dc = DeferredWithImpact(dc, st.BrewImpact)
		pkgKind := dc.EffectiveKind()
		blocked, isMDM, isBundleMismatch := IsBlockedDeferred(dc)
		snoozedByReason := strings.Contains(strings.ToLower(dc.Reason), "snoozed")
		hasHighCVE := dc.SecuritySeverity == state.SeverityHigh || dc.SecuritySeverity == state.SeverityCritical
		major := state.IsMajorBump(dc.Old, dc.New)
		running := slices.Contains(dc.RiskTags, state.TagRunningApp) || strings.Contains(strings.ToLower(dc.Reason), "running")

		reason := state.ToASCIIPlain(dc.Reason)
		if reason == "" {
			if pkgKind == KindFormula {
				reason = "outdated formula"
			} else {
				reason = "outdated cask"
			}
		}
		idx := p.appendWithRule(Item{
			Kind:             pkgKind,
			Name:             state.ToASCIIPlain(dc.Cask),
			AltCask:          state.ToASCIIPlain(dc.Cask),
			StepID:           st.ID,
			StepName:         stepName,
			OldVer:           state.ToASCIIPlain(dc.Old),
			NewVer:           state.ToASCIIPlain(dc.New),
			Reason:           reason,
			Critical:         hasHighCVE || major,
			Installable:      !blocked,
			Cached:           dc.Cached && !blocked,
			Major:            major,
			Running:          running,
			NeedsSudo:        dc.NeedsSudo,
			MinMacOS:         state.ToASCIIPlain(dc.MinMacOS),
			MDMManaged:       isMDM,
			BundleIDMismatch: isBundleMismatch,
			HasHighCVE:       hasHighCVE,
			SecuritySeverity: dc.SecuritySeverity,
			SecurityCVEs:     sanitizeSlice(dc.SecurityCVEs),
			AdvisoryURL:      safeAdvisoryURL(dc.AdvisoryURL),
			Replacement:      state.ToASCIIPlain(dc.Replacement),
			AppName:          state.ToASCIIPlain(dc.AppName),
			RiskTier:         dc.RiskTier,
			RiskTags:         append([]state.RiskTag(nil), dc.RiskTags...),
			DependentsCount:  dc.DependentsCount,
			Failed:           slices.Contains(dc.RiskTags, state.TagQuarantined),
			FailReason:       quarantineReason(dc.RiskTags, reason),
		}, pkgKind, dc.Cask, "", dc.New, blocked, snoozedByReason)

		normKey := NormalizeFormulaKey(dc.Cask)
		if pkgKind == KindFormula {
			p.formulaIdx[normKey] = append(p.formulaIdx[normKey], idx)
		} else {
			p.seenCask[normKey] = true
		}
		if p.pr.Items[idx].Disposition == DispActionable && dc.Cached && !blocked {
			p.pr.PrefetchedCount++
		}
		if !blocked {
			emitted++
		}
	}
	return emitted
}

func quarantineReason(tags []state.RiskTag, reason string) string {
	if slices.Contains(tags, state.TagQuarantined) {
		return reason
	}
	return ""
}

func (p *runProjector) collectDryRunBrewDetails(st state.StepRecord, stepName string) int {
	emitted := 0
	for _, det := range st.Details {
		kind, rest, ok := cutBrewDetailPrefix(det)
		if !ok {
			continue
		}
		namePart, verPart, hasColon := strings.Cut(rest, ":")
		if !hasColon {
			continue
		}
		name := state.ToASCIIPlain(namePart)
		if name == "" {
			continue
		}
		normKey := NormalizeFormulaKey(name)
		if kind == KindFormula && len(p.formulaIdx[normKey]) > 0 {
			continue
		}
		if kind == KindCask && p.seenCask[normKey] {
			continue
		}
		oldV, newV := parseVersionArrow(verPart)
		major := state.IsMajorBump(oldV, newV)
		reason := "outdated formula"
		if kind == KindCask {
			reason = "outdated cask"
		}
		if major {
			reason = "major bump"
		}
		impact := st.BrewImpact[state.RuleKey(kind, name)]
		blocked, isMDM, mismatch := brewRestrictions(impact.RiskTags)
		idx := p.appendWithRule(Item{
			RiskTier:         impact.RiskTier,
			RiskTags:         slices.Clone(impact.RiskTags),
			MDMManaged:       isMDM,
			BundleIDMismatch: mismatch,
			DependentsCount:  impact.DependentsCount,
			Running:          slices.Contains(impact.RiskTags, state.TagRunningApp),
			NeedsSudo:        slices.Contains(impact.RiskTags, state.TagNeedsSudo),
			Kind:             kind,
			Name:             name,
			StepID:           st.ID,
			StepName:         stepName,
			OldVer:           oldV,
			NewVer:           newV,
			Reason:           reason,
			Critical:         major,
			Installable:      !blocked,
			Major:            major,
		}, kind, name, "", newV, blocked, false)
		if kind == KindFormula {
			p.formulaIdx[normKey] = append(p.formulaIdx[normKey], idx)
		} else {
			p.seenCask[normKey] = true
		}
		emitted++
	}
	return emitted
}

func (p *runProjector) collectMAS(st state.StepRecord, stepName string) int {
	if st.ID != "mas" {
		return 0
	}
	masN := st.PendingUpdates
	if masN <= 0 {
		masN = len(st.Details)
	}
	for i := 0; i < masN; i++ {
		nm := ""
		if i < len(st.Details) {
			nm = state.ToASCIIPlain(st.Details[i])
		}
		p.pr.Items = append(p.pr.Items, Item{
			Disposition: DispActionable,
			Kind:        KindMAS,
			Name:        nm,
			StepID:      st.ID,
			StepName:    stepName,
			Reason:      "App Store update",
			Installable: true,
		})
	}
	return masN
}

// collectFailed keeps a package whose upgrade did not work in the findings,
// with the reason, even though the run no longer lists it anywhere else.
func (p *runProjector) collectFailed(st state.StepRecord, stepName string) int {
	added := 0
	for _, f := range st.FailedPackages {
		if f.Kind == "" {
			continue // a failed command, not a package
		}
		name := state.ToASCIIPlain(f.Name)
		reason := state.ToASCIIPlain(f.Reason)
		known := false
		for i := range p.pr.Items {
			it := &p.pr.Items[i]
			if it.Kind == f.Kind && NormalizeFormulaKey(it.Name) == NormalizeFormulaKey(name) {
				it.Failed, it.FailReason, it.Reason = true, reason, "upgrade failed: "+reason
				known = true
			}
		}
		if known || name == "" {
			continue
		}
		idx := p.appendWithRule(Item{
			Kind:        f.Kind,
			Name:        name,
			StepID:      st.ID,
			StepName:    stepName,
			OldVer:      state.ToASCIIPlain(f.OldVer),
			NewVer:      state.ToASCIIPlain(f.NewVer),
			Reason:      "upgrade failed: " + reason,
			Installable: true,
			Failed:      true,
			FailReason:  reason,
		}, f.Kind, name, "", f.NewVer, false, false)
		switch f.Kind {
		case KindFormula:
			p.formulaIdx[NormalizeFormulaKey(name)] = append(p.formulaIdx[NormalizeFormulaKey(name)], idx)
		case KindCask:
			p.seenCask[NormalizeFormulaKey(name)] = true
		}
		added++
	}
	return added
}

func (p *runProjector) collectPendingFallback(st state.StepRecord, stepName string, emitted int) {
	if p.rec.DryRun && len(st.Changes) > 0 && emitted == 0 {
		for _, ch := range st.Changes {
			p.pr.Items = append(p.pr.Items, Item{
				Disposition: DispActionable,
				Kind:        KindOther,
				Name:        state.ToASCIIPlain(ch.Name),
				StepID:      st.ID,
				StepName:    stepName,
				OldVer:      state.ToASCIIPlain(ch.Old),
				NewVer:      state.ToASCIIPlain(ch.New),
				Reason:      "pending update",
				Installable: true,
			})
			emitted++
		}
	}
	for i := emitted; i < st.PendingUpdates; i++ {
		p.pr.Items = append(p.pr.Items, Item{
			Disposition: DispActionable,
			Kind:        KindOther,
			StepID:      st.ID,
			StepName:    stepName,
			Reason:      "pending update",
			Installable: true,
		})
	}
}

func (p *runProjector) collectStepDiagnostics(st state.StepRecord, stepName string) {
	for _, prob := range st.Problems {
		teamMismatch, rolledBack, errTag := ClassifyProblem(prob)
		p.pr.Items = append(p.pr.Items, Item{
			Disposition:     DispDiagnostic,
			Kind:            KindProblem,
			StepID:          st.ID,
			StepName:        stepName,
			Reason:          state.ToASCIIPlain(prob.Message),
			ProblemSeverity: prob.Severity,
			ProblemCategory: state.ToASCIIPlain(prob.Category),
			TeamIDMismatch:  teamMismatch,
			AutoRolledBack:  rolledBack,
			ErrorTag:        errTag,
			FixHints:        sanitizeSlice(st.FixHints),
		})
	}
}

func (p *runProjector) collectFormulaVulns() {
	seenVuln := make(map[string]bool)
	for _, st := range p.rec.Steps {
		stepName := state.ToASCIIPlain(st.ShortName)
		for _, fv := range st.FormulaVulns {
			if !fv.HasHighOrCriticalFix() {
				if !fv.FixAvailable && fv.UnverifiedHighOrCritical() {
					p.pr.addUnverified(fv.Formula, p.rules, p.now)
				}
				continue
			}
			key := NormalizeFormulaKey(fv.Formula)
			if key == "" || seenVuln[key] {
				continue
			}
			seenVuln[key] = true
			cves := sanitizeSlice(fv.CVEs())
			advURL := safeAdvisoryURL(fv.AdvisoryURL)

			if idxs := p.formulaIdx[key]; len(idxs) > 0 {
				for _, idx := range idxs {
					enrichFormulaItem(&p.pr.Items[idx], fv, cves, advURL)
				}
				continue
			}

			reason := "HIGH/CRITICAL security fix"
			if fv.Pinned {
				reason = "pinned formula has HIGH/CRITICAL security fix"
			}
			p.appendWithRule(Item{
				Kind:             KindFormula,
				Source:           state.SourceHomebrewSecurity,
				Name:             state.ToASCIIPlain(fv.Formula),
				StepID:           st.ID,
				StepName:         stepName,
				OldVer:           state.ToASCIIPlain(fv.InstalledVer),
				NewVer:           state.ToASCIIPlain(fv.FixedInVersion),
				Reason:           reason,
				Critical:         true,
				Installable:      !fv.Pinned,
				Pinned:           fv.Pinned,
				HasHighCVE:       true,
				SecuritySeverity: fv.MaxSeverity,
				SecurityCVEs:     cves,
				SecurityVulns:    append([]state.VulnEntry(nil), fv.Vulnerabilities...),
				AdvisoryURL:      advURL,
			}, KindFormula, fv.Formula, "", fv.FixedInVersion, false, false)
		}
	}
}

func enrichFormulaItem(it *Item, fv state.FormulaVuln, cves []string, advURL string) {
	it.HasHighCVE = true
	it.Critical = true
	it.SecuritySeverity = fv.MaxSeverity
	it.SecurityCVEs = append([]string(nil), cves...)
	it.SecurityVulns = append([]state.VulnEntry(nil), fv.Vulnerabilities...)
	if it.AdvisoryURL == "" {
		it.AdvisoryURL = advURL
	}
	if fv.Pinned {
		it.Pinned = true
		it.Installable = false
	}
}

// collectAdvisoryOnlyMacOS enriches matching macOS items with SOFA advisory details
// and preserves a KEV advisory separately when softwareupdate does not offer its release.
func (p *runProjector) collectAdvisoryOnlyMacOS() {
	if p.latestAdv == nil {
		return
	}
	matched := false
	for i := range p.pr.Items {
		it := &p.pr.Items[i]
		if it.Kind != KindMacOS || !p.latestAdv.MatchesUpdate(it.NewVer, it.IsCLT) {
			continue
		}
		matched = true
		if it.CVECount == 0 {
			it.CVECount = p.latestAdv.UniqueCVECount
		}
		it.HasHighCVE = it.CVECount > 0
		if len(it.ActivelyExploitedCVEs) == 0 && len(p.latestAdv.ActivelyExploitedCVEs) > 0 {
			it.ActivelyExploitedCVEs = sanitizeSlice(p.latestAdv.ActivelyExploitedCVEs)
		}
		if it.AdvisoryURL == "" {
			it.AdvisoryURL = safeAdvisoryURL(p.latestAdv.AdvisoryURL)
		}
		if it.ReleaseDate == "" {
			it.ReleaseDate = state.ToASCIIPlain(p.latestAdv.ReleaseDate)
		}
		if len(it.ActivelyExploitedCVEs) > 0 {
			it.HasKEV = true
			it.KEVCount = len(it.ActivelyExploitedCVEs)
			it.Critical = true
			it.Reason = fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", it.KEVCount)
		} else if it.CVECount > 0 {
			it.Reason = fmt.Sprintf("macOS security update (%d CVEs)", it.CVECount)
		}
	}
	if matched || !p.latestAdv.HasKEV() {
		return
	}
	ver := state.ToASCIIPlain(p.latestAdv.LatestVersion)
	if ver == "" {
		ver = "latest"
	}
	kevs := sanitizeSlice(p.latestAdv.ActivelyExploitedCVEs)
	p.appendWithRule(Item{
		Kind:                  KindMacOS,
		Source:                state.SourceMacOSSecurity,
		Name:                  "macOS",
		StepID:                p.advStepID,
		StepName:              fallback(p.advStepName, "macOS"),
		NewVer:                ver,
		Reason:                fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", len(kevs)),
		Critical:              true,
		Installable:           false, // MDM-hidden advisory never triggers check --exit-code 10
		AdvisoryOnly:          true,
		HasKEV:                true,
		HasHighCVE:            p.latestAdv.UniqueCVECount > 0,
		KEVCount:              len(kevs),
		CVECount:              p.latestAdv.UniqueCVECount,
		ActivelyExploitedCVEs: kevs,
		AdvisoryURL:           safeAdvisoryURL(p.latestAdv.AdvisoryURL),
		ReleaseDate:           state.ToASCIIPlain(p.latestAdv.ReleaseDate),
	}, KindMacOS, ver, "", ver, false, false)
}

func cutBrewDetailPrefix(det string) (kind, rest string, ok bool) {
	if r, matched := strings.CutPrefix(det, "formula "); matched {
		return KindFormula, r, true
	}
	if r, matched := strings.CutPrefix(det, "cask "); matched {
		return KindCask, r, true
	}
	return "", "", false
}

func parseVersionArrow(s string) (oldV, newV string) {
	s = strings.TrimSpace(state.ToASCIIPlain(s))
	if ver, rebuilt := strings.CutSuffix(s, " (rebuilt)"); rebuilt {
		return ver, ver
	}
	if left, right, ok := strings.Cut(s, "->"); ok {
		oldFields := strings.Fields(left)
		newFields := strings.Fields(right)
		if len(oldFields) > 0 {
			oldV = oldFields[len(oldFields)-1]
		}
		if len(newFields) > 0 {
			newV = strings.TrimRight(newFields[0], ",;()")
		}
	} else if s != "updated" && len(strings.Fields(s)) == 1 {
		// Homebrew may report a target without an installed version.
		newV = s
	}
	return oldV, newV
}
