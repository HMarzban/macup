package state

import (
	"fmt"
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
	TagBundleIDMismatch RiskTag = "bundle-id-mismatch"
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
// Calendar versions using 4-digit years (2000..2100, e.g. 2026.11 -> 2027.1) or 8-digit dates
// (20000101..21001231, e.g. 20260401.1 -> 20260501.1) return BumpCalVer instead of BumpMajor.
func ClassifyVersionBump(oldV, newV string) VersionBumpKind {
	oldParts, ok1 := parseVersionParts(oldV)
	newParts, ok2 := parseVersionParts(newV)
	if !ok1 || !ok2 {
		return BumpUnknown
	}
	om, nm := oldParts[0], newParts[0]
	if isCalVerMajor(om) || isCalVerMajor(nm) {
		if strings.TrimSpace(oldV) == strings.TrimSpace(newV) {
			return BumpUnknown
		}
		return BumpCalVer
	}
	if nm < om {
		return BumpUnknown
	}
	if om > 0 && nm > om {
		return BumpMajor
	}
	// Pre-1.0 transitions (0.x -> 0.y or 0.x -> 1.0) are tracked distinctly from breaking >=1.x major bumps.
	if om == 0 {
		if nm > 0 {
			return BumpPre10Minor
		}
		if newParts[1] > oldParts[1] {
			return BumpPre10Minor
		}
		if newParts[1] < oldParts[1] {
			return BumpUnknown
		}
		if len(newParts) > 2 && len(oldParts) > 2 && newParts[2] > oldParts[2] {
			return BumpPatch
		}
		if strings.TrimSpace(oldV) != strings.TrimSpace(newV) {
			return BumpPatch
		}
		return BumpUnknown
	}
	if newParts[1] > oldParts[1] {
		return BumpMinor
	}
	if newParts[1] < oldParts[1] {
		return BumpUnknown
	}
	if len(newParts) > 2 && len(oldParts) > 2 && newParts[2] > oldParts[2] {
		return BumpPatch
	}
	if strings.TrimSpace(oldV) != strings.TrimSpace(newV) {
		return BumpPatch
	}
	return BumpUnknown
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
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1, true
		}
		if va > vb {
			return 1, true
		}
	}
	return 0, true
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
	if cmp, ok := CompareNumericVersion(primary, targetVer); ok {
		if cmp > 0 {
			return true
		}
		if cmp == 0 {
			hasBuildSuffix := strings.ContainsAny(targetVer, ",+")
			pa, _ := parseVersionParts(primary)
			pb, _ := parseVersionParts(targetVer)
			if !hasBuildSuffix && len(pa) >= len(pb) {
				return true
			}
			// If target has ",<build>", match against CFBundleVersion when present.
			if _, tgtBuild, hasComma := strings.Cut(targetVer, ","); hasComma && onDiskBuild != "" {
				if strings.EqualFold(strings.TrimSpace(onDiskBuild), strings.TrimSpace(tgtBuild)) {
					return true
				}
			}
		}
	}
	return false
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
	if base, _, ok := strings.Cut(low, "@"); ok && criticalRuntimeBases[base] {
		return true
	}
	return false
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
	downgrade := bump == BumpUnknown && isVersionDowngrade(in.OldVer, in.NewVer)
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
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: "non-pure-app cask (pre-fetched only)", SafeForAuto: false}
	case kind == "cask" && in.RunningApp:
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: "app is running (staged until closed)", SafeForAuto: false}
	case in.PolicyOverride == PolicyAlwaysAuto:
		return RiskAssessment{Tier: tier, Tags: tags, Reason: "always-auto rule configured", SafeForAuto: true}
	case bump == BumpMajor && !in.AutoApplyMajor:
		return RiskAssessment{Tier: RiskHigh, Tags: tags, Reason: fmt.Sprintf("major version bump (%s -> %s)", in.OldVer, in.NewVer), SafeForAuto: false}
	case crit && in.DependentsCount >= 5 && (bump == BumpMinor || bump == BumpPre10Minor):
		return RiskAssessment{Tier: RiskHigh, Tags: tags, Reason: fmt.Sprintf("minor bump on critical runtime (%d dependents)", in.DependentsCount), SafeForAuto: false}
	case downgrade:
		return RiskAssessment{Tier: maxRisk(tier, RiskMedium), Tags: tags, Reason: fmt.Sprintf("version downgrade (%s -> %s) requires review", in.OldVer, in.NewVer), SafeForAuto: false}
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

func isVersionDowngrade(oldV, newV string) bool {
	op, ok1 := parseVersionParts(oldV)
	np, ok2 := parseVersionParts(newV)
	if !ok1 || !ok2 {
		return false
	}
	if isCalVerMajor(op[0]) || isCalVerMajor(np[0]) {
		return false
	}
	if np[0] != op[0] {
		return np[0] < op[0]
	}
	return np[1] < op[1]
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
