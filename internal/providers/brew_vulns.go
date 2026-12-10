package providers

import (
	"context"
	"encoding/json"
	"regexp"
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

	var out []state.FormulaVuln
	seenFormula := make(map[string]struct{})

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
			return nil, true
		}
		if len(res.Stdout) == 0 || len(res.Stdout) >= brewVulnsMaxBytes {
			unavailable = true
			continue
		}
		var parsed brewVulnsJSON
		if err := json.Unmarshal([]byte(res.Stdout), &parsed); err != nil {
			unavailable = true
			continue
		}
		// Strict exit-code rule: rc=0 is clean; rc=1 is valid ONLY when findings are non-empty.
		if res.ExitCode != 0 && !(res.ExitCode == 1 && len(parsed.Findings) > 0) {
			unavailable = true
			continue
		}

		for _, f := range parsed.Findings {
			norm := normalizeBrewFormulaName(f.Formula)
			if norm == "" {
				continue
			}
			if _, dup := seenFormula[norm]; dup {
				continue
			}
			meta := metaByNorm[norm]
			name := meta.rawName
			if name == "" {
				name = norm
			}
			if !IsValidBrewToken(name) {
				continue
			}
			fv := state.FormulaVuln{
				Formula:        name,
				InstalledVer:   fallbackStr(state.SanitizeSingleLine(f.Version), meta.installed),
				FixedInVersion: meta.targetVer,
				Pinned:         meta.pinned,
			}
			if u, ok := state.ValidatePublicHTTPSURL(f.RepoURL); ok {
				fv.RepoURL = u
			}
			for i, item := range f.Vulnerabilities {
				if i >= 25 {
					break
				}
				sev := state.ParseVulnSeverity(item.Severity)
				cve := ""
				for _, al := range item.Aliases {
					al = strings.TrimSpace(al)
					if reCVEStrict.MatchString(al) {
						cve = al
						break
					}
				}
				id := state.SanitizeSingleLine(item.ID)
				if cve == "" && reCVEStrict.MatchString(id) {
					cve = id
				}
				summary := state.SanitizeSingleLine(item.Summary)
				if r := []rune(summary); len(r) > 240 {
					summary = string(r[:240])
				}
				entry := state.VulnEntry{
					ID:            id,
					CVE:           cve,
					Severity:      sev,
					Summary:       summary,
					FixedVersions: item.FixedVersions,
				}
				if len(item.FixedVersions) > 0 {
					fv.FixAvailable = true
				}
				if sev.Rank() > fv.MaxSeverity.Rank() {
					fv.MaxSeverity = sev
					if advURL := advisoryURLForEntry(entry); advURL != "" {
						fv.AdvisoryURL = advURL
					}
				} else if fv.AdvisoryURL == "" {
					if advURL := advisoryURLForEntry(entry); advURL != "" {
						fv.AdvisoryURL = advURL
					}
				}
				fv.Vulnerabilities = append(fv.Vulnerabilities, entry)
			}
			if len(fv.Vulnerabilities) == 0 {
				continue
			}
			if fv.AdvisoryURL == "" && fv.RepoURL != "" {
				fv.AdvisoryURL = fv.RepoURL
			}
			seenFormula[norm] = struct{}{}
			out = append(out, fv)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].MaxSeverity.Rank() != out[j].MaxSeverity.Rank() {
			return out[i].MaxSeverity.Rank() > out[j].MaxSeverity.Rank()
		}
		return out[i].Formula < out[j].Formula
	})
	return out, unavailable
}
