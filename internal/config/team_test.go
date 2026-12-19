package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTeamPolicyAcrossConfigAndEnvironment(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	path := filepath.Join(dir, "config.toml")
	t.Setenv("MACUP_CONFIG", path)
	t.Setenv("MACUP_SCHEDULE_MODE", "safe-apply")
	load := func(content string) (*Config, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load()
	}
	cfg, err := load(DefaultTOML())
	if err != nil || cfg.Team != Default().Team || cfg.Schedule.Mode != "smart-apply" {
		t.Fatalf("default policy changed existing behavior: %v %v", cfg, err)
	}
	cfg, err = load("[team]\nprefetch_only=true\nmax_check_age_hours=8760\n")
	if err != nil || cfg.Schedule.Mode != "prefetch" || cfg.Team.MaxCheckAgeHours != 8760 {
		t.Fatalf("team cap or maximum age lost: %v %v", cfg, err)
	}
	for _, bad := range []string{
		"max_check_age_hours=8761", "max_security_findings=-1", "prefetch_only=1",
		"prefetch_only=true\nPREFETCH_ONLY=false",
		"prefetch_only=true\n[TEAM]\nprefetch_only=false",
	} {
		if _, err := load("[team]\n" + bad + "\n"); err == nil {
			t.Errorf("accepted invalid policy %q", bad)
		}
	}
}

func TestSecurityChecksEnabledRespectsDisableSteps(t *testing.T) {
	if (*Config)(nil).SecurityChecksEnabled() {
		t.Fatal("nil config must not report security checks enabled")
	}
	for _, tc := range []struct {
		name     string
		mutate   func(*Config)
		expected bool
	}{
		{"default", func(*Config) {}, true},
		{"unrelated-disabled", func(c *Config) { c.DisableSteps = []string{"housekeeping"} }, true},
		{"macos-updates-disabled", func(c *Config) { c.DisableSteps = []string{"macos-updates"} }, false},
		{"macos-updates-case-space", func(c *Config) { c.DisableSteps = []string{" MACOS-UPDATES "} }, false},
		{"brew-upgrade-disabled", func(c *Config) { c.DisableSteps = []string{"brew-upgrade"} }, false},
		{"advisories-off", func(c *Config) { c.CheckSecurityAdvisories = false }, false},
		{"report-macos-off", func(c *Config) { c.ReportMacOS = false }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(cfg)
			if got := cfg.SecurityChecksEnabled(); got != tc.expected {
				t.Fatalf("SecurityChecksEnabled() = %v, want %v", got, tc.expected)
			}
		})
	}
}
