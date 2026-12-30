package triage

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// Disposition classifies each projected item into one of four mutually exclusive buckets.
type Disposition uint8

const (
	DispActionable Disposition = iota
	DispSnoozed
	DispBlocked
	DispDiagnostic
)

// Canonical item kinds shared across triage, pending.json, status, notifications, and UI.
const (
	KindFormula    = "formula"
	KindCask       = "cask"
	KindApp        = "app"
	KindMacOS      = "macos"
	KindCLT        = "clt"
	KindMAS        = "mas"
	KindDeprecated = "deprecated"
	KindOther      = "other"
	KindProblem    = "problem"
	KindReboot     = "reboot"
)

// Item is a normalized, pure-7-bit-ASCII projection entry produced by FromRun or FromPending.
type Item struct {
	Disposition Disposition
	Kind        string
	Name        string
	AltCask     string
	StepID      string
	StepName    string
	OldVer      string
	NewVer      string
	Reason      string

	RuleKey       string
	RuleKeys      []string
	SnoozeNote    string
	SnoozedByRule bool
	Policy        state.AutoPolicy

	Critical         bool
	Installable      bool
	AdvisoryOnly     bool
	Pinned           bool
	Cached           bool
	Major            bool
	Running          bool
	NeedsSudo        bool
	MinMacOS         string
	MDMManaged       bool
	BundleIDMismatch bool

	HasKEV                bool
	HasHighCVE            bool
	KEVCount              int
	CVECount              int
	ActivelyExploitedCVEs []string
	cachedKEVDigest       string
	SecuritySeverity      state.VulnSeverity
	SecurityCVEs          []string
	SecurityVulns         []state.VulnEntry
	AdvisoryURL           string
	ReleaseDate           string

	Replacement     string
	AppName         string
	AppPath         string
	FeedURL         string
	ReleaseNotesURL string
	DownloadURL     string

	SizeKiB int64
	Restart bool
	IsBSI   bool
	IsCLT   bool
	Label   string

	RiskTier        state.RiskTier
	RiskTags        []state.RiskTag
	DependentsCount int

	Source     string    // update source that reported the item
	SeenAt     time.Time // last scan that reported it
	Failed     bool      // the last upgrade attempt did not work
	FailReason string

	ProblemSeverity state.Status
	ProblemCategory string
	TeamIDMismatch  bool
	AutoRolledBack  bool
	ErrorTag        string
	FixHints        []string
}

// Projection is the single source of truth for actionable/snoozed/blocked/diagnostic
// triage across `check --exit-code`, `pending.json`, `status`, notifications, and reports.
type Projection struct {
	Stale                 bool // the cached check is older than the age limit
	Incomplete            bool
	SecurityChecksEnabled bool

	Items []Item
	Now   time.Time

	PrefetchedCount int
	DeprecatedCount int

	// Sources says which update sources completed, failed or were not checked.
	Sources map[string]state.SourceStatus

	Unverified []UnverifiedAdvisory
}

// PendingBreakdown summarizes unsnoozed actionable counts for status cards and JSON/MD output.
type PendingBreakdown struct {
	Total      int
	Formulae   int
	Casks      int
	Apps       int
	MacOS      int
	CLT        int
	MAS        int
	Deprecated int
	PinnedCVE  int
	MacOSKEV   int
	// Failed names the versions that did not install. They are pending but not
	// ready, so no other count includes them.
	Failed      []string
	Other       int
	Prefetched  int
	MajorBumps  []string
	RunningApps []string
}

// NormalizeFormulaKey returns a lowercased, tap-stripped Homebrew token key.
func NormalizeFormulaKey(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 && idx+1 < len(s) {
		s = s[idx+1:]
	}
	return s
}

// CanonicalRuleKeys returns the ordered, deduplicated rule keys that match an item.
// For adoptable Sparkle apps (KindApp with AltCask), cask:<altCask> is primary and
// app:<name> is secondary so rules written by Tab 3 or CLI both match seamlessly.
func CanonicalRuleKeys(kind, name, altCask string) []string {
	k := strings.ToLower(strings.TrimSpace(kind))
	n := strings.TrimSpace(name)
	alt := strings.TrimSpace(altCask)

	var out []string
	seen := make(map[string]bool, 4)
	add := func(rk, rn string) {
		if rk == "" || rn == "" {
			return
		}
		key := state.RuleKey(rk, rn)
		if key != "" && !seen[key] {
			seen[key] = true
			out = append(out, key)
		}
	}

	switch k {
	case KindApp:
		if alt != "" {
			add(KindCask, alt)
			if short := NormalizeFormulaKey(alt); short != strings.ToLower(alt) {
				add(KindCask, short)
			}
		}
		add(KindApp, n)
	case KindFormula, KindCask:
		add(k, n)
		if short := NormalizeFormulaKey(n); short != strings.ToLower(n) {
			add(k, short)
		}
	default:
		add(k, n)
	}
	return out
}

// CheckRule evaluates active snooze and auto-policy overrides across all canonical keys.
func CheckRule(rules *state.RuleSet, keys []string, version string, now time.Time) (snoozed bool, note string, policy state.AutoPolicy) {
	policy = state.PolicyDefault
	for _, key := range keys {
		if policy == state.PolicyDefault {
			policy = rules.PolicyFor(key)
		}
		if !snoozed && rules.IsSnoozed(key, version, now) {
			snoozed = true
			if sr, ok := rules.Snoozes[key]; ok {
				if sr.IgnoreVersion != "" {
					note = state.ToASCIIPlain("snoozed until next version (ignoring " + sr.IgnoreVersion + ")")
				} else if !sr.Until.IsZero() {
					note = "snoozed until " + sr.Until.Format("Mon 02 Jan")
				}
			}
		}
	}
	return snoozed, note, policy
}

// IsBlockedDeferred reports whether a DeferredCask cannot be installed on this machine
// (requires newer macOS, managed by MDM, BundleID mismatch, or disabled).
func IsBlockedDeferred(dc state.DeferredCask) (blocked, isMDM, isBundleMismatch bool) {
	blocked, isMDM, isBundleMismatch = brewRestrictions(dc.RiskTags)
	lowReason := strings.ToLower(dc.Reason)
	isMDM = isMDM || strings.Contains(lowReason, "mdm")
	isBundleMismatch = isBundleMismatch || strings.Contains(lowReason, "does not match homebrew cask")
	return blocked || isMDM || isBundleMismatch || strings.TrimSpace(dc.MinMacOS) != "", isMDM, isBundleMismatch
}

func brewRestrictions(tags []state.RiskTag) (blocked, isMDM, isBundleMismatch bool) {
	for _, tag := range tags {
		switch tag {
		case state.TagMDMManaged:
			isMDM = true
		case state.TagMinMacOS, state.TagDisabled, state.TagRootOwned:
			blocked = true
		case state.TagBundleIDMismatch:
			isBundleMismatch = true
		}
	}
	return blocked || isMDM || isBundleMismatch, isMDM, isBundleMismatch
}

// ClassifyProblem identifies signing/identity failures, automatic rollbacks, and error tags.
func ClassifyProblem(p state.Problem) (teamMismatch, rolledBack bool, errTag string) {
	low := strings.ToLower(p.Message)
	teamMismatch = strings.Contains(low, "team-id!") || strings.Contains(low, "teamid") ||
		strings.Contains(low, "team id") || strings.Contains(low, "signing identity") ||
		strings.Contains(low, "bundleid") || strings.Contains(low, "bundle id")
	rolledBack = strings.Contains(low, "rolled back") || strings.Contains(low, "auto-rollback") ||
		strings.Contains(low, "restored previous") || strings.Contains(low, "restored prior")
	switch {
	case strings.Contains(low, "sha256") || strings.Contains(low, "checksum mismatch"):
		errTag = "sha256!"
	case strings.Contains(low, "http 403") || strings.Contains(low, "github api 403") || strings.Contains(low, "cloudflare") || strings.Contains(low, "403 forbidden"):
		errTag = "http 403"
	case !teamMismatch && (strings.EqualFold(p.Category, "network") || state.IsNetworkError(p.Message, false)):
		errTag = "net"
	}
	return teamMismatch, rolledBack, errTag
}

// Actionable returns all unsnoozed, unblocked items requiring user awareness or action.
func (p *Projection) Actionable() []Item {
	return p.filterByDisposition(DispActionable)
}

// Snoozed returns all items currently suppressed by Smart Rules.
func (p *Projection) Snoozed() []Item {
	return p.filterByDisposition(DispSnoozed)
}

// Blocked returns items blocked by macOS version, MDM, BundleID mismatch, or disabled status.
func (p *Projection) Blocked() []Item {
	return p.filterByDisposition(DispBlocked)
}

// Diagnostic returns failures, warnings, and reboot notices.
func (p *Projection) Diagnostic() []Item {
	return p.filterByDisposition(DispDiagnostic)
}

func (p *Projection) filterByDisposition(d Disposition) []Item {
	if p == nil {
		return nil
	}
	var out []Item
	for _, it := range p.Items {
		if it.Disposition == d {
			out = append(out, it)
		}
	}
	return out
}

// HasInstallableUpdates implements the exact `macup check --exit-code` decision rule:
// returns true ONLY for actionable (or snoozed when includeSnoozed=true) items that can
// actually be installed on this machine (excluding pinned-only CVEs, MDM-hidden advisories,
// OS/MDM/BundleID-blocked casks, and diagnostics).
func (p *Projection) HasInstallableUpdates(includeSnoozed bool) bool {
	if p == nil {
		return false
	}
	for _, it := range p.Items {
		if !it.Installable {
			continue
		}
		if it.Disposition == DispActionable || (includeSnoozed && it.Disposition == DispSnoozed) {
			return true
		}
	}
	return false
}

// CriticalCount returns the number of unsnoozed actionable items marked Critical.
func (p *Projection) CriticalCount() int {
	if p == nil {
		return 0
	}
	n := 0
	for _, it := range p.Items {
		if it.Disposition == DispActionable && it.Critical {
			n++
		}
	}
	return n
}

// SecurityCounts computes unsnoozed HIGH/CRITICAL formula and macOS KEV/CVE rollups.
func (p *Projection) SecurityCounts() (secHigh, macosKEV, macosCVEs int, highFormulae, macosKEVIDs []string, macosLatest string) {
	return p.securityCounts(false)
}

// FleetSecurityFindings includes snoozed findings without changing interactive counts.
func (p *Projection) FleetSecurityFindings() int {
	high, kev, _, _, _, _ := p.securityCounts(true)
	return high + kev
}

func (p *Projection) securityCounts(includeSnoozed bool) (secHigh, macosKEV, macosCVEs int, highFormulae, macosKEVIDs []string, macosLatest string) {
	if p == nil {
		return 0, 0, 0, nil, nil, ""
	}
	seenF := make(map[string]bool)
	seenK := make(map[string]bool)
	for _, it := range p.Items {
		if it.Disposition != DispActionable && !(includeSnoozed && it.Disposition == DispSnoozed) {
			continue
		}
		if it.Kind == KindFormula && it.HasHighCVE && it.Name != "" {
			k := NormalizeFormulaKey(it.Name)
			if !seenF[k] {
				seenF[k] = true
				highFormulae = append(highFormulae, it.Name)
			}
		}
		if it.Kind == KindMacOS && (it.HasKEV || it.CVECount > 0) {
			if it.NewVer != "" && macosLatest == "" {
				macosLatest = it.NewVer
			}
			if it.CVECount > macosCVEs {
				macosCVEs = it.CVECount
			}
			for _, id := range it.ActivelyExploitedCVEs {
				if id != "" && !seenK[id] {
					seenK[id] = true
					macosKEVIDs = append(macosKEVIDs, id)
				}
			}
			// pending.json stores at most 20 IDs, but retains the full per-update count.
			if it.HasKEV {
				macosKEV = max(macosKEV, it.KEVCount, 1)
			}
		}
	}
	sort.Strings(highFormulae)
	secHigh = len(highFormulae)
	if len(macosKEVIDs) > macosKEV {
		macosKEV = len(macosKEVIDs)
	}
	return secHigh, macosKEV, macosCVEs, highFormulae, macosKEVIDs, macosLatest
}

// UnsnoozedSecurity builds a PendingSecurity containing strictly unsnoozed advisories, or nil if clean.
func (p *Projection) UnsnoozedSecurity() *state.PendingSecurity {
	return p.pendingSecurity(false)
}

const securitySampleLimit = 20

func (p *Projection) pendingSecurity(includeSnoozed bool) *state.PendingSecurity {
	_, macosKEV, macosCVEs, highFormulae, kevIDs, macosLatest := p.securityCounts(includeSnoozed)
	unverified := p.unverifiedNames(includeSnoozed)
	if len(highFormulae) == 0 && macosKEV == 0 && macosCVEs == 0 && len(unverified) == 0 {
		return nil
	}
	ps := &state.PendingSecurity{
		HighFormulae:  highFormulae[:min(len(highFormulae), securitySampleLimit)],
		MacOSLatest:   macosLatest,
		MacOSCVECount: macosCVEs,
		MacOSKEVs:     kevIDs[:min(len(kevIDs), securitySampleLimit)],

		UnverifiedFormulae: unverified,
	}
	if ps.IsEmpty() {
		return nil
	}
	return ps
}

// Breakdown computes unsnoozed counts by category for status cards and summaries.
func (p *Projection) Breakdown() PendingBreakdown {
	var b PendingBreakdown
	if p == nil {
		return b
	}
	b.Prefetched = p.PrefetchedCount
	seenMaj := make(map[string]bool)
	seenRun := make(map[string]bool)
	for _, it := range p.Items {
		if it.Disposition != DispActionable {
			continue
		}
		if it.Failed {
			b.Failed = append(b.Failed, failedLabel(it))
			continue
		}
		b.Total++
		switch it.Kind {
		case KindFormula:
			if it.Pinned && it.HasHighCVE {
				b.PinnedCVE++
			} else {
				b.Formulae++
			}
		case KindCask:
			b.Casks++
		case KindApp:
			b.Apps++
		case KindMacOS:
			if it.AdvisoryOnly && it.HasKEV {
				b.MacOSKEV += max(1, it.KEVCount)
			} else {
				b.MacOS++
			}
		case KindCLT:
			b.CLT++
		case KindMAS:
			b.MAS++
		case KindDeprecated:
			b.Deprecated++
		default:
			b.Other++
		}
		if it.Major && it.Name != "" {
			k := strings.ToLower(it.Name)
			if !seenMaj[k] {
				seenMaj[k] = true
				b.MajorBumps = append(b.MajorBumps, it.Name)
			}
		}
		if it.Running && it.Name != "" {
			k := strings.ToLower(it.Name)
			if !seenRun[k] {
				seenRun[k] = true
				b.RunningApps = append(b.RunningApps, it.Name)
			}
		}
	}
	return b
}

// PromptBadge formats the <1ms shell prompt badge (↑N / ↑N! / ↑!, or ^N / ^N! / ^! in plain ASCII).
// With nothing listed, a partial or old check shows "?" instead of reading as clear.
func (p *Projection) PromptBadge(lastRollbackNote string, plain bool) string {
	act := p.Actionable()
	if len(act) == 0 && lastRollbackNote == "" {
		if p != nil && (p.Incomplete || p.Stale) {
			return "?"
		}
		return ""
	}
	arrow := "↑"
	if plain {
		arrow = "^"
	}
	bang := ""
	if lastRollbackNote != "" || p.CriticalCount() > 0 {
		bang = "!"
	}
	if len(act) == 0 {
		return arrow + "!"
	}
	return fmt.Sprintf("%s%d%s", arrow, len(act), bang)
}

// Keep an identity for each macOS update so changing a snooze does not
// require a fresh scan. Older caches can only identify their saved sample.
func (it Item) kevDigest() string {
	if it.Kind != KindMacOS || !it.HasKEV {
		return ""
	}
	if len(it.cachedKEVDigest) == sha256.Size*2 {
		return it.cachedKEVDigest
	}
	ids := slices.Clone(it.ActivelyExploitedCVEs)
	sort.Strings(ids)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(slices.Compact(ids), "\x00"))))
}

// SecurityKey returns a deterministic key representing unsnoozed security advisories
// (used to detect newly surfaced CVEs/KEVs during background daemon ticks).
func (p *Projection) SecurityKey() string {
	high, kev, cves, names, _, latest := p.SecurityCounts()
	if high == 0 && kev == 0 && cves == 0 {
		return ""
	}
	var digests []string
	for _, it := range p.Items {
		if it.Disposition == DispActionable && it.HasKEV && it.Kind == KindMacOS {
			digests = append(digests, it.kevDigest())
		}
	}
	sort.Strings(digests)
	return fmt.Sprintf("%s|%s|%d|%s", strings.Join(names, ","), latest, kev, strings.Join(digests, ","))
}

func firstKey(keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

func fallback(v, fb string) string {
	if strings.TrimSpace(v) == "" {
		return fb
	}
	return v
}

func safeAdvisoryURL(raw string) string {
	if safe, ok := state.ValidatePublicHTTPSURL(raw); ok {
		return safe
	}
	return ""
}

func sanitizeSlice(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if clean := state.ToASCIIPlain(s); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}
