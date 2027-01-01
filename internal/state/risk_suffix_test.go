package state

import (
	"strings"
	"testing"
)

func TestOnDiskComparisonReadsSuffixes(t *testing.T) {
	for _, tc := range []struct {
		short, build, target string
		installed            bool
	}{
		{"1.2.3", "44", "1.2.3-45", false},
		{"1.2.3", "45", "1.2.3-45", true},
		{"1.2.3-45", "", "1.2.3-45", true},
		{"1.2.3-46", "", "1.2.3-45", true},
		{"1.2.3-44", "", "1.2.3-45", false},
		{"1.2.4", "", "1.2.3-45", true},
		{"2.0.0-beta", "", "2.0.0", false},
		{"2.0.0rc1", "", "2.0.0", false},
		{"2.0.0", "", "2.0.0-rc.1", true},
		{"2.0.0-rc1", "", "2.0.0-rc2", false},
		{"2.0.0-rc2", "", "2.0.0-rc2", true},
		{"2.0.0-beta3", "", "2.0.0-beta2", true},
		{"2.0.0-beta.10", "", "2.0.0-beta.9", true},
		{"2.0.0rc3", "", "2.0.0rc2,77", true},
		{"2.0.0-beta2", "", "2.0.0-beta3", false},
		// Different series or unnumbered: not ordered.
		{"2.0.0-rc1", "", "2.0.0-beta2", false},
		{"2.0.0-beta", "", "2.0.0-beta2", false},
		// Unchanged behaviour.
		{"1.2.3", "", "1.2.3", true},
		{"1.2.3", "9", "1.2.3,9", true},
		{"1.2.3", "8", "1.2.3,9", false},
	} {
		if got := IsOnDiskAtOrNewer(tc.short, tc.build, tc.target); got != tc.installed {
			t.Errorf("IsOnDiskAtOrNewer(%q, %q, %q) = %v, want %v", tc.short, tc.build, tc.target, got, tc.installed)
		}
	}
}

func TestPrereleasesAreNotSafeUpdates(t *testing.T) {
	assess := func(newVer string, override AutoPolicy) RiskAssessment {
		return AssessRisk(RiskInput{Name: "tool", Kind: "formula", OldVer: "1.0.0", NewVer: newVer, PolicyOverride: override})
	}
	for _, v := range []string{
		"1.0.1-rc1", "1.0.1rc", "1.0.1-alpha.2", "1.0.1-beta", "1.0.1-pre", "1.0.1-preview",
		"1.0.1-ea", "1.0.1-nightly", "1.0.1-SNAPSHOT", "1.0.1.dev0",
	} {
		got := assess(v, "")
		if got.SafeForAuto || got.Tier == RiskLow || !strings.Contains(got.Reason, "pre-release") {
			t.Errorf("%s: %+v", v, got)
		}
		if !assess(v, PolicyAlwaysAuto).SafeForAuto {
			t.Errorf("%s: an always-auto rule must still apply", v)
		}
	}
	// Ordinary suffixes and words that merely contain a marker.
	for _, v := range []string{"1.0.1", "1.0.1-2", "1.0.1,45", "1.0.1_1", "1.0.1-release", "1.0.1-prod", "1.0.1-developer-id"} {
		if got := assess(v, ""); !got.SafeForAuto {
			t.Errorf("%s: %+v", v, got)
		}
	}
}
