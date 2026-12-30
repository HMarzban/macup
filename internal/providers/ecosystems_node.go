package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

const maxEcosystemJSONBytes = 256 * 1024

var reNodeVerInLine = regexp.MustCompile(`\bv\d+\.\d+\.\d+(?:-[A-Za-z0-9.]+)?\b`)

func jsEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		npmGlobalStep(brew),
		fnmStep(),
		voltaStep(),
	}
}

func isIgnoredNPMGlobalPkg(pkgName string, skipClaude bool) bool {
	if pkgName == "npm" || pkgName == "corepack" {
		return true
	}
	return skipClaude && pkgName == claudePkg
}

func isVoltaPath(p string) bool {
	paths := resolvedAndRawPaths(p)
	if len(paths) == 0 {
		return false
	}
	var voltaPrefixes []string
	if vh := strings.TrimSpace(os.Getenv("VOLTA_HOME")); vh != "" && filepath.IsAbs(vh) && filepath.Clean(vh) != "/" {
		voltaPrefixes = append(voltaPrefixes, resolvedAndRawPaths(vh)...)
	}
	for _, cand := range paths {
		if strings.Contains(cand, "/.volta/") {
			return true
		}
		for _, vp := range voltaPrefixes {
			if hasPathPrefix(cand, vp) {
				return true
			}
		}
	}
	return false
}

func isUsableNPMBin(p string) bool {
	if strings.TrimSpace(p) == "" || !filepath.IsAbs(p) {
		return false
	}
	return !isSystemOrSIPPath(p) && !isManagedByToolWrapper(p) && !isVoltaPath(p)
}

func resolveNPMBin(r runner.Runner, cfg *config.Config, brew *BrewEnv) (string, bool) {
	if p, ok := resolveUserToolBin(r, "npm"); ok && isUsableNPMBin(p) {
		return p, true
	}
	if brew != nil && isUsableNPMBin(brew.NPM) {
		if st, err := os.Stat(brew.NPM); err == nil && !st.IsDir() {
			return brew.NPM, true
		}
	}
	if cfg != nil && strings.TrimSpace(cfg.NVMDir) != "" {
		if ver := ResolveNVMDefaultVersion(cfg.NVMDir); ver != "" {
			cand := filepath.Join(cfg.NVMDir, "versions", "node", ver, "bin", "npm")
			if isExecutableRegularFile(cand) && isUsableNPMBin(cand) {
				return cand, true
			}
		}
	}
	return "", false
}

func npmCustomPrefix() (prefix string, fromEnv bool, fromRC bool) {
	for _, key := range []string{"NPM_CONFIG_PREFIX", "npm_config_prefix"} {
		if p := strings.TrimSpace(os.Getenv(key)); p != "" && filepath.IsAbs(p) && filepath.Clean(p) != "/" {
			return filepath.Clean(p), true, false
		}
	}
	home := userHomeDir()
	if home == "" || !filepath.IsAbs(home) {
		return "", false, false
	}
	data, ok := readBoundedRegularFile(filepath.Join(home, ".npmrc"), 64*1024)
	if !ok {
		return "", false, false
	}
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found || !strings.EqualFold(strings.TrimSpace(k), "prefix") {
			continue
		}
		val := expandHomePath(strings.Trim(strings.TrimSpace(v), `"'`))
		if val != "" && filepath.IsAbs(val) && filepath.Clean(val) != "/" {
			return filepath.Clean(val), false, true
		}
	}
	return "", false, false
}

type npmGlobalTarget struct {
	npmBin         string
	nodeModulesDir string
	prefixDir      string
	customPrefix   bool
	brewPrefix     bool
}

func npmGlobalTargets(r runner.Runner, cfg *config.Config, brew *BrewEnv) []npmGlobalTarget {
	seen := make(map[string]bool)
	var out []npmGlobalTarget
	add := func(t npmGlobalTarget) {
		cleanDir := filepath.Clean(t.nodeModulesDir)
		key := cleanDir
		if resolved, err := filepath.EvalSymlinks(cleanDir); err == nil && resolved != "" {
			key = filepath.Clean(resolved)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		t.nodeModulesDir = cleanDir
		out = append(out, t)
	}

	if prefix, _, _ := npmCustomPrefix(); prefix != "" {
		nmDir := filepath.Join(prefix, "lib", "node_modules")
		isBrew := isBrewManagedBinary(nmDir, brew)
		cand := filepath.Join(prefix, "bin", "npm")
		var npmBin string
		if isExecutableRegularFile(cand) && isUsableNPMBin(cand) {
			npmBin = cand
		} else if p, ok := resolveNPMBin(r, cfg, brew); ok {
			npmBin = p
		}
		if npmBin != "" {
			add(npmGlobalTarget{npmBin: npmBin, nodeModulesDir: nmDir, prefixDir: prefix, customPrefix: true, brewPrefix: isBrew})
		}
	}
	if cfg != nil && strings.TrimSpace(cfg.NVMDir) != "" {
		if ver := ResolveNVMDefaultVersion(cfg.NVMDir); ver != "" {
			nvmNodeDir := filepath.Join(cfg.NVMDir, "versions", "node", ver)
			cand := filepath.Join(nvmNodeDir, "bin", "npm")
			if isExecutableRegularFile(cand) && isUsableNPMBin(cand) {
				add(npmGlobalTarget{
					npmBin:         cand,
					nodeModulesDir: filepath.Join(nvmNodeDir, "lib", "node_modules"),
					prefixDir:      nvmNodeDir,
				})
			}
		}
	}
	if brew != nil && strings.TrimSpace(brew.Prefix) != "" {
		brewNPM := strings.TrimSpace(brew.NPM)
		if brewNPM == "" {
			brewNPM = filepath.Join(brew.Prefix, "bin", "npm")
		}
		if isUsableNPMBin(brewNPM) {
			if st, err := os.Stat(brewNPM); err == nil && !st.IsDir() {
				add(npmGlobalTarget{
					npmBin:         brewNPM,
					nodeModulesDir: filepath.Join(brew.Prefix, "lib", "node_modules"),
					prefixDir:      filepath.Clean(brew.Prefix),
					brewPrefix:     true,
				})
			}
		}
	}
	return out
}

func readPackageJSONVersion(pkgJSONPath string) string {
	data, ok := readBoundedRegularFile(pkgJSONPath, maxEcosystemJSONBytes)
	if !ok {
		return ""
	}
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return ""
	}
	return sanitizeVersion(doc.Version)
}

func isRegularNPMDir(pkgDir string) bool {
	info, err := os.Lstat(pkgDir)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir()
}

func walkNPMGlobalPackages(nodeModulesDir string, skipClaude bool, fn func(pkgName, pkgDir string) bool) {
	entries, err := os.ReadDir(nodeModulesDir)
	if err != nil {
		return
	}
	visit := func(pkgName, pkgDir string) bool {
		if isIgnoredNPMGlobalPkg(pkgName, skipClaude) || !isValidNPMPackageName(pkgName) || !isRegularNPMDir(pkgDir) {
			return true
		}
		return fn(pkgName, pkgDir)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(nodeModulesDir, name)
		if strings.HasPrefix(name, "@") {
			if !isRegularNPMDir(full) {
				continue
			}
			subEntries, err := os.ReadDir(full)
			if err != nil {
				continue
			}
			for _, se := range subEntries {
				if strings.HasPrefix(se.Name(), ".") {
					continue
				}
				if !visit(name+"/"+se.Name(), filepath.Join(full, se.Name())) {
					return
				}
			}
			continue
		}
		if !visit(name, full) {
			return
		}
	}
}

// hasAnyNPMGlobalPackage short-circuits npm-global detection without JSON-parsing every package.json.
func hasAnyNPMGlobalPackage(nodeModulesDir string, skipClaude bool) bool {
	found := false
	walkNPMGlobalPackages(nodeModulesDir, skipClaude, func(_, pkgDir string) bool {
		if st, err := os.Stat(filepath.Join(pkgDir, "package.json")); err == nil && st.Mode().IsRegular() {
			found = true
			return false
		}
		return true
	})
	return found
}

func readNPMGlobalVersions(nodeModulesDir string, skipClaude bool) map[string]string {
	out := make(map[string]string)
	walkNPMGlobalPackages(nodeModulesDir, skipClaude, func(pkgName, pkgDir string) bool {
		if ver := readPackageJSONVersion(filepath.Join(pkgDir, "package.json")); ver != "" {
			out[pkgName] = ver
		}
		return true
	})
	return out
}

// ReadNPMGlobalVersions scans a global node_modules directory in pure Go (zero forks)
// and returns installed user package versions, including scoped @scope/pkg packages,
// while skipping npm link symlinks, dot-prefixed entries, npm, corepack, and @anthropic-ai/claude-code.
func ReadNPMGlobalVersions(nodeModulesDir string) map[string]string {
	return readNPMGlobalVersions(nodeModulesDir, true)
}

func npmGlobalStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:              "npm-global",
		Name:            "npm global packages",
		ShortName:       "npm global",
		Lane:            state.LaneToolchains,
		Autonomy:        engine.AutonomyInteractiveOnly,
		AutoDiscovered:  true,
		DependsOn:       []string{"brew-upgrade", "brew-npm", "nvm", "fnm", "claude-code"},
		WaitForFormulae: []string{"node", "node@"},
		Detect: func(_ context.Context, r runner.Runner, cfg *config.Config) bool {
			for _, t := range npmGlobalTargets(r, cfg, brew) {
				if isUserWritableDir(t.nodeModulesDir) && hasAnyNPMGlobalPackage(t.nodeModulesDir, t.brewPrefix) {
					return true
				}
			}
			return false
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			targets := npmGlobalTargets(sc.Runner, sc.Config, brew)
			if len(targets) == 0 {
				sc.CheckedEmpty()
				sc.Note("npm not installed in user space")
				sc.SetHeadline("not installed")
				return
			}

			type activeTarget struct {
				target npmGlobalTarget
				before map[string]string
				pkgs   []string
			}
			var active []activeTarget
			totalPkgs := 0
			for _, t := range targets {
				if !isUserWritableDir(t.nodeModulesDir) {
					continue
				}
				before := readNPMGlobalVersions(t.nodeModulesDir, t.brewPrefix)
				pkgs := slices.Sorted(maps.Keys(before))
				if len(pkgs) == 0 {
					continue
				}
				active = append(active, activeTarget{target: t, before: before, pkgs: pkgs})
				totalPkgs += len(pkgs)
			}
			if len(active) == 0 {
				sc.OK("No user global npm packages installed")
				sc.SetHeadline("none installed")
				return
			}
			if sc.DryRun {
				sc.NotChecked()
				sc.SetHeadline(fmt.Sprintf("%s (dry-run)", plural(totalPkgs, "package", "packages")))
				return
			}

			_, hasCustomPrefixEnv, hasNPMRCPrefix := npmCustomPrefix()
			var updated []string
			currentCount := 0
			failedTargets := 0
			for _, act := range active {
				args := make([]string, 0, 3+len(act.pkgs))
				args = append(args, "update", "-g", "--")
				args = append(args, act.pkgs...)

				env := withPrependPath(sc.Runner, filepath.Dir(act.target.npmBin))
				if !act.target.customPrefix && hasNPMRCPrefix && act.target.prefixDir != "" {
					env = append(env, "NPM_CONFIG_PREFIX="+act.target.prefixDir)
				}
				spec := runner.CmdSpec{
					Name:         act.target.npmBin,
					Args:         args,
					Env:          env,
					Timeout:      180 * time.Second,
					DisableStall: true,
				}
				if !act.target.customPrefix && hasCustomPrefixEnv {
					spec.RemoveEnv = []string{"NPM_CONFIG_PREFIX", "npm_config_prefix"}
				}
				res := sc.RunMutation(ctx, spec)
				if res.ExitCode != 0 {
					failedTargets++
					reason := firstErrorLine(res.Output, res.ExitCode)
					sc.Warn("npm update -g failed: " + reason)
					if ctx.Err() == nil {
						sc.AddFailedPackage(state.FailedPackage{Kind: triage.KindOther, Name: "npm global packages", Reason: reason})
					}
					sc.AddFix("npm update -g -- " + strings.Join(act.pkgs, " "))
					continue
				}

				after := readNPMGlobalVersions(act.target.nodeModulesDir, act.target.brewPrefix)
				warnBlockedScripts(sc, res.Output, runner.ShellQuote(act.target.npmBin), act.target.nodeModulesDir,
					func(pkg string) bool { return act.before[pkg] != after[pkg] })
				u, c := diffPackageVersions(sc, "npm global", act.pkgs, act.before, after, nil)
				updated = append(updated, u...)
				currentCount += c
			}

			if failedTargets == len(active) {
				sc.SetHeadline("update failed")
				return
			}
			if len(updated) == 0 && currentCount == 0 && failedTargets == 0 {
				currentCount = totalPkgs
			}
			finishPkgUpdate(sc, "npm global", updated, currentCount, failedTargets)
		},
	}
}

func fnmVersionDirs() []string {
	var dirs []string
	if fnmDir := strings.TrimSpace(os.Getenv("FNM_DIR")); fnmDir != "" && filepath.IsAbs(fnmDir) {
		dirs = append(dirs, filepath.Join(fnmDir, "node-versions"))
	}
	if home := userHomeDir(); home != "" {
		dirs = append(dirs,
			filepath.Join(home, "Library", "Application Support", "fnm", "node-versions"),
			filepath.Join(home, ".local", "share", "fnm", "node-versions"),
			filepath.Join(home, ".fnm", "node-versions"),
		)
	}
	return dirs
}

// fnmGlobalPackages lists the user's global packages of one fnm Node version.
func fnmGlobalPackages(version string) []string {
	if !IsValidNodeVersion(version) {
		return nil
	}
	var out []string
	for _, d := range fnmVersionDirs() {
		out = append(out, globalNodePackages(filepath.Join(d, version, "installation", "lib", "node_modules"))...)
	}
	return out
}

func hasFNMNodeVersions() bool {
	for _, d := range fnmVersionDirs() {
		if hasNonHiddenSubdir(d) {
			return true
		}
	}
	return false
}

func parseFNMDefaultVersion(listOut string) string {
	var fallback string
	for _, rawLine := range strings.Split(listOut, "\n") {
		line := strings.TrimSpace(runner.CleanActivityLine(rawLine))
		if line == "" {
			continue
		}
		var ver string
		isDefault := false
		for _, f := range strings.Fields(line) {
			tok := strings.Trim(f, ",()")
			if tok == "default" {
				isDefault = true
			}
			if ver == "" && IsValidNodeVersion(tok) {
				ver = tok
			}
		}
		if isDefault && ver != "" {
			return ver
		}
		if ver != "" {
			fallback = ver
		}
	}
	return fallback
}

func resolveFNMCurrentVersion(ctx context.Context, r runner.Runner, fnmBin string) string {
	probe := func(command string, timeout time.Duration) string {
		res := r.Run(ctx, runner.CmdSpec{
			Name: fnmBin, Args: []string{command}, Env: nonInteractiveEnv(),
			Timeout: timeout, SeparateStreams: true,
		})
		if !probeSucceeded(res) {
			return ""
		}
		return res.Stdout
	}
	if cur := sanitizeVersion(probe("current", 15*time.Second)); IsValidNodeVersion(cur) {
		return cur
	}
	return parseFNMDefaultVersion(probe("list", 10*time.Second))
}

func fnmStep() *engine.Step {
	fnmHomeRelPaths := []string{"Library/Application Support/fnm/fnm", ".local/share/fnm/fnm", ".fnm/fnm"}
	return &engine.Step{
		ID:              "fnm",
		Name:            "Fast Node Manager (fnm)",
		ShortName:       "Node (fnm)",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"fnm"},
		Autonomy:        engine.AutonomyIdleOnly,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			_, ok := resolveUserToolBin(r, "fnm", fnmHomeRelPaths...)
			return ok && hasFNMNodeVersions()
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			fnmBin, ok := resolveUserToolBin(sc.Runner, "fnm", fnmHomeRelPaths...)
			if !ok {
				sc.CheckedEmpty()
				sc.Note("fnm not installed")
				sc.SetHeadline("not installed")
				return
			}

			channel := "lts"
			if sc.Config != nil && strings.TrimSpace(sc.Config.NodeChannel) != "" {
				channel = sc.Config.NodeChannel
			}

			before := resolveFNMCurrentVersion(ctx, sc.Runner, fnmBin)
			if aborted, captive := sc.NetworkAborted(); aborted {
				reason := offlineReason(captive)
				sc.MarkIncomplete()
				sc.MarkNetworkError()
				if before != "" {
					sc.Warn(fmt.Sprintf("Skipped Node (fnm) release check (%s); left on %s", reason, before))
					sc.SetHeadline(reason + ", on " + before)
				} else {
					sc.Warn(fmt.Sprintf("Skipped Node (fnm) release check (%s)", reason))
					sc.SetHeadline(reason)
				}
				return
			}
			target, ok := FetchLatestNodeVersion(ctx, sc.Feeds, channel)
			if !ok {
				target = ""
			}

			if sc.DryRun {
				if target == "" {
					sc.MarkIncomplete()
					sc.Warn("Couldn't check Node releases for fnm")
					sc.SetHeadline("release list unavailable")
					return
				}
				if before == "" {
					sc.MarkIncomplete()
					sc.Warn("Couldn't determine the installed Node version for fnm")
					sc.SetHeadline("current version unknown")
					return
				}
				if before != target {
					sc.AddPendingUpdates(1)
					sc.OK(fmt.Sprintf("Node %s -> %s available via fnm (dry-run)", before, target))
					sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", before, target))
					return
				}
				sc.OK(fmt.Sprintf("Node %s default via fnm (dry-run)", before))
				sc.SetHeadline(before + " (dry-run)")
				return
			}

			if sc.SafeMode && (sc.Config == nil || !sc.Config.Schedule.AutoApplyMajor) {
				if before == "" {
					sc.Note("Deferred Node (fnm) update in safe-apply: current Node version unknown (cannot verify major version)")
					sc.SetHeadline("deferred (current version unknown)")
					return
				}
				if target == "" {
					sc.Note("Deferred Node (fnm) update in safe-apply: release index unreachable (cannot verify major version)")
					sc.SetHeadline("deferred (major check unavailable)")
					return
				}
				if state.IsMajorBump(before, target) {
					sc.Note(fmt.Sprintf("Deferred major Node bump %s -> %s in safe-apply", before, target))
					sc.SetHeadline(fmt.Sprintf("%s -> %s deferred (major)", before, target))
					return
				}
			}
			if before != "" && target != "" && before == target {
				sc.OK(fmt.Sprintf("Node %s already latest via fnm", before))
				sc.AddCurrent("Node (fnm)", before)
				sc.SetHeadline(fmt.Sprintf("%s (%s, current)", before, channel))
				return
			}

			installFlag := "--lts"
			if channel == "current" {
				installFlag = "--latest"
			}
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{
				Name:         fnmBin,
				Args:         []string{"install", installFlag},
				Env:          nonInteractiveEnv(),
				Timeout:      300 * time.Second,
				DisableStall: true,
			})
			if res.ExitCode != 0 {
				sc.Warn("fnm install failed: " + firstErrorLine(res.Output, res.ExitCode))
				sc.AddFix("fnm install " + installFlag)
				sc.SetHeadline("install failed")
				return
			}
			if !IsValidNodeVersion(target) {
				for _, rawLine := range strings.Split(strings.ReplaceAll(res.Output, "\r", "\n"), "\n") {
					line := runner.CleanActivityLine(rawLine)
					if m := reNodeVerInLine.FindString(line); IsValidNodeVersion(m) {
						target = m
						break
					}
				}
			}

			// fnm default is always an explicit version and fnm cannot move global
			// packages, so it only moves when nothing would be left behind.
			if IsValidNodeVersion(target) && before != "" && before != target {
				have := fnmGlobalPackages(target)
				lost := slices.DeleteFunc(fnmGlobalPackages(before), func(n string) bool { return slices.Contains(have, n) })
				if len(lost) > 0 {
					sc.Note(fmt.Sprintf("Installed Node %s; default stays on %s because global packages would be left behind: %s",
						target, before, strings.Join(lost, ", ")))
					sc.OK("Node (fnm) default left on " + before)
					sc.AddCurrent("Node (fnm)", before)
					sc.SetHeadline(fmt.Sprintf("%s installed; default kept on %s", target, before))
					return
				}
			}

			defaultSet := false
			if IsValidNodeVersion(target) {
				defRes := sc.RunCmd(ctx, runner.CmdSpec{Name: fnmBin, Args: []string{"default", target}, Env: nonInteractiveEnv(), Timeout: 15 * time.Second})
				if defRes.ExitCode != 0 {
					sc.Warn("fnm default failed: " + firstErrorLine(defRes.Output, defRes.ExitCode))
					sc.AddFix("fnm default " + target)
					sc.SetHeadline(fmt.Sprintf("installed %s, default failed", target))
					return
				}
				defaultSet = true
			}

			afterCur := probeToolVersion(ctx, sc.Runner, fnmBin, nil, "current")
			if strings.EqualFold(afterCur, "none") || strings.EqualFold(afterCur, "system") {
				afterCur = ""
			}
			after := before
			switch {
			case IsValidNodeVersion(afterCur) && afterCur != before:
				after = afterCur
			case defaultSet && IsValidNodeVersion(target):
				after = target
			case IsValidNodeVersion(afterCur):
				after = afterCur
			case IsValidNodeVersion(target):
				after = target
			}

			if before != "" && after != "" && before != after {
				sc.OK(fmt.Sprintf("Node (fnm) %s -> %s", before, after))
				sc.AddChange(state.Change{Group: "Node (fnm)", Old: before, New: after})
				sc.SetHeadline(fmt.Sprintf("%s -> %s (%s)", before, after, channel))
			} else if before == "" && after != "" {
				sc.OK("Node (fnm) " + after)
				sc.AddChange(state.Change{Group: "Node (fnm)", Old: "none", New: after})
				sc.SetHeadline(fmt.Sprintf("%s (%s)", after, channel))
			} else {
				v := fallbackStr(after, before)
				inst := fallbackStr(v, "installed")
				sc.OK("Node (fnm) current (" + inst + ")")
				sc.AddCurrent("Node (fnm)", inst)
				sc.SetHeadline(fallbackStr(v, "current") + " (current)")
			}
		},
	}
}

func voltaHome() string { return envOrHomeDir("VOLTA_HOME", ".volta") }

func walkVoltaPackageJSONs(voltaDir string, fn func(path string) bool) {
	if strings.TrimSpace(voltaDir) == "" {
		return
	}
	pkgsDir := filepath.Join(voltaDir, "tools", "user", "packages")
	entries, err := os.ReadDir(pkgsDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		nm := e.Name()
		if strings.HasPrefix(nm, ".") {
			continue
		}
		if !e.IsDir() {
			if strings.HasSuffix(nm, ".json") && !fn(filepath.Join(pkgsDir, nm)) {
				return
			}
			continue
		}
		if !strings.HasPrefix(nm, "@") {
			continue
		}
		subEntries, err := os.ReadDir(filepath.Join(pkgsDir, nm))
		if err != nil {
			continue
		}
		for _, se := range subEntries {
			if se.IsDir() || strings.HasPrefix(se.Name(), ".") || !strings.HasSuffix(se.Name(), ".json") {
				continue
			}
			if !fn(filepath.Join(pkgsDir, nm, se.Name())) {
				return
			}
		}
	}
}

func hasVoltaUserPackages(voltaDir string) bool {
	found := false
	walkVoltaPackageJSONs(voltaDir, func(_ string) bool {
		found = true
		return false
	})
	return found
}

// ReadVoltaUserPackages parses Volta user-installed package manifests under
// <voltaDir>/tools/user/packages/*.json (including scoped @scope/*.json),
// filtering package names strictly through isValidNPMPackageName.
func ReadVoltaUserPackages(voltaDir string) map[string]string {
	out := make(map[string]string)
	walkVoltaPackageJSONs(voltaDir, func(path string) bool {
		data, ok := readBoundedRegularFile(path, maxEcosystemJSONBytes)
		if !ok {
			return true
		}
		var doc struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		}
		if json.Unmarshal(data, &doc) != nil {
			return true
		}
		if name := strings.TrimSpace(doc.Name); isValidNPMPackageName(name) {
			out[name] = sanitizeVersion(doc.Version)
		}
		return true
	})
	return out
}

func voltaStep() *engine.Step {
	return &engine.Step{
		ID:              "volta",
		Name:            "Volta global tools",
		ShortName:       "Volta",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"volta"},
		Autonomy:        engine.AutonomyInteractiveOnly,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			_, ok := resolveUserToolBin(r, "volta", ".volta/bin/volta")
			return ok && hasVoltaUserPackages(voltaHome())
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			voltaBin, ok := resolveUserToolBin(sc.Runner, "volta", ".volta/bin/volta")
			if !ok {
				sc.CheckedEmpty()
				sc.Note("volta not installed")
				sc.SetHeadline("not installed")
				return
			}
			vHome := voltaHome()
			before := ReadVoltaUserPackages(vHome)
			names := slices.Sorted(maps.Keys(before))
			if len(names) == 0 {
				sc.OK("No Volta global packages installed")
				sc.SetHeadline("none installed")
				return
			}
			if sc.DryRun {
				sc.NotChecked()
				sc.SetHeadline(fmt.Sprintf("%s (dry-run)", plural(len(names), "package", "packages")))
				return
			}

			voltaEnv := withPrependPath(sc.Runner, filepath.Dir(voltaBin))
			failedSet := make(map[string]bool)
			var failed []string
			for _, pkg := range names {
				if ctx.Err() != nil {
					break
				}
				if !isValidNPMPackageName(pkg) {
					continue
				}
				sc.SetActivity("updating " + pkg + "...")
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         voltaBin,
					Args:         []string{"install", "--", pkg + "@latest"},
					Env:          voltaEnv,
					Timeout:      180 * time.Second,
					DisableStall: true,
				})
				if res.ExitCode != 0 {
					failedSet[pkg] = true
					failed = append(failed, pkg)
					sc.Warn(fmt.Sprintf("volta install %s@latest failed: %s", pkg, firstErrorLine(res.Output, res.ExitCode)))
					sc.AddFix("volta install -- " + pkg + "@latest")
				}
			}

			after := ReadVoltaUserPackages(vHome)
			updated, currentCount := diffPackageVersions(sc, "Volta", names, before, after, failedSet)
			finishPkgUpdate(sc, "Volta", updated, currentCount, len(failed))
		},
	}
}

func finishPkgUpdate(sc *engine.StepContext, label string, updated []string, currentCount, failedCount int) {
	var parts []string
	if len(updated) > 0 {
		sc.OK(fmt.Sprintf("%s: %s updated", label, plural(len(updated), "package", "packages")))
		if len(updated) <= 2 && failedCount == 0 {
			parts = append(parts, strings.Join(updated, ", "))
		} else {
			parts = append(parts, fmt.Sprintf("%s updated", plural(len(updated), "package", "packages")))
		}
	} else if currentCount > 0 {
		sc.OK(fmt.Sprintf("%s: %s current", label, plural(currentCount, "package", "packages")))
		parts = append(parts, fmt.Sprintf("%d current", currentCount))
	}
	if failedCount > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failedCount))
	}
	sc.SetHeadline(strings.Join(parts, " · "))
}

func diffPackageVersions(sc *engine.StepContext, group string, names []string, before, after map[string]string, skip map[string]bool) ([]string, int) {
	var updated []string
	currentCount := 0
	for _, pkg := range names {
		if skip != nil && skip[pkg] {
			continue
		}
		oldV, newV := before[pkg], after[pkg]
		if oldV != "" && newV != "" && oldV != newV {
			sc.AddChange(state.Change{Group: group, Name: pkg, Old: oldV, New: newV})
			updated = append(updated, fmt.Sprintf("%s %s -> %s", pkg, oldV, newV))
		} else {
			sc.AddCurrent(pkg, fallbackStr(newV, oldV))
			currentCount++
		}
	}
	return updated, currentCount
}

func summarizeToolList(names []string, limit int) string {
	if len(names) <= limit || limit <= 0 {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s +%d more", strings.Join(names[:limit], ", "), len(names)-limit)
}
