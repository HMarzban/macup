package providers

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const (
	// Output only arrives when a whole chunk is done, so chunks stay small.
	brewVulnsChunkSize    = 4
	brewVulnsChunkTimeout = 20 * time.Second
	brewVulnsTotalTimeout = 45 * time.Second
	brewVulnsMaxBytes     = 4 * 1024 * 1024
	brewVulnsDetailLimit  = 25
	// Entries of the limit reserved for advisories with no verified fix.
	brewVulnsUnverifiedSlots = 8
)

var reCVEStrict = regexp.MustCompile(`^CVE-\d{4}-\d{4,7}$`)

type brewVulnsJSON struct {
	Findings []brewVulnsFinding `json:"findings"`
	Checked  int                `json:"checked"`
	Complete bool               `json:"complete"`
	// The three reasons Homebrew reports complete=false.
	Skipped    []string          `json:"skipped_formulae"`
	NoSBOM     []string          `json:"outdated_without_sbom"`
	Unresolved map[string]string `json:"unscanned_formulae"`
}

// brewVulnsFormulaName accepts only the bare requested token or its
// core-qualified name.
func brewVulnsFormulaName(name string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), "homebrew/core/")
}

// brewVulnsCoverage reports whether p answers for all of chunk. Formulae with
// no supported source are answered as such and returned in skipped; any other
// reason for a partial answer makes ok false.
func brewVulnsCoverage(p brewVulnsJSON, chunk []string) (skipped map[string]bool, ok bool) {
	skipped = map[string]bool{}
	for _, name := range p.Skipped {
		norm := brewVulnsFormulaName(name)
		if !slices.ContainsFunc(chunk, func(t string) bool { return normalizeBrewFormulaName(t) == norm }) {
			return nil, false
		}
		skipped[norm] = true
	}
	ok = len(p.NoSBOM) == 0 && len(p.Unresolved) == 0 &&
		p.Complete == (len(p.Skipped) == 0) && p.Checked == len(chunk)-len(skipped)
	if !ok {
		return nil, false
	}
	return skipped, true
}

type brewVulnsFinding struct {
	Formula         string          `json:"formula"`
	Version         string          `json:"version"`
	Tag             string          `json:"tag"`
	RepoURL         string          `json:"repo_url"`
	Vulnerabilities []brewVulnsItem `json:"vulnerabilities"`
	Patched         []brewVulnsItem `json:"patched"`
}

type brewVulnsItem struct {
	ID            string   `json:"id"`
	Severity      string   `json:"severity"`
	Summary       string   `json:"summary"`
	Aliases       []string `json:"aliases"`
	FixedVersions []string `json:"fixed_versions"`
}

func normalizeBrewFormulaName(name string) string {
	s := strings.TrimSpace(name)
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.ToLower(s)
}

func isBrewVulnsUnsupportedStderr(stderr string) bool {
	low := strings.ToLower(stderr)
	if strings.Contains(low, "unknown command") ||
		strings.Contains(low, "invalid option") ||
		strings.Contains(low, "unrecognized option") {
		return true
	}
	if strings.Contains(low, "workbrew") &&
		(strings.Contains(low, "policy") || strings.Contains(low, "not allowed") || strings.Contains(low, "blocked")) {
		return true
	}
	return false
}

func advisoryURLForEntry(v state.VulnEntry) string {
	if reCVEStrict.MatchString(v.CVE) {
		return "https://nvd.nist.gov/vuln/detail/" + v.CVE
	}
	if strings.HasPrefix(v.ID, "GHSA-") && state.IsValidAdvisoryID(v.ID) {
		return "https://github.com/advisories/" + v.ID
	}
	if state.IsValidAdvisoryID(v.ID) {
		return "https://osv.dev/vulnerability/" + v.ID
	}
	return ""
}

func sameMajorMinor(a, b []int) bool {
	return len(a) >= 2 && len(b) >= 2 && a[0] == b[0] && a[1] == b[1]
}

var (
	reCommitSHA = regexp.MustCompile(`^[0-9a-f]{40,64}$|^[0-9a-f]*[a-f][0-9a-f]*$`)
	// Release segments: digits with an optional letter release (3.5a) or
	// portable patch (9.9p1). Pre-releases such as rc1 are not comparable.
	reVerSegment = regexp.MustCompile(`^(\d+)([a-z]|p\d+)?$`)
)

func isCommitSHA(s string) bool { return len(s) >= 7 && reCommitSHA.MatchString(s) }

// compareFixVer orders two release versions; ok is false when either cannot be read.
func compareFixVer(a, b string) (int, bool) {
	sa, sb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range max(len(sa), len(sb)) {
		ma, mb := []string{"", "0", ""}, []string{"", "0", ""}
		if i < len(sa) {
			ma = reVerSegment.FindStringSubmatch(sa[i])
		}
		if i < len(sb) {
			mb = reVerSegment.FindStringSubmatch(sb[i])
		}
		if ma == nil || mb == nil {
			return 0, false
		}
		if d := compareDigits(ma[1], mb[1]); d != 0 {
			return d, true
		}
		if d := strings.Compare(ma[2], mb[2]); d != 0 {
			return d, true
		}
	}
	return 0, true
}

// brewUpgradeIncludesFix reports whether upgrading installed to target is shown
// to include an advisory's fix. Fixes may name several upstream branches: the
// target is fixed when it is at or above every one of them, or when the fix on
// its own major.minor branch is in (installed, target].
func brewUpgradeIncludesFix(installed, target string, fixes []string) bool {
	installed, target = normalizeBrewVer(installed), normalizeBrewVer(target)
	if target == "" || len(fixes) == 0 {
		return false
	}
	if cmp, ok := compareFixVer(installed, target); installed != "" && (!ok || cmp >= 0) {
		return false
	}
	targetNums, targetOK := parseVerNums(target)
	all, newerThanInstalled := true, installed == ""
	branchMatched := false
	for _, raw := range fixes {
		// Only the package manager's versions have Homebrew revision syntax.
		// Stripping an upstream suffix could make a newer fix look included.
		fix := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "v"), "V")
		upper, upperOK := compareFixVer(fix, target)
		if fix == target {
			upper, upperOK = 0, true
		}
		if !upperOK {
			all = false
			continue
		}
		lower, lowerOK := compareFixVer(installed, fix)
		isNew := installed == "" || lowerOK && lower < 0
		if upper > 0 {
			all = false
		} else if isNew {
			newerThanInstalled = true
		}
		fixNums, fixOK := parseVerNums(fix)
		sameBranch := fix == target || targetOK && fixOK && sameMajorMinor(fixNums, targetNums)
		if !sameBranch {
			continue
		}
		if upper > 0 {
			return false
		}
		if isNew || fix == target {
			branchMatched = true
		}
	}
	return branchMatched || all && newerThanInstalled
}

// mergedAdvisory joins the records that describe one CVE, such as a project's
// own entry (release versions) and NVD's (commit SHAs, often rated higher).
type mergedAdvisory struct {
	id, cve, summary string
	severity         state.VulnSeverity
	fixes            []string
}

func advisoryCVE(item brewVulnsItem) string {
	for _, id := range append([]string{item.ID}, item.Aliases...) {
		if cve := strings.TrimSpace(id); reCVEStrict.MatchString(cve) {
			return cve
		}
	}
	return ""
}

func mergeAdvisories(items []brewVulnsItem) []*mergedAdvisory {
	byKey := make(map[string]*mergedAdvisory, len(items))
	var out []*mergedAdvisory
	for _, item := range items {
		id := state.SanitizeSingleLine(item.ID)
		cve := advisoryCVE(item)
		key := fallbackStr(cve, id)
		m := byKey[key]
		if m == nil {
			m = &mergedAdvisory{id: id, cve: cve, severity: state.ParseVulnSeverity(item.Severity)}
			byKey[key] = m
			out = append(out, m)
		}
		if sev := state.ParseVulnSeverity(item.Severity); sev.Rank() > m.severity.Rank() {
			m.severity = sev
		}
		var fixes []string
		for _, v := range item.FixedVersions {
			if version := state.SanitizeSingleLine(v); version != "" && !isCommitSHA(version) {
				fixes = append(fixes, version)
			}
		}
		if len(fixes) > 0 && len(m.fixes) == 0 {
			m.id = id // prefer the record that names a release
		}
		for _, v := range fixes {
			if !slices.Contains(m.fixes, v) {
				m.fixes = append(m.fixes, v)
			}
		}
		if summary := state.SanitizeSingleLine(item.Summary); summary != "" && m.summary == "" {
			m.summary = summary
		}
	}
	return out
}

// vulnEntryBefore orders verified fixes first, then by severity.
func vulnEntryBefore(a, b state.VulnEntry) bool {
	if a.FixUnverified != b.FixUnverified {
		return b.FixUnverified
	}
	return a.Severity.Rank() > b.Severity.Rank()
}

// retainBrewFixes adds a row's advisories to fv and reports whether every one
// of them is verified as fixed by the offered version.
func retainBrewFixes(fv *state.FormulaVuln, items []brewVulnsItem) (complete bool) {
	complete = len(items) > 0
	for _, m := range mergeAdvisories(items) {
		entry := state.VulnEntry{
			ID:            m.id,
			CVE:           m.cve,
			Severity:      m.severity,
			Summary:       m.summary,
			FixedVersions: m.fixes,
			FixUnverified: !brewUpgradeIncludesFix(fv.InstalledVer, fv.FixedInVersion, m.fixes),
		}
		if entry.FixUnverified {
			complete = false
		}
		if r := []rune(entry.Summary); len(r) > 240 {
			entry.Summary = string(r[:240])
		}
		entries := fv.Vulnerabilities
		pos := sort.Search(len(entries), func(i int) bool { return vulnEntryBefore(entry, entries[i]) })
		fv.Vulnerabilities = slices.Insert(entries, pos, entry)
	}
	return complete
}

// trimVulnEntries cuts an ordered list to the display limit, keeping room for
// the most severe unverified advisories behind the verified ones.
func trimVulnEntries(entries []state.VulnEntry) []state.VulnEntry {
	if len(entries) <= brewVulnsDetailLimit {
		return entries
	}
	split := slices.IndexFunc(entries, func(v state.VulnEntry) bool { return v.FixUnverified })
	if split < 0 {
		return entries[:brewVulnsDetailLimit]
	}
	keep := min(len(entries)-split, max(brewVulnsUnverifiedSlots, brewVulnsDetailLimit-split))
	return append(entries[:brewVulnsDetailLimit-keep:brewVulnsDetailLimit-keep], entries[split:split+keep]...)
}

// unverifiedFixNote names the formulae with serious advisories no offered
// upgrade is verified to fix.
func unverifiedFixNote(vulns []state.FormulaVuln) string {
	var names []string
	for _, fv := range vulns {
		if fv.UnverifiedHighOrCritical() {
			names = append(names, fv.Formula)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "HIGH/CRITICAL advisories with fix unverified: " + strings.Join(names, ", ")
}

// scanBrewFormulaVulns runs `brew vulns --json -- <tokens...>` scoped to
// outdated core Homebrew formulae. It never returns an error that fails a run; failures degrade
// silently via unavailable=true. uncovered names the formulae it has no data source for.
// unconfirmed names formulae with a fix it could not confirm, and is empty when
// anything else also made the lookup unavailable.
func scanBrewFormulaVulns(
	ctx context.Context,
	r runner.Runner,
	brew *BrewEnv,
	outdated []BrewOutdatedFormula,
	cat *Brew7Catalog,
	workDir string,
	cache *vulnsCache,
) (vulns []state.FormulaVuln, uncovered []string, unavailable bool, unconfirmed []string) {
	if r == nil || brew == nil || brew.Bin == "" || len(outdated) == 0 {
		return nil, nil, false, nil
	}
	if brew.vulnsUnsupported.Load() {
		return nil, nil, true, nil
	}

	type formulaMeta struct {
		rawName   string
		pinned    bool
		targetVer string
		installed string
	}
	metaByNorm := make(map[string]formulaMeta, len(outdated))
	seenTok := make(map[string]struct{}, len(outdated))
	var tokens []string

	for _, f := range outdated {
		tok := strings.TrimSpace(f.Name)
		if !vulnScannable(tok, cat) {
			continue
		}
		norm := normalizeBrewFormulaName(tok)
		oldV, newV, _ := FormatBrewVersionBump(f.InstalledVersions, f.CurrentVersion)
		metaByNorm[norm] = formulaMeta{
			rawName:   tok,
			pinned:    f.Pinned,
			targetVer: newV,
			installed: oldV,
		}
		if _, dup := seenTok[tok]; !dup {
			seenTok[tok] = struct{}{}
			tokens = append(tokens, tok)
		}
	}
	if len(tokens) == 0 {
		return nil, nil, false, nil
	}
	sort.Strings(tokens)

	scanCtx, cancel := context.WithTimeout(ctx, brewVulnsTotalTimeout)
	defer cancel()

	dir := strings.TrimSpace(workDir)
	if dir == "" {
		dir = "/"
	}

	byFormula := make(map[string]state.FormulaVuln)
	// incomplete is every gap other than a fix that could not be confirmed.
	incomplete := false
	record := func(norm string, f brewVulnsFinding) {
		// A patch-only row is clean.
		if f.Vulnerabilities != nil && len(f.Vulnerabilities) == 0 && len(f.Patched) > 0 {
			return
		}
		meta := metaByNorm[norm]
		fv, seen := byFormula[norm]
		if !seen {
			fv = state.FormulaVuln{
				Formula:        meta.rawName,
				InstalledVer:   fallbackStr(state.SanitizeSingleLine(f.Version), meta.installed),
				FixedInVersion: meta.targetVer,
				Pinned:         meta.pinned,
			}
			fv.RepoURL, _ = state.ValidatePublicHTTPSURL(f.RepoURL)
		}
		switch {
		case retainBrewFixes(&fv, f.Vulnerabilities):
		case len(f.Vulnerabilities) == 0:
			incomplete = true
		default:
			unconfirmed = append(unconfirmed, meta.rawName)
		}
		if len(fv.Vulnerabilities) > 0 {
			byFormula[norm] = fv
		}
	}

	var unchecked []string
	for _, tok := range tokens {
		norm := normalizeBrewFormulaName(tok)
		if e, ok := cache.get(norm, metaByNorm[norm].installed); !ok {
			unchecked = append(unchecked, tok)
		} else if e.Uncovered {
			uncovered = append(uncovered, metaByNorm[norm].rawName)
		} else {
			for _, row := range e.Findings {
				record(norm, row)
			}
		}
	}

	for start := 0; start < len(unchecked); start += brewVulnsChunkSize {
		if scanCtx.Err() != nil {
			incomplete = true
			break
		}
		chunk := unchecked[start:min(start+brewVulnsChunkSize, len(unchecked))]

		args := make([]string, 0, 3+len(chunk))
		// No --fix-available: it drops records whose fix is only a commit range,
		// which includes NVD's higher ratings.
		args = append(args, "vulns", "--json", "--")
		args = append(args, chunk...)

		res := r.Run(scanCtx, runner.CmdSpec{
			Name:            brew.Bin,
			Args:            args,
			Dir:             dir,
			Env:             []string{"HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_INSTALL_CLEANUP=1", "HOMEBREW_NO_ENV_HINTS=1", "SUDO_ASKPASS=/usr/bin/false"},
			Timeout:         brewVulnsChunkTimeout,
			DisableStall:    true,
			SeparateStreams: true,
		})
		if scanCtx.Err() != nil {
			incomplete = true
			break
		}
		if res.TimedOut {
			incomplete = true
			continue
		}
		if res.ExitCode != 0 && strings.TrimSpace(res.Stdout) == "" && isBrewVulnsUnsupportedStderr(res.Stderr) {
			brew.vulnsUnsupported.Store(true)
			incomplete = true
			break
		}
		if len(res.Stdout) == 0 || len(res.Stdout) >= brewVulnsMaxBytes {
			incomplete = true
			continue
		}
		var parsed brewVulnsJSON
		if err := json.Unmarshal([]byte(res.Stdout), &parsed); err != nil || parsed.Findings == nil {
			incomplete = true
			continue
		}
		// Exit 1 requires an open finding.
		hasOpen := slices.ContainsFunc(parsed.Findings, func(f brewVulnsFinding) bool {
			return len(f.Vulnerabilities) > 0
		})
		if res.ExitCode != 0 && !(res.ExitCode == 1 && hasOpen) {
			incomplete = true
			continue
		}

		skipped, complete := brewVulnsCoverage(parsed, chunk)
		if !complete {
			incomplete = true
		}
		found := map[string][]brewVulnsFinding{}
		for _, f := range parsed.Findings {
			norm := brewVulnsFormulaName(f.Formula)
			meta, ok := metaByNorm[norm]
			if !ok || !slices.Contains(chunk, meta.rawName) || skipped[norm] {
				incomplete = true
				complete = false
				continue
			}
			record(norm, f)
			found[norm] = append(found[norm], f)
		}
		// Only a complete answer says anything about the formulae it left out.
		if complete {
			for _, tok := range chunk {
				norm := normalizeBrewFormulaName(tok)
				if skipped[norm] {
					uncovered = append(uncovered, metaByNorm[norm].rawName)
				}
				cache.put(norm, metaByNorm[norm].installed, vulnsCacheEntry{Findings: found[norm], Uncovered: skipped[norm]})
			}
			cache.save()
		}
	}

	var out []state.FormulaVuln
	for _, fv := range byFormula {
		// Entries are ordered verified-first, so the head carries the severity
		// of the offered fix, or of the unverified advisories when none is.
		fv.FixAvailable = !fv.Vulnerabilities[0].FixUnverified
		fv.MaxSeverity = fv.Vulnerabilities[0].Severity
		fv.Vulnerabilities = trimVulnEntries(fv.Vulnerabilities)
		fv.AdvisoryURL = fallbackStr(advisoryURLForEntry(fv.Vulnerabilities[0]), fv.RepoURL)
		out = append(out, fv)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MaxSeverity.Rank() != out[j].MaxSeverity.Rank() {
			return out[i].MaxSeverity.Rank() > out[j].MaxSeverity.Rank()
		}
		return out[i].Formula < out[j].Formula
	})
	slices.Sort(uncovered)
	slices.Sort(unconfirmed)
	unconfirmed = slices.Compact(unconfirmed)
	if incomplete {
		return out, uncovered, true, nil
	}
	return out, uncovered, len(unconfirmed) > 0, unconfirmed
}

// unconfirmedFixReason says why a lookup that answered is still not trusted.
func unconfirmedFixReason(names []string) string {
	return "fix not confirmed for " + strings.Join(names, ", ")
}
