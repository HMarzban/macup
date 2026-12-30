package providers

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var (
	// Matches `Upgraded Python 3.12 from 3.12.8 to 3.12.9` or `Upgraded Python 3.12 3.12.8 -> 3.12.9`.
	reUVPythonNamed = regexp.MustCompile("(?i)upgraded\\s+(?:python\\s+)?([0-9]+\\.[0-9]+)\\s+(?:from\\s+)?v?(\\d+\\.\\d+\\.\\d+[A-Za-z0-9.+-]*)\\s+(?:->|\u2192|to)\\s+v?(\\d+\\.\\d+\\.\\d+[A-Za-z0-9.+-]*)")
	// Matches `Upgraded cpython-3.12.8-macos-aarch64-none to cpython-3.12.9-macos-aarch64-none`.
	reUVPythonCPython = regexp.MustCompile("(?i)(?:upgraded|updated)\\s+cpython-(\\d+\\.\\d+\\.\\d+)\\S*\\s+(?:->|\u2192|to)\\s+(?:cpython-)?(\\d+\\.\\d+\\.\\d+)")
	// Matches `Upgraded Python 3.12.8 -> 3.12.9` or `Upgraded 3.12.8 to 3.12.9`.
	reUVPythonPlain = regexp.MustCompile("(?i)(?:upgraded|updated)\\s+(?:python\\s+)?v?(\\d+\\.\\d+\\.\\d+[A-Za-z0-9.+-]*)\\s*(?:->|\u2192|to)\\s*v?(\\d+\\.\\d+\\.\\d+[A-Za-z0-9.+-]*)")
	// Matches real `uv python upgrade` output: `Installed Python 3.10.22 in 4.79s` or `+ cpython-3.10.22-macos-aarch64-none`.
	reUVPythonInstalled = regexp.MustCompile(`(?i)(?:^installed\s+python\s+v?(\d+\.\d+\.\d+[A-Za-z0-9.+]*)|^\+\s*cpython-(\d+\.\d+\.\d+)(?:-|$))`)
	reUVPythonDirVer    = regexp.MustCompile(`^(cpython|pypy)-(\d+\.\d+)\.(\d+[A-Za-z0-9.+]*)-`)
)

func pythonEcosystemSteps(brew *BrewEnv) []*engine.Step {
	return []*engine.Step{
		uvPythonStep(brew),
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:              "poetry",
			name:            "Poetry (standalone)",
			shortName:       "Poetry",
			binName:         "poetry",
			homeRel:         []string{".local/bin/poetry"},
			group:           "Poetry",
			waitForFormulae: []string{"poetry", "python@"},
			autonomy:        engine.AutonomyIdleOnly,
			updateArgs:      []string{"self", "update", "--no-interaction"},
			extraEnv:        []string{"PIP_NO_INPUT=1"},
			fixCmd:          "poetry self update",
			timeout:         180 * time.Second,
			disableStall:    true,
		}),
		standaloneSelfUpdateStep(brew, selfUpdateSpec{
			id:              "pdm",
			name:            "PDM (standalone)",
			shortName:       "PDM",
			binName:         "pdm",
			homeRel:         []string{".local/bin/pdm"},
			group:           "PDM",
			waitForFormulae: []string{"pdm", "python@"},
			autonomy:        engine.AutonomyIdleOnly,
			updateArgs:      []string{"--non-interactive", "self", "update"},
			extraEnv:        []string{"PDM_NON_INTERACTIVE=1", "PIP_NO_INPUT=1"},
			fixCmd:          "pdm --non-interactive self update",
			timeout:         180 * time.Second,
			disableStall:    true,
		}),
		pixiStep(brew),
		condaStep(brew),
		pyenvStep(),
	}
}

func uvPythonInstallDir() string {
	return xdgOrHomeDir("UV_PYTHON_INSTALL_DIR", "XDG_DATA_HOME", []string{"uv", "python"}, ".local", "share", "uv", "python")
}

func parseUVPythonDirEntry(name string) (label, ver string, ok bool) {
	m := reUVPythonDirVer.FindStringSubmatch(name)
	if len(m) != 4 {
		return "", "", false
	}
	label = "Python " + m[2]
	if m[1] == "pypy" {
		label = "PyPy " + m[2]
	}
	patch := m[3]
	if idx := strings.Index(strings.ToLower(patch), "+freethreaded"); idx >= 0 {
		label += "+freethreaded"
		patch = patch[:idx] + patch[idx+len("+freethreaded"):]
	}
	return label, m[2] + "." + patch, true
}

// readUVManagedPythons snapshots each managed Python minor line (e.g. "Python 3.10" or
// "Python 3.13+freethreaded") to its highest installed patch version directly from disk.
func readUVManagedPythons(pyDir string) map[string]string {
	entries, err := os.ReadDir(pyDir)
	if err != nil {
		return nil
	}
	out := make(map[string]string)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		targetName := name
		if e.Type()&os.ModeSymlink != 0 {
			if target, err := os.Readlink(filepath.Join(pyDir, name)); err == nil && target != "" {
				targetName = filepath.Base(target)
			}
		}
		label, ver, ok := parseUVPythonDirEntry(targetName)
		if !ok {
			continue
		}
		if cur, exists := out[label]; !exists || CompareSemver(cur, ver) < 0 {
			out[label] = ver
		}
	}
	return out
}

func findSupersededUVPythonDirs(pyDir string) []string {
	entries, err := os.ReadDir(pyDir)
	if err != nil {
		return nil
	}
	type item struct {
		dirName string
		label   string
		ver     string
	}
	var all []item
	maxByLabel := make(map[string]string)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		label, ver, ok := parseUVPythonDirEntry(name)
		if !ok {
			continue
		}
		all = append(all, item{dirName: name, label: label, ver: ver})
		if cur, exists := maxByLabel[label]; !exists || CompareSemver(cur, ver) < 0 {
			maxByLabel[label] = ver
		}
	}
	var superseded []string
	for _, it := range all {
		if CompareSemver(it.ver, maxByLabel[it.label]) < 0 {
			superseded = append(superseded, it.dirName)
		}
	}
	sort.Strings(superseded)
	return superseded
}

// ParseUVPythonUpgrades parses `uv python upgrade` output into structured version changes.
func ParseUVPythonUpgrades(out string) []state.Change {
	var changes []state.Change
	seen := make(map[string]bool)
	seenNew := make(map[string]bool)
	add := func(name, oldV, newV string) {
		oldV = sanitizeVersion(oldV)
		newV = sanitizeVersion(newV)
		if newV == "" || oldV == newV {
			return
		}
		key := name + "\x00" + oldV + "\x00" + newV
		if seen[key] {
			return
		}
		seen[key] = true
		seenNew[newV] = true
		changes = append(changes, state.Change{Group: "uv Python", Name: name, Old: oldV, New: newV})
	}

	var installedOnly []string
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(runner.CleanActivityLine(rawLine))
		if line == "" {
			continue
		}
		if m := reUVPythonNamed.FindStringSubmatch(line); len(m) == 4 {
			add("Python "+m[1], m[2], m[3])
		} else if m := reUVPythonCPython.FindStringSubmatch(line); len(m) == 3 {
			add("Python", m[1], m[2])
		} else if m := reUVPythonPlain.FindStringSubmatch(line); len(m) == 3 {
			add("Python", m[1], m[2])
		} else if m := reUVPythonInstalled.FindStringSubmatch(line); len(m) == 3 {
			v := fallbackStr(m[1], m[2])
			if v != "" {
				installedOnly = append(installedOnly, v)
			}
		}
	}
	for _, v := range installedOnly {
		v = sanitizeVersion(v)
		if v == "" || seenNew[v] {
			continue
		}
		seenNew[v] = true
		minor := v
		if parts := strings.Split(v, "."); len(parts) >= 2 {
			minor = parts[0] + "." + parts[1]
		}
		changes = append(changes, state.Change{
			Group:   "uv Python",
			Name:    "Python " + minor,
			New:     v,
			Display: fmt.Sprintf("Python %s -> %s", minor, v),
		})
	}
	return changes
}

func uvPythonStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:              "uv-python",
		Name:            "uv self & managed Pythons",
		ShortName:       "uv Python",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"uv"},
		Autonomy:        engine.AutonomyIdleOnly,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			p, ok := resolveUserToolBin(r, "uv", ".local/bin/uv", ".cargo/bin/uv")
			if !ok {
				return false
			}
			standalone := !isBrewManagedBinary(p, brew) && !isManagedByToolWrapper(p)
			return standalone || hasNonHiddenSubdir(uvPythonInstallDir())
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			uvBin, ok := resolveUserToolBin(sc.Runner, "uv", ".local/bin/uv", ".cargo/bin/uv")
			if !ok {
				sc.CheckedEmpty()
				sc.Note("uv not installed")
				sc.SetHeadline("not installed")
				return
			}
			standalone := !isBrewManagedBinary(uvBin, brew) && !isManagedByToolWrapper(uvBin)
			hasPythons := hasNonHiddenSubdir(uvPythonInstallDir())
			if !standalone && !hasPythons {
				sc.OK("uv managed externally; no managed Pythons")
				sc.SetHeadline("managed externally")
				return
			}

			before := extractToolVersion(probeToolOutput(ctx, sc.Runner, uvBin, nil, 10*time.Second, "--version"))
			if sc.DryRun {
				var parts []string
				if standalone {
					parts = append(parts, "uv "+fallbackStr(before, "standalone"))
				} else if before != "" {
					parts = append(parts, "uv "+before+" (external)")
				}
				if hasPythons {
					parts = append(parts, "managed Pythons present")
				}
				summary := strings.Join(parts, " · ")
				sc.NotChecked()
				sc.SetHeadline(summary + " (dry-run)")
				return
			}

			var parts []string
			if standalone {
				hl := runVersionedSelfUpdate(ctx, sc, uvBin, before, selfUpdateSpec{
					shortName:    "uv",
					group:        "uv",
					changeName:   "uv",
					updateArgs:   []string{"self", "update"},
					fixCmd:       "uv self update",
					timeout:      120 * time.Second,
					disableStall: true,
				})
				parts = append(parts, "uv "+hl)
			}

			if hasPythons {
				pyDir := uvPythonInstallDir()
				beforePythons := readUVManagedPythons(pyDir)
				res := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         uvBin,
					Args:         []string{"python", "upgrade"},
					Env:          nonInteractiveEnv(),
					Timeout:      300 * time.Second,
					DisableStall: true,
				})
				if res.ExitCode == 0 {
					afterPythons := readUVManagedPythons(pyDir)
					var changes []state.Change
					for _, k := range slices.Sorted(maps.Keys(afterPythons)) {
						newV := afterPythons[k]
						oldV := beforePythons[k]
						if oldV != "" && newV != "" && oldV != newV {
							changes = append(changes, state.Change{Group: "uv Python", Name: k, Old: oldV, New: newV})
						}
					}
					if len(changes) == 0 {
						changes = ParseUVPythonUpgrades(res.Output)
					}
					for _, ch := range changes {
						sc.AddChange(ch)
					}
					if len(changes) > 0 {
						sc.OK(fmt.Sprintf("uv Python: %s upgraded", plural(len(changes), "version", "versions")))
						parts = append(parts, fmt.Sprintf("%s upgraded", plural(len(changes), "Python", "Pythons")))
					} else {
						sc.OK("uv managed Pythons current")
						sc.AddCurrent("uv Python", "all current")
						parts = append(parts, "Pythons current")
					}
					if superseded := findSupersededUVPythonDirs(pyDir); len(superseded) > 0 {
						sc.AddDetail(fmt.Sprintf("Superseded uv Python patch dirs still on disk (%d): %s", len(superseded), summarizeToolList(superseded, 5)))
					}
				} else {
					low := strings.ToLower(res.Output)
					if strings.Contains(low, "unrecognized subcommand") ||
						strings.Contains(low, "unexpected argument 'upgrade'") ||
						strings.Contains(low, "no such subcommand") {
						sc.Note("uv python upgrade requires uv 0.8+; skipping managed Python upgrade on older uv")
						parts = append(parts, "uv <0.8 (python upgrade unsupported)")
					} else {
						sc.Warn("uv python upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
						sc.AddFix("uv python upgrade")
						parts = append(parts, "Python upgrade failed")
					}
				}
			}

			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}

func pixiHome() string { return envOrHomeDir("PIXI_HOME", ".pixi") }

func hasPixiGlobals(homeDir string) bool {
	if strings.TrimSpace(homeDir) == "" {
		return false
	}
	if hasNonHiddenSubdir(filepath.Join(homeDir, "envs")) {
		return true
	}
	if st, err := os.Stat(filepath.Join(homeDir, "manifests", "pixi-global.toml")); err == nil && !st.IsDir() {
		return true
	}
	return false
}

func pixiStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:              "pixi",
		Name:            "Pixi & global tools",
		ShortName:       "Pixi",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"pixi"},
		Autonomy:        engine.AutonomyInteractiveOnly,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			p, ok := resolveUserToolBin(r, "pixi", ".pixi/bin/pixi")
			if !ok {
				return false
			}
			standalone := !isBrewManagedBinary(p, brew) && !isManagedByToolWrapper(p)
			return standalone || hasPixiGlobals(pixiHome())
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			pixiBin, ok := resolveUserToolBin(sc.Runner, "pixi", ".pixi/bin/pixi")
			if !ok {
				sc.CheckedEmpty()
				sc.Note("Pixi not installed")
				sc.SetHeadline("not installed")
				return
			}
			standalone := !isBrewManagedBinary(pixiBin, brew) && !isManagedByToolWrapper(pixiBin)
			hasGlobals := hasPixiGlobals(pixiHome())
			if !standalone && !hasGlobals {
				sc.OK("Pixi managed externally; no global envs")
				sc.SetHeadline("managed externally")
				return
			}

			before := extractToolVersion(probeToolOutput(ctx, sc.Runner, pixiBin, nil, 10*time.Second, "--version"))
			if sc.DryRun {
				parts := []string{"pixi " + fallbackStr(before, "installed")}
				if hasGlobals {
					parts = append(parts, "global envs present")
				}
				summary := strings.Join(parts, " · ")
				sc.NotChecked()
				sc.SetHeadline(summary + " (dry-run)")
				return
			}

			var parts []string
			if standalone {
				hl := runVersionedSelfUpdate(ctx, sc, pixiBin, before, selfUpdateSpec{
					shortName:    "Pixi",
					group:        "Pixi",
					updateArgs:   []string{"self-update", "--no-release-note"},
					fixCmd:       "pixi self-update",
					timeout:      180 * time.Second,
					disableStall: true,
				})
				parts = append(parts, "pixi "+hl)
			}
			if hasGlobals {
				gres := sc.RunCmdSmart(ctx, runner.CmdSpec{
					Name:         pixiBin,
					Args:         []string{"global", "update"},
					Env:          nonInteractiveEnv(),
					Timeout:      300 * time.Second,
					DisableStall: true,
				})
				fixGlobal := "pixi global update"
				if gres.ExitCode != 0 {
					low := strings.ToLower(gres.Output)
					if strings.Contains(low, "unrecognized subcommand") ||
						strings.Contains(low, "unexpected argument") ||
						strings.Contains(low, "no such subcommand") {
						fixGlobal = "pixi global upgrade-all"
						gres = sc.RunCmdSmart(ctx, runner.CmdSpec{
							Name:         pixiBin,
							Args:         []string{"global", "upgrade-all"},
							Env:          nonInteractiveEnv(),
							Timeout:      300 * time.Second,
							DisableStall: true,
						})
					}
				}
				if gres.ExitCode == 0 {
					sc.OK("Pixi global tools updated")
					parts = append(parts, "globals updated")
				} else {
					sc.Warn(fixGlobal + " failed: " + firstErrorLine(gres.Output, gres.ExitCode))
					sc.AddFix(fixGlobal)
					parts = append(parts, "globals failed")
				}
			}

			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}

type condaInstall struct {
	tool    string // "mamba" | "conda"
	binPath string
	prefix  string
	pkgsDir string
}

func validateCondaInstall(tool, binPath string, requireWritablePkgs bool) (condaInstall, bool) {
	if binPath == "" || isSystemOrSIPPath(binPath) {
		return condaInstall{}, false
	}
	paths := resolvedAndRawPaths(binPath)
	if len(paths) == 0 {
		return condaInstall{}, false
	}
	binDir := filepath.Dir(paths[len(paths)-1])
	prefix := binDir
	if base := filepath.Base(binDir); base == "bin" || base == "condabin" {
		prefix = filepath.Dir(binDir)
	}
	if !isUserWritableDir(prefix) {
		return condaInstall{}, false
	}
	if st, err := os.Stat(filepath.Join(prefix, "conda-meta")); err != nil || !st.IsDir() {
		return condaInstall{}, false
	}
	pkgsDir := filepath.Join(prefix, "pkgs")
	if requireWritablePkgs && (!isUserWritableDir(binDir) || !isUserWritableDir(pkgsDir)) {
		return condaInstall{}, false
	}
	return condaInstall{tool: tool, binPath: binPath, prefix: prefix, pkgsDir: pkgsDir}, true
}

func hasCondaPkgInMeta(prefix string) bool {
	entries, err := os.ReadDir(filepath.Join(prefix, "conda-meta"))
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasPrefix(name, "conda-") && strings.HasSuffix(name, ".json") &&
			len(name) > len("conda-") && name[len("conda-")] >= '0' && name[len("conda-")] <= '9' {
			return true
		}
	}
	return false
}

func detectCondaInstall(r runner.Runner, brew *BrewEnv, requireWritablePkgs bool) (condaInstall, bool) {
	mambaPaths := []string{
		"miniforge3/bin/mamba",
		"mambaforge/bin/mamba",
		"/opt/homebrew/Caskroom/miniforge/base/bin/mamba",
		"/usr/local/Caskroom/miniforge/base/bin/mamba",
	}
	condaPaths := []string{
		"miniconda3/bin/conda",
		"anaconda3/bin/conda",
		"opt/miniconda3/bin/conda",
		"opt/anaconda3/bin/conda",
		"miniforge3/bin/conda",
		"mambaforge/bin/conda",
		"/opt/homebrew/Caskroom/miniforge/base/bin/conda",
		"/opt/homebrew/Caskroom/miniconda/base/bin/conda",
		"/usr/local/Caskroom/miniforge/base/bin/conda",
		"/usr/local/Caskroom/miniconda/base/bin/conda",
	}
	if brew != nil && strings.TrimSpace(brew.Prefix) != "" {
		mambaPaths = append(mambaPaths, filepath.Join(brew.Prefix, "Caskroom", "miniforge", "base", "bin", "mamba"))
		condaPaths = append(condaPaths,
			filepath.Join(brew.Prefix, "Caskroom", "miniforge", "base", "bin", "conda"),
			filepath.Join(brew.Prefix, "Caskroom", "miniconda", "base", "bin", "conda"),
		)
	}
	home := userHomeDir()
	for _, entry := range []struct {
		tool  string
		paths []string
	}{
		{"mamba", mambaPaths},
		{"conda", condaPaths},
	} {
		if r != nil {
			if p, err := r.LookPath(entry.tool); err == nil && p != "" {
				if inst, ok := validateCondaInstall(entry.tool, p, requireWritablePkgs); ok {
					return inst, true
				}
			}
		}
		for _, rel := range entry.paths {
			cand := rel
			if !filepath.IsAbs(cand) {
				if home == "" || !filepath.IsAbs(home) {
					continue
				}
				cand = filepath.Join(home, filepath.FromSlash(rel))
			}
			if !isExecutableRegularFile(cand) {
				continue
			}
			if inst, ok := validateCondaInstall(entry.tool, cand, requireWritablePkgs); ok {
				return inst, true
			}
		}
	}
	return condaInstall{}, false
}

func condaStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:             "conda",
		Name:           "Conda / Mamba (base)",
		ShortName:      "Conda",
		Lane:           state.LaneToolchains,
		Autonomy:       engine.AutonomyInteractiveOnly,
		AutoDiscovered: true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			_, ok := detectCondaInstall(r, brew, false)
			return ok
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			inst, ok := detectCondaInstall(sc.Runner, brew, false)
			if !ok {
				sc.CheckedEmpty()
				sc.Note("conda/mamba not found in a user-writable prefix")
				sc.SetHeadline("not installed")
				return
			}

			condaEnv := append(withPrependPath(sc.Runner, filepath.Dir(inst.binPath)),
				"CONDA_ALWAYS_YES=true",
				"MAMBA_ROOT_PREFIX="+inst.prefix,
			)

			before := extractToolVersion(probeToolOutput(ctx, sc.Runner, inst.binPath, condaEnv, 15*time.Second, "--version"))
			if sc.DryRun {
				msg := fmt.Sprintf("%s %s (dry-run)", inst.tool, fallbackStr(before, "installed"))
				sc.NotChecked()
				sc.SetHeadline(msg)
				return
			}

			args := []string{"update", "--name", "base", "--yes", "--quiet", "conda"}
			if inst.tool == "mamba" {
				if hasCondaPkgInMeta(inst.prefix) {
					args = []string{"update", "--name", "base", "--yes", "--quiet", "mamba", "conda"}
				} else {
					args = []string{"update", "--name", "base", "--yes", "--quiet", "mamba"}
				}
			}
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{
				Name:         inst.binPath,
				Args:         args,
				Env:          condaEnv,
				Timeout:      300 * time.Second,
				DisableStall: true,
			})
			after := extractToolVersion(probeToolOutput(ctx, sc.Runner, inst.binPath, condaEnv, 15*time.Second, "--version"))

			if res.ExitCode != 0 {
				sc.Warn(fmt.Sprintf("%s base update failed: %s", inst.tool, firstErrorLine(res.Output, res.ExitCode)))
				sc.AddFix(inst.tool + " " + strings.Join(args, " "))
				sc.SetHeadline("update failed, on " + fallbackStr(before, "?"))
				return
			}
			if before != "" && after != "" && before != after {
				sc.OK(fmt.Sprintf("%s %s -> %s", inst.tool, before, after))
				sc.AddChange(state.Change{Group: "Conda", Name: inst.tool, Old: before, New: after})
				sc.SetHeadline(fmt.Sprintf("%s %s -> %s", inst.tool, before, after))
				return
			}
			v := fallbackStr(fallbackStr(after, before), "current")
			sc.OK(fmt.Sprintf("%s base current (%s)", inst.tool, v))
			sc.AddCurrent(inst.tool, v)
			sc.SetHeadline(fmt.Sprintf("%s %s (current)", inst.tool, v))
		},
	}
}

func pyenvRoot() string { return envOrHomeDir("PYENV_ROOT", ".pyenv") }

func pyenvStep() *engine.Step {
	return gitManagerStep("pyenv", "pyenv & plugins", "pyenv", []string{"pyenv", "git"}, pyenvRoot)
}
