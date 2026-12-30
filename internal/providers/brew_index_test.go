package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

// Without brew-update in the run, "nothing outdated" only describes the last
// index Homebrew fetched, so the answer has to say how old that is.
func TestNothingOutdatedFromAnOldIndexSaysItsAge(t *testing.T) {
	for name, tc := range map[string]struct {
		withUpdate bool
		indexAge   time.Duration // 0: no index on disk
		want       string
	}{
		"old index":         {false, 72*time.Hour + time.Minute, "nothing outdated (index 3d old)"},
		"recent index":      {false, 5*time.Hour + time.Minute, "nothing outdated (index 5h old)"},
		"no index":          {false, 0, "nothing outdated (index not refreshed)"},
		"after brew update": {true, 72 * time.Hour, "nothing outdated"},
	} {
		t.Run(name, func(t *testing.T) {
			isolateEcosystemEnv(t)
			cfg := testIsolatedConfig(t)
			brew := &BrewEnv{Bin: "/nonexistent/brew", Prefix: t.TempDir()}
			if tc.indexAge > 0 {
				head := filepath.Join(brew.Prefix, ".git", "FETCH_HEAD")
				if err := os.MkdirAll(filepath.Dir(head), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(head, nil, 0o644); err != nil {
					t.Fatal(err)
				}
				at := time.Now().Add(-tc.indexAge)
				if err := os.Chtimes(head, at, at); err != nil {
					t.Fatal(err)
				}
			}
			mr := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
				if len(spec.Args) > 0 && spec.Args[0] == "outdated" {
					return runner.Result{Output: `{"formulae":[],"casks":[]}`}
				}
				return runner.Result{}
			}}
			upgrade := brewUpgradeStep(brew)
			steps := []*engine.Step{upgrade}
			if tc.withUpdate {
				steps = []*engine.Step{brewUpdateStep(brew), upgrade}
			}
			rec := engine.Execute(context.Background(), engine.Options{Steps: steps, Config: cfg, Runner: mr})
			for _, s := range rec.Steps {
				if s.ID == "brew-upgrade" {
					if s.Summary != tc.want {
						t.Errorf("headline = %q, want %q", s.Summary, tc.want)
					}
					return
				}
			}
			t.Fatalf("brew-upgrade did not run: %+v", rec.Steps)
		})
	}
}
