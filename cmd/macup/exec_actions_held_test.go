package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// Upgrades the report offers one package at a time must not drag along a held one.
func TestUpgradeManagedFormulaKeepsHeldFormulae(t *testing.T) {
	isolatedCLIHome(t)
	prefix := t.TempDir()
	if err := os.MkdirAll(filepath.Join(prefix, "Cellar", "libuv", "1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	brewBin, calls := writeFakeBrew(t, `case "$*" in
*--dry-run*) printf '==> Would upgrade 1 requested outdated package\nlibuv  1.0.0 -> 1.0.1\n==> Would upgrade 1 dependents\nnode  22.0.0 -> 24.0.0\n' ;;
*) mkdir -p "`+filepath.Join(prefix, "Cellar", "libuv", "1.0.1")+`" ;;
esac
exit 0`)
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	if err := store.SavePending(&state.PendingStatus{Entries: []state.PendingEntry{
		{Kind: "formula", Name: "node", OldVer: "22.0.0", Version: "24.0.0", Major: true},
	}}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	p := brewUpgradeParams{
		cfg:        config.Default(),
		store:      store,
		execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
		brew:       &providers.BrewEnv{Bin: brewBin, Prefix: prefix},
		neutralDir: tmp,
		env:        []string{"PATH=/usr/bin:/bin"},
		out:        &out,
	}

	err := upgradeManagedFormula(p, "libuv", "1.0.0", "1.0.1")
	if err == nil || !strings.Contains(err.Error(), "would also change node") {
		t.Fatalf("err = %v, want it to name node", err)
	}
	for _, line := range strings.Split(readFileText(calls), "\n") {
		if strings.Contains(line, "ARGS=upgrade") && !strings.Contains(line, "--dry-run") {
			t.Fatalf("brew upgrade ran anyway: %s", line)
		}
	}

	// Selecting both in one request lifts the hold on node.
	p.selected = []string{"libuv", "node"}
	if err := upgradeManagedFormula(p, "libuv", "1.0.0", "1.0.1"); err != nil {
		t.Fatalf("upgrade with node selected: %v", err)
	}
	if !strings.Contains(readFileText(calls), "ARGS=upgrade --formula -- libuv") {
		t.Fatalf("expected libuv to be upgraded:\n%s", readFileText(calls))
	}
}
