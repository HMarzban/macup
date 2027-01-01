package providers

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// A cask stuck by an interrupted install is not fixed by upgrading it again.
func TestBrewUpgradeStepSuggestsRollbackForAStuckCask(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")
	backup := filepath.Join(tmp, "backups", "demo")
	for _, dir := range []string{
		filepath.Join(prefix, "Caskroom", "demo", "1.0.upgrading"),
		filepath.Join(backup, "Demo.app"),
		filepath.Join(backup, "Caskroom", "demo", "1.0"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	store := state.NewStore(tmp, tmp, 5, 5)
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "rb-demo", Timestamp: time.Now(), Kind: "cask", Name: "demo", OldVer: "1.0", NewVer: "2.0",
		AppDir: filepath.Join(tmp, "apps"), AppName: "Demo.app", BackupPath: backup, Status: "active", ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false

	rec := engine.Execute(t.Context(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix})},
		Config: cfg,
		Store:  store,
		Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
			switch {
			case len(spec.Args) > 0 && spec.Args[0] == "info":
				return runner.Result{Output: `{"casks":[{"token":"demo","artifacts":[{"app":["Demo.app"]}]}]}`}
			case len(spec.Args) > 0 && spec.Args[0] == "outdated":
				out := `{"formulae":[],"casks":[{"name":"demo","installed_versions":["1.0"],"current_version":"2.0"}]}`
				return runner.Result{Output: out, Stdout: out}
			case len(spec.Args) > 1 && spec.Args[0] == "upgrade" && spec.Args[1] == "--cask":
				return runner.Result{ExitCode: 1, Output: "Error: demo: It seems there is already an App at '/Applications/Demo.app'."}
			}
			return runner.Result{}
		}},
	})
	if fixes := rec.Steps[0].FixHints; !slices.Equal(fixes, []string{"macup rollback demo"}) {
		t.Fatalf("fixes = %v, problems = %+v", fixes, rec.Steps[0].Problems)
	}
}
