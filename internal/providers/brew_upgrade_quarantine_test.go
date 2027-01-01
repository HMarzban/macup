package providers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

func runInteractiveUpgrade(t *testing.T, store *state.Store, m *brewPlanMock) *state.StepRecord {
	t.Helper()
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false
	rec := engine.Execute(t.Context(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")})},
		Config: cfg,
		Store:  store,
		Runner: &ecoMockRunner{allFound: true, runFn: m.run},
	})
	return &rec.Steps[0]
}

// With no pin left behind, quarantine alone has to keep the broken version out.
func TestInteractiveUpgradeSkipsVersionThatFailedItsHealthCheck(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	ds := state.NewDaemonState()
	ds.RecordStrike(state.RuleKey("formula", "app"), "2.0", "crashed", true, time.Now())
	for range 3 {
		ds.RecordStrike(state.RuleKey("formula", "flaky"), "2.0", "upgrade failed", false, time.Now())
	}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	outdated := func(appVer string) string {
		return `{"formulae":[{"name":"app","installed_versions":["1.0"],"current_version":"` + appVer + `"},
			{"name":"flaky","installed_versions":["1.0"],"current_version":"2.0"}],"casks":[]}`
	}

	m := &brewPlanMock{outdated: outdated("2.0")}
	rec := runInteractiveUpgrade(t, store, m)
	if !slices.Equal(m.upgraded, []string{"flaky"}) {
		t.Fatalf("upgraded %v, want only flaky", m.upgraded)
	}
	if len(rec.DeferredCasks) != 1 || rec.DeferredCasks[0].Cask != "app" || !strings.Contains(rec.DeferredCasks[0].Reason, "health check") {
		t.Fatalf("deferred = %+v", rec.DeferredCasks)
	}

	fixed := &brewPlanMock{outdated: outdated("2.1")}
	runInteractiveUpgrade(t, store, fixed)
	if !slices.Contains(fixed.upgraded, "app") {
		t.Fatalf("the newer release was not tried: %v", fixed.upgraded)
	}
}

// Pins left by earlier versions stay, but the report says where they came from.
func TestPinnedAfterRollbackSaysHowToRelease(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "rb-app", Timestamp: time.Now(), Kind: "formula", Name: "app", OldVer: "1.0", NewVer: "2.0",
		Status: "rolled_back", Error: "dyld: Library not loaded", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	m := &brewPlanMock{outdated: `{"formulae":[{"name":"app","installed_versions":["1.0"],"current_version":"2.1","pinned":true,"pinned_version":"1.0"}],"casks":[]}`}
	rec := runInteractiveUpgrade(t, store, m)
	text := strings.Join(rec.Notes, "\n") + "\n" + rec.Summary
	for _, p := range rec.Problems {
		text += "\n" + p.Message
	}
	// A newer release is held back, so this is a warning on screen, not a log line.
	if rec.Status != state.StatusWarn || !strings.Contains(text, "brew unpin app") || !slices.Contains(rec.FixHints, "brew unpin app") {
		t.Fatalf("no release hint (%s, %v):\n%s", rec.Status, rec.FixHints, text)
	}
	if strings.Contains(text, "up to date") {
		t.Fatalf("claims up to date while a pinned formula is outdated:\n%s", text)
	}
}

// Interactive runs retry after repeated failures, but not without saying so.
func TestInteractiveRetryOfAQuarantinedVersionSaysSo(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	ds := state.NewDaemonState()
	for range 3 {
		ds.RecordStrike(state.RuleKey("cask", "zz-demo"), "2.0", "upgrade failed", false, time.Now())
		ds.RecordStrike(state.RuleKey("formula", "flaky"), "2.0", "upgrade failed", false, time.Now())
	}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	m := &brewPlanMock{outdated: `{"formulae":[{"name":"flaky","installed_versions":["1.0"],"current_version":"2.0"}],
		"casks":[{"name":"zz-demo","installed_versions":["1.0"],"current_version":"2.0"}]}`}
	notes := strings.Join(runInteractiveUpgrade(t, store, m).Notes, "\n")
	for _, name := range []string{"flaky 2.0", "zz-demo 2.0"} {
		if !strings.Contains(notes, "Retrying quarantined "+name) {
			t.Fatalf("no retry note for %s:\n%s", name, notes)
		}
	}
}

// Without the background agent, an upgrade run is what expires old snapshots.
func TestInteractiveUpgradePrunesExpiredRollbacks(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	backup := filepath.Join(store.RollbacksDir(), "old")
	if err := os.MkdirAll(backup, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "old", Timestamp: time.Now().Add(-10 * 24 * time.Hour), Kind: "cask", Name: "demo",
		BackupPath: backup, Status: "active", ExpiresAt: time.Now().Add(-3 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	runInteractiveUpgrade(t, store, &brewPlanMock{outdated: `{"formulae":[],"casks":[]}`})
	if _, err := os.Stat(backup); !os.IsNotExist(err) || len(store.ListRollbacks()) != 0 {
		t.Fatalf("expired snapshot kept: stat=%v records=%d", err, len(store.ListRollbacks()))
	}
}
