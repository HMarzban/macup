package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// The --force hint is only offered when forcing would move the app forward.
func TestAdoptMismatchHintShowsBothVersions(t *testing.T) {
	for _, tc := range []struct {
		brewHas   string
		offerHint bool
	}{{"2.0", true}, {"0.5", false}} {
		t.Run(tc.brewHas, func(t *testing.T) {
			isolatedCLIHome(t)
			dir := evalTempDir(t)
			app := filepath.Join(dir, "Zz Demo.app")
			writeMinimalTestBundle(t, app, "ZzDemo", "com.example.zzdemo", "1.0")
			brewBin := filepath.Join(dir, "brew")
			script := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in info) echo '{\"casks\":[{\"version\":\"%s\"}]}'; exit 0 ;; esac\necho 'Error: the bundle short version differs' >&2\nexit 1\n", tc.brewHas)
			if err := os.WriteFile(brewBin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.StateDir = t.TempDir()
			_, said := captureStdout(t, func() int {
				runAdoptTargets(context.Background(), cfg, state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5),
					runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), &providers.BrewEnv{Bin: brewBin, Prefix: t.TempDir()},
					[]state.UnmanagedApp{{Name: "Zz Demo", Path: app, HomebrewCask: "zz-demo"}}, false, nil, ui.NewTheme(ui.ModeASCII))
				return 0
			})
			if !strings.Contains(said, "1.0") || !strings.Contains(said, tc.brewHas) {
				t.Fatalf("both versions expected:\n%s", said)
			}
			if got := strings.Contains(said, "adopt --force"); got != tc.offerHint {
				t.Fatalf("--force hint = %v, want %v:\n%s", got, tc.offerHint, said)
			}
		})
	}
}
