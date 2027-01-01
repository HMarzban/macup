package automate

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// Uninstall must not suggest releasing a hold the user set.
func TestPinsMacupMade(t *testing.T) {
	store := state.NewStore(t.TempDir(), t.TempDir(), 5, 5)
	prefix := t.TempDir()
	pinned := filepath.Join(prefix, "var", "homebrew", "pinned")
	if err := os.MkdirAll(pinned, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, ver := range map[string]string{"jq": "1.0", "mise": "2.0"} {
		if err := os.Symlink(filepath.Join("..", "..", "..", "Cellar", name, ver), filepath.Join(pinned, name)); err != nil {
			t.Fatal(err)
		}
	}
	rec := &state.RollbackRecord{ID: "one", Kind: "formula", Name: "jq", OldVer: "1.0", NewVer: "1.1", Status: "rolled_back"}
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	ours, others := PinsMacupMade(store, prefix)
	if !slices.Equal(ours, []string{"jq"}) || !slices.Equal(others, []string{"mise"}) {
		t.Fatalf("ours=%v others=%v", ours, others)
	}
}
