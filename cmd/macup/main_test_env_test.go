package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestMain keeps every test away from this Mac: its LaunchAgents folder, its
// home folder, its tools and its Homebrew. A test that reaches a real run by
// mistake then finds nothing to change.
func TestMain(m *testing.M) {
	// A helper child already has a temp HOME from its parent test and leaves
	// through os.Exit, so it keeps its files there for the parent to remove.
	dir := os.Getenv("HOME")
	if os.Getenv(helperArgsEnv) == "" {
		var err error
		if dir, err = os.MkdirTemp("", "macup-test-env-*"); err != nil {
			panic(err)
		}
	}
	// Homebrew is also looked up at fixed paths, so PATH alone does not hide it.
	brew := filepath.Join(dir, "brew")
	if err := os.WriteFile(brew, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		panic(err)
	}
	// A helper child keeps the paths its parent test chose for it.
	if os.Getenv(helperArgsEnv) == "" {
		for _, kv := range os.Environ() {
			if name, _, _ := strings.Cut(kv, "="); steersToRealFiles(name) {
				_ = os.Unsetenv(name)
			}
		}
		standardBrewPrefixes = []string{filepath.Join(dir, "no-homebrew")}
	}
	for k, v := range map[string]string{
		"MACUP_LAUNCHAGENTS_DIR":      filepath.Join(dir, "LaunchAgents"),
		"HOME":                        filepath.Join(dir, "home"),
		"PATH":                        "/usr/bin:/bin:/usr/sbin:/sbin",
		"HOMEBREW_FORCE_BREW_WRAPPER": brew,
	} {
		_ = os.Setenv(k, v)
	}
	code := m.Run()
	if os.Getenv(helperArgsEnv) == "" {
		_ = os.RemoveAll(dir)
	}
	os.Exit(code)
}

// steersToRealFiles reports a variable that names a folder or file macup or a
// tool would read or write.
func steersToRealFiles(name string) bool {
	return strings.HasPrefix(name, "XDG_") || slices.Contains([]string{
		"ZDOTDIR", "ZSH", "NVM_DIR", "GOPATH", "GOBIN", "PNPM_HOME", "PNPM_STORE_DIR", "VOLTA_HOME",
		"FNM_DIR", "MISE_DATA_DIR", "AQUA_ROOT_DIR", "PROTO_HOME", "PIXI_HOME", "GEM_HOME",
		"JULIA_DEPOT_PATH", "HELM_PLUGINS", "HELM_REPOSITORY_CONFIG", "TEALDEER_CACHE_DIR",
		"HOMEBREW_PREFIX", "HOMEBREW_CACHE", "HOMEBREW_CASK_OPTS", "HOMEBREW_XDG_CONFIG_HOME",
		"MACUP_CONFIG", "MACUP_STATE_DIR", "MACUP_LOG_DIR", "MACUP_PAM_DIR", "MACUP_BREW", "MACUP_BRAND_ICON",
	}, name)
}

// Variables set in the shell that runs the tests must not steer them to real files.
func TestTestsCannotReachThisMac(t *testing.T) {
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); value != "" && steersToRealFiles(name) {
			t.Errorf("%s is still set", name)
		}
	}
	tmp := strings.TrimSuffix(os.TempDir(), "/")
	for _, name := range []string{"HOME", "HOMEBREW_FORCE_BREW_WRAPPER", "MACUP_LAUNCHAGENTS_DIR"} {
		if !strings.HasPrefix(os.Getenv(name), tmp) {
			t.Errorf("%s = %q, want a temporary path", name, os.Getenv(name))
		}
	}
	if path, err := exec.LookPath("brew"); err == nil {
		t.Errorf("brew is on PATH at %s", path)
	}
}
