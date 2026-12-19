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
	brewVulnsChunkSize    = 64
	brewVulnsTotalTimeout = 15 * time.Second
	brewVulnsMaxBytes     = 4 * 1024 * 1024
	brewVulnsDetailLimit  = 25
)

var reCVEStrict = regexp.MustCompile(`^CVE-\d{4}-\d{4,7}$`)

type brewVulnsJSON struct {
	Findings []brewVulnsFinding `json:"findings"`
	Checked  int                `json:"checked"`
	Complete bool               `json:"complete"`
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

// Homebrew's --fix-available means an upstream release exists. Multiple
// upstream fixes can refer to different branches, so accept exact matches,
// single numeric fixes in (installed, target], or multi-branch fixes on the
// same major.minor release branch when no same-branch fix is newer than target.
func brewUpgradeIncludesFix(installed, target string, fixes []string) bool {
	installed, target = normalizeBrewVer(installed), normalizeBrewVer(target)
	if target == "" {
		return false
	}
	targetNums, targetOK := parseVerNums(target)
	if cmp, ok := compareReleaseVer(installed, target); installed != "" && (!ok || cmp >= 0) {
		return false
	}
	branchMatched := false
	for _, raw := range fixes {
		// Only the package manager's versions have Homebrew revision syntax.
		// Stripping an upstream suffix could make a newer fix look included.
		fix := strings.TrimSpace(raw)
		if strings.HasPrefix(fix, "v") || strings.HasPrefix(fix, "V") {
			fix = fix[1:]
		}
		if fix == target {
			branchMatched = true
			continue
		}
		if !targetOK || strings.ContainsAny(fix, "+-") || strings.ContainsAny(target, "+-") {
			continue
		}
		fixNums, fixOK := parseVerNums(fix)
		if !fixOK {
			continue
		}
		upper, upperOK := compareReleaseVer(fix, target)
		if !upperOK {
			continue
		}
		if len(fixes) == 1 {
			if upper > 0 {
				return false
			}
			if installed == "" {
				return true
			}
			lower, lowerOK := compareReleaseVer(installed, fix)
			return lowerOK && lower < 0
		}
		if !sameMajorMinor(fixNums, targetNums) {
			continue
		}
		if upper > 0 {
			return false
		}
		if installed == "" {
			branchMatched = true
			continue
		}
		if lower, lowerOK := compareReleaseVer(installed, fix); lowerOK && lower < 0 {
			branchMatched = true
		}
	}
	return branchMatched
}

// Keep the most severe fixes, even when a later row describes the same formula.
func retainBrewFixes(fv *state.FormulaVuln, items []brewVulnsItem) (complete bool) {
	complete = len(items) > 0
	for _, item := range items {
		fixed := item.FixedVersions[:0]
		for _, v := range item.FixedVersions {
			if version := state.SanitizeSingleLine(v); version != "" {
				fixed = append(fixed, version)
			}
		}
		if !brewUpgradeIncludesFix(fv.InstalledVer, fv.FixedInVersion, fixed) {
			complete = false
			continue
		}
		sev := state.ParseVulnSeverity(item.Severity)
		entries := fv.Vulnerabilities
		pos := sort.Search(len(entries), func(i int) bool { return entries[i].Severity.Rank() < sev.Rank() })
		if pos >= brewVulnsDetailLimit {
			continue
		}
		entry := state.VulnEntry{
			ID:            state.SanitizeSingleLine(item.ID),
			Severity:      sev,
			Summary:       state.SanitizeSingleLine(item.Summary),
			FixedVersions: fixed,
		}
		if r := []rune(entry.Summary); len(r) > 240 {
			entry.Summary = string(r[:240])
		}
		for _, alias := range item.Aliases {
			if cve := strings.TrimSpace(alias); reCVEStrict.MatchString(cve) {
				entry.CVE = cve
				break
			}
		}
		if entry.CVE == "" && reCVEStrict.MatchString(entry.ID) {
			entry.CVE = entry.ID
		}
		if len(entries) == brewVulnsDetailLimit {
			entries = entries[:brewVulnsDetailLimit-1]
		}
		fv.Vulnerabilities = slices.Insert(entries, pos, entry)
	}
	return complete
}

// scanBrewFormulaVulns runs `brew vulns --fix-available --json -- <tokens...>` scoped to
// outdated core Homebrew formulae. It never returns an error that fails a run; failures degrade
// silently via unavailable=true.
func scanBrewFormulaVulns(
	ctx context.Context,
	r runner.Runner,
	brew *BrewEnv,
	outdated []BrewOutdatedFormula,
	cat *Brew7Catalog,
	workDir string,
) (vulns []state.FormulaVuln, unavailable bool) {
	if r == nil || brew == nil || brew.Bin == "" || len(outdated) == 0 {
		return nil, false
	}
	if brew.vulnsUnsupported.Load() {
		return nil, true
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
	hasCoreCat := cat != nil && len(cat.Formulae) > 0

	for _, f := range outdated {
		tok := strings.TrimSpace(f.Name)
		// Reject invalid or tap-prefixed tokens (prevents Homebrew 7 UntrustedTapError aborts).
		if !IsValidBrewToken(tok) || strings.Contains(tok, "/") {
			continue
		}
		norm := normalizeBrewFormulaName(tok)
		if hasCoreCat {
			if _, ok := cat.Formulae[tok]; !ok {
				if _, ok2 := cat.Formulae[norm]; !ok2 {
					continue
				}
			}
		}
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
		return nil, false
	}
	sort.Strings(tokens)

	scanCtx, cancel := context.WithTimeout(ctx, brewVulnsTotalTimeout)
	defer cancel()

	dir := strings.TrimSpace(workDir)
	if dir == "" {
		dir = "/"
	}

	byFormula := make(map[string]state.FormulaVuln)

	for start := 0; start < len(tokens); start += brewVulnsChunkSize {
		if scanCtx.Err() != nil {
			unavailable = true
			break
		}
		end := min(start+brewVulnsChunkSize, len(tokens))
		chunk := tokens[start:end]

		args := make([]string, 0, 4+len(chunk))
		args = append(args, "vulns", "--fix-available", "--json", "--")
		args = append(args, chunk...)

		res := r.Run(scanCtx, runner.CmdSpec{
			Name:            brew.Bin,
			Args:            args,
			Dir:             dir,
			Env:             []string{"HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_INSTALL_CLEANUP=1", "HOMEBREW_NO_ENV_HINTS=1", "SUDO_ASKPASS=/usr/bin/false"},
			DisableStall:    true,
			SeparateStreams: true,
		})
		if res.TimedOut || scanCtx.Err() != nil {
			unavailable = true
			break
		}
		if res.ExitCode != 0 && strings.TrimSpace(res.Stdout) == "" && isBrewVulnsUnsupportedStderr(res.Stderr) {
			brew.vulnsUnsupported.Store(true)
			unavailable = true
			break
		}
		if len(res.Stdout) == 0 || len(res.Stdout) >= brewVulnsMaxBytes {
			unavailable = true
			continue
		}
		var parsed brewVulnsJSON
		if err := json.Unmarshal([]byte(res.Stdout), &parsed); err != nil || parsed.Findings == nil {
			unavailable = true
			continue
		}
		// A patch-only row is clean. Exit 1 requires an open finding.
		hasOpen := slices.ContainsFunc(parsed.Findings, func(f brewVulnsFinding) bool {
			return len(f.Vulnerabilities) > 0
		})
		if res.ExitCode != 0 && !(res.ExitCode == 1 && hasOpen) {
			unavailable = true
			continue
		}

		if !parsed.Complete || parsed.Checked != len(chunk) {
			unavailable = true
		}
		for _, f := range parsed.Findings {
			// Only accept the bare requested token or its core-qualified name.
			norm := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(f.Formula)), "homebrew/core/")
			meta, ok := metaByNorm[norm]
			if !ok || !slices.Contains(chunk, meta.rawName) {
				unavailable = true
				continue
			}
			if f.Vulnerabilities != nil && len(f.Vulnerabilities) == 0 && len(f.Patched) > 0 {
				continue
			}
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
			if !retainBrewFixes(&fv, f.Vulnerabilities) {
				unavailable = true
			}
			if len(fv.Vulnerabilities) > 0 {
				byFormula[norm] = fv
			}
		}
	}

	var out []state.FormulaVuln
	for _, fv := range byFormula {
		fv.FixAvailable = true
		fv.MaxSeverity = fv.Vulnerabilities[0].Severity
		fv.AdvisoryURL = fallbackStr(advisoryURLForEntry(fv.Vulnerabilities[0]), fv.RepoURL)
		out = append(out, fv)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MaxSeverity.Rank() != out[j].MaxSeverity.Rank() {
			return out[i].MaxSeverity.Rank() > out[j].MaxSeverity.Rank()
		}
		return out[i].Formula < out[j].Formula
	})
	return out, unavailable
}
