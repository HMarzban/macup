package automate

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestQuarantinedKegAgesFromTheMoveNotTheInstall(t *testing.T) {
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "homebrew")
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	newKeg := filepath.Join(prefix, "Cellar", "tool", "2.0")
	for _, dir := range []string{filepath.Join(prefix, "Cellar", "tool", "1.0"), newKeg, filepath.Join(prefix, "opt")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	installed := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(newKeg, installed, installed); err != nil {
		t.Fatal(err)
	}
	rec := &state.RollbackRecord{
		ID: "tool-1", Kind: "formula", Name: "tool", OldVer: "1.0", NewVer: "2.0",
		KegOnly: true, Status: "active", ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
	}
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}

	if err := RollbackFormula(context.Background(), nil, store, prefix, "", rec, false); err != nil {
		t.Fatal(err)
	}
	store.PruneExpiredRollbacks(time.Now())

	moved := filepath.Join(store.RollbacksDir(), "quarantined-kegs", "tool", "2.0")
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("a keg quarantined just now was pruned as old: %v", err)
	}
}
