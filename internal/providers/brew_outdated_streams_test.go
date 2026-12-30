package providers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// Homebrew prints warnings on stderr, sometimes after the JSON is already out.
func TestOutdatedQueryIgnoresStderr(t *testing.T) {
	brew := filepath.Join(t.TempDir(), "brew")
	script := "#!/bin/sh\necho '{\"formulae\":[],\"casks\":[]}'\necho 'Warning: something after the JSON' >&2\n"
	if err := os.WriteFile(brew, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	r := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})
	if _, err := queryBrewOutdated(t.Context(), r, brew, "none"); err != nil {
		t.Fatal(err)
	}
}
