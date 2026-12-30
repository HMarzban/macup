package automate

import (
	"slices"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestEveryConfigSwitchTurnsItsSourceOff(t *testing.T) {
	for _, tc := range []struct {
		name    string
		set     func(*config.Config)
		sources []string
	}{
		{"update_rust", func(c *config.Config) { c.UpdateRust = false }, []string{"rust"}},
		{"update_uv_tools", func(c *config.Config) { c.UpdateUVTools = false }, []string{"uv"}},
		{"update_pipx", func(c *config.Config) { c.UpdatePipx = false }, []string{"pipx"}},
		{"update_bun", func(c *config.Config) { c.UpdateBun = false }, []string{"bun"}},
		{"update_go_tools", func(c *config.Config) { c.UpdateGoTools = false }, []string{"go-tools"}},
		{"update_omz", func(c *config.Config) { c.UpdateOMZ = false }, []string{"shell-plugins"}},
		{"update_editor_extensions", func(c *config.Config) { c.UpdateEditorExtensions = false }, []string{"editor-extensions"}},
		{"update_mas", func(c *config.Config) { c.UpdateMAS = false }, []string{state.SourceMAS}},
		{"update_macports", func(c *config.Config) { c.UpdateMacPorts = false }, []string{"macports"}},
		{"report_macos", func(c *config.Config) { c.ReportMacOS = false }, []string{state.SourceMacOS, state.SourceMacOSSecurity}},
		{"audit_unmanaged_apps", func(c *config.Config) { c.AuditUnmanagedApps = false }, []string{state.SourceApps}},
		{"skip_docker", func(c *config.Config) { c.SkipDocker = true }, []string{"docker", "containers"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			tc.set(cfg)
			got := DisabledSources(cfg)
			for _, source := range tc.sources {
				if !slices.Contains(got, source) {
					t.Errorf("%s: %q missing from %v", tc.name, source, got)
				}
			}
		})
	}
}

func TestSwitchesThatAreOnKeepTheirSource(t *testing.T) {
	cfg := config.Default()
	cfg.UpdateMacPorts = true
	if got := DisabledSources(cfg); len(got) != 0 {
		t.Errorf("sources turned off with everything on: %v", got)
	}
}
