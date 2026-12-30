package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
)

func TestMissingBrewCatalogIsNotReportedAsClean(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("HOMEBREW_CACHE", "")
	t.Setenv("HOMEBREW_PREFIX", filepath.Join(tmp, "brew"))
	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.ConfigPath = filepath.Join(tmp, "config.toml")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)

	rep := runDoctorReport(context.Background(), cfg, store, &fakeScriptRunner{}, &providers.BrewEnv{Prefix: filepath.Join(tmp, "brew")})
	found := false
	for _, chk := range rep.Checks {
		if chk.Name != "Brew hygiene" {
			continue
		}
		found = true
		if chk.Status != state.StatusWarn || !strings.Contains(chk.Detail, "not checked") {
			t.Fatalf("Brew hygiene without a catalog = %+v", chk)
		}
	}
	if !found {
		t.Fatal("no Brew hygiene check")
	}

	_, md := captureStdout(t, func() int {
		printAuditDeepHygieneMarkdown(providers.HygieneReport{CatalogUnavailable: true})
		return 0
	})
	if !strings.Contains(md, "not checked") {
		t.Fatalf("markdown audit does not say deprecations were not checked:\n%s", md)
	}
}
