package providers

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

func stopRun(t *testing.T, fn func(ctx context.Context, sc *engine.StepContext, brew *BrewEnv), upgrade func(cancel context.CancelFunc, spec runner.CmdSpec) runner.Result, versions string) (changes, unknown, notStarted []string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("HOMEBREW_CASK_OPTS", "")
	cfg := config.Default()
	cfg.StateDir = tmp
	cfg.BatchBrewFormulae = true
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: tmp}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == brew.Bin && len(spec.Args) > 0 {
			switch spec.Args[0] {
			case "upgrade":
				if !slices.Contains(spec.Args, "--dry-run") {
					return upgrade(cancel, spec)
				}
			case "list":
				return runner.Result{Output: versions}
			}
		}
		return runner.Result{}
	}}
	step := &engine.Step{ID: "brew-upgrade", Run: func(c context.Context, sc *engine.StepContext) { fn(c, sc, brew) }}
	out := engine.Execute(ctx, engine.Options{Steps: []*engine.Step{step}, Config: cfg, Runner: r, Shared: engine.NewSharedState()})
	st := out.Steps[0]
	for _, ch := range st.Changes {
		changes = append(changes, ch.Name)
	}
	return changes, st.Unknown, st.NotStarted
}

func TestStoppedFormulaBatchSaysWhatHappenedToEach(t *testing.T) {
	var pkgs []brewPkg
	for _, n := range []string{"gh", "jq", "node", "yq"} {
		pkgs = append(pkgs, brewPkg{Kind: "formula", Name: n, Installed: []string{"1.0"}, Current: "2.0"})
	}
	changes, unknown, notStarted := stopRun(t,
		func(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) {
			upgradeBrewFormulae(ctx, sc, brew, pkgs, nil, &Brew7Catalog{}, nil, &brewUpgradeTracker{total: 4})
		},
		func(cancel context.CancelFunc, spec runner.CmdSpec) runner.Result {
			for _, line := range []string{
				"==> Upgrading gh",
				"\U0001F37A  /opt/homebrew/Cellar/gh/2.0: 3 files, 1MB",
				"==> Upgrading jq",
				"\U0001F37A  /opt/homebrew/Cellar/jq/2.0: 3 files, 1MB",
				"==> Upgrading node",
			} {
				if spec.OnLine != nil {
					spec.OnLine(line)
				}
			}
			cancel()
			return runner.Result{ExitCode: 130}
		},
		"gh 2.0\njq 2.0\nnode 1.0 2.0\nyq 1.0\n")
	if got := strings.Join(changes, ","); got != "gh,jq" {
		t.Errorf("upgraded = %q, want gh,jq", got)
	}
	if got := strings.Join(unknown, ","); got != "node" {
		t.Errorf("unknown = %q, want node", got)
	}
	if got := strings.Join(notStarted, ","); got != "yq" {
		t.Errorf("not started = %q, want yq", got)
	}
}

func TestStoppedCaskRunListsTheRest(t *testing.T) {
	cat := &Brew7Catalog{Casks: map[string]Brew7CaskMeta{}}
	var pkgs []brewPkg
	for _, n := range []string{"one", "two", "three"} {
		cat.Casks[n] = Brew7CaskMeta{Token: n, PureAppSafe: true}
		pkgs = append(pkgs, brewPkg{Kind: "cask", Name: n, Installed: []string{"1.0"}, Current: "2.0"})
	}
	_, unknown, notStarted := stopRun(t,
		func(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) {
			upgradeBrewCasks(ctx, sc, brew, pkgs, cat, nil, &brewUpgradeTracker{total: 3})
		},
		func(cancel context.CancelFunc, _ runner.CmdSpec) runner.Result {
			cancel()
			return runner.Result{ExitCode: 130}
		}, "")
	if got := strings.Join(unknown, ","); got != "one" {
		t.Errorf("unknown = %q, want one", got)
	}
	if got := strings.Join(notStarted, ","); got != "two,three" {
		t.Errorf("not started = %q, want two,three", got)
	}
}
