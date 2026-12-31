package automate

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// adoptVersions pairs the installed app's version with the one Homebrew would install.
type adoptVersions struct {
	short, build string // CFBundleShortVersionString, CFBundleVersion
	cask         string
	selfUpdates  bool // the cask is auto_updates
}

func (v adoptVersions) installed() string {
	if v.short == "" {
		return v.build
	}
	if _, build, ok := strings.Cut(v.cask, ","); ok && v.build != "" && build != v.build {
		return v.short + " (" + v.build + ")"
	}
	return v.short
}

// refusal explains why the cask must not replace the app; "" means it may.
// Only a demonstrably older app is replaced, so an unknown order refuses.
func (v adoptVersions) refusal() string {
	installed := v.installed()
	if installed == "" || strings.EqualFold(v.cask, "latest") {
		return "" // nothing readable to protect, or a cask that is always current
	}
	if v.cask == "" {
		return fmt.Sprintf("could not read Homebrew's version; installed %s was not replaced", installed)
	}
	order, ok := v.order()
	switch {
	case !ok:
		return fmt.Sprintf("installed %s and Homebrew's %s cannot be ordered; the app was not replaced", installed, v.cask)
	case order < 0:
		return ""
	case order > 0:
		return fmt.Sprintf("installed %s is newer than Homebrew's %s; the app was not replaced", installed, v.cask)
	}
	return fmt.Sprintf("installed %s matches Homebrew's %s; the app was not replaced", installed, v.cask)
}

// needsForce explains why the app must not be linked as it is; "" means it may.
// Homebrew links a self-updating app whatever its version and records the cask
// version, which hides the pending update. Only a reliably older app is held back.
func (v adoptVersions) needsForce(token string) string {
	order, ok := v.order()
	if !ok || order >= 0 {
		return ""
	}
	caskMain, _, _ := strings.Cut(v.cask, ",")
	// Some casks append the bundle version to the marketing version.
	if v.build != "" && strings.Count(v.short, ".") >= 2 && caskMain == v.short+"."+v.build {
		return ""
	}
	// A year on one side only means the two are numbered differently.
	year := func(s string) bool {
		major, _, _ := strings.Cut(s, ".")
		n, err := strconv.Atoi(major)
		return err == nil && n >= 2000 && n <= 2100
	}
	if v.short != "" && year(v.short) != year(caskMain) {
		return ""
	}
	return fmt.Sprintf("installed %s is older than Homebrew's %s; to update it run: macup adopt %s --force", v.installed(), v.cask, token)
}

// unverifiedAdoption is needsForce for self-updating casks, the ones Homebrew
// links without comparing versions.
func (tm *TxManager) unverifiedAdoption(ctx context.Context, token, path string) (adoptVersions, string) {
	v := tm.adoptVersions(ctx, BrewShortToken(token), path)
	if !v.selfUpdates {
		return v, ""
	}
	return v, v.needsForce(token)
}

// AdoptNeedsForce reports why adopting the app at path would need --force, so a
// preview can say what the real run does. "" means macup does not hold it back.
func (tm *TxManager) AdoptNeedsForce(ctx context.Context, token, path string) string {
	_, reason := tm.unverifiedAdoption(ctx, token, path)
	return reason
}

// order compares the installed app with the cask version ("main" or "main,build");
// ok is false when the two cannot be ordered.
func (v adoptVersions) order() (int, bool) {
	caskMain, caskBuild, _ := strings.Cut(v.cask, ",")
	primary := v.short
	if primary == "" {
		primary = v.build
	}
	order, ok := state.CompareNumericVersion(primary, caskMain)
	if a, errA := strconv.Atoi(primary); errA == nil {
		if b, errB := strconv.Atoi(caskMain); errB == nil {
			order, ok = a-b, true
		}
	}
	if primary == caskMain {
		order, ok = 0, true
	}
	if ok && order == 0 {
		have, errA := strconv.Atoi(v.build)
		want, errB := strconv.Atoi(caskBuild)
		if errA == nil && errB == nil {
			order = have - want
		}
	}
	return order, ok
}

func (tm *TxManager) adoptVersions(ctx context.Context, token, path string) adoptVersions {
	var v adoptVersions
	if path != "" && !protectedUserPath(filepath.Dir(path)) {
		if dict, ok := plist.ParseFile(filepath.Join(path, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion"); ok {
			v.short = strings.TrimSpace(plist.String(dict, "CFBundleShortVersionString"))
			v.build = strings.TrimSpace(plist.String(dict, "CFBundleVersion"))
		}
	}
	if tm.LookupCask != nil {
		if meta, ok := tm.LookupCask(token); ok {
			v.cask, v.selfUpdates = strings.TrimSpace(meta.Version), meta.AutoUpdates
		}
	}
	if v.cask == "" {
		v.cask, v.selfUpdates = tm.brewCask(ctx, token)
	}
	return v
}

// brewCask returns the version and auto_updates of casks the cached catalog does
// not list, such as tap casks.
func (tm *TxManager) brewCask(ctx context.Context, token string) (string, bool) {
	if tm.Runner == nil || tm.BrewBin == "" {
		return "", false
	}
	res := tm.Runner.Run(ctx, runner.CmdSpec{
		Name:            tm.BrewBin,
		Args:            []string{"info", "--cask", "--json=v2", "--", token},
		Env:             []string{"HOMEBREW_NO_AUTO_UPDATE=1"},
		Timeout:         30 * time.Second,
		SeparateStreams: true,
	})
	var info struct {
		Casks []struct {
			Version     string `json:"version"`
			AutoUpdates bool   `json:"auto_updates"`
		} `json:"casks"`
	}
	if res.ExitCode != 0 || json.NewDecoder(strings.NewReader(res.Stdout)).Decode(&info) != nil || len(info.Casks) != 1 {
		return "", false
	}
	return strings.TrimSpace(info.Casks[0].Version), info.Casks[0].AutoUpdates
}
