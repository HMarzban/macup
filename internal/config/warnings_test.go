package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func loadFrom(t *testing.T, body string) (*Config, string, error) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "config.toml")
	t.Setenv("MACUP_CONFIG", path)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	return cfg, path, err
}

func warningLines(cfg *Config) []string {
	var out []string
	for _, w := range cfg.Warnings {
		out = append(out, w.String())
	}
	return out
}

func TestLoadWarnsAboutSettingsWithNoEffect(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"misspelled key", `disable_step = ["bun"]`,
			[]string{"disable_step: unknown. Did you mean disable_steps?"}},
		{"key in the wrong table", "[hooks]\nupdate_bun = false",
			[]string{"[hooks] update_bun: this key belongs at the top of the file"}},
		{"section key at the top", `mode = "off"`,
			[]string{"mode: this key belongs under [schedule]"}},
		{"misspelled table", "[schedul]\nmode = \"off\"",
			[]string{"[schedul]: unknown table. Did you mean [schedule]?"}},
		{"invalid choice", `greedy_casks = "off"`,
			[]string{`greedy_casks = "off": not a valid value, using "auto-updates". Did you mean "none"?`}},
		{"unknown schedule mode", "[schedule]\nmode = \"disabled\"",
			[]string{`[schedule] mode = "disabled": not a valid value, using "off"`}},
		{"number out of range", "fetch_jobs = 99",
			[]string{"fetch_jobs = 99: out of range, using 16"}},
		{"custom step key", "[[custom_steps]]\nid = \"a\"\nupdate_cmd = \"true\"\nversion_cmdd = \"x\"",
			[]string{"[[custom_steps]] version_cmdd: unknown. Did you mean version_cmd?"}},
		{"accepted spellings stay quiet", "greedy_casks = \"ALL\"\n[schedule]\nmode = \"safe-apply\"\nnotify_policy = \"security-only\"", nil},
		{"starter file", DefaultTOML(), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _, err := loadFrom(t, tc.body)
			if err != nil {
				t.Fatalf("warnings must not stop an older file from loading: %v", err)
			}
			if got := warningLines(cfg); !slices.Equal(got, tc.want) {
				t.Errorf("warnings = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUnknownScheduleModeTurnsAutopilotOff(t *testing.T) {
	cfg, _, err := loadFrom(t, "[schedule]\nmode = \"disabled\"")
	if err != nil || cfg.Schedule.Mode != "off" {
		t.Fatalf("mode = %q, %v; want off", cfg.Schedule.Mode, err)
	}
	cfg, _, err = loadFrom(t, "[schedule]\nmode = \"\"")
	if err != nil || cfg.Schedule.Mode != "prefetch" {
		t.Fatalf("empty mode = %q, %v; want the default", cfg.Schedule.Mode, err)
	}
}

func TestTwoSpellingsOfOneSettingAreRejected(t *testing.T) {
	for _, body := range []string{
		"[Schedule]\nmode = \"off\"\n[schedule]\nmode = \"smart-apply\"",
		"update_bun = false\nUpdate_Bun = true",
	} {
		if _, _, err := loadFrom(t, body); err == nil || !strings.Contains(err.Error(), "ambiguous") {
			t.Errorf("%q: err = %v, want ambiguous", body, err)
		}
	}
}

func TestSavingASettingReusesItsExistingSpelling(t *testing.T) {
	_, path, err := loadFrom(t, "[Schedule]\nMode = \"off\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetTOMLSectionString(path, "schedule", "mode", "smart-apply"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil || cfg.Schedule.Mode != "smart-apply" {
		data, _ := os.ReadFile(path)
		t.Fatalf("mode = %v, %v after save:\n%s", cfg, err, data)
	}
}

func TestDisabledStepWarnings(t *testing.T) {
	cfg := &Config{DisableSteps: []string{"brew", "Bun", "nvmm"}}
	var got []string
	for _, w := range cfg.DisabledStepWarnings([]string{"brew-update", "brew-upgrade", "bun", "nvm"}) {
		got = append(got, w.String())
	}
	want := []string{
		`disable_steps = "brew": no step has this ID. Did you mean brew-update, brew-upgrade?`,
		`disable_steps = "nvmm": no step has this ID. Did you mean nvm?`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("warnings = %q, want %q", got, want)
	}
}

func TestEnvironmentSwitchesAcceptOnAndOff(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"1", true}, {"true", true}, {"YES", true}, {"on", true}, {"y", true},
		{"0", false}, {"false", false}, {"No", false}, {"off", false}, {"n", false},
	} {
		t.Setenv("MACUP_NOTIFY", tc.value)
		cfg, _, err := loadFrom(t, "notify = "+map[bool]string{true: "false", false: "true"}[tc.want])
		if err != nil || cfg.Notify != tc.want || len(cfg.Warnings) != 0 {
			t.Errorf("MACUP_NOTIFY=%q: notify=%v warnings=%v err=%v", tc.value, cfg.Notify, cfg.Warnings, err)
		}
	}
	t.Setenv("MACUP_NOTIFY", "enabled")
	cfg, _, err := loadFrom(t, "")
	if err != nil || !cfg.Notify {
		t.Fatalf("an unreadable value must keep the setting: %v %v", cfg.Notify, err)
	}
	want := []string{`MACUP_NOTIFY="enabled": not a yes or no value, keeping true. Use on or off.`}
	if got := warningLines(cfg); !slices.Equal(got, want) {
		t.Fatalf("warnings = %q", got)
	}
}
