package config

import (
	"runtime/debug"
	"testing"
)

func TestBuildVersionStringMarksAGoInstallBuild(t *testing.T) {
	origInfo, origVersion, origCommit, origDate := readBuildInfo, Version, Commit, BuildDate
	t.Cleanup(func() { readBuildInfo, Version, Commit, BuildDate = origInfo, origVersion, origCommit, origDate })
	Version, Commit, BuildDate = "6.4.0", "dev", ""

	for module, want := range map[string]string{
		// go install @latest builds the default branch, not the last release.
		"v0.0.0-20261229101500-abcdef123456":       "6.4.0+unreleased (abcdef123456, 2026-12-29)",
		"v0.0.0-20261229101500-abcdef123456+dirty": "6.4.0+unreleased (abcdef123456, 2026-12-29)",
		"(devel)": "6.4.0",
		"":        "6.4.0",
	} {
		readBuildInfo = func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Version: module}}, true
		}
		if got := BuildVersionString(); got != want {
			t.Errorf("module version %q: got %q, want %q", module, got, want)
		}
	}

	// Release builds carry ldflags provenance and ignore the module version.
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v0.0.0-20261229101500-abcdef123456"}}, true
	}
	Commit = "83b7af3"
	if got := BuildVersionString(); got != "6.4.0 (83b7af3)" {
		t.Errorf("release build: got %q", got)
	}
}
