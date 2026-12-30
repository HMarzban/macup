package providers

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

// Homebrew leaves packages it does not trust out of `outdated` without a word,
// and `brew doctor` says nothing when the rest of the tap is trusted.
func TestUntrustedTapPackagesMakeTheCheckIncomplete(t *testing.T) {
	for name, tc := range map[string]struct {
		formulae, casks string
		untrusted       []string
		fixes           []string
	}{
		"one of several in a trusted tap": {
			formulae: "git\nlab/toys/ok\nlab/toys/hidden\n", untrusted: []string{"lab/toys/hidden"},
			fixes: []string{"brew trust --formula lab/toys/hidden"},
		},
		"whole tap and a cask": {
			formulae: "lab/toys/a\nlab/toys/b\n", casks: "lab/toys/app\n",
			untrusted: []string{"lab/toys/a", "lab/toys/b", "lab/toys/app"},
			fixes:     []string{"brew trust --formula lab/toys/a lab/toys/b", "brew trust --cask lab/toys/app"},
		},
		"all trusted":      {formulae: "lab/toys/ok\n"},
		"no tap installed": {formulae: "git\njq\n"},
	} {
		t.Run(name, func(t *testing.T) {
			isolateEcosystemEnv(t)
			cfg := testIsolatedConfig(t)
			cfg.CheckSecurityAdvisories = false
			rec := engine.Execute(t.Context(), engine.Options{
				Steps:  []*engine.Step{brewUpdateStep(&BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(t.TempDir(), "brew")})},
				DryRun: true,
				Config: cfg,
				Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
					switch spec.Args[0] {
					case "outdated":
						return runner.Result{Output: `{"formulae":[],"casks":[]}`, Stdout: `{"formulae":[],"casks":[]}`}
					case "list":
						out := tc.formulae
						if slices.Contains(spec.Args, "--cask") {
							out = tc.casks
						}
						return runner.Result{Output: out, Stdout: out}
					case "info":
						kind := strings.TrimPrefix(spec.Args[2], "--")
						for _, n := range spec.Args[slices.Index(spec.Args, "--")+1:] {
							if slices.Contains(tc.untrusted, n) {
								return runner.Result{ExitCode: 1, Output: "Error: Refusing to load " + kind + " " + n + " from untrusted tap lab/toys.\nRun `brew trust`"}
							}
						}
					}
					return runner.Result{}
				}},
			})
			step := rec.Steps[0]
			if step.Incomplete != (len(tc.untrusted) > 0) {
				t.Fatalf("incomplete = %v: %+v", step.Incomplete, step)
			}
			hints := strings.Join(step.FixHints, "\n")
			for _, fix := range tc.fixes {
				if !strings.Contains(hints, fix) {
					t.Fatalf("missing %q in %q", fix, hints)
				}
			}
			if len(tc.untrusted) > 0 && !strings.Contains(fmt.Sprint(step.Problems), tc.untrusted[0]) {
				t.Fatalf("warning does not name the package: %v", step.Problems)
			}
		})
	}
}
