package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// An adopted app is Homebrew's to update, so its app-feed entry is finished.
func TestAdoptingAnAppDropsItsPendingUpdate(t *testing.T) {
	isolatedCLIHome(t)
	dir := evalTempDir(t)
	app := filepath.Join(dir, "Zz Demo.app")
	writeMinimalTestBundle(t, app, "ZzDemo", "com.example.zzdemo", "1.0")
	brewBin := filepath.Join(dir, "brew")
	script := "#!/bin/sh\ncase \"$1\" in info) echo '{\"casks\":[{\"version\":\"1.0\"}]}' ;; esac\nexit 0\n"
	if err := os.WriteFile(brewBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.StateDir = t.TempDir()
	store := state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5)
	if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now(), Entries: []state.PendingEntry{
		{Kind: "app", Name: "Zz Demo", AltCask: "zz-demo", OldVer: "1.0", Version: "2.0", Installable: true, Source: state.SourceApps},
		{Kind: "app", Name: "Other", AltCask: "other", Version: "3.0", Installable: true, Source: state.SourceApps},
	}}); err != nil {
		t.Fatal(err)
	}

	_, out := captureStdout(t, func() int {
		if adopted, _, _, _ := runAdoptTargets(context.Background(), cfg, store,
			runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), &providers.BrewEnv{Bin: brewBin, Prefix: t.TempDir()},
			[]state.UnmanagedApp{{Name: "Zz Demo", Path: app, HomebrewCask: "zz-demo"}}, false, nil, ui.NewTheme(ui.ModeASCII)); adopted != 1 {
			t.Errorf("adopted = %d", adopted)
		}
		return 0
	})
	p, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Entries) != 1 || p.Entries[0].Name != "Other" || p.TotalPending != 1 {
		t.Fatalf("pending = %d, %+v\n%s", p.TotalPending, p.Entries, out)
	}
}
