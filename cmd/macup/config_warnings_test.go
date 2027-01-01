package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func wantAll(t *testing.T, where, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Fatalf("%s does not say %q:\n%s", where, w, got)
		}
	}
}

func loadConfigFixture(t *testing.T, body string) *config.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "config.toml")
	t.Setenv("MACUP_CONFIG", path)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

const ineffectiveConfig = "disable_step = [\"bun\"]\ndisable_steps = [\"nvmm\"]\n"

func TestRunSaysWhichSettingsHaveNoEffect(t *testing.T) {
	cfg, store, brew, _ := newIsolatedRuntimeFixture(t)
	cfg.Warnings = []config.Warning{{Setting: "disable_step", Problem: "unknown"}}
	cfg.DisableSteps = []string{"nvmm"}
	execRunner := runner.NewExecRunner(nil)
	fl := cliFlags{subcmd: "check", only: "housekeeping", plain: true, noStay: true}
	_, errOut := captureStderr(t, func() int {
		code, _ := captureStdout(t, func() int {
			c, _ := runInteractivePipeline(context.Background(), cfg, store, execRunner, brew, fl)
			return c
		})
		return code
	})
	wantAll(t, "check", errOut, "config.toml: disable_step: unknown", `disable_steps = "nvmm"`, "Did you mean nvm?")
}

func TestDaemonLogsSettingsWithNoEffect(t *testing.T) {
	cfg := loadConfigFixture(t, ineffectiveConfig+"[schedule]\nmode = \"disabled\"\n")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	var errOut string
	_, errOut = captureStderr(t, func() int {
		code, _ := captureStdout(t, func() int {
			return cmdDaemon(context.Background(), cfg, store, runner.NewExecRunner(nil), nil, cliFlags{subcmd: "daemon"})
		})
		return code
	})
	wantAll(t, "daemon", errOut, "disable_step: unknown", `[schedule] mode = "disabled"`)
}

func TestConfigEditReportsSettingsWithNoEffect(t *testing.T) {
	cfg := loadConfigFixture(t, ineffectiveConfig)
	t.Setenv("VISUAL", "/usr/bin/true")
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = null
	t.Cleanup(func() { os.Stdin = orig; _ = null.Close() })

	code, out := captureStdout(t, func() int {
		return cmdConfig(cfg, cliFlags{subcmd: "config", subArgs: []string{"edit"}, plain: true})
	})
	if code != 0 {
		t.Fatalf("config edit exit %d:\n%s", code, out)
	}
	wantAll(t, "config edit", out, "2 settings will have no effect",
		"\n  disable_step            unknown. Did you mean disable_steps?\n",
		"\n  disable_steps = \"nvmm\"  no step has this ID. Did you mean nvm?\n")
	assertPure7BitASCII(t, "config edit", out)
}

func TestDoctorWarnsAboutSettingsWithNoEffect(t *testing.T) {
	check := configDoctorCheck(loadConfigFixture(t, ineffectiveConfig))
	if check.Status != state.StatusWarn {
		t.Fatalf("doctor status = %v, detail %q", check.Status, check.Detail)
	}
	wantAll(t, "doctor", check.Detail, "disable_step: unknown", `disable_steps = "nvmm"`)

	clean := configDoctorCheck(loadConfigFixture(t, "disable_steps = [\"bun\"]\n"))
	if clean.Status != state.StatusOK {
		t.Fatalf("clean config: %v %q", clean.Status, clean.Detail)
	}
}

func TestSkippedCustomStepsAreReported(t *testing.T) {
	cfg := loadConfigFixture(t, "[[custom_steps]]\nid = \"mine\"\n")
	got := configNotice(cfg)
	check := configDoctorCheck(cfg)
	wantAll(t, "doctor", check.Detail, `"mine"`, "update_cmd")
	if got == "" || check.Status != state.StatusWarn {
		t.Fatalf("notice=%q status=%v", got, check.Status)
	}
}
