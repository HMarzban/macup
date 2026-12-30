package providers

import (
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// `Lazy! sync` also cleans, which deletes every plugin the current config does
// not list and rewrites the lockfile without them.
func TestNvimLazyUpdatesWithoutRemovingPlugins(t *testing.T) {
	_, calls := toolRun(t, nvimLazyStep(), "nvim", true, nil, nil)
	if !slices.Contains(calls, "--headless +Lazy! update +qa") {
		t.Errorf("want Lazy! update, ran %q", calls)
	}
	if slices.ContainsFunc(calls, func(c string) bool { return strings.Contains(c, "sync") || strings.Contains(c, "clean") }) {
		t.Errorf("must never sync or clean: %q", calls)
	}
	rec, _ := toolRun(t, nvimLazyStep(), "nvim", false, nil, map[string]runner.Result{"--headless": {ExitCode: 1}})
	if !slices.Contains(rec.FixHints, `nvim --headless "+Lazy! update" +qa`) {
		t.Errorf("fix hints = %q", rec.FixHints)
	}
}
