package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestToggleIgnoreCaskRootTableAndMultiline(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	// Case 1: ignore_casks absent when [schedule] and [hooks] sections exist — MUST insert into root table!
	initial := `# starter config
node_channel = "lts"

[schedule]
mode = "prefetch"

[hooks]
post_run = ""
`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ToggleIgnoreCask(cfgPath, "firefox", true); err != nil {
		t.Fatalf("ToggleIgnoreCask add failed: %v", err)
	}
	var loaded Config
	if _, err := toml.DecodeFile(cfgPath, &loaded); err != nil {
		t.Fatalf("resulting TOML invalid: %v", err)
	}
	if len(loaded.IgnoreCasks) != 1 || loaded.IgnoreCasks[0] != "firefox" {
		t.Fatalf("expected [firefox] in root ignore_casks, got %#v", loaded.IgnoreCasks)
	}
	if loaded.Schedule.Mode != "prefetch" {
		t.Fatalf("schedule section corrupted: %#v", loaded.Schedule)
	}

	// Case 2: multi-line ignore_casks array must be replaced cleanly without leaving dangling lines!
	multiline := `node_channel = "lts"
ignore_casks = [
  "firefox",
  "slack",
]

[schedule]
mode = "safe-apply"
`
	if err := os.WriteFile(cfgPath, []byte(multiline), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ToggleIgnoreCask(cfgPath, "slack", false); err != nil {
		t.Fatalf("ToggleIgnoreCask remove multiline failed: %v", err)
	}
	var afterMulti Config
	if _, err := toml.DecodeFile(cfgPath, &afterMulti); err != nil {
		t.Fatalf("multiline TOML corrupted: %v", err)
	}
	if len(afterMulti.IgnoreCasks) != 1 || afterMulti.IgnoreCasks[0] != "firefox" {
		t.Fatalf("expected [firefox] after removing slack, got %#v", afterMulti.IgnoreCasks)
	}
	if afterMulti.Schedule.Mode != "safe-apply" {
		t.Fatalf("schedule mode lost after multiline edit: %q", afterMulti.Schedule.Mode)
	}
}

func TestEffectiveContainerFilterAndNormalize(t *testing.T) {
	cfg := Default()
	cfg.SupabaseFilter = "_legacy_proj"
	if got := cfg.EffectiveContainerFilter(); got != "_legacy_proj" {
		t.Fatalf("expected legacy alias, got %q", got)
	}
	cfg.ContainerFilter = "new_filter"
	if got := cfg.EffectiveContainerFilter(); got != "new_filter" {
		t.Fatalf("expected container_filter precedence, got %q", got)
	}

	cfg.LogsKeep = 0
	cfg.RunsKeep = -1
	cfg.SnapshotsKeep = 1
	cfg.FetchJobs = 99
	cfg.normalize()
	if cfg.LogsKeep != 15 || cfg.RunsKeep != 20 || cfg.SnapshotsKeep != 15 || cfg.FetchJobs != 16 {
		t.Fatalf("normalize failed to clamp bounds: %+v", cfg)
	}
}

func TestBuildVersionString(t *testing.T) {
	if Version != "6.3.0" {
		t.Fatalf("default Version = %q, want 6.3.0", Version)
	}
	origV, origC, origD := Version, Commit, BuildDate
	t.Cleanup(func() { Version, Commit, BuildDate = origV, origC, origD })

	Version, Commit, BuildDate = "5.1.0", "dev", ""
	if got := BuildVersionString(); got != "5.1.0" {
		t.Fatalf("dev version mismatch: %q", got)
	}
	Commit, BuildDate = "abc1234", "2026-11-28"
	if got := BuildVersionString(); got != "5.1.0 (abc1234, 2026-11-28)" {
		t.Fatalf("stamped version mismatch: %q", got)
	}
}

func TestSetTOMLStringAndBoolRootTable(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	// Missing file seeds from DefaultTOML() and sets key cleanly in root table.
	if err := SetTOMLString(cfgPath, "icons", "nerd"); err != nil {
		t.Fatalf("SetTOMLString on missing file failed: %v", err)
	}
	if err := SetTOMLBool(cfgPath, "prefer_touchid", false); err != nil {
		t.Fatalf("SetTOMLBool failed: %v", err)
	}

	var loaded Config
	if _, err := toml.DecodeFile(cfgPath, &loaded); err != nil {
		t.Fatalf("decode failed: %v", err)
	}
	if loaded.Icons != "nerd" {
		t.Fatalf("expected icons=nerd, got %q", loaded.Icons)
	}
	if loaded.PreferTouchID {
		t.Fatalf("expected prefer_touchid=false")
	}
	if loaded.Schedule.Mode != "prefetch" {
		t.Fatalf("schedule section corrupted: %+v", loaded.Schedule)
	}

	// Update in place and verify invalid keys are rejected.
	if err := SetTOMLString(cfgPath, "icons", "unicode"); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	var loaded2 Config
	if _, err := toml.DecodeFile(cfgPath, &loaded2); err != nil {
		t.Fatalf("decode2 failed: %v", err)
	}
	if loaded2.Icons != "unicode" {
		t.Fatalf("expected updated icons=unicode, got %q", loaded2.Icons)
	}
	if err := SetTOMLString(cfgPath, "BAD-KEY", "nerd"); err == nil {
		t.Fatal("expected invalid TOML key error")
	}

	// Verify MACUP_ICONS env override + invalid env ignored cleanly.
	t.Setenv("MACUP_CONFIG", cfgPath)
	t.Setenv("MACUP_ICONS", "invalid-mode")
	c1, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if c1.Icons != "unicode" {
		t.Fatalf("invalid MACUP_ICONS should not clobber config.toml, got %q", c1.Icons)
	}
	t.Setenv("MACUP_ICONS", "nerd")
	c2, err := Load()
	if err != nil {
		t.Fatalf("Load2 failed: %v", err)
	}
	if c2.Icons != "nerd" {
		t.Fatalf("valid MACUP_ICONS should override config.toml, got %q", c2.Icons)
	}
}

func TestAppearancePrefsAndSetTOMLInt(t *testing.T) {
	for _, key := range []string{"MACUP_THEME", "MACUP_DENSITY", "MACUP_BRAND_ICON", "MACUP_MAX_WIDTH"} {
		t.Setenv(key, "")
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	if err := SetTOMLString(cfgPath, "theme", "tokyo"); err != nil {
		t.Fatalf("SetTOMLString theme failed: %v", err)
	}
	if err := SetTOMLString(cfgPath, "ui_density", "spacious"); err != nil {
		t.Fatalf("SetTOMLString ui_density failed: %v", err)
	}
	if err := SetTOMLString(cfgPath, "brand_icon", "rocket"); err != nil {
		t.Fatalf("SetTOMLString brand_icon failed: %v", err)
	}
	if err := SetTOMLInt(cfgPath, "max_width", 120); err != nil {
		t.Fatalf("SetTOMLInt max_width failed: %v", err)
	}

	t.Setenv("MACUP_CONFIG", cfgPath)
	c, err := Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if c.Theme != "tokyo" || c.UIDensity != "spacious" || c.BrandIcon != "rocket" || c.MaxWidth != 120 {
		t.Fatalf("loaded appearance prefs mismatch: %+v", c)
	}

	// Env overrides win for valid values; invalid values fall back gracefully.
	t.Setenv("MACUP_THEME", "gruvbox")
	t.Setenv("MACUP_DENSITY", "compact")
	t.Setenv("MACUP_BRAND_ICON", "bolt")
	t.Setenv("MACUP_MAX_WIDTH", "140")
	c2, err := Load()
	if err != nil {
		t.Fatalf("Load2 failed: %v", err)
	}
	if c2.Theme != "gruvbox" || c2.UIDensity != "compact" || c2.BrandIcon != "bolt" || c2.MaxWidth != 140 {
		t.Fatalf("env appearance prefs mismatch: %+v", c2)
	}

	// Out-of-bounds width and unknown strings normalize safely.
	c2.Theme = "bogus"
	c2.UIDensity = "huge"
	c2.BrandIcon = "alien"
	c2.MaxWidth = 40
	c2.normalize()
	if c2.Theme != "cyberwarm" || c2.UIDensity != "comfortable" || c2.BrandIcon != "sparkle" || c2.MaxWidth != 80 {
		t.Fatalf("normalize failed for appearance prefs: %+v", c2)
	}
}

func TestScheduleConfigCompatibilityAndSectionTOML(t *testing.T) {
	t.Setenv("MACUP_THEME", "")
	t.Setenv("MACUP_SCHEDULE_MODE", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")

	// Legacy v5.1 config with safe-apply and notify_on_updates = false (no notify_policy).
	legacy := `# user comment preserved
theme = "midnight"

[schedule]
mode = "safe-apply"
interval_hours = 4
notify_on_updates = false

[hooks]
post_run = "echo ok"
`
	if err := os.WriteFile(cfgPath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MACUP_CONFIG", cfgPath)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load legacy config failed: %v", err)
	}
	if cfg.Schedule.Mode != "smart-apply" {
		t.Fatalf("expected legacy safe-apply -> smart-apply, got %q", cfg.Schedule.Mode)
	}
	if cfg.Schedule.NotifyPolicy != "off" || cfg.Schedule.NotifyOnUpdates {
		t.Fatalf("expected legacy notify_on_updates=false -> notify_policy=off, got policy=%q on=%v", cfg.Schedule.NotifyPolicy, cfg.Schedule.NotifyOnUpdates)
	}
	if cfg.Schedule.MinFreeDiskGB != 5 || cfg.Schedule.AppQuitGraceMin != 5 || cfg.Schedule.RollbackRetentionDays != 7 {
		t.Fatalf("expected new schedule defaults populated, got %+v", cfg.Schedule)
	}
	if cfg.Schedule.QuietStart != "22:00" || cfg.Schedule.QuietEnd != "08:00" {
		t.Fatalf("expected default quiet hours 22:00..08:00, got %s..%s", cfg.Schedule.QuietStart, cfg.Schedule.QuietEnd)
	}

	// Update existing and new keys inside [schedule] without disturbing root or [hooks].
	if err := SetTOMLSectionString(cfgPath, "schedule", "mode", "prefetch"); err != nil {
		t.Fatalf("SetTOMLSectionString mode failed: %v", err)
	}
	if err := SetTOMLSectionString(cfgPath, "schedule", "notify_policy", "security-only"); err != nil {
		t.Fatalf("SetTOMLSectionString notify_policy failed: %v", err)
	}
	if err := SetTOMLSectionInt(cfgPath, "schedule", "min_battery_pct", 55); err != nil {
		t.Fatalf("SetTOMLSectionInt min_battery_pct failed: %v", err)
	}
	if err := SetTOMLSectionBool(cfgPath, "schedule", "allow_low_power", true); err != nil {
		t.Fatalf("SetTOMLSectionBool allow_low_power failed: %v", err)
	}
	if err := ToggleIgnoreApp(cfgPath, "LegacyApp.app", true); err != nil {
		t.Fatalf("ToggleIgnoreApp add failed: %v", err)
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw)[:25] != "# user comment preserved\n" {
		t.Fatalf("expected top comment preserved, got prefix: %q", string(raw)[:30])
	}

	reloaded, err := Load()
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if reloaded.Theme != "midnight" || reloaded.Hooks.PostRun != "echo ok" {
		t.Fatalf("root or [hooks] disturbed: theme=%q post_run=%q", reloaded.Theme, reloaded.Hooks.PostRun)
	}
	if reloaded.Schedule.Mode != "prefetch" || reloaded.Schedule.NotifyPolicy != "critical" ||
		reloaded.Schedule.MinBatteryPct != 55 || !reloaded.Schedule.AllowLowPower {
		t.Fatalf("section updates mismatch: %+v", reloaded.Schedule)
	}
	if len(reloaded.IgnoreApps) != 1 || reloaded.IgnoreApps[0] != "LegacyApp.app" {
		t.Fatalf("expected ignore_apps=[LegacyApp.app], got %#v", reloaded.IgnoreApps)
	}

	// Remove from ignore_apps and create a missing [schedule] section from scratch.
	if err := ToggleIgnoreApp(cfgPath, "LegacyApp.app", false); err != nil {
		t.Fatalf("ToggleIgnoreApp remove failed: %v", err)
	}
	minPath := filepath.Join(dir, "minimal.toml")
	if err := os.WriteFile(minPath, []byte("theme = \"tokyo\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SetTOMLSectionString(minPath, "schedule", "mode", "off"); err != nil {
		t.Fatalf("create missing [schedule] failed: %v", err)
	}
	t.Setenv("MACUP_CONFIG", minPath)
	minCfg, err := Load()
	if err != nil {
		t.Fatalf("Load minimal failed: %v", err)
	}
	if minCfg.Theme != "tokyo" || minCfg.Schedule.Mode != "off" {
		t.Fatalf("minimal section creation mismatch: theme=%q mode=%q", minCfg.Theme, minCfg.Schedule.Mode)
	}
	if err := SetTOMLSectionString(minPath, "BAD-SEC", "mode", "off"); err == nil {
		t.Fatal("expected error for invalid section name")
	}
	if !IsValidClockHHMM("08:30") || !IsValidClockHHMM("23:59") || IsValidClockHHMM("24:00") || IsValidClockHHMM("8:5") {
		t.Fatal("IsValidClockHHMM validation mismatch")
	}
}

func TestEnvStallSecsAllowsZeroToDisableAndClampsSmallPositives(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "missing.toml")
	t.Setenv("MACUP_CONFIG", cfgPath)

	cases := []struct {
		env  string
		want int
	}{
		{"0", 0},    // explicit 0 disables stall timeout
		{"5", 10},   // positive < 10 clamps to 10
		{"45", 45},  // valid positive preserved
		{"-5", 120}, // negative ignored, keeps default
	}
	for _, tc := range cases {
		t.Run("MACUP_STALL_SECS="+tc.env, func(t *testing.T) {
			t.Setenv("MACUP_STALL_SECS", tc.env)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() failed: %v", err)
			}
			if cfg.StallSec != tc.want {
				t.Errorf("MACUP_STALL_SECS=%q -> StallSec=%d, want %d", tc.env, cfg.StallSec, tc.want)
			}
		})
	}
}
