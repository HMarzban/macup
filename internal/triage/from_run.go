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

	formulaIdx := make(map[string][]int)
	seenCask := make(map[string]bool)
	var latestAdv *state.MacOSSecurityAdvisory
	var advStepID, advStepName string

	for _, st := range rec.Steps {
		emittedForStep := 0
		stepName := state.ToASCIIPlain(st.ShortName)

		if st.MacOSAdvisory != nil && (st.MacOSAdvisory.HasKEV() || st.MacOSAdvisory.UniqueCVECount > 0) {
			advCopy := *st.MacOSAdvisory
			latestAdv = &advCopy
			advStepID = st.ID
			advStepName = stepName
		}

		// 1. Structured macOS & CLT updates.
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
			keys := CanonicalRuleKeys(kind, ruleTarget, "")
			snoozed, note, pol := CheckRule(rules, keys, u.Version, now)
			disp := DispActionable
			if snoozed {
				disp = DispSnoozed
			}
			pr.Items = append(pr.Items, Item{
				Disposition:           disp,
				Kind:                  kind,
				Name:                  name,
				StepID:                st.ID,
				StepName:              stepName,
				NewVer:                state.ToASCIIPlain(u.Version),
				Reason:                state.ToASCIIPlain(reason),
				RuleKey:               firstKey(keys),
				RuleKeys:              keys,
				SnoozeNote:            note,
				SnoozedByRule:         snoozed,
				Policy:                pol,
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
			})
			emittedForStep++
		}

		// 2. Structured unmanaged Sparkle updates.
		for _, sp := range st.SparkleUpdates {
			keys := CanonicalRuleKeys(KindApp, sp.AppName, sp.HomebrewCask)
			snoozed, note, pol := CheckRule(rules, keys, sp.Latest, now)
			disp := DispActionable
			if snoozed {
				disp = DispSnoozed
			}
			pr.Items = append(pr.Items, Item{
				Disposition:     disp,
				Kind:            KindApp,
				Name:            state.ToASCIIPlain(sp.AppName),
				AltCask:         state.ToASCIIPlain(sp.HomebrewCask),
				StepID:          st.ID,
				StepName:        stepName,
				OldVer:          state.ToASCIIPlain(sp.Current),
				NewVer:          state.ToASCIIPlain(sp.Latest),
				Reason:          "unmanaged app update",
				RuleKey:         firstKey(keys),
				RuleKeys:        keys,
				SnoozeNote:      note,
				SnoozedByRule:   snoozed,
				Policy:          pol,
				Installable:     true,
				AppName:         state.ToASCIIPlain(sp.AppName),
				AppPath:         state.ToASCIIPlain(sp.AppPath),
				FeedURL:         safeAdvisoryURL(sp.FeedURL),
				ReleaseNotesURL: safeAdvisoryURL(sp.ReleaseNotesURL),
				DownloadURL:     safeAdvisoryURL(sp.DownloadURL),
			})
			emittedForStep++
		}

		// 3. Deferred Brew formulae & casks.
		for _, dc := range st.DeferredCasks {
			dc = DeferredWithImpact(dc, st.BrewImpact)
			pkgKind := dc.EffectiveKind()
			blocked, isMDM, isBundleMismatch := IsBlockedDeferred(dc)
			keys := CanonicalRuleKeys(pkgKind, dc.Cask, "")
			snoozedByRule, note, pol := CheckRule(rules, keys, dc.New, now)
			snoozedByReason := strings.Contains(strings.ToLower(dc.Reason), "snoozed")
			hasHighCVE := dc.SecuritySeverity == state.SeverityHigh || dc.SecuritySeverity == state.SeverityCritical
			major := state.IsMajorBump(dc.Old, dc.New)
			running := slices.Contains(dc.RiskTags, state.TagRunningApp) || strings.Contains(strings.ToLower(dc.Reason), "running")

			disp := DispActionable
			installable := true
			switch {
			case blocked:
				disp = DispBlocked
				installable = false
			case snoozedByRule || snoozedByReason:
				disp = DispSnoozed
			}

			reason := state.ToASCIIPlain(dc.Reason)
			if reason == "" {
				if pkgKind == KindFormula {
					reason = "outdated formula"
				} else {
					reason = "outdated cask"
				}
			}
			idx := len(pr.Items)
			pr.Items = append(pr.Items, Item{
				Disposition:      disp,
				Kind:             pkgKind,
				Name:             state.ToASCIIPlain(dc.Cask),
				AltCask:          state.ToASCIIPlain(dc.Cask),
				StepID:           st.ID,
				StepName:         stepName,
				OldVer:           state.ToASCIIPlain(dc.Old),
				NewVer:           state.ToASCIIPlain(dc.New),
				Reason:           reason,
				RuleKey:          firstKey(keys),
				RuleKeys:         keys,
				SnoozeNote:       note,
				SnoozedByRule:    snoozedByRule,
				Policy:           pol,
				Critical:         hasHighCVE || major,
				Installable:      installable,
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
			})
			normKey := NormalizeFormulaKey(dc.Cask)
			if pkgKind == KindFormula {
				formulaIdx[normKey] = append(formulaIdx[normKey], idx)
			} else {
				seenCask[normKey] = true
			}
			if disp == DispActionable && dc.Cached && !blocked {
				pr.PrefetchedCount++
			}
			if !blocked {
				emittedForStep++
			}
		}

		// 4. Dry-run `macup check` brew-upgrade Details lines ("formula X: old -> new", "cask Y: old -> new").
		if rec.DryRun && st.ID == "brew-upgrade" {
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
				if kind == KindFormula && len(formulaIdx[normKey]) > 0 {
					continue
				}
				if kind == KindCask && seenCask[normKey] {
					continue
				}
				oldV, newV := parseVersionArrow(verPart)
				keys := CanonicalRuleKeys(kind, name, "")
				snoozed, note, pol := CheckRule(rules, keys, newV, now)
				disp := DispActionable
				if snoozed {
					disp = DispSnoozed
				}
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
				if blocked {
					disp = DispBlocked
				}
				idx := len(pr.Items)
				pr.Items = append(pr.Items, Item{
					RiskTier:         impact.RiskTier,
					RiskTags:         slices.Clone(impact.RiskTags),
					MDMManaged:       isMDM,
					BundleIDMismatch: mismatch,
					DependentsCount:  impact.DependentsCount,
					Running:          slices.Contains(impact.RiskTags, state.TagRunningApp),
					NeedsSudo:        slices.Contains(impact.RiskTags, state.TagNeedsSudo),
					Disposition:      disp,
					Kind:             kind,
					Name:             name,
					StepID:           st.ID,
					StepName:         stepName,
					OldVer:           oldV,
					NewVer:           newV,
					Reason:           reason,
					RuleKey:          firstKey(keys),
					RuleKeys:         keys,
					SnoozeNote:       note,
					SnoozedByRule:    snoozed,
					Policy:           pol,
					Critical:         major,
					Installable:      !blocked,
					Major:            major,
				})
				if kind == KindFormula {
					formulaIdx[normKey] = append(formulaIdx[normKey], idx)
				} else {
					seenCask[normKey] = true
				}
				emittedForStep++
			}
		}

		// 5. Mac App Store updates.
		if st.ID == "mas" {
			masN := st.PendingUpdates
			if masN <= 0 {
				masN = len(st.Details)
			}
			for i := 0; i < masN; i++ {
				nm := ""
				if i < len(st.Details) {
					nm = state.ToASCIIPlain(st.Details[i])
				}
				pr.Items = append(pr.Items, Item{
					Disposition: DispActionable,
					Kind:        KindMAS,
					Name:        nm,
					StepID:      st.ID,
					StepName:    stepName,
					Reason:      "App Store update",
					Installable: true,
				})
				emittedForStep++
			}
		}

		// 6. Dry-run generic changes or PendingUpdates not already accounted for by structured slices.
		if rec.DryRun && len(st.Changes) > 0 && emittedForStep == 0 {
			for _, ch := range st.Changes {
				pr.Items = append(pr.Items, Item{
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
				emittedForStep++
			}
		}
		if st.PendingUpdates > emittedForStep {
			for i := emittedForStep; i < st.PendingUpdates; i++ {
				pr.Items = append(pr.Items, Item{
					Disposition: DispActionable,
					Kind:        KindOther,
					StepID:      st.ID,
					StepName:    stepName,
					Reason:      "pending update",
					Installable: true,
				})
			}
		}

		// 7. Diagnostic problems (failures / warnings).
		for _, p := range st.Problems {
			teamMismatch, rolledBack, errTag := ClassifyProblem(p)
			pr.Items = append(pr.Items, Item{
				Disposition:     DispDiagnostic,
				Kind:            KindProblem,
				StepID:          st.ID,
				StepName:        stepName,
				Reason:          state.ToASCIIPlain(p.Message),
				ProblemSeverity: p.Severity,
				ProblemCategory: state.ToASCIIPlain(p.Category),
				TeamIDMismatch:  teamMismatch,
				AutoRolledBack:  rolledBack,
				ErrorTag:        errTag,
				FixHints:        sanitizeSlice(st.FixHints),
			})
		}
	}

	// 8. Merge unresolved HIGH/CRITICAL formula vulnerabilities (in-place enrichment or new item).
	seenVuln := make(map[string]bool)
	for _, st := range rec.Steps {
		stepName := state.ToASCIIPlain(st.ShortName)
		for _, fv := range st.FormulaVulns {
			if !fv.HasHighOrCriticalFix() {
				continue
			}
			key := NormalizeFormulaKey(fv.Formula)
			if key == "" || seenVuln[key] {
				continue
			}
			seenVuln[key] = true
			cves := sanitizeSlice(fv.CVEs())
			advURL := safeAdvisoryURL(fv.AdvisoryURL)

			if idxs := formulaIdx[key]; len(idxs) > 0 {
				for _, idx := range idxs {
					it := &pr.Items[idx]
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
				continue
			}

			keys := CanonicalRuleKeys(KindFormula, fv.Formula, "")
			snoozed, note, pol := CheckRule(rules, keys, fv.FixedInVersion, now)
			disp := DispActionable
			if snoozed {
				disp = DispSnoozed
			}
			reason := "HIGH/CRITICAL security fix"
			if fv.Pinned {
				reason = "pinned formula has HIGH/CRITICAL security fix"
			}
			pr.Items = append(pr.Items, Item{
				Disposition:      disp,
				Kind:             KindFormula,
				Name:             state.ToASCIIPlain(fv.Formula),
				StepID:           st.ID,
				StepName:         stepName,
				OldVer:           state.ToASCIIPlain(fv.InstalledVer),
				NewVer:           state.ToASCIIPlain(fv.FixedInVersion),
				Reason:           reason,
				RuleKey:          firstKey(keys),
				RuleKeys:         keys,
				SnoozeNote:       note,
				SnoozedByRule:    snoozed,
				Policy:           pol,
				Critical:         true,
				Installable:      !fv.Pinned,
				Pinned:           fv.Pinned,
				HasHighCVE:       true,
				SecuritySeverity: fv.MaxSeverity,
				SecurityCVEs:     cves,
				SecurityVulns:    append([]state.VulnEntry(nil), fv.Vulnerabilities...),
				AdvisoryURL:      advURL,
			})
		}
	}

	// 9. Keep a KEV advisory separate if softwareupdate does not offer its release.
	if latestAdv != nil {
		matched := false
		for i := range pr.Items {
			it := &pr.Items[i]
			if it.Kind != KindMacOS || !latestAdv.MatchesUpdate(it.NewVer, it.IsCLT) {
				continue
			}
			matched = true
			if it.CVECount == 0 {
				it.CVECount = latestAdv.UniqueCVECount
			}
			it.HasHighCVE = it.CVECount > 0
			if len(it.ActivelyExploitedCVEs) == 0 && len(latestAdv.ActivelyExploitedCVEs) > 0 {
				it.ActivelyExploitedCVEs = sanitizeSlice(latestAdv.ActivelyExploitedCVEs)
			}
			if it.AdvisoryURL == "" {
				it.AdvisoryURL = safeAdvisoryURL(latestAdv.AdvisoryURL)
			}
			if it.ReleaseDate == "" {
				it.ReleaseDate = state.ToASCIIPlain(latestAdv.ReleaseDate)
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
		if !matched && latestAdv.HasKEV() {
			ver := state.ToASCIIPlain(latestAdv.LatestVersion)
			if ver == "" {
				ver = "latest"
			}
			kevs := sanitizeSlice(latestAdv.ActivelyExploitedCVEs)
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
				StepID:                advStepID,
				StepName:              fallback(advStepName, "macOS"),
				NewVer:                ver,
				Reason:                fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", len(kevs)),
				RuleKey:               firstKey(keys),
				RuleKeys:              keys,
				SnoozeNote:            note,
				SnoozedByRule:         snoozed,
				Policy:                pol,
				Critical:              true,
				Installable:           false, // MDM-hidden advisory never triggers check --exit-code 10
				AdvisoryOnly:          true,
				HasKEV:                true,
				HasHighCVE:            latestAdv.UniqueCVECount > 0,
				KEVCount:              len(kevs),
				CVECount:              latestAdv.UniqueCVECount,
				ActivelyExploitedCVEs: kevs,
				AdvisoryURL:           safeAdvisoryURL(latestAdv.AdvisoryURL),
				ReleaseDate:           state.ToASCIIPlain(latestAdv.ReleaseDate),
			})
		}
	}

	return pr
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
