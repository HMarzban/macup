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
			v.cask = strings.TrimSpace(meta.Version)
		}
	}
	if v.cask == "" {
		v.cask = tm.brewCaskVersion(ctx, token)
	}
	return v
}

// brewCaskVersion covers casks the cached catalog does not list, such as tap casks.
func (tm *TxManager) brewCaskVersion(ctx context.Context, token string) string {
	if tm.Runner == nil || tm.BrewBin == "" {
		return ""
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
			Version string `json:"version"`
		} `json:"casks"`
	}
	if res.ExitCode != 0 || json.NewDecoder(strings.NewReader(res.Stdout)).Decode(&info) != nil || len(info.Casks) != 1 {
		return ""
	}
	return strings.TrimSpace(info.Casks[0].Version)
}
