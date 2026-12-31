package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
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
	errs := upgradeManagedFormulae(p, []automate.FormulaTarget{
		{Name: "libuv", OldVer: "1.0.0", NewVer: "1.0.1"}, {Name: "node", OldVer: "22.0.0", NewVer: "24.0.0"},
	}, nil)
	if err := errs["libuv"]; err != nil {
		t.Fatalf("upgrade with node selected: %v", err)
	}
	if !strings.Contains(readFileText(calls), "ARGS=upgrade --formula -- libuv") {
		t.Fatalf("expected libuv to be upgraded:\n%s", readFileText(calls))
	}
}

// Upgrading curl also upgrades openssl@3, so both must be planned before either changes.
func TestApplyCachedPlansSelectedFormulaeTogether(t *testing.T) {
	cfg, store, _, _ := newIsolatedRuntimeFixture(t)
	prefix := t.TempDir()
	for _, dir := range []string{"Cellar/curl/8.0", "Cellar/openssl@3/3.4.0", "opt"} {
		if err := os.MkdirAll(filepath.Join(prefix, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Like Homebrew, the fake only warns about a formula that is already current.
	brewBin, calls := writeFakeBrew(t, `p="`+prefix+`"
keg() { mkdir -p "$p/Cellar/$1/$2" && ln -sfn "../Cellar/$1/$2" "$p/opt/$1"; }
case "$*" in
*--dry-run*)
	case "$*" in *curl*) printf '==> Would upgrade 1 dependency:\nopenssl@3  3.4.0 -> 3.5.0\n==> Would upgrade 1 requested outdated package\ncurl  8.0 -> 8.1\n' ;;
	*) [ -d "$p/Cellar/openssl@3/3.5.0" ] && echo 'Warning: openssl@3 3.5.0 already installed' >&2 ||
		printf '==> Would upgrade 1 requested outdated package\nopenssl@3  3.4.0 -> 3.5.0\n' ;;
	esac ;;
"upgrade "*curl) keg openssl@3 3.5.0; keg curl 8.1 ;;
"upgrade "*openssl@3) keg openssl@3 3.5.0 ;;
esac
exit 0`)
	if err := store.SavePending(&state.PendingStatus{Entries: []state.PendingEntry{
		{Kind: "formula", Name: "curl", OldVer: "8.0", Version: "8.1", Cached: true, Installable: true},
		{Kind: "formula", Name: "openssl@3", OldVer: "3.4.0", Version: "3.5.0", Cached: true, Installable: true},
		{Kind: "formula", Name: "node", OldVer: "22.0.0", Version: "24.0.0", Major: true},
	}}); err != nil {
		t.Fatal(err)
	}
	starter := startReportTask(execActionBase{cfg: cfg, store: store, execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
		brew: &providers.BrewEnv{Bin: brewBin, Prefix: prefix}}, nil, ui.NewTheme(ui.ModeASCII))
	out, _, logs := runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{Kind: ui.TaskUpgrade, CachedTargets: []ui.CachedUpgradeTarget{
		{Kind: "formula", Name: "curl"}, {Kind: "formula", Name: "openssl@3"},
	}})
	if out.Err != nil || out.Summary != "Applied 2 cached updates" {
		t.Fatalf("summary = %q err = %v\n%s\n%s", out.Summary, out.Err, logs, readFileText(calls))
	}
}

// The report's apply keys upgrade without a background run's rollback guard, so
// they have to say when an upgrade cannot be undone.
func TestReportUpgradeNamesWhatCannotBeRolledBack(t *testing.T) {
	const cannot = "cannot be rolled back: jq"
	for _, unwritable := range []bool{true, false} {
		for _, single := range []bool{true, false} {
			cfg, store, _, _ := newIsolatedRuntimeFixture(t)
			prefix := t.TempDir()
			for _, dir := range []string{"Cellar/jq/1.0", "opt"} {
				if err := os.MkdirAll(filepath.Join(prefix, dir), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			brewBin, _ := writeFakeBrew(t, `p="`+prefix+`"
case "$*" in
*--dry-run*) printf '==> Would upgrade 1 requested outdated package\njq  1.0 -> 1.1\n' ;;
"upgrade "*) mkdir -p "$p/Cellar/jq/1.1" && ln -sfn "../Cellar/jq/1.1" "$p/opt/jq" ;;
esac
exit 0`)
			if err := os.MkdirAll(store.RollbacksDir(), 0o700); err != nil {
				t.Fatal(err)
			}
			if unwritable {
				if err := os.Chmod(store.RollbacksDir(), 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(store.RollbacksDir(), 0o700) })
			}
			starter := startReportTask(execActionBase{cfg: cfg, store: store, execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
				brew: &providers.BrewEnv{Bin: brewBin, Prefix: prefix}}, nil, ui.NewTheme(ui.ModeASCII))
			req := ui.TaskRequest{Kind: ui.TaskUpgrade, CachedTargets: []ui.CachedUpgradeTarget{{Kind: "formula", Name: "jq"}}}
			if single {
				req.PkgKind = "formula"
			}
			out, _, logs := runTaskToOutcome(t, starter, context.Background(), req)
			said := strings.Contains(out.Summary, cannot)
			noted := strings.Contains(out.Notice, cannot)
			if out.Err != nil || said != unwritable || noted != unwritable {
				t.Fatalf("unwritable=%v single=%v: summary %q notice %q err %v\n%s", unwritable, single, out.Summary, out.Notice, out.Err, logs)
			}
		}
	}
}
