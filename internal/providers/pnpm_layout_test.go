package providers

import (
	"path/filepath"
	"testing"
)

func TestPNPMGlobalsAreDetectedInBothLayouts(t *testing.T) {
	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"pnpm 10 and older", "5/package.json", true},
		{"pnpm 11 isolated install", "v11/1f2e3d4c5b/package.json", true},
		{"pnpm 11 with nothing installed", "v11/pnpm-lock.yaml", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := isolateEcosystemEnv(t)
			t.Setenv("PNPM_HOME", "")
			mkFile(t, filepath.Join(home, "Library", "pnpm", "global", filepath.FromSlash(c.path)), `{"dependencies":{"tsx":"4.0.0"}}`, 0o644)
			if got := hasPNPMGlobalDeps(); got != c.want {
				t.Errorf("hasPNPMGlobalDeps() = %v, want %v", got, c.want)
			}
		})
	}
}
