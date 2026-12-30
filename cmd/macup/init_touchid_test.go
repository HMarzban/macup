package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

func TestInitTouchIDEnterDoesNotEnable(t *testing.T) {
	if ok, ver := runner.SupportsSudoLocal(); !ok {
		t.Skipf("needs macOS 14+, have %s", ver)
	}
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	cfg := &config.Config{PAMDir: t.TempDir(), ConfigPath: filepath.Join(t.TempDir(), "config.toml")}
	asked := false
	pressEnter := func(_ string, defaultYes bool) bool { asked = true; return defaultYes }
	initTouchID(context.Background(), cfg, pressEnter, func(string) {}, func(string) {})
	if !asked {
		t.Fatal("setup was not offered")
	}
	if runner.TouchIDEnabled(cfg.PAMDir) {
		t.Fatal("pressing Enter enabled Touch ID")
	}
}
