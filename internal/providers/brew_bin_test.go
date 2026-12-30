package providers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

// A configured brew_bin that can't be run must be named, not used anyway.
func TestFindBrewRejectsUnusableBrewBin(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{filepath.Join(dir, "typo"), dir, plain, "no-such-brew-command"} {
		brew, _, err := FindBrew(&config.Config{BrewBin: bin}, runner.NewExecRunner(nil))
		if err == nil || brew != nil {
			t.Errorf("FindBrew(%s) = %+v, want an error", bin, brew)
			continue
		}
		if !strings.Contains(err.Error(), "brew_bin") || !strings.Contains(err.Error(), filepath.Base(bin)) {
			t.Errorf("error must name brew_bin and the path: %v", err)
		}
	}
}
