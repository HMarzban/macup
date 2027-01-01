package providers

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func nvmStep() *engine.Step {
	return &engine.Step{
		ID:        "nvm",
		Name:      "Node via nvm",
		ShortName: "Node (nvm)",
		Lane:      state.LaneToolchains,
		Autonomy:  engine.AutonomyIdleOnly,
		Run:       runNVM,
	}
}

func runNVM(ctx context.Context, sc *engine.StepContext) {
	nvmDir := sc.Config.NVMDir
	nvmSh := filepath.Join(nvmDir, "nvm.sh")
	if _, err := os.Stat(nvmSh); err != nil {
		sc.CheckedEmpty()
		sc.Note("nvm not found at " + nvmDir)
		sc.SetHeadline("not installed")
		return
	}
	safeNvmSh, okSafe := resolveSafeNVMScript(nvmSh, nvmDir)
	if !okSafe {
		sc.MarkIncomplete()
		sc.Warn("Refused to source unsafe nvm.sh (must be user-owned regular file or Homebrew Cellar symlink): " + nvmSh)
		sc.SetHeadline("unsafe nvm.sh")
		return
	}
	nvmSh = safeNvmSh

	nvmCmd := func(script string, timeout time.Duration, extraArgs ...string) runner.Result {
		return sc.RunCmd(ctx, nvmCmdSpec(nvmDir, nvmSh, script, timeout, extraArgs...))
	}
	nvmNetCmd := func(script string, timeout time.Duration, extraArgs ...string) runner.Result {
		spec := nvmCmdSpec(nvmDir, nvmSh, script, timeout, extraArgs...)
		spec.DisableStall = true
		return sc.RunCmdSmart(ctx, spec)
	}

	channelAlias := "lts/*"
	remoteCmd := "nvm version-remote --lts"
	if sc.Config.NodeChannel == "current" {
		channelAlias = "node"
		remoteCmd = "nvm version-remote node"
	}

	before := ResolveNVMDefaultVersion(nvmDir)
	if aborted, captive := sc.NetworkAborted(); aborted {
		reason := offlineReason(captive)
		sc.MarkIncomplete()
		sc.MarkNetworkError()
		if before != "" {
			sc.Warn(fmt.Sprintf("Skipped Node release check (%s); nvm left on %s", reason, before))
			sc.SetHeadline(reason + ", on " + before)
		} else {
			sc.Warn(fmt.Sprintf("Skipped Node release check (%s); nvm left as is", reason))
			sc.SetHeadline(reason)
		}
		return
	}

	// Fast path (~150ms HTTP + ETag): avoid spawning bash + sourcing nvm.sh just to check versions!
	target, ok := FetchLatestNodeVersion(ctx, sc.Feeds, sc.Config.NodeChannel)
	if !ok || target == "" {
		spec := nvmCmdSpec(nvmDir, nvmSh, remoteCmd, 30*time.Second)
		spec.SeparateStreams = true
		res := sc.Runner.Run(ctx, spec)
		target = lastNonEmptyLine(res.Stdout)
		ok = probeSucceeded(res)
	}
	if !ok || !IsValidNodeVersion(target) {
		sc.MarkIncomplete()
		sc.Warn("Couldn't reach Node release list (offline?); nvm left as is")
		sc.SetHeadline("release list unreachable")
		return
	}

	if before == "" {
		before = resolveNVMDefaultWithFallback(ctx, sc.Runner, nvmDir, nvmSh, 15*time.Second)
	}

	// The default alias is the user's choice. macup only rewrites it when there
	// is none, when it already is the configured channel, or to widen lts/* to
	// the "current" channel. Any other default moves only if nvm itself would
	// resolve it to the new release.
	alias := readTrimmed(filepath.Join(nvmDir, "alias", "default"))
	rewrite := alias == "" || alias == channelAlias || (alias == "lts/*" && channelAlias == "node")
	follows := true
	switch {
	case before == target:
	case rewrite:
		follows = before == "" || CompareSemver(target, before) > 0
	default:
		installed := listInstalledNVMVersions(nvmDir)
		if !slices.Contains(installed, target) {
			installed = append(installed, target)
			slices.SortFunc(installed, CompareSemver)
		}
		follows = resolveNVMAlias(nvmDir, alias, installed, 0) == target
	}
	if !follows {
		msg := fmt.Sprintf("Node default is pinned to %s (%s); %s is available and was not installed", alias, fallbackStr(before, "not installed"), target)
		sc.Note(msg)
		sc.OK("Node default left on " + alias)
		if before != "" {
			sc.AddCurrent("Node (nvm)", before)
		}
		sc.SetHeadline(fmt.Sprintf("%s (default pinned to %s)", fallbackStr(before, alias), alias))
		pruneNVM(sc, nvmCmd, before)
		return
	}

	if sc.DryRun {
		if before == target {
			sc.OK(fmt.Sprintf("Node %s already default", target))
			sc.SetHeadline(target + " (current)")
		} else {
			sc.AddPendingUpdates(1)
			sc.OK(fmt.Sprintf("Node %s -> %s available", fallbackStr(before, "none"), target))
			sc.SetHeadline(fmt.Sprintf("%s -> %s (dry-run)", fallbackStr(before, "none"), target))
		}
		return
	}

	// Switching an installed version is as much a major change as installing one.
	if before != target && sc.SafeMode && !sc.Config.Schedule.AutoApplyMajor && state.IsMajorBump(before, target) {
		sc.Note(fmt.Sprintf("Deferred major Node bump %s -> %s in safe-apply", before, target))
		sc.OK("Node left on " + before)
		sc.SetHeadline(fmt.Sprintf("%s -> %s deferred (major)", before, target))
		return
	}

	hasTarget := NVMHasVersion(nvmDir, target)
	if !hasTarget {
		hasTarget = sc.Runner.Run(ctx, nvmCmdSpec(nvmDir, nvmSh, `nvm ls "$3"`, 15*time.Second, target)).ExitCode == 0
	}

	if hasTarget && before == target {
		localNPM := ReadLocalNPMVersion(nvmDir, target)
		if ab, _ := sc.NetworkAborted(); !ab {
			if latestNPM, npmOK := FetchLatestNPMVersion(ctx, sc.Feeds); npmOK && localNPM != "" && localNPM == latestNPM {
				sc.OK(fmt.Sprintf("Node %s (default) and npm %s already latest", target, localNPM))
				sc.AddCurrent("Node (nvm)", target)
				sc.AddCurrent("npm (nvm)", localNPM)
				sc.SetHeadline(fmt.Sprintf("%s (%s, default) · npm %s", target, sc.Config.NodeChannel, localNPM))
				pruneNVM(sc, nvmCmd, target)
				return
			}
		}
	}

	if hasTarget {
		sc.OK(fmt.Sprintf("Node %s already installed", target))
	} else {
		res := nvmNetCmd(`nvm install "$3"`, 300*time.Second, target)
		if res.ExitCode != 0 {
			sc.Fail(fmt.Sprintf("nvm install %s failed", target))
			sc.AddFix("nvm install " + target)
			sc.SetHeadline(fmt.Sprintf("nvm install %s failed", target))
			return
		}
		sc.OK("Installed Node " + target)
	}

	switching := before != target
	if switching && before != "" {
		if missing := carryNVMGlobals(sc, nvmNetCmd, before, target); len(missing) > 0 {
			// Keep the old default: its command-line tools still work there.
			now := ResolveNVMDefaultVersion(nvmDir)
			sc.Warn(fmt.Sprintf("Global packages not carried from Node %s to %s: %s (default is %s)",
				before, target, strings.Join(missing, ", "), fallbackStr(now, before)))
			sc.AddFix(fmt.Sprintf("nvm use %s && nvm reinstall-packages %s", target, before))
			sc.SetHeadline(fmt.Sprintf("%s installed; default not switched (globals missing)", target))
			return
		}
	}

	hl := fmt.Sprintf("%s (%s, default)", target, sc.Config.NodeChannel)
	if switching {
		if rewrite {
			if res := nvmCmd(`nvm alias default "$3"`, 15*time.Second, channelAlias); res.ExitCode != 0 {
				sc.Fail("Couldn't set nvm default to " + channelAlias)
				sc.SetHeadline("couldn't set default")
				return
			}
		}
		sc.OK("nvm default -> " + target)
		sc.AddChange(state.Change{Group: "Node (nvm)", Old: fallbackStr(before, "none"), New: target})
		if before != "" {
			hl = before + " -> " + hl
		}
	} else {
		sc.AddCurrent("Node (nvm)", target)
	}
	hl += updateNVMNpm(ctx, sc, nvmNetCmd, target)

	pruneNVM(sc, nvmCmd, target)
	sc.SetHeadline(hl)
}

// updateNVMNpm updates the npm bundled with the default Node and returns the
// headline suffix.
func updateNVMNpm(ctx context.Context, sc *engine.StepContext, nvmNetCmd func(string, time.Duration, ...string) runner.Result, target string) string {
	// Check npm version via fast HTTP before spawning `nvm install-latest-npm`.
	localNPM := ReadLocalNPMVersion(sc.Config.NVMDir, target)
	var latestNPM string
	var npmOK bool
	if ab, _ := sc.NetworkAborted(); !ab {
		latestNPM, npmOK = FetchLatestNPMVersion(ctx, sc.Feeds)
	}
	if localNPM != "" && npmOK && localNPM == latestNPM {
		sc.OK(fmt.Sprintf("npm for Node %s is %s (latest)", target, localNPM))
		sc.AddCurrent("npm (nvm)", localNPM)
		return " · npm " + localNPM
	}
	if holdsMajors(sc) && (localNPM == "" || !npmOK) {
		noteUncheckedMajors(sc, "nvm npm", "nvm use "+target+" && nvm install-latest-npm")
		return ""
	}
	if holdsMajors(sc) && crossesMajor(localNPM, latestNPM) {
		noteHeldMajors(sc, "npm", "nvm use "+target+" && nvm install-latest-npm", []string{localNPM + " -> " + latestNPM})
		sc.AddCurrent("npm (nvm)", localNPM)
		return " · npm " + localNPM
	}
	// Prepend target nvm Node bin dir to PATH so Homebrew's /opt/homebrew/bin/npm
	// never shadows nvm's own npm during `nvm install-latest-npm`!
	const npmScript = `nvm use "$3" >/dev/null && export PATH="$NVM_DIR/versions/node/$3/bin:$PATH" && hash -r && npm0=$(npm -v 2>/dev/null) && echo "MACUP_NPM0=$npm0" && nvm install-latest-npm && npm1=$(npm -v 2>/dev/null) && echo "MACUP_NPM1=$npm1"`
	res := nvmNetCmd(npmScript, 180*time.Second, target)
	npm0 := extractKV(res.Output, "MACUP_NPM0=")
	npm1 := extractKV(res.Output, "MACUP_NPM1=")
	if res.ExitCode != 0 || npm1 == "" {
		sc.Warn("Couldn't update npm inside nvm's Node " + target)
		sc.AddFix("nvm use " + target + " && nvm install-latest-npm")
		return ""
	}
	sc.OK(fmt.Sprintf("npm for Node %s is %s", target, npm1))
	if npm0 != "" && npm0 != npm1 {
		sc.AddChange(state.Change{Group: "npm (nvm)", Old: npm0, New: npm1})
		return fmt.Sprintf(" · npm %s -> %s", npm0, npm1)
	}
	sc.AddCurrent("npm (nvm)", npm1)
	return " · npm " + npm1
}

// nvmGlobalPackages lists the user's global packages of one installed Node,
// leaving out the npm and corepack that ship with it.
func nvmGlobalPackages(nvmDir, version string) []string {
	return globalNodePackages(filepath.Join(nvmDir, "versions", "node", version, "lib", "node_modules"))
}

func globalNodePackages(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == "npm" || name == "corepack" || strings.HasPrefix(name, "."):
		case strings.HasPrefix(name, "@"):
			scoped, _ := os.ReadDir(filepath.Join(root, name))
			for _, s := range scoped {
				if !strings.HasPrefix(s.Name(), ".") {
					out = append(out, name+"/"+s.Name())
				}
			}
		default:
			out = append(out, name)
		}
	}
	return out
}

func missingGlobals(nvmDir, from, to string) []string {
	return without(nvmGlobalPackages(nvmDir, from), nvmGlobalPackages(nvmDir, to))
}

// without removes the names found in have, reusing the storage of names.
func without(names, have []string) []string {
	return slices.DeleteFunc(names, func(n string) bool { return slices.Contains(have, n) })
}

// carryNVMGlobals reinstalls from's global packages into to and returns the
// ones that are still missing afterwards.
func carryNVMGlobals(sc *engine.StepContext, nvmNetCmd func(string, time.Duration, ...string) runner.Result, from, to string) []string {
	nvmDir := sc.Config.NVMDir
	missing := missingGlobals(nvmDir, from, to)
	if len(missing) == 0 {
		return nil
	}
	sc.SetActivity(fmt.Sprintf("reinstalling global packages for Node %s…", to))
	res := nvmNetCmd(`nvm use "$3" >/dev/null && export PATH="$NVM_DIR/versions/node/$3/bin:$PATH" && hash -r && nvm reinstall-packages "$4"`, 600*time.Second, to, from)
	warnBlockedScripts(sc, res.Output, "nvm use "+to+" && npm",
		filepath.Join(nvmDir, "versions", "node", to, "lib", "node_modules"),
		func(string) bool { return true })
	if still := missingGlobals(nvmDir, from, to); len(still) > 0 {
		return still
	}
	sc.Note(fmt.Sprintf("Carried %s from Node %s to %s: %s",
		plural(len(missing), "global package", "global packages"), from, to, strings.Join(missing, ", ")))
	return nil
}

func pruneNVM(sc *engine.StepContext, nvmCmd func(string, time.Duration, ...string) runner.Result, keep string) {
	if sc.DryRun {
		return
	}
	// Detect (and optionally prune) superseded patch Node versions within same major.
	pruneable := FindSupersededNvmVersions(sc.Config.NVMDir, keep)
	if len(pruneable) == 0 {
		return
	}
	if !sc.Config.NvmPruneOld {
		sc.AddDetail(fmt.Sprintf("%s installed (%s); set nvm_prune_old = true in config.toml to auto-prune", plural(len(pruneable), "superseded nvm patch version", "superseded nvm patch versions"), strings.Join(pruneable, ", ")))
		return
	}
	var pruned []string
	for _, ver := range pruneable {
		if !IsValidNodeVersion(ver) {
			continue
		}
		if r := nvmCmd(`nvm uninstall "$3"`, 30*time.Second, ver); r.ExitCode == 0 {
			pruned = append(pruned, ver)
		}
	}
	if len(pruned) > 0 {
		sc.AddDetail(fmt.Sprintf("Pruned %s: %s", plural(len(pruned), "superseded nvm patch version", "superseded nvm patch versions"), strings.Join(pruned, ", ")))
	}
}

// namedNVMVersions is every installed version that an nvm alias or ~/.nvmrc
// resolves to.
func namedNVMVersions(nvmDir string, installed []string) map[string]bool {
	named := map[string]bool{}
	add := func(spec string) {
		if v := resolveNVMAlias(nvmDir, spec, installed, 0); v != "" {
			named[v] = true
		}
	}
	_ = filepath.WalkDir(filepath.Join(nvmDir, "alias"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			add(readTrimmed(p))
		}
		return nil
	})
	if home := userHomeDir(); home != "" {
		add(readTrimmed(filepath.Join(home, ".nvmrc")))
	}
	return named
}

// FindSupersededNvmVersions returns older patch/minor installs within any major
// line that are safe to remove: not the active version, not named by an alias,
// and without global packages the line's newest install lacks.
func FindSupersededNvmVersions(nvmDir, keepVer string) []string {
	entries, err := os.ReadDir(filepath.Join(nvmDir, "versions", "node"))
	if err != nil {
		return nil
	}
	byMajor := make(map[string][]string)
	var installed []string
	for _, e := range entries {
		if !e.IsDir() || !IsValidNodeVersion(e.Name()) {
			continue
		}
		major := strings.SplitN(strings.TrimPrefix(e.Name(), "v"), ".", 2)[0]
		byMajor[major] = append(byMajor[major], e.Name())
		installed = append(installed, e.Name())
	}
	slices.SortFunc(installed, CompareSemver)
	named := namedNVMVersions(nvmDir, installed)
	var old []string
	for _, vers := range byMajor {
		if len(vers) <= 1 {
			continue
		}
		slices.SortFunc(vers, CompareSemver)
		newest := vers[len(vers)-1]
		for _, v := range vers[:len(vers)-1] {
			if v != keepVer && !named[v] && len(missingGlobals(nvmDir, v, newest)) == 0 {
				old = append(old, v)
			}
		}
	}
	sort.Strings(old)
	return old
}
