package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClassifyVersionBumpAndCalVer(t *testing.T) {
	cases := []struct {
		oldV, newV string
		wantKind   VersionBumpKind
		wantMajor  bool
	}{
		{"2026.11", "2027.1", BumpCalVer, false},
		{"2025.12.3", "2026.1.0", BumpCalVer, false},
		{"20260401.1", "20260501.2", BumpCalVer, false},
		{"2.1.0", "3.0.0", BumpMajor, true},
		{"v24.13.0", "v26.0.0", BumpMajor, true},
		{"8.0", "14.1", BumpMajor, true},
		{"2.1.0", "2.9.0", BumpMinor, false},
		{"2.1.0", "2.1.4", BumpPatch, false},
		{"0.5.1", "0.6.0", BumpPre10Minor, false},
		{"0.9.1", "1.0.0", BumpPre10Minor, false},
		{"0.40.18", "0.40.19", BumpPatch, false},
		{"3.0.0", "2.9.9", BumpUnknown, false},
		{"44a5dec", "99b1abc", BumpUnknown, false},
	}
	for _, tc := range cases {
		if got := ClassifyVersionBump(tc.oldV, tc.newV); got != tc.wantKind {
			t.Errorf("ClassifyVersionBump(%q, %q) = %q, want %q", tc.oldV, tc.newV, got, tc.wantKind)
		}
		if got := IsMajorBump(tc.oldV, tc.newV); got != tc.wantMajor {
			t.Errorf("IsMajorBump(%q, %q) = %v, want %v", tc.oldV, tc.newV, got, tc.wantMajor)
		}
	}
}

func TestAssessRiskExplainablePolicy(t *testing.T) {
	// Safe patch formula -> low risk, auto-safe.
	r := AssessRisk(RiskInput{Name: "jq", Kind: "formula", OldVer: "1.7.0", NewVer: "1.7.1"})
	if r.Tier != RiskLow || !r.SafeForAuto {
		t.Fatalf("safe patch expected low+auto, got %+v", r)
	}

	// CalVer bump -> low risk, auto-safe.
	r = AssessRisk(RiskInput{Name: "yt-dlp", Kind: "formula", OldVer: "2026.11.0", NewVer: "2027.1.0"})
	if r.Tier != RiskLow || !r.SafeForAuto {
		t.Fatalf("calver expected low+auto, got %+v", r)
	}

	// Major bump -> high risk, deferred unless AutoApplyMajor or always-auto.
	r = AssessRisk(RiskInput{Name: "node", Kind: "formula", OldVer: "22.1.0", NewVer: "24.0.0"})
	if r.Tier != RiskHigh || r.SafeForAuto {
		t.Fatalf("major bump expected high+deferred, got %+v", r)
	}
	r = AssessRisk(RiskInput{Name: "node", Kind: "formula", OldVer: "22.1.0", NewVer: "24.0.0", PolicyOverride: PolicyAlwaysAuto})
	if !r.SafeForAuto {
		t.Fatalf("always-auto should permit major formula, got %+v", r)
	}

	// Quarantined & NeedsSudo MUST NEVER auto-apply even under PolicyAlwaysAuto.
	r = AssessRisk(RiskInput{Name: "gh", Kind: "formula", OldVer: "2.1.0", NewVer: "2.2.0", Quarantined: true, PolicyOverride: PolicyAlwaysAuto})
	if r.Tier != RiskHigh || r.SafeForAuto {
		t.Fatalf("quarantined must block even always-auto, got %+v", r)
	}
	r = AssessRisk(RiskInput{Name: "docker-desktop", Kind: "cask", OldVer: "4.0.0", NewVer: "4.1.0", NeedsSudo: true, SafeCask: false, PolicyOverride: PolicyAlwaysAuto})
	if r.Tier != RiskHigh || r.SafeForAuto {
		t.Fatalf("needs-sudo must block even always-auto, got %+v", r)
	}

	// Pure-app closed cask -> auto-safe; running cask -> deferred (staged).
	r = AssessRisk(RiskInput{Name: "cursor", Kind: "cask", OldVer: "2.1.0", NewVer: "2.2.0", SafeCask: true, RunningApp: false})
	if !r.SafeForAuto {
		t.Fatalf("closed pure-app cask expected auto-safe, got %+v", r)
	}
	r = AssessRisk(RiskInput{Name: "cursor", Kind: "cask", OldVer: "2.1.0", NewVer: "2.2.0", SafeCask: true, RunningApp: true})
	if r.SafeForAuto {
		t.Fatalf("running pure-app cask expected staged/not immediate auto, got %+v", r)
	}
}

func TestDeferredCaskLegacyJSONAndGuardSkip(t *testing.T) {
	// Legacy JSON without `kind` defaults to "cask".
	var legacy DeferredCask
	if err := json.Unmarshal([]byte(`{"cask":"slack","old":"1.0","new":"1.1","reason":"running","cached":true}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.EffectiveKind() != "cask" {
		t.Fatalf("expected legacy empty kind -> cask, got %q", legacy.EffectiveKind())
	}
	f := DeferredCask{Cask: "node", Kind: "formula"}
	if f.EffectiveKind() != "formula" {
		t.Fatalf("expected formula kind, got %q", f.EffectiveKind())
	}

	// Guard skip preserves CheckedAt!
	t0 := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	t1 := t0.Add(30 * time.Minute)
	p := &PendingStatus{CheckedAt: t0, Mode: "prefetch"}
	p.RecordGuardSkip("smart-apply", "active call (Zoom)", t1)
	if !p.CheckedAt.Equal(t0) || !p.LastGuardAt.Equal(t1) || p.SkippedReason != "active call (Zoom)" {
		t.Fatalf("RecordGuardSkip clobbered CheckedAt or missed guard telemetry: %+v", p)
	}
}

func TestRuleSetLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir, dir, 5, 5)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	rs, err := st.LoadRules()
	if err != nil {
		t.Fatalf("LoadRules on missing file failed: %v", err)
	}
	kSlack := RuleKey("cask", "Slack")
	kNode := RuleKey("formula", "node")

	rs.SetSnooze(SnoozeRule{Key: kSlack, Until: now.Add(7 * 24 * time.Hour), CreatedAt: now})
	rs.SetSnooze(SnoozeRule{Key: kNode, IgnoreVersion: "26.0.0", CreatedAt: now})
	rs.SetPolicy(kNode, PolicyManualOnly)
	rs.SetPolicy(RuleKey("formula", "gh"), PolicyAlwaysAuto)

	if err := st.SaveRules(rs); err != nil {
		t.Fatalf("SaveRules failed: %v", err)
	}
	loaded, err := st.LoadRules()
	if err != nil {
		t.Fatalf("reload rules failed: %v", err)
	}
	if !loaded.IsSnoozed(kSlack, "4.0", now.Add(time.Hour)) {
		t.Fatal("expected time-based snooze active")
	}
	if loaded.IsSnoozed(kSlack, "4.0", now.Add(8*24*time.Hour)) {
		t.Fatal("expected time-based snooze expired after 8d")
	}
	if !loaded.IsSnoozed(kNode, "26.0.0", now.Add(30*24*time.Hour)) {
		t.Fatal("expected version snooze active while version unchanged")
	}
	if loaded.IsSnoozed(kNode, "26.1.0", now) {
		t.Fatal("expected version snooze to lift when version changes")
	}
	if loaded.PolicyFor(kNode) != PolicyManualOnly || NextPolicy(PolicyDefault) != PolicyAlwaysAuto || NextPolicy(PolicyAlwaysAuto) != PolicyManualOnly || NextPolicy(PolicyManualOnly) != PolicyDefault {
		t.Fatal("policy roundtrip or NextPolicy cycle mismatch")
	}
	sn, autoC, manC := loaded.ActiveCounts(now)
	if sn != 2 || autoC != 1 || manC != 1 {
		t.Fatalf("ActiveCounts mismatch: sn=%d auto=%d man=%d", sn, autoC, manC)
	}
	if pruned := loaded.PruneExpired(now.Add(8 * 24 * time.Hour)); pruned != 1 {
		t.Fatalf("expected 1 expired snooze pruned, got %d", pruned)
	}
}

func TestDaemonStateBackoffQuarantineAndRollbacks(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir, dir, 5, 5)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	ds, err := st.LoadDaemonState()
	if err != nil {
		t.Fatal(err)
	}
	// Backoff ladder: 5m -> 15m -> 30m -> 60m -> 60m.
	wantDelays := []time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute, 60 * time.Minute, 60 * time.Minute}
	for i, want := range wantDelays {
		got := ds.RecordBackoff(now, "offline", true)
		if got != want {
			t.Fatalf("backoff step %d = %v, want %v", i+1, got, want)
		}
	}
	ds.ResetBackoff()
	if ds.BackoffLevel != 0 || ds.WasOffline {
		t.Fatalf("ResetBackoff failed: %+v", ds)
	}

	// 3-strike quarantine + upstream version auto-lift.
	ds.RecordStrike("formula:foo", "2.0.0", "err1", false, now)
	ds.RecordStrike("formula:foo", "2.0.0", "err2", false, now)
	if ds.IsQuarantined("formula:foo", "2.0.0") {
		t.Fatal("should not quarantine after 2 strikes")
	}
	ds.RecordStrike("formula:foo", "2.0.0", "err3", false, now)
	if !ds.IsQuarantined("formula:foo", "2.0.0") {
		t.Fatal("expected quarantine after 3 strikes")
	}
	if ds.IsQuarantined("formula:foo", "2.0.1") {
		t.Fatal("expected quarantine to lift automatically on newer upstream version")
	}
	if err := st.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	ds2, err := st.LoadDaemonState()
	if err != nil || !ds2.IsQuarantined("formula:foo", "2.0.0") {
		t.Fatalf("DaemonState reload failed: %+v err=%v", ds2, err)
	}

	// ActiveQuarantined handles nil safely, skips non-quarantined entries, and sorts by Key.
	var nilDS *DaemonState
	if got := nilDS.ActiveQuarantined(now); len(got) != 0 {
		t.Fatalf("nil DaemonState.ActiveQuarantined = %+v, want empty", got)
	}
	ds2.RecordStrike("cask:zeta", "1.0.0", "err", true, now)
	ds2.RecordStrike("cask:alpha", "1.0.0", "err", true, now)
	ds2.RecordStrike("formula:pending", "1.0.0", "only1strike", false, now)
	activeQ := ds2.ActiveQuarantined(now)
	if len(activeQ) != 3 || activeQ[0].Key != "cask:alpha" || activeQ[1].Key != "cask:zeta" || activeQ[2].Key != "formula:foo" {
		t.Fatalf("ActiveQuarantined = %+v, want sorted [cask:alpha, cask:zeta, formula:foo]", activeQ)
	}

	// Rollback manifests, protected formula kegs, and expiration pruning.
	cowDir := filepath.Join(st.RollbacksDir(), "casks", "cursor", "2.0.0")
	if err := os.MkdirAll(cowDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rbActive := &RollbackRecord{
		ID: "rb-1", Timestamp: now, Kind: "formula", Name: "gh",
		OldVer: "2.1.0", NewVer: "2.2.0", WasLinked: true, Status: "active",
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	rbExpired := &RollbackRecord{
		ID: "rb-2", Timestamp: now.Add(-10 * 24 * time.Hour), Kind: "cask", Name: "cursor",
		OldVer: "2.0.0", NewVer: "2.1.0", BackupPath: cowDir, Status: "active",
		ExpiresAt: now.Add(-3 * 24 * time.Hour),
	}
	if err := st.SaveRollback(rbActive); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRollback(rbExpired); err != nil {
		t.Fatal(err)
	}
	prot := st.ProtectedRollbackFormulae(now)
	if !prot["gh"] || len(prot) != 1 {
		t.Fatalf("expected protected formula {gh}, got %+v", prot)
	}
	if pruned := st.PruneExpiredRollbacks(now); pruned != 1 {
		t.Fatalf("expected 1 expired rollback pruned, got %d", pruned)
	}
	if _, err := os.Stat(cowDir); !os.IsNotExist(err) {
		t.Fatal("expected expired CoW backup directory removed on prune")
	}

	// Sibling prefix directory outside RollbacksDir MUST NEVER be deleted by PruneExpiredRollbacks!
	siblingDir := st.RollbacksDir() + "-sibling"
	if err := os.MkdirAll(siblingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rbEscape := &RollbackRecord{
		ID: "rb-escape", Timestamp: now.Add(-10 * 24 * time.Hour), Kind: "cask", Name: "evil",
		OldVer: "1.0", NewVer: "2.0", BackupPath: siblingDir, Status: "active",
		ExpiresAt: now.Add(-1 * time.Hour),
	}
	if err := st.SaveRollback(rbEscape); err != nil {
		t.Fatal(err)
	}
	_ = st.PruneExpiredRollbacks(now)
	if _, err := os.Stat(siblingDir); err != nil {
		t.Fatalf("sibling directory outside RollbacksDir was unexpectedly deleted: %v", err)
	}
}

func TestRecordStrikeRejectsEmptyBadVersion(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	ds := NewDaemonState()

	for _, bad := range []string{"", " ", "\t\n "} {
		got := ds.RecordStrike("formula:jq", bad, "boom", true, now)
		if got != (QuarantineEntry{}) {
			t.Fatalf("RecordStrike(badVersion=%q) = %+v, want empty QuarantineEntry", bad, got)
		}
		got = ds.RecordStrike("cask:demo", bad, "boom", false, now)
		if got != (QuarantineEntry{}) {
			t.Fatalf("RecordStrike(cask, badVersion=%q) = %+v, want empty QuarantineEntry", bad, got)
		}
	}
	if len(ds.Quarantine) != 0 {
		t.Fatalf("empty BadVersion polluted Quarantine map: %+v", ds.Quarantine)
	}
	if ds.IsQuarantined("formula:jq", "") || ds.IsQuarantined("formula:jq", "1.7.1") {
		t.Fatal("empty BadVersion must never quarantine package")
	}

	entry := ds.RecordStrike("formula:jq", " 1.7.1 ", "verify failed", true, now)
	if !entry.Quarantined || entry.BadVersion != "1.7.1" || entry.FailCount != 1 {
		t.Fatalf("trimmed valid BadVersion failed: %+v", entry)
	}
	if !ds.IsQuarantined("formula:jq", "1.7.1") || ds.IsQuarantined("formula:jq", "1.7.2") {
		t.Fatalf("expected quarantine strictly scoped to 1.7.1: %+v", ds.Quarantine)
	}
}

func TestPrefetchPlanFreshnessAndFlockContention(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir, dir, 5, 5)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	fp := PlanFingerprint{
		BrewPrefix:        "/opt/homebrew",
		GreedyCasks:       "all",
		ConfigHash:        "abc123",
		CellarMtimeUnix:   1000,
		CaskroomMtimeUnix: 2000,
		PinnedMtimeUnix:   3000,
		APICatalogMtime:   4000,
		AppsMtimeUnix:     5000,
		UserAppsMtimeUnix: 6000,
	}
	plan := &PrefetchPlan{
		GeneratedAt:   now,
		Fingerprint:   fp,
		BrewOutdated:  json.RawMessage(`{"formulae":[],"casks":[]}`),
		Fetched:       map[string]bool{"cask:cursor": true},
		UnmanagedApps: []UnmanagedApp{{Name: "Demo", Version: "1.0"}},
		MacOSChecked:  true,
	}
	if err := st.SavePlan(plan); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadPlan()
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.IsBrewFresh(now.Add(10*time.Minute), fp, 30*time.Minute) {
		t.Fatal("expected brew plan fresh")
	}
	if loaded.IsBrewFresh(now.Add(45*time.Minute), fp, 30*time.Minute) {
		t.Fatal("expected brew plan stale after 45m")
	}
	drifted := fp
	drifted.CellarMtimeUnix = 1001
	if loaded.IsBrewFresh(now.Add(5*time.Minute), drifted, 30*time.Minute) {
		t.Fatal("expected brew plan invalidated on Cellar mtime drift")
	}
	if !loaded.IsAppsFresh(now.Add(20*time.Minute), fp, 60*time.Minute) || !loaded.IsMacOSFresh(now.Add(20*time.Minute), 60*time.Minute) {
		t.Fatal("expected apps and macOS sections fresh")
	}
	if err := st.InvalidatePlan(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadPlan(); !os.IsNotExist(err) {
		t.Fatalf("expected plan.json removed after invalidate, err=%v", err)
	}

	// Flock contention test: second AcquireLock in-process opens a distinct fd and MUST fail cleanly.
	lock1, err := st.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock #1 failed: %v", err)
	}
	if lock2, err := st.AcquireLock(); err == nil {
		lock2.Release()
		lock1.Release()
		t.Fatal("expected second AcquireLock to fail while lock1 is held")
	}
	lock1.Release()
	lock3, err := st.AcquireLock()
	if err != nil {
		t.Fatalf("AcquireLock after Release failed: %v", err)
	}
	lock3.Release()
}

func TestLoadEstimatesEWMAAndColdPriors(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir, dir, 10, 10)

	// Cold-start priors exist before any runs.
	cold := st.LoadEstimates()
	if cold["brew-upgrade"] <= cold["raycast"] {
		t.Fatalf("expected cold-start brew-upgrade prior > raycast, got %d vs %d", cold["brew-upgrade"], cold["raycast"])
	}

	// Recent runs dominate EWMA over older runs (10, 10, 10, 10, 50 -> EWMA >> 18 simple average).
	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	durs := []int{10, 10, 10, 10, 50}
	for i, d := range durs {
		rec := &RunRecord{
			Version: "5.1.0",
			Start:   base.Add(time.Duration(i) * time.Hour),
			End:     base.Add(time.Duration(i)*time.Hour + time.Duration(d)*time.Second),
			Result:  "ok",
			Steps:   []StepRecord{{Index: 1, ID: "brew-upgrade", Status: StatusOK, DurationSec: d}},
		}
		if err := st.SaveRun(rec, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	est := st.LoadEstimates()
	// Exact EWMA(alpha=0.45): 10 -> 10 -> 10 -> 10 -> 0.45*50 + 0.55*10 = 28.
	if est["brew-upgrade"] != 28 {
		t.Fatalf("expected EWMA estimate 28, got %d", est["brew-upgrade"])
	}
}
