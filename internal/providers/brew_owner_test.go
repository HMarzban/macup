package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

func TestBrewUpdateNamesTheOwnerOfAnUnwritableHomebrew(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	isolateEcosystemEnv(t)
	prefix := t.TempDir()
	cellar := filepath.Join(prefix, "Cellar")
	if err := os.Mkdir(cellar, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(cellar, 0o755) })
	r := fnRunner("", "", func(runner.CmdSpec) runner.Result {
		return runner.Result{ExitCode: 1, Output: "Error: Permission denied"}
	})

	rec := runSteps(t, testFetchCfg(t, 1), r, brewUpdateStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix}))

	if all := strings.Join(rec.Warnings, "\n"); !strings.Contains(all, "is owned by ") || !strings.Contains(all, "cannot be upgraded from this account") {
		t.Fatalf("warnings = %q", rec.Warnings)
	}
}
