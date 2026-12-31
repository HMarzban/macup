package providers

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// A package that failed is reported by its own error. A second warning about
// the earlier download would list it twice and take the failure mark.
func TestBrewUpgradeReportsAFailedPackageByItsErrorOnly(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")
	link := func(name, ver string) {
		keg := filepath.Join(prefix, "Cellar", name, ver)
		opt := filepath.Join(prefix, "opt", name)
		for _, dir := range []string{keg, filepath.Dir(opt)} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.Remove(opt)
		if err := os.Symlink(keg, opt); err != nil {
			t.Fatal(err)
		}
	}
	link("jq", "1.0.0")
	link("yq", "1.0.0")
	cfg := testIsolatedConfig(t)
	cfg.BatchBrewFormulae, cfg.CheckSecurityAdvisories, cfg.AutoRetryTransient = false, false, false
	pkg := func(name string) string {
		return `{"name":"` + name + `","installed_versions":["1.0.0"],"current_version":"1.0.1"}`
	}
	var yqDone bool
	rec := engine.Execute(t.Context(), engine.Options{
		Steps:  []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix})},
		Config: cfg,
		Store:  state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 5, 5),
		Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 0 {
				return runner.Result{}
			}
			switch spec.Args[0] {
			case "outdated":
				list := []string{pkg("jq")}
				if !yqDone {
					list = append(list, pkg("yq"))
				}
				out := `{"formulae":[` + strings.Join(list, ",") + `],"casks":[]}`
				return runner.Result{Output: out, Stdout: out}
			case "fetch":
				return runner.Result{ExitCode: 1, Output: "Error: checksum service said no"}
			case "upgrade":
				if res, ok := dryRunPlanReply(spec, nil); ok {
					return res
				}
				if slices.Contains(spec.Args, "jq") {
					return runner.Result{ExitCode: 1, Output: "Error: jq would not build"}
				}
				link("yq", "1.0.1")
				yqDone = true
			}
			return runner.Result{}
		}},
	})

	step := rec.Steps[0]
	var retried, naming []string
	for _, p := range step.Problems {
		if strings.Contains(p.Message, "retried during install") {
			retried = append(retried, p.Message)
		}
		if mentionsToken(p.Message, "jq") {
			naming = append(naming, p.Message)
		}
	}
	if len(step.FailedPackages) != 1 || step.FailedPackages[0].Name != "jq" {
		t.Fatalf("failed %+v, problems %+v", step.FailedPackages, step.Problems)
	}
	if len(naming) != 1 || !strings.Contains(naming[0], "jq would not build") {
		t.Errorf("jq must be reported once, by its error: %q", naming)
	}
	if !slices.Equal(retried, []string{"Download failed for yq; retried during install"}) {
		t.Errorf("retry warnings = %q", retried)
	}
}

func mentionsToken(msg, name string) bool {
	return slices.Contains(strings.FieldsFunc(msg, func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == ':'
	}), name)
}
