package main

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// brewPrefixOnDisk is the Homebrew prefix without running brew, so status stays instant.
func brewPrefixOnDisk(cfg *config.Config) string {
	bin := cfg.BrewBin
	if bin == "" {
		for _, cand := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
			if _, err := os.Stat(cand); err == nil {
				bin = cand
				break
			}
		}
	}
	if bin == "" {
		bin = "brew"
	}
	if !filepath.IsAbs(bin) {
		found, err := exec.LookPath(bin)
		if err != nil || !filepath.IsAbs(found) {
			return ""
		}
		bin = found
	}
	return filepath.Dir(filepath.Dir(bin))
}

// currentAlerts lists what needs repair right now, whatever the last check said.
func currentAlerts(cfg *config.Config, store *state.Store) []state.Alert {
	_, running := runLockState(store.LockPath())
	prefix := brewPrefixOnDisk(cfg)
	alerts := automate.UnsettledCasks(store, prefix, running)
	for _, pin := range automate.RollbackPins(store, prefix) {
		alerts = append(alerts, pin.Alert())
	}
	return alerts
}

// criticalAlert returns the first alert about something broken, if any.
func criticalAlert(alerts []state.Alert) (state.Alert, bool) {
	for _, a := range alerts {
		if a.Critical {
			return a, true
		}
	}
	return state.Alert{}, false
}
