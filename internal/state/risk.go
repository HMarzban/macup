package state

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// RiskTier communicates explainable update risk without opaque numeric scores.
type RiskTier string

const (
	RiskLow    RiskTier = "low"
	RiskMedium RiskTier = "medium"
	RiskHigh   RiskTier = "high"
)

// RiskTag labels specific risk attributes contributing to an update policy decision.
type RiskTag string

const (
	TagSafePatch        RiskTag = "safe-patch"
	TagSafeMinor        RiskTag = "safe-minor"
	TagCalVer           RiskTag = "calver"
	TagPre10Minor       RiskTag = "pre-1.0-minor"
	TagMajorBreaking    RiskTag = "major-breaking"
	TagCriticalRuntime  RiskTag = "critical-runtime"
	TagHasDependents    RiskTag = "has-dependents"
	TagNeedsSudo        RiskTag = "needs-sudo"
	TagRunningApp       RiskTag = "running-app"
	TagDeprecated       RiskTag = "deprecated"
	TagDisabled         RiskTag = "disabled"
	TagQuarantined      RiskTag = "quarantined"
	TagMinMacOS         RiskTag = "min-macos"
	TagMDMManaged       RiskTag = "mdm-managed"
	TagRootOwned        RiskTag = "root-owned" // only an administrator can change the app
	TagBundleIDMismatch RiskTag = "bundle-id-mismatch"
	TagHeldDependency   RiskTag = "held-dependency" // upgrading it would also change a package automatic runs hold
)

// VersionBumpKind classifies the semantic or calendar nature of a version transition.
type VersionBumpKind string

const (
	BumpUnknown    VersionBumpKind = "unknown"
	BumpPatch      VersionBumpKind = "patch"
	BumpMinor      VersionBumpKind = "minor"
	BumpPre10Minor VersionBumpKind = "pre-1.0-minor"
	BumpMajor      VersionBumpKind = "major"
	BumpCalVer     VersionBumpKind = "calver"
)

// ClassifyVersionBump distinguishes patch, minor, pre-1.0 minor, breaking major, and CalVer transitions.
// Leaving 0.x (0.9.1 -> 1.0.0) counts as major on purpose: it may break, and
// holding it costs one manual upgrade.
// Calendar versions using 4-digit years (2000..2100, e.g. 2026.11 -> 2027.1) or 8-digit dates
// (20000101..21001231, e.g. 20260401.1 -> 20260501.1) return BumpCalVer instead of BumpMajor.
// A bare integer is a major version (24 -> 25 is a major bump).
func ClassifyVersionBump(oldV, newV string) VersionBumpKind {
	oldParts, ok1 := parseBumpParts(oldV)
	newParts, ok2 := parseBumpParts(newV)
	if !ok1 || !ok2 {
		return BumpUnknown
	}
	if strings.TrimSpace(oldV) == strings.TrimSpace(newV) || compareVersionParts(oldParts, newParts) > 0 {
		return BumpUnknown
	}
	om, nm := oldParts[0], newParts[0]
	switch {
	case isCalVerMajor(om) || isCalVerMajor(nm):
		return BumpCalVer
	case om == 0 && nm == 0 && newParts[1] > oldParts[1]:
		return BumpPre10Minor
	case nm > om:
		return BumpMajor
	case newParts[1] > oldParts[1]:
		return BumpMinor
	default:
		// Includes new Homebrew revisions with the same numeric version.
		return BumpPatch
	}
}

// parseBumpParts is parseVersionParts that also reads a bare integer as N.0.
// CompareNumericVersion keeps requiring a dot: it matches on-disk app versions,
// where a lone number is often a build counter.
func parseBumpParts(v string) ([]int, bool) {
	if parts, ok := parseVersionParts(v); ok {
		return parts, true
	}
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, ",-+ "); i >= 0 {
		v = v[:i]
	}
	if v == "" || leadingDigits(v) != v {
		return nil, false
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return nil, false
	}
	return []int{n, 0}, true
}

// VersionNeedsReview reports that either version cannot be read, so the size of
// the change is unknown. Such updates are never applied without an always-auto rule.
func VersionNeedsReview(oldV, newV string) bool {
	_, ok1 := parseBumpParts(oldV)
	_, ok2 := parseBumpParts(newV)
	return !ok1 || !ok2
}

func isCalVerMajor(n int) bool {
	return (n >= 2000 && n <= 2100) || (n >= 20000101 && n <= 21001231)
}

func parseVersionParts(v string) ([]int, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return nil, false
	}
	if i := strings.IndexAny(v, ",-+ "); i >= 0 {
		v = v[:i]
	}
	// Require at least one dot so bare git SHAs or single build numbers aren't misclassified.
	if !strings.ContainsRune(v, '.') {
		return nil, false
	}
	raw := strings.Split(v, ".")
	parts := make([]int, 0, len(raw))
	for idx, tok := range raw {
		if tok == "" {
			if idx == 0 {
				return nil, false
			}
			parts = append(parts, 0)
			continue
		}
		n, err := strconv.Atoi(tok)
		if err != nil {
			if idx == 0 {
				return nil, false
			}
			digits := leadingDigits(tok)
			if digits == "" {
				parts = append(parts, 0)
			} else {
				n, _ = strconv.Atoi(digits)
				parts = append(parts, n)
			}
			continue
		}
		if n < 0 {
			return nil, false
		}
		parts = append(parts, n)
	}
	if len(parts) < 2 {
		return nil, false
	}
	return parts, true
}

func leadingDigits(s string) string {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	return s[:end]
}

// CompareNumericVersion compares two dotted numeric versions (ignoring leading "v" and
// ",build" / "-pre" suffixes). Returns (-1|0|1, true) when both parse as >=2 numeric parts.
func CompareNumericVersion(a, b string) (int, bool) {
	pa, ok1 := parseVersionParts(a)
	pb, ok2 := parseVersionParts(b)
	if !ok1 || !ok2 {
		return 0, false
	}
	return compareVersionParts(pa, pb), true
}

func compareVersionParts(pa, pb []int) int {
	for i := range max(len(pa), len(pb)) {
		va, vb := 0, 0
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
}

// prereleaseMarker matches "rc", "beta" and similar words standing on their own.
// "ea" needs a separator before it, since "5ea" is common in build hashes.
var prereleaseMarker = regexp.MustCompile(`(?i)(?:(?:^|[\d._+ -])(?:rc|alpha|beta|preview|pre|nightly|snapshot|dev)|[._+ -]ea)(?:$|[\d._+ -])`)

// IsPrerelease reports whether a version is marked as not final. Anything after
// a "," is a build identifier and is ignored.
func IsPrerelease(v string) bool {
	v, _, _ = strings.Cut(strings.TrimSpace(v), ",")
	return prereleaseMarker.MatchString(v)
}

// numberedPrerelease splits "2.0.0-beta3" into "2.0.0-beta" and "3".
var numberedPrerelease = regexp.MustCompile(`(?i)^(.*(?:^|[\d._+ -])(?:rc|alpha|beta|preview|pre|ea|nightly|snapshot|dev)[._ -]?)(\d+)$`)

// laterPrerelease reports whether have is a higher number than want in the same
// pre-release series. Anything else is left unordered.
func laterPrerelease(have, want string) bool {
	want, _, _ = strings.Cut(want, ",")
	h := numberedPrerelease.FindStringSubmatch(have)
	w := numberedPrerelease.FindStringSubmatch(want)
	if h == nil || w == nil || !strings.EqualFold(h[1], w[1]) {
		return false
	}
	hn, herr := strconv.Atoi(h[2])
	wn, werr := strconv.Atoi(w[2])
	return herr == nil && werr == nil && hn > wn
}

// hyphenBuild returns the number in a trailing "-<digits>" build suffix.
func hyphenBuild(v string) (int, bool) {
	i := strings.LastIndexByte(v, '-')
	if i < 0 || v[i+1:] == "" || leadingDigits(v[i+1:]) != v[i+1:] {
		return 0, false
	}
	n, err := strconv.Atoi(v[i+1:])
	return n, err == nil
}

// sameReleaseInstalled decides for equal numeric versions whether the installed
// one is at least the target, using the suffixes the numbers leave out.
func sameReleaseInstalled(primary, onDiskBuild, targetVer string) bool {
	if IsPrerelease(targetVer) {
		// A final release on disk is newer than any of its pre-releases.
		return !IsPrerelease(primary) || laterPrerelease(primary, targetVer)
	}
	if IsPrerelease(primary) {
		return false
	}
	// If target has ",<build>", match against CFBundleVersion when present.
	if _, build, ok := strings.Cut(targetVer, ","); ok {
		return onDiskBuild != "" && strings.EqualFold(strings.TrimSpace(onDiskBuild), strings.TrimSpace(build))
	}
	if strings.Contains(targetVer, "+") {
		return false
	}
	if want, ok := hyphenBuild(targetVer); ok {
		if have, ok := hyphenBuild(primary); ok {
			return have >= want
		}
		return strings.TrimSpace(onDiskBuild) == strconv.Itoa(want)
	}
	pa, _ := parseVersionParts(primary)
	pb, _ := parseVersionParts(targetVer)
	return len(pa) >= len(pb)
}

// IsOnDiskAtOrNewer reports whether an on-disk app bundle's Info.plist version is already
// strictly newer than targetVer (preventing silent downgrades on self-updating casks), or
// equal when targetVer carries no extra build suffix or sub-patch component.
func IsOnDiskAtOrNewer(onDiskShort, onDiskBuild, targetVer string) bool {
	targetVer = strings.TrimSpace(targetVer)
	if targetVer == "" || strings.EqualFold(targetVer, "latest") {
		return false
	}
	primary := strings.TrimSpace(onDiskShort)
	if primary == "" {
		primary = strings.TrimSpace(onDiskBuild)
	}
	if strings.EqualFold(primary, targetVer) {
		_, ok := parseVersionParts(primary)
		return ok
	}
	cmp, ok := CompareNumericVersion(primary, targetVer)
	if !ok || cmp < 0 {
		return false
	}
	return cmp > 0 || sameReleaseInstalled(primary, onDiskBuild, targetVer)
}

var criticalRuntimeBases = map[string]bool{
	"python": true, "node": true, "go": true, "rust": true,
	"openjdk": true, "postgresql": true, "mysql": true, "sqlite": true,
	"openssl": true, "ruby": true, "php": true, "llvm": true,
	"gcc": true, "git": true, "docker": true, "podman": true,
	"colima": true, "orbstack": true, "kubernetes-cli": true, "kubectl": true,
}

// IsCriticalRuntime reports whether pkg is a core runtime, compiler, database, or TLS library.
func IsCriticalRuntime(pkg string) bool {
	low := strings.ToLower(strings.TrimSpace(pkg))
	if low == "" {
		return false
	}
	if criticalRuntimeBases[low] {
		return true
	}
	base, _, ok := strings.Cut(low, "@")
	return ok && criticalRuntimeBases[base]
}

// BrewImpact carries the classifier's facts alongside human-readable check details.
type BrewImpact struct {
	RiskTier        RiskTier  `json:"risk_tier"`
	RiskTags        []RiskTag `json:"risk_tags,omitempty"`
	DependentsCount int       `json:"dependents_count,omitempty"`
}

// RiskInput captures all structured signals needed to assess an update's risk and autonomy safety.
type RiskInput struct {
	Name            string
	Kind            string // "formula" | "cask" | "app" | "toolchain"
	OldVer          string
	NewVer          string
	NeedsSudo       bool
	RunningApp      bool
	Deprecated      bool
	Disabled        bool
	Quarantined     bool
	SafeCask        bool // pure-.app non-sudo user-writable APFS cask
	AutoApplyMajor  bool
	DependentsCount int
	PolicyOverride  AutoPolicy
}

// RiskAssessment is the transparent, explainable output of AssessRisk.
type RiskAssessment struct {
	Tier        RiskTier  `json:"tier"`
	Tags        []RiskTag `json:"tags,omitempty"`
	Reason      string    `json:"reason"`
	SafeForAuto bool      `json:"safe_for_auto"`
}

// AssessRisk produces a deterministic RiskTier, explicit RiskTags, human-readable Reason,
// and SafeForAuto verdict shared across providers, automate/policy, and UI views.
func AssessRisk(in RiskInput) RiskAssessment {
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	var tags []RiskTag
	addTag := func(t RiskTag) {
		for _, ex := range tags {
			if ex == t {
				return
			}
		}
		tags = append(tags, t)
	}

	bump := ClassifyVersionBump(in.OldVer, in.NewVer)
	downgrade := bump == BumpUnknown && IsVersionDowngrade(in.OldVer, in.NewVer)
	switch bump {
	case BumpPatch:
		addTag(TagSafePatch)
	case BumpMinor:
		addTag(TagSafeMinor)
	case BumpCalVer:
		addTag(TagCalVer)
	case BumpPre10Minor:
		addTag(TagPre10Minor)
	case BumpMajor:
		addTag(TagMajorBreaking)
	}

	crit := IsCriticalRuntime(in.Name)
	if crit {
		addTag(TagCriticalRuntime)
	}
	if in.DependentsCount >= 5 {
		addTag(TagHasDependents)
	}
	if in.NeedsSudo {
		addTag(TagNeedsSudo)
	}
	if in.RunningApp {
		addTag(TagRunningApp)
	}
	if in.Deprecated {
		addTag(TagDeprecated)
	}
	if in.Disabled {
		addTag(TagDisabled)
	}
	if in.Quarantined {
		addTag(TagQuarantined)
	}

	// Compute transparent RiskTier.
	tier := RiskLow
	switch {
	case in.Quarantined || in.Disabled || in.NeedsSudo || bump == BumpMajor:
		tier = RiskHigh
	case crit && in.DependentsCount >= 5 && (bump == BumpMinor || bump == BumpPre10Minor):
		tier = RiskHigh
	case downgrade || bump == BumpPre10Minor || in.RunningApp || in.Deprecated || crit || in.DependentsCount >= 5:
		tier = RiskMedium
	}

	// Compute SafeForAuto and crisp human explanation.
	switch {
	case in.Quarantined:
		return RiskAssessment{Tier: RiskHigh, Tags: tags, Reason: "quarantined after failed verification", SafeForAuto: false}
	case in.Disabled:
		return RiskAssessment{Tier: RiskHigh, Tags: tags, Reason: "package is disabled in Homebrew", SafeForAuto: false}
	case in.NeedsSudo:
		return RiskAssessment{Tier: RiskHigh, Tags: tags, Reason: "requires admin sudo authentication", SafeForAuto: false}
	case in.PolicyOverride == PolicyManualOnly:
		return RiskAssessment{Tier: tier, Tags: tags, Reason: "manual-only rule configured", SafeForAuto: false}
	case in.Deprecated:
		return RiskAssessment{Tier: tier, Tags: tags, Reason: "deprecated package (review replacement)", SafeForAuto: false}
	case kind == "cask" && !in.SafeCask:
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: "not verified as an app-only cask (pre-fetched only)", SafeForAuto: false}
	case kind == "cask" && in.RunningApp:
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: "app is running (staged until closed)", SafeForAuto: false}
	case downgrade:
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: fmt.Sprintf("version downgrade (%s -> %s) requires review", in.OldVer, in.NewVer), SafeForAuto: false}
	case in.PolicyOverride == PolicyAlwaysAuto:
		return RiskAssessment{Tier: tier, Tags: tags, Reason: "always-auto rule configured", SafeForAuto: true}
	case IsPrerelease(in.NewVer):
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: fmt.Sprintf("pre-release version (%s -> %s); review before updating", in.OldVer, in.NewVer), SafeForAuto: false}
	case VersionNeedsReview(in.OldVer, in.NewVer):
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: unreadableVersionReason(in.OldVer, in.NewVer), SafeForAuto: false}
	case bump == BumpMajor && !in.AutoApplyMajor:
		return RiskAssessment{Tier: RiskHigh, Tags: tags, Reason: fmt.Sprintf("major version bump (%s -> %s)", in.OldVer, in.NewVer), SafeForAuto: false}
	case crit && in.DependentsCount >= 5 && (bump == BumpMinor || bump == BumpPre10Minor):
		return RiskAssessment{Tier: RiskHigh, Tags: tags, Reason: fmt.Sprintf("minor bump on critical runtime (%d dependents)", in.DependentsCount), SafeForAuto: false}
	default:
		reason := "safe update"
		switch bump {
		case BumpPatch:
			reason = "safe patch release"
		case BumpMinor:
			reason = "safe minor release"
		case BumpCalVer:
			reason = "calendar-versioned release"
		case BumpPre10Minor:
			reason = "pre-1.0 minor update"
		case BumpMajor:
			reason = "major bump allowed by auto_apply_major"
		}
		return RiskAssessment{Tier: tier, Tags: tags, Reason: reason, SafeForAuto: true}
	}
}

func unreadableVersionReason(oldV, newV string) string {
	return fmt.Sprintf("version cannot be read (%s -> %s); review before updating", orUnknown(oldV), orUnknown(newV))
}

func orUnknown(v string) string {
	if v = strings.TrimSpace(v); v == "" {
		return "unknown"
	}
	return v
}

// IsVersionDowngrade reports a decrease in any numeric component, including CalVer.
func IsVersionDowngrade(oldV, newV string) bool {
	pa, ok1 := parseBumpParts(oldV)
	pb, ok2 := parseBumpParts(newV)
	return ok1 && ok2 && compareVersionParts(pa, pb) > 0
}

func maxRisk(a, b RiskTier) RiskTier {
	rank := func(r RiskTier) int {
		switch r {
		case RiskHigh:
			return 3
		case RiskMedium:
			return 2
		default:
			return 1
		}
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}
