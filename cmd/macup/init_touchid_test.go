package main

import (
	"context"
	"os"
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
	pressEnter := func(_ string, defaultYes bool) (bool, bool) { asked = true; return defaultYes, true }
	initTouchID(context.Background(), cfg, pressEnter, func(string) {}, func(string) {})
	if !asked {
		t.Fatal("setup was not offered")
	}
	if runner.TouchIDEnabled(cfg.PAMDir) {
		t.Fatal("pressing Enter enabled Touch ID")
	}
}

// Ctrl+C at this question is not a "no" to remember for every later run.
func TestInitTouchIDStopSavesNothing(t *testing.T) {
	if ok, ver := runner.SupportsSudoLocal(); !ok {
		t.Skipf("needs macOS 14+, have %s", ver)
	}
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	cfg := &config.Config{PAMDir: t.TempDir(), ConfigPath: filepath.Join(t.TempDir(), "config.toml")}
	stop := func(string, bool) (bool, bool) { return false, false }
	initTouchID(context.Background(), cfg, stop, func(string) {}, func(string) {})
	if _, err := os.Stat(cfg.ConfigPath); !os.IsNotExist(err) {
		t.Fatal("a stopped setup wrote the config")
	}
}
