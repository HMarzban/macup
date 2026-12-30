package main

import (
	"os"
	"testing"
)

// TestMain keeps every test away from the real LaunchAgents folder.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "macup-test-agents-*")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("MACUP_LAUNCHAGENTS_DIR", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
