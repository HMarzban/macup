package state

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// VulnSeverity represents normalized advisory severity from Homebrew `brew vulns`.
type VulnSeverity string

const (
	SeverityUnknown  VulnSeverity = "UNKNOWN"
	SeverityLow      VulnSeverity = "LOW"
	SeverityMedium   VulnSeverity = "MEDIUM"
	SeverityHigh     VulnSeverity = "HIGH"
	SeverityCritical VulnSeverity = "CRITICAL"
)

// ParseVulnSeverity normalizes an upstream severity token into a VulnSeverity.
func ParseVulnSeverity(raw string) VulnSeverity {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "CRITICAL":
		return SeverityCritical
	case "HIGH":
		return SeverityHigh
	case "MEDIUM", "MODERATE":
		return SeverityMedium
	case "LOW":
		return SeverityLow
	default:
		return SeverityUnknown
	}
}

func (s VulnSeverity) Rank() int {
	switch s {
	case SeverityCritical:
		return 4
	case SeverityHigh:
		return 3
	case SeverityMedium:
		return 2
	case SeverityLow:
		return 1
	default:
		return 0
	}
}

func (s VulnSeverity) IsHighOrCritical() bool {
	return s.Rank() >= SeverityHigh.Rank()
}

// VulnEntry is a normalized vulnerability record from `brew vulns --json`.
type VulnEntry struct {
	ID            string       `json:"id"`
	CVE           string       `json:"cve,omitempty"`
	Severity      VulnSeverity `json:"severity"`
	Summary       string       `json:"summary,omitempty"`
	FixedVersions []string     `json:"fixed_versions,omitempty"`
}

// FormulaVuln aggregates reported advisories for one installed Homebrew formula.
type FormulaVuln struct {
	Formula         string       `json:"formula"`
	InstalledVer    string       `json:"installed_version"`
	FixAvailable    bool         `json:"fix_available"`
	FixedInVersion  string       `json:"fixed_in_version,omitempty"`
	MaxSeverity     VulnSeverity `json:"max_severity"`
	RepoURL         string       `json:"repo_url,omitempty"`
	AdvisoryURL     string       `json:"advisory_url,omitempty"`
	Pinned          bool         `json:"pinned,omitempty"`
	ResolvedInRun   bool         `json:"resolved_in_run,omitempty"`
	Vulnerabilities []VulnEntry  `json:"vulnerabilities"`
}

// HasHighOrCriticalFix reports whether this formula has an unresolved HIGH/CRITICAL fixable vulnerability.
func (f FormulaVuln) HasHighOrCriticalFix() bool {
	return !f.ResolvedInRun && f.FixAvailable && f.MaxSeverity.IsHighOrCritical()
}

// CVEs returns sorted, deduplicated CVE/advisory IDs for display.
func (f FormulaVuln) CVEs() []string {
	seen := make(map[string]struct{}, len(f.Vulnerabilities))
	var out []string
	for _, v := range f.Vulnerabilities {
		id := strings.TrimSpace(v.CVE)
		if id == "" {
			id = strings.TrimSpace(v.ID)
		}
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// MacOSSecurityAdvisory is the normalized Apple SOFA v2 triage result for the local macOS train.
type MacOSSecurityAdvisory struct {
	CurrentVersion        string   `json:"current_version"`
	LatestVersion         string   `json:"latest_version"`
	LatestBuild           string   `json:"latest_build,omitempty"`
	ReleaseDate           string   `json:"release_date,omitempty"`
	UniqueCVECount        int      `json:"unique_cve_count"`
	ActivelyExploitedCVEs []string `json:"actively_exploited_cves,omitempty"`
	AdvisoryURL           string   `json:"advisory_url,omitempty"`
}

// HasKEV reports whether at least one unpatched CISA KEV exists for the current macOS train.
func (m *MacOSSecurityAdvisory) HasKEV() bool {
	return m != nil && len(m.ActivelyExploitedCVEs) > 0
}

// SecuritySummary rolls up active security findings computed on the fly from StepRecord data.
type SecuritySummary struct {
	HighFixableFormulae int                    `json:"high_fixable_formulae"`
	MacOSKEVCount       int                    `json:"macos_kev_count"`
	MacOSCVECount       int                    `json:"macos_cve_count"`
	FormulaVulns        []FormulaVuln          `json:"formula_vulns,omitempty"`
	MacOSAdvisory       *MacOSSecurityAdvisory `json:"macos_advisory,omitempty"`
}

// PendingSecurity is the compact, <1ms cache payload stored inside PendingStatus (`pending.json`).
type PendingSecurity struct {
	HighFormulae  []string `json:"high_formulae,omitempty"`
	MacOSLatest   string   `json:"macos_latest,omitempty"`
	MacOSCVECount int      `json:"macos_cve_count,omitempty"`
	MacOSKEVs     []string `json:"macos_kevs,omitempty"`
}

// IsEmpty reports whether no security advisories are pending.
func (p *PendingSecurity) IsEmpty() bool {
	if p == nil {
		return true
	}
	return len(p.HighFormulae) == 0 && len(p.MacOSKEVs) == 0 && p.MacOSCVECount == 0
}

// BuildSecuritySummary computes a rolled-up security summary from finished StepRecords.
func BuildSecuritySummary(steps []StepRecord) *SecuritySummary {
	s := &SecuritySummary{}
	for _, st := range steps {
		for _, fv := range st.FormulaVulns {
			s.FormulaVulns = append(s.FormulaVulns, fv)
			if fv.HasHighOrCriticalFix() {
				s.HighFixableFormulae++
			}
		}
		if st.MacOSAdvisory != nil && s.MacOSAdvisory == nil {
			adv := *st.MacOSAdvisory
			s.MacOSAdvisory = &adv
			s.MacOSKEVCount = len(adv.ActivelyExploitedCVEs)
			s.MacOSCVECount = adv.UniqueCVECount
		}
	}
	if len(s.FormulaVulns) == 0 && s.MacOSAdvisory == nil {
		return nil
	}
	return s
}

// BuildPendingSecurity builds the compact PendingStatus security snapshot from StepRecords,
// strictly excluding vulnerabilities already resolved during the run.
func BuildPendingSecurity(steps []StepRecord) *PendingSecurity {
	sum := BuildSecuritySummary(steps)
	if sum == nil {
		return nil
	}
	ps := &PendingSecurity{}
	seen := map[string]struct{}{}
	for _, fv := range sum.FormulaVulns {
		if !fv.HasHighOrCriticalFix() {
			continue
		}
		name := strings.TrimSpace(fv.Formula)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		ps.HighFormulae = append(ps.HighFormulae, name)
	}
	sort.Strings(ps.HighFormulae)
	if len(ps.HighFormulae) > 20 {
		ps.HighFormulae = ps.HighFormulae[:20]
	}
	if sum.MacOSAdvisory != nil && (len(sum.MacOSAdvisory.ActivelyExploitedCVEs) > 0 || sum.MacOSAdvisory.UniqueCVECount > 0) {
		ps.MacOSLatest = sum.MacOSAdvisory.LatestVersion
		ps.MacOSCVECount = sum.MacOSAdvisory.UniqueCVECount
		if len(sum.MacOSAdvisory.ActivelyExploitedCVEs) > 0 {
			kevs := append([]string(nil), sum.MacOSAdvisory.ActivelyExploitedCVEs...)
			if len(kevs) > 20 {
				kevs = kevs[:20]
			}
			ps.MacOSKEVs = kevs
		}
	}
	if ps.IsEmpty() {
		return nil
	}
	return ps
}

var reAdvisoryID = regexp.MustCompile(`^(?:CVE-\d{4}-\d{4,7}|GHSA-[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}|[A-Za-z0-9][A-Za-z0-9._-]{1,63})$`)

// IsValidAdvisoryID checks whether an advisory identifier matches a safe strict pattern.
func IsValidAdvisoryID(id string) bool {
	return reAdvisoryID.MatchString(strings.TrimSpace(id))
}

// ValidatePublicHTTPSURL enforces strict public HTTPS URLs across both providers and UI,
// rejecting non-HTTPS schemes, empty hostnames (e.g. https://:443), credentials, backslashes,
// whitespace/control/Bidi runes, local/internal hostnames, and non-public/NAT64 literal IPs.
func ValidatePublicHTTPSURL(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 {
		return "", false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\\' || isUnsafeBidiOrLineSep(r) {
			return "", false
		}
	}
	u, err := url.Parse(s)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return "", false
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".home.arpa") {
		return "", false
	}
	if ip := net.ParseIP(host); ip != nil && !IsPublicLiteralIP(ip) {
		return "", false
	}
	return u.String(), true
}

// IsPublicLiteralIP reports whether ip is a globally routable public unicast IP,
// rejecting private, loopback, link-local, CGNAT, NAT64 (64:ff9b::/96, 64:ff9b:1::/48),
// documentation (2001:db8::/32), and reserved ranges.
func IsPublicLiteralIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	if addr.Is4() {
		v4 := addr.As4()
		switch {
		case v4[0] == 0:
			return false
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127:
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0:
			return false
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19):
			return false
		case v4[0] >= 240:
			return false
		}
		return true
	}
	v6 := addr.As16()
	// 64:ff9b::/96 (RFC 6052 NAT64) and 64:ff9b:1::/48 (RFC 8215 local-use NAT64)
	if v6[0] == 0x00 && v6[1] == 0x64 && v6[2] == 0xff && v6[3] == 0x9b {
		if (v6[4] == 0 && v6[5] == 0 && v6[6] == 0 && v6[7] == 0 && v6[8] == 0 && v6[9] == 0 && v6[10] == 0 && v6[11] == 0) ||
			(v6[4] == 0 && v6[5] == 0x01) {
			return false
		}
	}
	// 2001:db8::/32 (RFC 3849 documentation)
	if v6[0] == 0x20 && v6[1] == 0x01 && v6[2] == 0x0d && v6[3] == 0xb8 {
		return false
	}
	return true
}
