package state

import (
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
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
	// FixUnverified marks a known advisory that the offered upgrade cannot be shown to fix.
	FixUnverified bool `json:"fix_unverified,omitempty"`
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

// UnverifiedHighOrCritical reports a HIGH/CRITICAL advisory with no verified fix.
func (f FormulaVuln) UnverifiedHighOrCritical() bool {
	for _, v := range f.Vulnerabilities {
		if v.FixUnverified && v.Severity.IsHighOrCritical() {
			return !f.ResolvedInRun
		}
	}
	return false
}

// CVEs returns sorted, deduplicated CVE/advisory IDs. When a fix is available
// only the advisories it is verified to cover are listed.
func (f FormulaVuln) CVEs() []string {
	seen := make(map[string]struct{}, len(f.Vulnerabilities))
	var out []string
	for _, v := range f.Vulnerabilities {
		if f.FixAvailable && v.FixUnverified {
			continue
		}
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

// MatchesUpdate requires the specific SOFA release, including any security response suffix.
func (m *MacOSSecurityAdvisory) MatchesUpdate(version string, isCLT bool) bool {
	version = strings.TrimSpace(version)
	return m != nil && !isCLT && version != "" && strings.EqualFold(version, strings.TrimSpace(m.LatestVersion))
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
	// UnverifiedFormulae have HIGH/CRITICAL advisories no offered upgrade is
	// known to fix. They are not pending updates.
	UnverifiedFormulae []string `json:"unverified_formulae,omitempty"`
}

// IsEmpty reports whether no security advisories are pending.
func (p *PendingSecurity) IsEmpty() bool {
	if p == nil {
		return true
	}
	return len(p.HighFormulae) == 0 && len(p.MacOSKEVs) == 0 && p.MacOSCVECount == 0 && len(p.UnverifiedFormulae) == 0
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

const maxExternalURLLength = 4096

// ValidateExternalURL enforces strict HTTPS-only external URLs (optionally permitting HTTP/HTTPS
// loopback targets when allowLoopback is true). It rejects empty/oversized URLs, userinfo,
// backslashes, control/C1/Bidi runes, invalid ports, non-ASCII/fullwidth hosts, multiple trailing
// dots, IPv6 zone IDs, dotless internal hosts, inet_aton numeric/octal/hex/shorthand IPv4 literals,
// internal suffixes (.localhost/.local/.internal/.home.arpa), and non-public/special-use IPs.
func ValidateExternalURL(rawURL string, allowLoopback bool) (*url.URL, error) {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return nil, errURL("empty URL")
	}
	if len(s) > maxExternalURLLength {
		return nil, errURL("URL exceeds length cap")
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\\' || isUnsafeBidiOrLineSep(r) {
			return nil, errURL("unsafe character in URL")
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	if u.User != nil {
		return nil, errURL("userinfo not allowed in URL")
	}
	if p := u.Port(); p != "" {
		portNum, perr := strconv.Atoi(p)
		if perr != nil || portNum < 1 || portNum > 65535 {
			return nil, errURL("invalid port in URL")
		}
	}

	rawHost := u.Hostname()
	if rawHost == "" {
		return nil, errURL("missing host in URL")
	}
	if strings.Contains(rawHost, "%") {
		return nil, errURL("zone-scoped host not allowed")
	}
	if strings.HasPrefix(rawHost, ".") || strings.Contains(rawHost, "..") {
		return nil, errURL("malformed host dots in URL")
	}
	for _, r := range rawHost {
		if r < 0x21 || r > 0x7e {
			return nil, errURL("non-ASCII hostname rejected")
		}
	}

	host := strings.ToLower(strings.TrimSuffix(rawHost, "."))
	if host == "" {
		return nil, errURL("missing host in URL")
	}

	scheme := strings.ToLower(u.Scheme)
	if addr, perr := netip.ParseAddr(host); perr == nil {
		unmapped := addr.Unmap()
		isLoop := unmapped.IsLoopback()
		if scheme != "https" && !(scheme == "http" && allowLoopback && isLoop) {
			return nil, errURL("URL must use https://")
		}
		if allowLoopback && isLoop {
			return u, nil
		}
		if !IsPublicIP(unmapped.AsSlice()) {
			return nil, errURL("non-public IP rejected")
		}
		return u, nil
	}

	isLoopName := host == "localhost"
	if scheme != "https" && !(scheme == "http" && allowLoopback && isLoopName) {
		return nil, errURL("URL must use https://")
	}
	if isLoopName {
		if !allowLoopback {
			return nil, errURL("internal hostname localhost rejected")
		}
		return u, nil
	}
	if !strings.Contains(host, ".") {
		return nil, errURL("dotless hostname rejected")
	}
	if strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".home.arpa") {
		return nil, errURL("internal hostname rejected")
	}
	// Block legacy inet_aton numeric/octal/hex/shorthand IPv4 forms (e.g. 2130706433, 0x7f000001,
	// 0177.0.0.1, 127.1, 169.254.43518): no valid IANA TLD begins with an ASCII digit.
	lastDot := strings.LastIndexByte(host, '.')
	tld := host[lastDot+1:]
	if tld == "" || (tld[0] >= '0' && tld[0] <= '9') {
		return nil, errURL("numeric-TLD or shorthand IPv4 hostname rejected")
	}
	return u, nil
}

type urlValidationError string

func (e urlValidationError) Error() string { return string(e) }
func errURL(msg string) error              { return urlValidationError(msg) }

// ValidatePublicHTTPSURL enforces strict public HTTPS URLs across providers and UI.
func ValidatePublicHTTPSURL(raw string) (string, bool) {
	u, err := ValidateExternalURL(raw, false)
	if err != nil {
		return "", false
	}
	return u.String(), true
}

// IsPublicLiteralIP is a compatibility wrapper for IsPublicIP.
func IsPublicLiteralIP(ip net.IP) bool {
	return IsPublicIP(ip)
}

// IsPublicIP reports whether ip is a globally routable public unicast IP, rejecting private,
// loopback, link-local, multicast, unspecified, CGNAT, TEST-NET-1/2/3, benchmarking, reserved,
// deprecated IPv4-compatible (::/96), SIIT (::ffff:0:0:0/96), NAT64 (64:ff9b::/96, 64:ff9b:1::/48),
// Discard (100::/64), 2001::/23 (Teredo/IETF/benchmarking), 2001:db8::/32, and 6to4 (2002::/16).
func IsPublicIP(ip net.IP) bool {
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
		case v4[0] == 0: // 0.0.0.0/8
			return false
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127: // 100.64.0.0/10 (RFC 6598 CGNAT)
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // 192.0.0.0/24 (IETF protocol assignments)
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 2: // 192.0.2.0/24 (TEST-NET-1)
			return false
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19): // 198.18.0.0/15 (benchmarking)
			return false
		case v4[0] == 198 && v4[1] == 51 && v4[2] == 100: // 198.51.100.0/24 (TEST-NET-2)
			return false
		case v4[0] == 203 && v4[1] == 0 && v4[2] == 113: // 203.0.113.0/24 (TEST-NET-3)
			return false
		case v4[0] >= 240: // 240.0.0.0/4 (reserved / broadcast)
			return false
		}
		return true
	}
	v6 := addr.As16()
	// ::/96 (deprecated IPv4-compatible)
	if v6[0] == 0 && v6[1] == 0 && v6[2] == 0 && v6[3] == 0 &&
		v6[4] == 0 && v6[5] == 0 && v6[6] == 0 && v6[7] == 0 &&
		v6[8] == 0 && v6[9] == 0 && v6[10] == 0 && v6[11] == 0 {
		return false
	}
	// ::ffff:0:0:0/96 (RFC 2765 SIIT translated IPv4)
	if v6[0] == 0 && v6[1] == 0 && v6[2] == 0 && v6[3] == 0 &&
		v6[4] == 0 && v6[5] == 0 && v6[6] == 0 && v6[7] == 0 &&
		v6[8] == 0xff && v6[9] == 0xff && v6[10] == 0 && v6[11] == 0 {
		return false
	}
	// 64:ff9b::/96 (RFC 6052 NAT64) and 64:ff9b:1::/48 (RFC 8215 local-use NAT64)
	if v6[0] == 0x00 && v6[1] == 0x64 && v6[2] == 0xff && v6[3] == 0x9b {
		if (v6[4] == 0 && v6[5] == 0 && v6[6] == 0 && v6[7] == 0 && v6[8] == 0 && v6[9] == 0 && v6[10] == 0 && v6[11] == 0) ||
			(v6[4] == 0 && v6[5] == 0x01) {
			return false
		}
	}
	// 100::/64 (RFC 6666 Discard-Only)
	if v6[0] == 0x01 && v6[1] == 0x00 && v6[2] == 0 && v6[3] == 0 && v6[4] == 0 && v6[5] == 0 && v6[6] == 0 && v6[7] == 0 {
		return false
	}
	// 2001::/23 (IETF protocol assignments, Teredo 2001::/32, benchmarking 2001:2::/48)
	if v6[0] == 0x20 && v6[1] == 0x01 && (v6[2]&0xfe) == 0x00 {
		return false
	}
	// 2001:db8::/32 (RFC 3849 documentation)
	if v6[0] == 0x20 && v6[1] == 0x01 && v6[2] == 0x0d && v6[3] == 0xb8 {
		return false
	}
	// 2002::/16 (RFC 3056 6to4)
	return !(v6[0] == 0x20 && v6[1] == 0x02)
}
