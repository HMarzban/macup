package providers

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

// Homebrew leaves formulae of untrusted taps out of `outdated` without a word.
func TestUntrustedTapMakesTheCheckIncomplete(t *testing.T) {
	untrusted := "Warning: The following taps are not trusted:\n  lab/toys\n\nTrust installed formulae from these taps with:\n  brew trust --formula lab/toys/toyuv\n\nUntap them with:\n  brew untap lab/toys\n"
	for name, tc := range map[string]struct {
		doctor     string
		exit       int
		incomplete bool
	}{
		"installed from an untrusted tap": {untrusted, 1, true},
		"nothing installed from it":       {"Warning: The following taps are not trusted:\n  lab/toys\n\nUntap them with:\n  brew untap lab/toys\n", 1, false},
		"all trusted":                     {"", 0, false},
		"older Homebrew":                  {"Error: Unknown check: check_untrusted_taps", 1, false},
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
					switch {
					case len(spec.Args) > 0 && spec.Args[0] == "outdated":
						return runner.Result{Output: `{"formulae":[],"casks":[]}`, Stdout: `{"formulae":[],"casks":[]}`}
					case len(spec.Args) > 1 && spec.Args[0] == "doctor" && spec.Args[1] == "check_untrusted_taps":
						return runner.Result{ExitCode: tc.exit, Output: tc.doctor}
					}
					return runner.Result{}
				}},
			})
			step := rec.Steps[0]
			if step.Incomplete != tc.incomplete {
				t.Fatalf("incomplete = %v: %+v", step.Incomplete, step)
			}
			if tc.incomplete && (len(step.Problems) == 0 || !strings.Contains(strings.Join(step.FixHints, "\n"), "brew trust --formula lab/toys/toyuv")) {
				t.Fatalf("no warning or fix: %+v %v", step.Problems, step.FixHints)
			}
		})
	}
}
