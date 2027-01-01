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

// A manual run still upgrades what it cannot roll back, but must not call that
// all good. Background runs hold such formulae back, as before.
func TestBrewUpgradeStepWarnsAboutUpgradesWithoutARollbackRecord(t *testing.T) {
	for _, tc := range []struct {
		name               string
		unwritable, safe   bool
		casks              bool
		upgraded, noRecord []string
	}{
		{"recorded", false, false, false, []string{"jq", "yq"}, nil},
		{"unwritable rollbacks", true, false, false, []string{"jq", "yq"}, []string{"jq", "yq"}},
		{"background run", true, true, false, nil, nil},
		{"cask that never gets a snapshot", false, false, true, []string{"font-demo"}, nil},
	} {
		for _, batch := range []bool{true, false} {
			t.Run(tc.name+map[bool]string{true: "/batch", false: "/single"}[batch], func(t *testing.T) {
				isolateEcosystemEnv(t)
				tmp := t.TempDir()
				prefix := filepath.Join(tmp, "brew")
				link := func(name, ver string) {
					keg := filepath.Join(prefix, "Cellar", name, ver)
					opt := filepath.Join(prefix, "opt", name)
					if err := os.MkdirAll(keg, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.MkdirAll(filepath.Dir(opt), 0o755); err != nil {
						t.Fatal(err)
					}
					_ = os.Remove(opt)
					if err := os.Symlink(keg, opt); err != nil {
						t.Fatal(err)
					}
				}
				link("jq", "1.0.0")
				link("yq", "1.0.0")
				store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 5, 5)
				if err := os.MkdirAll(store.RollbacksDir(), 0o700); err != nil {
					t.Fatal(err)
				}
				if tc.unwritable {
					if err := os.Chmod(store.RollbacksDir(), 0o500); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Chmod(store.RollbacksDir(), 0o700) })
				}
				cfg := testIsolatedConfig(t)
				cfg.BatchBrewFormulae = batch
				cfg.CheckSecurityAdvisories = false
				outdated := `{"formulae":[{"name":"jq","installed_versions":["1.0.0"],"current_version":"1.0.1"},
					{"name":"yq","installed_versions":["1.0.0"],"current_version":"1.0.1"}],"casks":[]}`
				if tc.casks {
					outdated = `{"formulae":[],"casks":[{"name":"font-demo","installed_versions":["1.0"],"current_version":"2.0"}]}`
				}
				plan := &brewPlanMock{outdated: outdated}
				rec := engine.Execute(t.Context(), engine.Options{
					Steps:    []*engine.Step{brewUpgradeStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix})},
					SafeMode: tc.safe,
					Config:   cfg,
					Store:    store,
					Runner: &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
						if len(spec.Args) > 0 && spec.Args[0] == "info" {
							return runner.Result{Output: `{"casks":[{"token":"font-demo","artifacts":[{"font":["Demo.ttf"]}]}]}`}
						}
						res := plan.run(spec)
						if len(spec.Args) > 0 && spec.Args[0] == "upgrade" && !slices.Contains(spec.Args, "--dry-run") {
							for _, name := range spec.Args {
								if name == "jq" || name == "yq" {
									link(name, "1.0.1")
								}
							}
						}
						return res
					}},
				})

				step := rec.Steps[0]
				var upgraded []string
				for _, ch := range step.Changes {
					upgraded = append(upgraded, ch.Name)
				}
				slices.Sort(upgraded)
				if !slices.Equal(upgraded, tc.upgraded) {
					t.Fatalf("upgraded %v, want %v; problems %+v", upgraded, tc.upgraded, step.Problems)
				}
				warnings := strings.Join(rec.Warnings, "\n")
				if tc.safe {
					if strings.Contains(warnings, "rolled back:") || len(step.DeferredCasks) != 2 {
						t.Fatalf("background run must only hold them back: warnings %q, deferred %+v", warnings, step.DeferredCasks)
					}
					return
				}
				if tc.noRecord == nil {
					if rec.Result != "ok" || step.Status != state.StatusOK {
						t.Fatalf("result %q, status %q, warnings %q", rec.Result, step.Status, warnings)
					}
					return
				}
				if rec.Result != "warnings" || step.Status != state.StatusWarn || len(rec.Failures) != 0 {
					t.Fatalf("result %q, status %q, warnings %q, failures %v", rec.Result, step.Status, warnings, rec.Failures)
				}
				if want := "cannot be rolled back: " + strings.Join(tc.noRecord, ", "); !strings.Contains(warnings, want) {
					t.Fatalf("warnings %q must say %q", warnings, want)
				}
				// The upgrade already happened; running the step again changes other things.
				if p := step.Problems[0]; p.Category != state.ProblemNoRetry {
					t.Fatalf("the warning must not invite a retry: %+v", p)
				}
			})
		}
	}
}

func TestSupabaseUpgradeWarnsWithoutARollbackRecord(t *testing.T) {
	isolateEcosystemEnv(t)
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")
	link := func(ver string) {
		keg := filepath.Join(prefix, "Cellar", "supabase", ver)
		opt := filepath.Join(prefix, "opt", "supabase")
		if err := os.MkdirAll(keg, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(opt), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(opt)
		if err := os.Symlink(keg, opt); err != nil {
			t.Fatal(err)
		}
	}
	link("1.0.0")
	store := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 5, 5)
	if err := os.MkdirAll(store.RollbacksDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(store.RollbacksDir(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(store.RollbacksDir(), 0o700) })
	plan := &brewPlanMock{outdated: outdatedSupabase}
	rec := engine.Execute(t.Context(), engine.Options{
		Steps:  []*engine.Step{supabaseCLIStep(&BrewEnv{Bin: "/fake/brew", Prefix: prefix})},
		Config: testIsolatedConfig(t),
		Store:  store,
		Runner: fnRunner("supabase", "/fake/supabase", func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "supabase" {
				return runner.Result{Output: "1.0.0\n"}
			}
			res := plan.run(spec)
			if len(spec.Args) > 0 && spec.Args[0] == "upgrade" && !slices.Contains(spec.Args, "--dry-run") {
				link("1.1.0")
			}
			return res
		}),
	})
	warnings := strings.Join(rec.Warnings, "\n")
	if !strings.Contains(warnings, "cannot be rolled back: supabase") {
		t.Fatalf("warnings %q must say the upgrade cannot be rolled back\n%s", warnings, recordText(rec.Steps[0]))
	}
}
