package providers

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// `brew pin --cask` holds a cask; upgrading it anyway fails and used to quarantine it.
func TestPinnedCaskIsNeverUpgradedOrReportedOutstanding(t *testing.T) {
	isolateEcosystemEnv(t)
	outdated := `{"formulae":[],"casks":[{"name":"zz-demo","installed_versions":["1.0"],"current_version":"2.0","pinned":true,"pinned_version":"1.0"}]}`
	var mutations []string
	r := &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		switch {
		case len(spec.Args) == 0:
		case spec.Args[0] == "outdated":
			return runner.Result{Output: outdated, Stdout: outdated}
		case spec.Args[0] == "upgrade" || spec.Args[0] == "fetch":
			mutations = append(mutations, strings.Join(spec.Args, " "))
		}
		return runner.Result{}
	}}
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")}
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false
	shared := engine.NewSharedState()
	rec := engine.Execute(t.Context(), engine.Options{
		Steps: []*engine.Step{brewUpgradeStep(brew), finalCheckStep(brew)}, Config: cfg, Runner: r, Shared: shared,
	})
	if len(mutations) != 0 {
		t.Fatalf("brew touched a pinned cask: %v", mutations)
	}
	up, final := rec.Steps[0], rec.Steps[1]
	if !strings.Contains(strings.Join(up.Notes, "\n"), "pinned cask zz-demo") {
		t.Fatalf("notes = %v", up.Notes)
	}
	if len(up.DeferredCasks) != 0 || final.Status != state.StatusOK || len(shared.OutdatedCasks) != 0 {
		t.Fatalf("pinned cask reported as outstanding: %+v / %s %s", up.DeferredCasks, final.Status, final.Summary)
	}

	decisions, err := ExplainBrewPolicy(t.Context(), cfg, nil, r, brew, nil, nil, time.Now())
	if err != nil || len(decisions) != 0 {
		t.Fatalf("explain = %+v, %v", decisions, err)
	}
}
