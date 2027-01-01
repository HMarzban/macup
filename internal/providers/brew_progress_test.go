package providers

import (
	"context"
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

// One brew process upgrades the whole batch, so progress has to come from the
// summary line brew prints as it finishes each formula.
func TestBatchedFormulaUpgradeCountsFinishedFormulae(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false
	cfg.BatchBrewFormulae = true

	const outdated = `{"formulae":[` +
		`{"name":"gh","installed_versions":["1"],"current_version":"2"},` +
		`{"name":"user/tap/jq","installed_versions":["1"],"current_version":"2"},` +
		`{"name":"yq","installed_versions":["1"],"current_version":"2"}],"casks":[]}`
	mr := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
			return runner.Result{Output: outdated}
		}
		if len(spec.Args) > 2 && spec.Args[0] == "upgrade" && spec.OnLine != nil {
			for _, l := range []string{
				"==> Upgrading 3 outdated packages:",
				"==> Upgrading gh",
				"==> Pouring gh--2.arm64_tahoe.bottle.tar.gz",
				"🍺  /opt/homebrew/Cellar/gh/2: 210 files, 56.1MB",
				"🍺  /opt/homebrew/Cellar/some-dependency/3: 9 files, 1MB",
				"/opt/homebrew/Cellar/jq/2: 1 file, 2KB, built in 3 seconds",
				"🍺  /opt/homebrew/Cellar/gh/2: 210 files, 56.1MB",
				"Removing: /opt/homebrew/Cellar/yq/1... (8 files, 1MB)",
			} {
				spec.OnLine(l)
			}
		}
		return runner.Result{}
	}}
	brew := &BrewEnv{Bin: "/nonexistent/brew", Prefix: t.TempDir()}
	st := brewUpgradeStep(brew)
	st.DependsOn = nil

	events := make(chan engine.Event, 256)
	var finished []int
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for ev := range events {
			if ev.Kind == engine.EventStepProgress && ev.Progress.Label == "Upgrading formulae" {
				finished = append(finished, ev.Progress.Current)
				if ev.Progress.Total != 3 {
					t.Errorf("total = %d, want 3", ev.Progress.Total)
				}
			}
		}
	}()
	engine.Execute(context.Background(), engine.Options{Steps: []*engine.Step{st}, Config: cfg, Runner: mr, Events: events})
	close(events)
	<-drained

	if want := []int{0, 1, 2}; !slices.Equal(finished, want) {
		t.Errorf("progress = %v, want %v", finished, want)
	}
}
