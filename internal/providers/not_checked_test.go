package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

// A check that asks a tool nothing must not call it up to date.
func TestCheckSaysNotCheckedForToolsItDoesNotQuery(t *testing.T) {
	home := isolateEcosystemEnv(t)
	for _, dir := range []string{".local/share/gh/extensions/gh-x", ".asdf/plugins/nodejs", ".local/share/nvim/lazy", "Library/Caches/tealdeer"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, ".composer"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".composer", "composer.json"), []byte(`{"require":{"a/b":"^1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testIsolatedConfig(t)
	runner := &ecoMockRunner{allFound: true}
	all, _ := BuildStepsForMode(context.Background(), cfg, runner, &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}, false)
	want := map[string]bool{"composer-global": true, "gh-extensions": true, "asdf": true, "nvim-lazy": true, "tldr": true}
	var steps []*engine.Step
	for _, st := range all {
		if want[st.ID] {
			st.DependsOn, st.WaitForFormulae, st.WaitForCask = nil, nil, ""
			steps = append(steps, st)
		}
	}
	if len(steps) != len(want) {
		t.Fatalf("found %d of %d steps", len(steps), len(want))
	}
	rec := engine.Execute(context.Background(), engine.Options{Steps: steps, Config: cfg, Runner: runner, DryRun: true})
	for _, st := range rec.Steps {
		if st.Status != state.StatusSkip || !st.NotChecked || !strings.HasPrefix(st.Summary, "not checked") {
			t.Errorf("%s: status %q, not checked %v, summary %q", st.ID, st.Status, st.NotChecked, st.Summary)
		}
	}
}
