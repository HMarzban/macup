package providers

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// npxCleanup ages two npx cache entries and runs housekeeping with `ps`
// reporting ps.
func npxCleanup(t *testing.T, ps func(home string) runner.Result) (running, idle bool) {
	t.Helper()
	home := isolateEcosystemEnv(t)
	dir := func(name string) string { return filepath.Join(home, ".npm", "_npx", name) }
	old := time.Now().Add(-30 * 24 * time.Hour)
	for _, name := range []string{"aaaa1111", "bbbb2222"} {
		mkFile(t, filepath.Join(dir(name), "package.json"), "{}", 0o644)
		if err := os.Chtimes(dir(name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/ps" {
			return ps(home)
		}
		return runner.Result{ExitCode: 1}
	})
	execStep(t, housekeepingStep(nil, nil), r, false)
	exists := func(name string) bool { _, err := os.Stat(dir(name)); return err == nil }
	return exists("aaaa1111"), exists("bbbb2222")
}

func TestNpxCleanupKeepsEntriesAProcessIsRunningFrom(t *testing.T) {
	running, idle := npxCleanup(t, func(home string) runner.Result {
		return runner.Result{Output: "node " + home + "/.npm/_npx/aaaa1111/node_modules/.bin/mcp-server --stdio\n/sbin/launchd\n"}
	})
	if !running {
		t.Error("removed the npx entry a running process was started from")
	}
	if idle {
		t.Error("kept an aged entry nothing is running from")
	}
}

func TestNpxCleanupRemovesNothingWhenProcessesCannotBeListed(t *testing.T) {
	a, b := npxCleanup(t, func(string) runner.Result { return runner.Result{ExitCode: 1} })
	if !a || !b {
		t.Errorf("removed npx entries without knowing what is running: %v %v", a, b)
	}
}
