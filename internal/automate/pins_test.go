package automate

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func pinFormula(t *testing.T, prefix, name, version string) {
	t.Helper()
	for _, dir := range []string{
		filepath.Join(prefix, "Cellar", name, version),
		filepath.Join(prefix, "var", "homebrew", "pinned"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(prefix, "var", "homebrew", "pinned", name)
	if err := os.Symlink(filepath.Join("..", "..", "..", "Cellar", name, version), link); err != nil {
		t.Fatal(err)
	}
}

func TestRollbackPins(t *testing.T) {
	prefix := t.TempDir()
	store := state.NewStore(t.TempDir(), t.TempDir(), 5, 5)
	// macup 6.4.0: the record still exists.
	pinFormula(t, prefix, "kept", "1.0")
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "rb-kept", Timestamp: time.Now(), Kind: "formula", Name: "lab/toys/kept", OldVer: "1.0", NewVer: "1.1",
		Status: "rolled_back", Error: "smoke test crashed", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	// macup 6.4.0: the record has expired; only its quarantine entry is left.
	pinFormula(t, prefix, "expired", "2.0")
	// The user's own pins, one of a formula that merely failed to build three times.
	pinFormula(t, prefix, "mine", "3.0")
	pinFormula(t, prefix, "flaky", "4.0")
	// macup 6.5.0 rolls back without pinning, so this pin is the user's.
	pinFormula(t, prefix, "recent", "5.0")
	if err := store.UpdateDaemonState(func(ds *state.DaemonState) {
		ds.Quarantine = map[string]state.QuarantineEntry{
			"formula:expired": {Key: "formula:expired", BadVersion: "2.1", FailCount: 1, Quarantined: true},
			"formula:flaky":   {Key: "formula:flaky", BadVersion: "4.1", FailCount: 3, Quarantined: true},
			"formula:recent":  {Key: "formula:recent", BadVersion: "5.1", FailCount: 1, Quarantined: true, HealthCheck: true},
		}
	}); err != nil {
		t.Fatal(err)
	}

	got := RollbackPins(store, prefix)

	want := []RollbackPin{{Name: "expired", Version: "2.0", Failed: "2.1"}, {Name: "kept", Version: "1.0", Failed: "1.1"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("pins = %+v", got)
	}
	if a := got[1].Alert(); a.Fix != "brew unpin kept" || a.Name != "kept" || a.Critical {
		t.Fatalf("alert = %+v", a)
	}
}
