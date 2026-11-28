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
