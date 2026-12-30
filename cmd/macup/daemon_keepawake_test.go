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
)

// A background pass must not be suspended by idle sleep, and a tick with
// nothing due must not hold the Mac awake at all.
func TestDaemonPassKeepsMacAwake(t *testing.T) {
	for name, force := range map[string]bool{"scan": true, "nothing due": false} {
		t.Run(name, func(t *testing.T) {
			home := isolatedCLIHome(t)
			cfg := config.Default()
			cfg.StateDir, cfg.LogDir = filepath.Join(home, "state"), filepath.Join(home, "logs")
			cfg.ReportMacOS, cfg.AuditUnmanagedApps, cfg.Notify = false, false, false
			cfg.Schedule.NotifyPolicy = "off"
			store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
			if !force {
				ds := state.NewDaemonState()
				ds.LastScanAt = time.Now()
				if err := store.SaveDaemonState(ds); err != nil {
					t.Fatal(err)
				}
			}
			argsFile := fakeCaffeinate(t)
			// Hold the brew update open until the fake caffeinate has checked in.
			brewBin, _ := writeFakeBrew(t, `case "$1" in
  update) for i in $(seq 100); do [ -s '`+argsFile+`' ] && break; sleep 0.05; done ;;
  outdated) echo '{"formulae":[],"casks":[]}' ;;
esac`)
			captureStdout(t, func() int {
				return cmdDaemon(context.Background(), cfg, store, runner.NewExecRunner(os.Environ()),
					testBrewEnv(brewBin), cliFlags{subcmd: "daemon", force: force})
			})
			if !force {
				if data, err := os.ReadFile(argsFile); err == nil {
					t.Fatalf("an idle tick held the Mac awake: %s", data)
				}
				return
			}
			assertStopped(t, waitForCaffeinate(argsFile))
		})
	}
}

func testBrewEnv(bin string) *providers.BrewEnv {
	return &providers.BrewEnv{Bin: bin, Prefix: filepath.Dir(bin)}
}
