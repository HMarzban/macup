package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/charmbracelet/lipgloss"
)

func hasStandaloneKEV(st state.StepRecord) bool {
	if !st.MacOSAdvisory.HasKEV() {
		return false
	}
	for _, u := range st.MacOSUpdates {
		kind, _ := triage.SystemUpdateIdentity(u)
		if st.MacOSAdvisory.MatchesUpdate(u.Version, kind == triage.KindCLT) {
			return false
		}
	}
	return true
}

func safeFormulaAdvisoryURL(fv state.FormulaVuln) string {
	if safe, ok := state.ValidatePublicHTTPSURL(fv.AdvisoryURL); ok {
		return safe
	}
	return ""
}

func stepHasActionableSecurity(st state.StepRecord) bool {
	for _, fv := range st.FormulaVulns {
		if fv.HasHighOrCriticalFix() {
			return true
		}
	}
	return st.MacOSAdvisory != nil && (st.MacOSAdvisory.HasKEV() || st.MacOSAdvisory.UniqueCVECount > 0)
}

// mergeSecurityAttention enriches existing deferred/macOS AttentionItems with CVE/KEV metadata
// and emits non-duplicate AttnSecurity or advisory-only AttnMacOS rows where needed.
func mergeSecurityAttention(
	rec *state.RunRecord,
	deferreds, macos []AttentionItem,
	nextID func(string) string,
) (outDeferreds, outMacOS, secFormulaItems []AttentionItem) {
	outDeferreds = deferreds
	outMacOS = macos
	if rec == nil {
		return outDeferreds, outMacOS, nil
	}

	defIdxByFormula := make(map[string][]int)
	for i, it := range outDeferreds {
		if it.PackageKind != "formula" {
			continue
		}
		if key := triage.NormalizeFormulaKey(fallbackStr(it.PackageName, it.HomebrewCask)); key != "" {
			defIdxByFormula[key] = append(defIdxByFormula[key], i)
		}
	}

	seenFormula := make(map[string]bool)
	var latestAdv *state.MacOSSecurityAdvisory
	var advStep state.StepRecord

	for _, st := range rec.Steps {
		if st.MacOSAdvisory != nil && (st.MacOSAdvisory.HasKEV() || st.MacOSAdvisory.UniqueCVECount > 0) {
			advCopy := *st.MacOSAdvisory
			latestAdv = &advCopy
			advStep = st
		}
		for _, fv := range st.FormulaVulns {
			unverifiedOnly := !fv.FixAvailable && fv.UnverifiedHighOrCritical()
			if !fv.HasHighOrCriticalFix() && !unverifiedOnly {
				continue
			}
			key := triage.NormalizeFormulaKey(fv.Formula)
			if key == "" || seenFormula[key] {
				continue
			}
			seenFormula[key] = true

			cves := fv.CVEs()
			advURL := safeFormulaAdvisoryURL(fv)
			if unverifiedOnly {
				if len(defIdxByFormula[key]) == 0 {
					secFormulaItems = append(secFormulaItems, unverifiedAdvisoryItem(nextID("sec"), st, fv, cves, advURL))
				}
				continue
			}
			if idxs := defIdxByFormula[key]; len(idxs) > 0 {
				for _, idx := range idxs {
					enrichDeferredFormulaItem(&outDeferreds[idx], fv, cves, advURL)
				}
				continue
			}

			sevLbl := strings.ToUpper(string(fv.MaxSeverity))
			if sevLbl == "" {
				sevLbl = "HIGH"
			}
			cveSummary := pluralStr(max1(len(cves)), "CVE", "CVEs")
			if len(cves) > 0 {
				cveSummary = strings.Join(cves[:minInt(2, len(cves))], ", ")
				if len(cves) > 2 {
					cveSummary += fmt.Sprintf(" +%d more", len(cves)-2)
				}
			}
			title := fmt.Sprintf("Security fix: %s %s -> %s", fv.Formula, fv.InstalledVer, fv.FixedInVersion)
			if fv.InstalledVer == "" || fv.FixedInVersion == "" {
				title = fmt.Sprintf("Security fix: %s", fv.Formula)
			}
			det := fmt.Sprintf("%s vulnerability (%s) — fix available in %s", sevLbl, cveSummary, fallbackStr(fv.FixedInVersion, "latest"))
			fixCmds := []string{"brew upgrade " + fv.Formula}
			if fv.Pinned {
				title = fmt.Sprintf("Pinned vulnerable: %s %s -> %s", fv.Formula, fv.InstalledVer, fv.FixedInVersion)
				det = fmt.Sprintf("Pinned formula has a %s fix (%s) — unpin to apply %s", sevLbl, cveSummary, fallbackStr(fv.FixedInVersion, "latest"))
				fixCmds = nil
			}
			secFormulaItems = append(secFormulaItems, AttentionItem{
				ID:               nextID("sec"),
				Kind:             AttnSecurity,
				Severity:         state.StatusFail,
				StepID:           st.ID,
				StepName:         st.ShortName,
				Title:            title,
				Detail:           det,
				FixCommands:      fixCmds,
				PackageKind:      "formula",
				PackageName:      fv.Formula,
				RuleKey:          state.RuleKey("formula", fv.Formula),
				OldVer:           fv.InstalledVer,
				NewVer:           fv.FixedInVersion,
				Pinned:           fv.Pinned,
				HasHighCVE:       true,
				SecuritySeverity: fv.MaxSeverity,
				SecurityCVEs:     cves,
				SecurityVulns:    append([]state.VulnEntry(nil), fv.Vulnerabilities...),
				AdvisoryURL:      advURL,
			})
		}
	}

	if latestAdv != nil {
		matched := false
		for i := range outMacOS {
			if !latestAdv.MatchesUpdate(outMacOS[i].NewVer, outMacOS[i].IsCLT) {
				continue
			}
			matched = true
			if outMacOS[i].CVECount == 0 {
				outMacOS[i].CVECount = latestAdv.UniqueCVECount
			}
			if len(outMacOS[i].ActivelyExploitedCVEs) == 0 && len(latestAdv.ActivelyExploitedCVEs) > 0 {
				outMacOS[i].ActivelyExploitedCVEs = append([]string(nil), latestAdv.ActivelyExploitedCVEs...)
			}
			if outMacOS[i].AdvisoryURL == "" {
				outMacOS[i].AdvisoryURL = latestAdv.AdvisoryURL
			}
			if outMacOS[i].ReleaseDate == "" {
				outMacOS[i].ReleaseDate = state.NormalizeISODate(latestAdv.ReleaseDate)
			}
			if len(outMacOS[i].ActivelyExploitedCVEs) > 0 {
				outMacOS[i].HasKEV = true
				outMacOS[i].Severity = state.StatusFail
			}
			if outMacOS[i].CVECount > 0 {
				outMacOS[i].HasHighCVE = true
			}
		}
		// MDM deferral / hidden update with active KEVs: emit snoozable advisory-only AttnMacOS row.
		if !matched && latestAdv.HasKEV() {
			kevs := append([]string(nil), latestAdv.ActivelyExploitedCVEs...)
			ver := fallbackStr(latestAdv.LatestVersion, "latest")
			det := fmt.Sprintf("Apple SOFA reports %s and %s in macOS %s (not shown by softwareupdate; may be deferred by MDM)",
				pluralStr(len(kevs), "actively exploited KEV", "actively exploited KEVs"),
				pluralStr(latestAdv.UniqueCVECount, "total CVE", "total CVEs"),
				ver)
			outMacOS = append(outMacOS, AttentionItem{
				ID:                    nextID("macos-sec"),
				Kind:                  AttnMacOS,
				AdvisoryOnly:          true,
				Severity:              state.StatusFail,
				StepID:                advStep.ID,
				StepName:              fallbackStr(advStep.ShortName, "macOS"),
				Title:                 fmt.Sprintf("macOS %s security advisory (%s)", ver, pluralStr(len(kevs), "KEV", "KEVs")),
				Detail:                det,
				PackageKind:           "macos",
				PackageName:           ver,
				NewVer:                ver,
				RuleKey:               state.RuleKey("macos", ver),
				CVECount:              latestAdv.UniqueCVECount,
				ActivelyExploitedCVEs: kevs,
				HasKEV:                true,
				HasHighCVE:            latestAdv.UniqueCVECount > 0,
				AdvisoryURL:           latestAdv.AdvisoryURL,
				ReleaseDate:           state.NormalizeISODate(latestAdv.ReleaseDate),
				FixCommands:           []string{"System Settings -> General -> Software Update"},
			})
		}
	}

	return outDeferreds, outMacOS, secFormulaItems
}

// unverifiedAdvisoryItem reports advisories the offered upgrade cannot be shown
// to fix. It is a warning, never a "security fix".
func unverifiedAdvisoryItem(id string, st state.StepRecord, fv state.FormulaVuln, cves []string, advURL string) AttentionItem {
	sev := strings.ToUpper(string(fv.MaxSeverity))
	shown := strings.Join(cves[:minInt(2, len(cves))], ", ")
	if len(cves) > 2 {
		shown += fmt.Sprintf(" +%d more", len(cves)-2)
	}
	return AttentionItem{
		ID:               id,
		Kind:             AttnSecurity,
		Severity:         state.StatusWarn,
		StepID:           st.ID,
		StepName:         st.ShortName,
		Title:            fmt.Sprintf("Security: %s %s (fix unverified)", fv.Formula, fv.InstalledVer),
		Detail:           fmt.Sprintf("%s advisory (%s); upgrading to %s is not verified to fix it", sev, shown, fallbackStr(fv.FixedInVersion, "latest")),
		PackageKind:      "formula",
		PackageName:      fv.Formula,
		RuleKey:          state.RuleKey("formula", fv.Formula),
		OldVer:           fv.InstalledVer,
		NewVer:           fv.FixedInVersion,
		Pinned:           fv.Pinned,
		HasHighCVE:       true,
		SecuritySeverity: fv.MaxSeverity,
		SecurityCVEs:     cves,
		SecurityVulns:    append([]state.VulnEntry(nil), fv.Vulnerabilities...),
		AdvisoryURL:      advURL,
	}
}

func enrichDeferredFormulaItem(it *AttentionItem, fv state.FormulaVuln, cves []string, advURL string) {
	it.HasHighCVE = true
	it.SecuritySeverity = fv.MaxSeverity
	it.SecurityCVEs = append([]string(nil), cves...)
	it.SecurityVulns = append([]state.VulnEntry(nil), fv.Vulnerabilities...)
	if it.AdvisoryURL == "" {
		it.AdvisoryURL = advURL
	}
	if fv.Pinned {
		it.Pinned = true
		it.FixCommands = nil
	}
	it.Severity = state.StatusFail
}

// partitionSecurityItems promotes KEV items right below signing failures and CVE items right below fails.
func partitionSecurityItems(
	secFails, fails, reboots, warns, deferreds, macos, sparkles, secFormula []AttentionItem,
) []AttentionItem {
	var kevItems, cveItems, normDeferreds, normMacOS []AttentionItem

	for _, it := range macos {
		if it.HasKEV {
			kevItems = append(kevItems, it)
		} else {
			normMacOS = append(normMacOS, it)
		}
	}
	for _, it := range secFormula {
		if it.HasKEV {
			kevItems = append(kevItems, it)
		} else {
			cveItems = append(cveItems, it)
		}
	}
	for _, it := range deferreds {
		if it.HasKEV {
			kevItems = append(kevItems, it)
		} else if it.HasHighCVE {
			cveItems = append(cveItems, it)
		} else {
			normDeferreds = append(normDeferreds, it)
		}
	}

	// A critical fix on a deferred package outranks a standalone high finding.
	sort.SliceStable(cveItems, func(i, j int) bool {
		return cveItems[i].SecuritySeverity.Rank() > cveItems[j].SecuritySeverity.Rank()
	})
	total := len(secFails) + len(kevItems) + len(fails) + len(cveItems) + len(reboots) + len(warns) + len(normDeferreds) + len(normMacOS) + len(sparkles)
	out := make([]AttentionItem, 0, total)
	out = append(out, secFails...)
	out = append(out, kevItems...)
	out = append(out, fails...)
	out = append(out, cveItems...)
	out = append(out, reboots...)
	out = append(out, warns...)
	out = append(out, normDeferreds...)
	out = append(out, normMacOS...)
	out = append(out, sparkles...)
	return out
}

// renderDetailSecuritySection renders the bounded progressive SECURITY ADVISORIES block
// inside Tab 3's right-hand Detail Pane without ever clipping Quick Actions.
func renderDetailSecuritySection(it AttentionItem, rInner, viewH int, theme Theme) []string {
	if !it.HasKEV && !it.HasHighCVE && len(it.SecurityCVEs) == 0 && len(it.ActivelyExploitedCVEs) == 0 && it.CVECount == 0 {
		return nil
	}
	ascii := theme.IsASCII()
	maxEntries := 3
	if viewH <= 18 {
		maxEntries = 1
	} else if viewH <= 24 {
		maxEntries = 2
	}

	var lines []string
	lines = append(lines, "", theme.RedBold.Render("SECURITY ADVISORIES"))

	if len(it.ActivelyExploitedCVEs) > 0 || it.CVECount > 0 {
		if viewH <= 16 {
			// Compact 2-line advisory layout on 24-26 row screens so Quick Actions never clip.
			summary := ""
			if len(it.ActivelyExploitedCVEs) > 0 {
				summary = "KEV: " + it.ActivelyExploitedCVEs[0]
				if len(it.ActivelyExploitedCVEs) > 1 {
					summary += fmt.Sprintf(" (+%d)", len(it.ActivelyExploitedCVEs)-1)
				}
			}
			if it.CVECount > 0 {
				if summary != "" {
					summary += " · "
				}
				summary += pluralStr(it.CVECount, "CVE", "CVEs")
			}
			if summary != "" {
				lines = append(lines, "  "+theme.Red.Render(ClipRunes(SanitizeText(summary, ascii), maxInt(10, rInner-2), ascii)))
			}
			if safeURL, ok := state.ValidatePublicHTTPSURL(it.AdvisoryURL); ok {
				prefix := "  Advisory: "
				lbl := ClipRunes("Apple Security Content", maxInt(10, rInner-lipgloss.Width(prefix)), ascii)
				lines = append(lines, theme.Subtle.Render(prefix)+theme.Cyan.Render(OSCHTTPSLink(safeURL, lbl, theme.Mode)))
			}
			return lines
		}
		if len(it.ActivelyExploitedCVEs) > 0 {
			prefix := "  KEV: "
			shown := it.ActivelyExploitedCVEs
			if len(shown) > maxEntries {
				shown = shown[:maxEntries]
			}
			lbl := strings.Join(shown, ", ")
			if len(it.ActivelyExploitedCVEs) > len(shown) {
				lbl += fmt.Sprintf(" (+%d)", len(it.ActivelyExploitedCVEs)-len(shown))
			}
			clipped := ClipRunes(SanitizeText(lbl, ascii), maxInt(10, rInner-lipgloss.Width(prefix)), ascii)
			lines = append(lines, theme.RedBold.Render(prefix)+theme.Red.Render(clipped))
		}
		if it.CVECount > 0 {
			meta := pluralStr(it.CVECount, "CVE fixed", "CVEs fixed")
			if relDate := state.NormalizeISODate(it.ReleaseDate); relDate != "" {
				meta += " · released " + relDate
			}
			lines = append(lines, "  "+theme.Dim.Render(ClipRunes(SanitizeText(meta, ascii), maxInt(10, rInner-2), ascii)))
		}
		if safeURL, ok := state.ValidatePublicHTTPSURL(it.AdvisoryURL); ok {
			prefix := "  Advisory: "
			lbl := ClipRunes("Apple Security Content", maxInt(10, rInner-lipgloss.Width(prefix)), ascii)
			lines = append(lines, theme.Subtle.Render(prefix)+theme.Cyan.Render(OSCHTTPSLink(safeURL, lbl, theme.Mode)))
		}
		return lines
	}

	safeAdv, hasAdv := state.ValidatePublicHTTPSURL(it.AdvisoryURL)
	if len(it.SecurityVulns) > 0 {
		shown := 0
		for _, v := range it.SecurityVulns {
			if shown >= maxEntries {
				break
			}
			sev := strings.ToUpper(string(v.Severity))
			if sev == "" {
				sev = "HIGH"
			}
			prefix := fmt.Sprintf("  [%s] ", sev)
			lbl := fallbackStr(v.CVE, fallbackStr(v.ID, "advisory"))
			if v.FixUnverified {
				lbl += " (fix unverified)"
			}
			if v.Summary != "" {
				lbl += " — " + v.Summary
			}
			clipped := ClipRunes(SanitizeText(lbl, ascii), maxInt(10, rInner-lipgloss.Width(prefix)), ascii)
			renderedLbl := clipped
			if hasAdv {
				renderedLbl = OSCHTTPSLink(safeAdv, clipped, theme.Mode)
			}
			lines = append(lines, theme.RedBold.Render(prefix)+theme.Dim.Render(renderedLbl))
			shown++
		}
		if rem := len(it.SecurityVulns) - shown; rem > 0 {
			lines = append(lines, "  "+theme.Subtle.Render(fmt.Sprintf("+%d more %s", rem, pluralWord(rem, "advisory", "advisories"))))
		}
		return lines
	}

	if len(it.SecurityCVEs) > 0 {
		prefix := "  CVE: "
		shown := it.SecurityCVEs
		if len(shown) > maxEntries {
			shown = shown[:maxEntries]
		}
		lbl := strings.Join(shown, ", ")
		if len(it.SecurityCVEs) > len(shown) {
			lbl += fmt.Sprintf(" (+%d)", len(it.SecurityCVEs)-len(shown))
		}
		clipped := ClipRunes(SanitizeText(lbl, ascii), maxInt(10, rInner-lipgloss.Width(prefix)), ascii)
		if hasAdv {
			clipped = OSCHTTPSLink(safeAdv, clipped, theme.Mode)
		}
		lines = append(lines, theme.RedBold.Render(prefix)+theme.Red.Render(clipped))
	}
	return lines
}

// standaloneFormulaFixes excludes advisories already shown on deferred rows.
func standaloneFormulaFixes(st state.StepRecord) []state.FormulaVuln {
	deferredFormulas := make(map[string]bool)
	for _, dc := range st.DeferredCasks {
		if dc.EffectiveKind() == "formula" {
			deferredFormulas[triage.NormalizeFormulaKey(dc.Cask)] = true
		}
	}
	var fixes []state.FormulaVuln
	for _, fv := range st.FormulaVulns {
		if fv.HasHighOrCriticalFix() && !deferredFormulas[triage.NormalizeFormulaKey(fv.Formula)] {
			fixes = append(fixes, fv)
		}
	}
	return fixes
}

// formatStaticSecurityLines formats unresolved HIGH/CRITICAL formula vulns and MDM-hidden
// macOS KEV advisories for static/ASCII Needs Attention cards.
func formatStaticSecurityLines(st state.StepRecord, iw int, theme Theme) []string {
	ascii := theme.IsASCII()
	var lines []string
	for _, fv := range standaloneFormulaFixes(st) {
		tag := "[CVE]"
		if theme.Mode == ModeColor {
			tag = theme.RenderPill("CVE", theme.PillSoftDanger)
		}
		ids := fv.CVEs()
		cves := strings.Join(ids[:minInt(2, len(ids))], ", ")
		ver := fmt.Sprintf("%s -> %s", fv.InstalledVer, fv.FixedInVersion)
		if fv.InstalledVer == "" || fv.FixedInVersion == "" {
			ver = ""
		}
		msg := strings.TrimSpace(fv.Formula + " " + ver)
		if fv.Pinned {
			msg += " (pinned)"
		}
		if cves != "" {
			msg += " (" + cves + ")"
		}
		lines = append(lines, "  "+tag+" "+theme.RedBold.Render(ClipRunes(SanitizeText(msg, ascii), maxInt(12, iw-10), ascii)))
	}

	if hasStandaloneKEV(st) {
		tag := "[KEV]"
		if theme.Mode == ModeColor {
			tag = theme.RenderPill("KEV", theme.PillSoftDanger)
		}
		msg := fmt.Sprintf("macOS %s security advisory (%s, %s)",
			fallbackStr(st.MacOSAdvisory.LatestVersion, "latest"),
			pluralStr(len(st.MacOSAdvisory.ActivelyExploitedCVEs), "KEV", "KEVs"),
			pluralStr(st.MacOSAdvisory.UniqueCVECount, "CVE", "CVEs"))
		lines = append(lines, "  "+tag+" "+theme.RedBold.Render(ClipRunes(SanitizeText(msg, ascii), maxInt(12, iw-10), ascii)))
	}
	return lines
}

// formatMarkdownSecurityLines formats unresolved security findings for Markdown export.
func formatMarkdownSecurityLines(st state.StepRecord) []string {
	var out []string
	for _, fv := range standaloneFormulaFixes(st) {
		cves := strings.Join(fv.CVEs(), ", ")
		pinTxt := ""
		if fv.Pinned {
			pinTxt = " (pinned)"
		}
		out = append(out, fmt.Sprintf("  - `CVE` **%s**%s (%s → %s): %s",
			EscapeMarkdown(fv.Formula), pinTxt,
			EscapeMarkdown(fv.InstalledVer), EscapeMarkdown(fv.FixedInVersion),
			EscapeMarkdown(fallbackStr(cves, string(fv.MaxSeverity)))))
	}
	if hasStandaloneKEV(st) {
		kevs := strings.Join(st.MacOSAdvisory.ActivelyExploitedCVEs, ", ")
		out = append(out, fmt.Sprintf("  - `KEV` **macOS %s security advisory**: %s (%s)",
			EscapeMarkdown(fallbackStr(st.MacOSAdvisory.LatestVersion, "latest")),
			EscapeMarkdown(kevs),
			pluralStr(st.MacOSAdvisory.UniqueCVECount, "CVE", "CVEs")))
	}
	return out
}
