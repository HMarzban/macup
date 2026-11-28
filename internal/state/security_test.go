package state

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestComputeRunDiffZeroToIdxNoPanic(t *testing.T) {
	runs := []*RunRecord{{Start: time.Now(), Result: "ok"}}
	d := ComputeRunDiff(runs, 1, 0)
	if d.RunCount != 1 {
		t.Fatalf("expected RunCount=1, got %d", d.RunCount)
	}
}

func TestParseSinceDurationRejectsOverflow(t *testing.T) {
	if _, err := ParseSinceDuration("999999d"); err == nil {
		t.Fatalf("expected huge day duration to fail overflow check")
	}
	if _, err := ParseSinceDuration("99999w"); err == nil {
		t.Fatalf("expected huge week duration to fail overflow check")
	}
}

func TestAssessRiskCriticalMinorAndDowngradeBlocked(t *testing.T) {
	r := AssessRisk(RiskInput{
		Name: "python@3.12", Kind: "formula", OldVer: "3.12.0", NewVer: "3.13.0", DependentsCount: 8,
	})
	if r.Tier != RiskHigh || r.SafeForAuto {
		t.Fatalf("critical runtime minor bump with >=5 dependents must be RiskHigh + deferred, got %+v", r)
	}
	dg := AssessRisk(RiskInput{
		Name: "jq", Kind: "formula", OldVer: "3.0.0", NewVer: "2.9.0",
	})
	if dg.SafeForAuto {
		t.Fatalf("version downgrade must not auto-apply, got %+v", dg)
	}
	ci := AssessRisk(RiskInput{
		Name: "docker", Kind: "Cask", OldVer: "4.0.0", NewVer: "4.0.1", SafeCask: false,
	})
	if ci.SafeForAuto {
		t.Fatalf("case-insensitive Cask kind with SafeCask=false must not auto-apply, got %+v", ci)
	}
}

func TestPruneExpiredRollbacksRejectsSymlinkEscape(t *testing.T) {
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside-secret")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(secretFile, []byte("do not delete"), 0o600); err != nil {
		t.Fatal(err)
	}

	st := NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	_ = os.MkdirAll(st.RollbacksDir(), 0o700)
	escapeLink := filepath.Join(st.RollbacksDir(), "escape")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}
	rec := &RollbackRecord{
		ID:         "expired-1",
		Timestamp:  time.Now().Add(-48 * time.Hour),
		Kind:       "cask",
		Name:       "evil",
		BackupPath: escapeLink,
		Status:     "active",
		ExpiresAt:  time.Now().Add(-24 * time.Hour),
	}
	if err := st.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	st.PruneExpiredRollbacks(time.Now())
	if _, err := os.Stat(secretFile); err != nil {
		t.Fatalf("PruneExpiredRollbacks followed symlink and deleted outside file: %v", err)
	}
}
