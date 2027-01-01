package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func TestUnverifiedAdvisoryIsShownWithoutClaimingAFix(t *testing.T) {
	rec := &state.RunRecord{Steps: []state.StepRecord{{ID: "brew-upgrade", FormulaVulns: []state.FormulaVuln{{
		Formula: "jq", InstalledVer: "1.7", FixedInVersion: "1.8", MaxSeverity: state.SeverityCritical,
		Vulnerabilities: []state.VulnEntry{{CVE: "CVE-2026-2222", Severity: state.SeverityCritical, FixUnverified: true}},
	}}}}}
	_, _, items := mergeSecurityAttention(rec, nil, nil, func(p string) string { return p })
	if len(items) != 1 {
		t.Fatalf("want one attention row, got %+v", items)
	}
	it := items[0]
	text := it.Title + " " + it.Detail
	if !strings.Contains(it.Title, "fix unverified") || !strings.Contains(text, "CVE-2026-2222") {
		t.Errorf("row must name the advisory and say the fix is unverified: %q", text)
	}
	if strings.Contains(text, "fix available") || strings.HasPrefix(it.Title, "Security fix") || it.Severity == state.StatusFail {
		t.Errorf("row must not claim a fix: %q severity=%s", text, it.Severity)
	}
}
