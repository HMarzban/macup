package state

import "testing"

func TestAssessRiskUnreadableVersionsNeedReview(t *testing.T) {
	cases := []struct {
		name, oldV, newV string
		auto             bool
		tag              RiskTag
	}{
		{"bare integer major", "24.0.2", "25", false, TagMajorBreaking},
		{"bare integers", "24", "25", false, TagMajorBreaking},
		{"dotted to bare major", "1.9.9", "2", false, TagMajorBreaking},
		{"bare integer downgrade", "25", "24", false, ""},
		{"r numbers", "r3108", "r3222", false, ""},
		{"word version", "latest", "latest", false, ""},
		{"missing old version", "", "2.0.1", false, ""},
		{"readable patch", "1.2.3", "1.2.4", true, TagSafePatch},
		{"rebuilt same version", "1.2.3", "1.2.3", true, ""},
		{"bare integer rebuild", "25", "25", true, ""},
		{"calver date", "20260401", "20260501", true, TagCalVer},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := RiskInput{Name: "toy", Kind: "formula", OldVer: c.oldV, NewVer: c.newV}
			got := AssessRisk(in)
			if got.SafeForAuto != c.auto {
				t.Fatalf("%q -> %q: SafeForAuto=%v (%s), want %v", c.oldV, c.newV, got.SafeForAuto, got.Reason, c.auto)
			}
			if c.tag != "" {
				found := false
				for _, tg := range got.Tags {
					found = found || tg == c.tag
				}
				if !found {
					t.Fatalf("tags %v missing %s", got.Tags, c.tag)
				}
			}
			// An explicit always-auto rule still wins, except over a downgrade.
			in.PolicyOverride = PolicyAlwaysAuto
			if c.name != "bare integer downgrade" && !AssessRisk(in).SafeForAuto {
				t.Fatalf("%q -> %q: always-auto rule must allow it: %+v", c.oldV, c.newV, AssessRisk(in))
			}
		})
	}
}
