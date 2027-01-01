package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// standardBrewPrefixes are where Homebrew installs itself.
var standardBrewPrefixes = []string{"/opt/homebrew", "/usr/local"}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// brewPrefixOnDisk is the Homebrew prefix without running brew, so status stays
// instant. It is "" when the folders around brew do not show one, as with a
// wrapper script.
func brewPrefixOnDisk(cfg *config.Config) string {
	bin := cfg.BrewBin
	if bin == "" {
		for _, prefix := range standardBrewPrefixes {
			if cand := filepath.Join(prefix, "bin", "brew"); fileExists(cand) {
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
	prefix := filepath.Dir(filepath.Dir(bin))
	if filepath.Base(bin) != "brew" || !fileExists(filepath.Join(prefix, "Cellar")) && !fileExists(filepath.Join(prefix, "Caskroom")) {
		return ""
	}
	return prefix
}

// pinPrefixes is where to look for pins: the known prefix, or else every place
// Homebrew could be. A pin only counts when it matches a rollback macup made.
func pinPrefixes(store *state.Store, known string) []string {
	if known != "" {
		return []string{known}
	}
	var out []string
	for _, rec := range store.ListRollbacks() {
		out = append(out, rec.BrewPrefix)
	}
	out = append(out, os.Getenv("HOMEBREW_PREFIX"))
	out = append(out, standardBrewPrefixes...)
	out = slices.DeleteFunc(out, func(dir string) bool { return !filepath.IsAbs(dir) })
	slices.Sort(out)
	return slices.Compact(out)
}

// currentAlerts lists what needs repair right now, whatever the last check said.
func currentAlerts(cfg *config.Config, store *state.Store) []state.Alert {
	_, running := runLockState(store.LockPath())
	prefix := brewPrefixOnDisk(cfg)
	alerts := automate.UnsettledCasks(store, prefix, running)
	alerts = append(alerts, automate.UncheckedFormulae(store, prefix, running)...)
	seen := make(map[string]bool)
	for _, dir := range pinPrefixes(store, prefix) {
		for _, pin := range automate.RollbackPins(store, dir) {
			if !seen[pin.Name] {
				seen[pin.Name] = true
				alerts = append(alerts, pin.Alert())
			}
		}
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
