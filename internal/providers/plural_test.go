package providers

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

func TestBrewStepsCountOnePackageInTheSingular(t *testing.T) {
	for name, tc := range map[string]struct{ outdated, want string }{
		"one of each": {
			`{"formulae":[{"name":"jq","installed_versions":["1.0"],"current_version":"1.1"}],
			"casks":[{"name":"iina","installed_versions":["1.0"],"current_version":"1.1"}]}`,
			"2 outdated (1 formula, 1 cask)",
		},
		"one pinned": {
			`{"formulae":[{"name":"jq","installed_versions":["1.0"],"current_version":"1.1","pinned":true,"pinned_version":"1.0"}],"casks":[]}`,
			"Nothing to upgrade; 1 pinned package is outdated",
		},
	} {
		t.Run(name, func(t *testing.T) {
			isolateEcosystemEnv(t)
			cfg := testIsolatedConfig(t)
			cfg.CheckSecurityAdvisories = false
			rec := engine.Execute(t.Context(), engine.Options{
				Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()})},
				Config: cfg,
				DryRun: true,
				Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
					if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
						return runner.Result{Output: tc.outdated, Stdout: tc.outdated}
					}
					return runner.Result{}
				}},
			})
			step := rec.Steps[0]
			if got := step.Summary + "\n" + strings.Join(step.LogLines, "\n"); !strings.Contains(got, tc.want) {
				t.Errorf("want %q in:\n%s", tc.want, got)
			}
		})
	}
}
