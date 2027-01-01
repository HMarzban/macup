package main

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// The parts of a total add up to it, and a failed update is not among them.
func TestStatusCountPartsMatchTheTotal(t *testing.T) {
	isolatedCLIHome(t)
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	entry := func(name, source string, failed bool) state.PendingEntry {
		return state.PendingEntry{Kind: "other", Name: name, Source: source, Installable: true, Failed: failed}
	}
	if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now(), Entries: []state.PendingEntry{
		{Kind: "cask", Name: "editor", Version: "2", Installable: true, Source: state.SourceHomebrew},
		entry("RubyGems", "ruby-gems", false), entry("RubyGems", "ruby-gems", false),
		entry("My CLI", "my-cli", true),
	}}); err != nil {
		t.Fatal(err)
	}
	_, card := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{plain: true}) })
	if !strings.Contains(card, "3 available (1 cask, 2 ruby-gems)") || !strings.Contains(card, "My CLI") {
		t.Errorf("card:\n%s", card)
	}
	_, md := captureStdout(t, func() int { return cmdStatus(cfg, store, cliFlags{md: true}) })
	if !strings.Contains(md, "**Pending:** 3 (0 formulae, 1 casks, 0 apps, 0 macOS, 0 CLT, 2 other)") {
		t.Errorf("markdown:\n%s", md)
	}
}
