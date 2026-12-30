package state

import "testing"

// A 0.x -> 1.x change is treated as a major bump, deliberately conservatively:
// unattended runs must hold it like any other major.
func TestLeavingZeroIsAMajorBump(t *testing.T) {
	for _, tc := range []struct {
		oldV, newV string
		major      bool
	}{
		{"0.9.1", "1.0.0", true},
		{"0.45.0", "1.2.0", true},
		{"0.9", "2.0", true},
		{"v0.5.2", "v1.0.0", true},
		{"0", "1", true},
		{"0.9.1_2", "1.0", true},
		{"0.5.1", "0.6.0", false},
		{"0.5.1", "0.5.2", false},
		{"0.9.1", "2026.1", false}, // a switch to calendar versions is not a major
		{"1.0.0", "0.9.1", false},  // a downgrade is not a bump
	} {
		if got := IsMajorBump(tc.oldV, tc.newV); got != tc.major {
			t.Errorf("IsMajorBump(%q, %q) = %v, want %v", tc.oldV, tc.newV, got, tc.major)
		}
		a := AssessRisk(RiskInput{Name: "tool", Kind: "formula", OldVer: tc.oldV, NewVer: tc.newV})
		if tc.major && (a.SafeForAuto || a.Tier != RiskHigh) {
			t.Errorf("%s -> %s: unattended verdict = safe %v tier %s, want held as high", tc.oldV, tc.newV, a.SafeForAuto, a.Tier)
		}
		allowed := AssessRisk(RiskInput{Name: "tool", Kind: "formula", OldVer: tc.oldV, NewVer: tc.newV, AutoApplyMajor: true})
		if tc.major && !allowed.SafeForAuto {
			t.Errorf("%s -> %s: auto_apply_major must still allow it, got %q", tc.oldV, tc.newV, allowed.Reason)
		}
	}
}
