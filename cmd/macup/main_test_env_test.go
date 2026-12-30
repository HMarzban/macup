package main

import (
	"os"
	"path/filepath"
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
