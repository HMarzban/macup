package providers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func userHomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// expandHomePath expands leading ~, ~/, $HOME/, or ${HOME}/ against userHomeDir().
func expandHomePath(p string) string {
	home := userHomeDir()
	if home == "" || !filepath.IsAbs(home) {
		return p
	}
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, strings.TrimPrefix(p, "~/"))
	case strings.HasPrefix(p, "${HOME}/"):
		return filepath.Join(home, strings.TrimPrefix(p, "${HOME}/"))
	case strings.HasPrefix(p, "$HOME/"):
		return filepath.Join(home, strings.TrimPrefix(p, "$HOME/"))
	default:
		return p
	}
}

func envOrHomeDir(envKey string, homeParts ...string) string {
	if envKey != "" {
		if d := strings.TrimSpace(os.Getenv(envKey)); d != "" && filepath.IsAbs(d) {
			return filepath.Clean(d)
		}
	}
	if home := userHomeDir(); home != "" && filepath.IsAbs(home) {
		return filepath.Join(append([]string{home}, homeParts...)...)
	}
	return ""
}

func xdgOrHomeDir(envKey, xdgKey string, xdgParts []string, homeParts ...string) string {
	if envKey != "" {
		if d := strings.TrimSpace(os.Getenv(envKey)); d != "" && filepath.IsAbs(d) {
			return filepath.Clean(d)
		}
	}
	if xdgKey != "" {
		if xdg := strings.TrimSpace(os.Getenv(xdgKey)); xdg != "" && filepath.IsAbs(xdg) {
			return filepath.Join(append([]string{filepath.Clean(xdg)}, xdgParts...)...)
		}
	}
	return envOrHomeDir("", homeParts...)
}

func rbenvRoot() string   { return envOrHomeDir("RBENV_ROOT", ".rbenv") }
func asdfDataDir() string { return envOrHomeDir("ASDF_DATA_DIR", ".asdf") }
func miseDataDir() string {
	return xdgOrHomeDir("MISE_DATA_DIR", "XDG_DATA_HOME", []string{"mise"}, ".local", "share", "mise")
}

func versionManagerShimPaths(bin string, includeRbenv bool) []string {
	var paths []string
	if includeRbenv {
		if root := rbenvRoot(); root != "" {
			paths = append(paths, filepath.Join(root, "shims", bin))
		}
		paths = append(paths, ".rbenv/shims/"+bin)
	}
	if ad := asdfDataDir(); ad != "" {
		paths = append(paths, filepath.Join(ad, "shims", bin))
	}
	paths = append(paths, ".asdf/shims/"+bin)
	if md := miseDataDir(); md != "" {
		paths = append(paths, filepath.Join(md, "shims", bin))
	}
	paths = append(paths, ".local/share/mise/shims/"+bin)
	return paths
}

func isDashedTableSep(line string) bool {
	dashes := 0
	for _, r := range line {
		switch r {
		case '-':
			dashes++
		case ' ':
		default:
			return false
		}
	}
	return dashes >= 3
}

var reToolSemver = regexp.MustCompile(`\bv?\d+\.\d+(?:\.\d+)?(?:(?:a|b|rc)\d+|[-+][A-Za-z0-9.]+)?\b`)

func probeToolOutput(ctx context.Context, r runner.Runner, bin string, env []string, timeout time.Duration, args ...string) string {
	if env == nil {
		env = nonInteractiveEnv()
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return r.Run(ctx, runner.CmdSpec{
		Name:    bin,
		Args:    args,
		Env:     env,
		Timeout: timeout,
	}).Output
}

func probeToolVersion(ctx context.Context, r runner.Runner, bin string, env []string, args ...string) string {
	if len(args) == 0 {
		args = []string{"--version"}
	}
	return sanitizeVersion(probeToolOutput(ctx, r, bin, env, 15*time.Second, args...))
}

func extractToolVersion(raw string) string {
	clean := sanitizeVersion(raw)
	if clean == "" {
		return ""
	}
	if m := reToolSemver.FindString(clean); m != "" {
		return strings.TrimPrefix(m, "v")
	}
	return clean
}

type selfUpdateSpec struct {
	id                string
	name              string
	shortName         string
	binName           string
	homeRel           []string
	group             string
	changeName        string
	dependsOn         []string
	waitForFormulae   []string
	autonomy          engine.Autonomy
	versionArgs       []string            // default ["--version"]
	parseVersion      func(string) string // default extractToolVersion
	updateArgs        []string
	extraEnv          []string
	fixCmd            string
	timeout           time.Duration
	disableStall      bool
	caskTokens        []string
	skipExternalCheck bool
	skipVersionProbe  bool
	extraGuard        func(runner.Runner) (ok bool, note, headline string)
}

func probeSelfUpdateVersion(ctx context.Context, r runner.Runner, cmdBin string, cfg selfUpdateSpec) string {
	vArgs := cfg.versionArgs
	if len(vArgs) == 0 {
		vArgs = []string{"--version"}
	}
	parse := cfg.parseVersion
	if parse == nil {
		parse = extractToolVersion
	}
	return parse(probeToolOutput(ctx, r, cmdBin, nonInteractiveEnv(cfg.extraEnv...), 10*time.Second, vArgs...))
}

func runVersionedSelfUpdate(ctx context.Context, sc *engine.StepContext, cmdBin, before string, cfg selfUpdateSpec) string {
	res := sc.RunCmdSmart(ctx, runner.CmdSpec{
		Name:         cmdBin,
		Args:         cfg.updateArgs,
		Env:          nonInteractiveEnv(cfg.extraEnv...),
		Timeout:      cfg.timeout,
		DisableStall: cfg.disableStall,
	})
	after := probeSelfUpdateVersion(ctx, sc.Runner, cmdBin, cfg)
	group := fallbackStr(cfg.group, cfg.shortName)
	if res.ExitCode == 0 {
		if before != "" && after != "" && before != after {
			sc.OK(fmt.Sprintf("%s %s -> %s", cfg.shortName, before, after))
			sc.AddChange(state.Change{Group: group, Name: cfg.changeName, Old: before, New: after})
			return fmt.Sprintf("%s -> %s", before, after)
		}
		v := fallbackStr(fallbackStr(after, before), "current")
		sc.OK(fmt.Sprintf("%s already latest (%s)", cfg.shortName, v))
		sc.AddCurrent(group, v)
		return v + " (latest)"
	}
	sc.Warn(fmt.Sprintf("%s failed: %s", cfg.fixCmd, firstErrorLine(res.Output, res.ExitCode)))
	sc.AddFix(cfg.fixCmd)
	return "update failed, on " + fallbackStr(before, "?")
}

func standaloneSelfUpdateStep(brew *BrewEnv, cfg selfUpdateSpec) *engine.Step {
	return &engine.Step{
		ID:              cfg.id,
		Name:            cfg.name,
		ShortName:       cfg.shortName,
		Lane:            state.LaneToolchains,
		DependsOn:       cfg.dependsOn,
		WaitForFormulae: cfg.waitForFormulae,
		Autonomy:        cfg.autonomy,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			p, ok := resolveUserToolBin(r, cfg.binName, cfg.homeRel...)
			if !ok {
				return false
			}
			if !cfg.skipExternalCheck && (isBrewManagedBinary(p, brew, cfg.caskTokens...) || isManagedByToolWrapper(p)) {
				return false
			}
			if cfg.extraGuard != nil {
				if guardOK, _, _ := cfg.extraGuard(r); !guardOK {
					return false
				}
			}
			return true
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			cmdBin, resolvedPath, ok := resolveSafeToolCmd(sc.Runner, cfg.binName, cfg.homeRel...)
			if !ok {
				sc.Note(cfg.shortName + " not installed")
				sc.SetHeadline("not installed")
				return
			}
			if !cfg.skipExternalCheck && (isBrewManagedBinary(resolvedPath, brew, cfg.caskTokens...) || isManagedByToolWrapper(resolvedPath)) {
				sc.Note(cfg.shortName + " managed externally; skipping self update")
				sc.SetHeadline("managed externally")
				return
			}
			if cfg.extraGuard != nil {
				if guardOK, note, hl := cfg.extraGuard(sc.Runner); !guardOK {
					sc.Note(note)
					sc.SetHeadline(hl)
					return
				}
			}
			if cfg.skipVersionProbe {
				if sc.DryRun {
					sc.OK(cfg.shortName + " detected (dry-run)")
					sc.SetHeadline("detected (dry-run)")
					return
				}
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         cmdBin,
					Args:         cfg.updateArgs,
					Env:          nonInteractiveEnv(cfg.extraEnv...),
					Timeout:      cfg.timeout,
					DisableStall: cfg.disableStall,
				})
				if res.ExitCode == 0 {
					sc.OK(cfg.shortName + " upgraded")
					sc.SetHeadline("upgraded")
				} else {
					sc.Warn(cfg.fixCmd + " failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix(cfg.fixCmd)
					sc.SetHeadline("upgrade failed")
				}
				return
			}
			before := probeSelfUpdateVersion(ctx, sc.Runner, cmdBin, cfg)
			if sc.DryRun {
				v := fallbackStr(before, "installed")
				sc.OK(cfg.shortName + " " + v + " (dry-run)")
				sc.SetHeadline(v + " (dry-run)")
				return
			}
			sc.SetHeadline(runVersionedSelfUpdate(ctx, sc, cmdBin, before, cfg))
		},
	}
}

func discoverGitRootAndPlugins(root string) []string {
	if root == "" || isSystemOrSIPPath(root) {
		return nil
	}
	seen := make(map[string]bool)
	var repos []string
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		seen[root] = true
		repos = append(repos, root)
	}
	var plugins []string
	if entries, err := os.ReadDir(filepath.Join(root, "plugins")); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			cand := filepath.Join(root, "plugins", e.Name())
			if _, err := os.Stat(filepath.Join(cand, ".git")); err == nil && !seen[cand] {
				seen[cand] = true
				plugins = append(plugins, cand)
			}
		}
	}
	sort.Strings(plugins)
	return append(repos, plugins...)
}

func formatGitPullHeadline(noun string, pu, pc, fn int) string {
	pl := noun + "s"
	var parts []string
	if pu > 0 {
		parts = append(parts, plural(pu, noun, pl)+" updated")
	}
	if pc > 0 {
		parts = append(parts, plural(pc, noun, pl)+" current")
	}
	if fn > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", fn))
	}
	return strings.Join(parts, " · ")
}

func gitManagerStep(id, name, shortName string, waitFor []string, rootFn func() string) *engine.Step {
	return &engine.Step{
		ID:              id,
		Name:            name,
		ShortName:       shortName,
		Lane:            state.LaneToolchains,
		WaitForFormulae: waitFor,
		Autonomy:        engine.AutonomySafe,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			return hasUsableGit(r) && len(discoverGitRootAndPlugins(rootFn())) > 0
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			repos := discoverGitRootAndPlugins(rootFn())
			if len(repos) == 0 {
				sc.Note("No git-backed " + shortName + " repos found")
				sc.SetHeadline("none installed")
				return
			}
			if sc.DryRun {
				sc.OK(fmt.Sprintf("%s detected (dry-run)", plural(len(repos), shortName+" git repo", shortName+" git repos")))
				sc.SetHeadline(fmt.Sprintf("%s (dry-run)", plural(len(repos), "repo", "repos")))
				return
			}
			pu, pc, fn := pullGitReposParallel(ctx, sc, shortName, repos)
			sc.SetHeadline(formatGitPullHeadline("repo", pu, pc, fn))
		},
	}
}

func ensurePrimedSudo(ctx context.Context, sc *engine.StepContext) bool {
	if sc.Sudo != nil && sc.Sudo.IsTTY() {
		sc.Sudo.RefreshIfNeeded(ctx, os.Stdout)
	}
	return os.Geteuid() == 0 || (sc.Sudo != nil && sc.Sudo.Valid())
}

func sudoNonInteractiveSpec(bin string, timeout time.Duration, disableStall bool, env []string, args ...string) runner.CmdSpec {
	if os.Geteuid() == 0 {
		return runner.CmdSpec{
			Name:         bin,
			Args:         args,
			Env:          env,
			Timeout:      timeout,
			DisableStall: disableStall,
		}
	}
	sudoArgs := make([]string, 0, 3+len(args))
	sudoArgs = append(sudoArgs, "-n", "--", bin)
	sudoArgs = append(sudoArgs, args...)
	return runner.CmdSpec{
		Name:         "/usr/bin/sudo",
		Args:         sudoArgs,
		Env:          env,
		Timeout:      timeout,
		DisableStall: disableStall,
	}
}

func effectiveContainerCLI(r runner.Runner) string {
	if cli := DetectDockerRuntime(r).CLI; cli != "" {
		return cli
	}
	return "docker"
}

func nvmCmdSpec(nvmDir, nvmSh, script string, timeout time.Duration, extraArgs ...string) runner.CmdSpec {
	args := make([]string, 0, 5+len(extraArgs))
	args = append(args, "-c", `export NVM_DIR="$1"; . "$2" --no-use; `+script, "_", nvmDir, nvmSh)
	args = append(args, extraArgs...)
	return runner.CmdSpec{
		Name:    "/bin/bash",
		Args:    args,
		Env:     nonInteractiveEnv(),
		Timeout: timeout,
	}
}

func resolveNVMDefaultWithFallback(ctx context.Context, r runner.Runner, nvmDir, safeNvmSh string, timeout time.Duration) string {
	if ver := ResolveNVMDefaultVersion(nvmDir); ver != "" {
		return ver
	}
	if safeNvmSh == "" {
		var ok bool
		safeNvmSh, ok = resolveSafeNVMScript(filepath.Join(nvmDir, "nvm.sh"), nvmDir)
		if !ok {
			return ""
		}
	}
	ver := lastNonEmptyLine(r.Run(ctx, nvmCmdSpec(nvmDir, safeNvmSh, "nvm version default", timeout)).Output)
	if ver == "N/A" {
		return ""
	}
	return ver
}
