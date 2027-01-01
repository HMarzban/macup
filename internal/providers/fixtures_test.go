package providers

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

// Output captured from the real tools, installed into throwaway directories:
// testdata/<tool>_<version>_<command>. Installed: chardet 3.0.4 (a major upgrade
// available), pyfiglet 0.8.post1 (to 1.0.4, held because leaving 0.x counts as
// major) and pycowsay 0.0.0.1 (a patch).
func fixture(t *testing.T, name string) runner.Result {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return runner.Result{Output: string(data), Stdout: string(data)}
}

func TestCapturedUVOutput(t *testing.T) {
	rec, calls := toolRun(t, uvStep(), "uv", true, nil, map[string]runner.Result{
		"tool list --outdated": fixture(t, "uv_0.14.0_tool_list_outdated.txt"),
		"tool list":            fixture(t, "uv_0.14.0_tool_list.txt"),
	})
	wantCalls(t, rec, calls, []string{"tool upgrade pycowsay"}, []string{"tool upgrade --all"}, "chardet 3.0.4 -> 7.8.0", "pyfiglet 0.8.post1 -> 1.0.4")
}

func TestCapturedPipxOutput(t *testing.T) {
	list := fixture(t, "pipx_1.22.0_list.json")
	rec, calls := toolRun(t, pipxStep(), "pipx", true, nil, map[string]runner.Result{
		"list --outdated --json": fixture(t, "pipx_1.22.0_list_outdated.json"),
		"list --json":            list,
	})
	wantCalls(t, rec, calls, []string{"upgrade pycowsay"}, []string{"upgrade-all", "upgrade chardet", "upgrade pyfiglet"}, "chardet 3.0.4 -> 7.8.0", "pyfiglet 0.8.post1 -> 1.0.4")

	got, ok := pipxVersions(t.Context(), fnRunner("pipx", "/opt/fake/bin/pipx", func(runner.CmdSpec) runner.Result { return list }))
	if want := map[string]string{"chardet": "3.0.4", "pycowsay": "0.0.0.1", "pyfiglet": "0.8.post1"}; !ok || !maps.Equal(got, want) {
		t.Errorf("pipxVersions = %v ok=%v, want %v", got, ok, want)
	}
}

func TestCapturedRustupCheckOutput(t *testing.T) {
	if got := checkRustup(fixture(t, "rustup_1.29.4_check_current.txt")); got != rustupCurrent {
		t.Errorf("checkRustup = %v, want current", got)
	}
}

func TestCapturedGoListOutput(t *testing.T) {
	reply := fixture(t, "go_1.27_list_m_latest.json")
	var version string
	var ok bool
	step := &engine.Step{ID: "probe", Name: "probe", Autonomy: engine.AutonomyIdleOnly, Run: func(ctx context.Context, sc *engine.StepContext) {
		version, ok = goListLatest(ctx, sc, "go", "golang.org/x/tools/gopls")
	}}
	toolRun(t, step, "go", false, nil, map[string]runner.Result{"list -m -json": reply})
	if !ok || version != "v0.25.0" {
		t.Errorf("goListLatest = %q ok=%v", version, ok)
	}
}
