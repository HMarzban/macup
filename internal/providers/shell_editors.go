package providers

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// readGitShortHEAD resolves the 7-char HEAD commit hash directly from .git/HEAD and
// .git/refs or .git/packed-refs in <0.1ms (zero git subprocess forks).
func readGitShortHEAD(dir string) string {
	gitDir := filepath.Join(dir, ".git")
	if st, err := os.Stat(gitDir); err != nil {
		return ""
	} else if !st.IsDir() {
		// Handle worktrees/submodules where .git is a file containing "gitdir: ...".
		raw := readTrimmed(gitDir)
		if after, ok := strings.CutPrefix(raw, "gitdir:"); ok {
			p := strings.TrimSpace(after)
			if !filepath.IsAbs(p) {
				p = filepath.Join(dir, p)
			}
			gitDir = p
		}
	}
	head := readTrimmed(filepath.Join(gitDir, "HEAD"))
	if head == "" {
		return ""
	}
	sha := head
	if ref, ok := strings.CutPrefix(head, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		sha = readTrimmed(filepath.Join(gitDir, filepath.FromSlash(ref)))
		if sha == "" {
			sha = lookupPackedRef(filepath.Join(gitDir, "packed-refs"), ref)
		}
	}
	sha = strings.TrimSpace(sha)
	if len(sha) < 7 {
		return ""
	}
	return sha[:7]
}

func lookupPackedRef(packedPath, ref string) string {
	data, ok := readBoundedRegularFile(packedPath, 2*1024*1024)
	if !ok {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		f := strings.Fields(line)
		if len(f) >= 2 && f[1] == ref {
			return f[0]
		}
	}
	return ""
}

func gitShortHEAD(ctx context.Context, r runner.Runner, dir string) string {
	if h := readGitShortHEAD(dir); h != "" {
		return h
	}
	return firstLine(r.Run(ctx, runner.CmdSpec{
		Name: "git", Args: []string{"-C", dir, "rev-parse", "--short", "HEAD"}, Timeout: 5 * time.Second,
	}).Output)
}

func hasOhMyFish(home string) bool {
	if home == "" {
		return false
	}
	stDir, err := os.Stat(filepath.Join(home, ".local", "share", "omf"))
	if err != nil || !stDir.IsDir() {
		return false
	}
	stConf, err := os.Stat(filepath.Join(home, ".config", "fish", "conf.d", "omf.fish"))
	return err == nil && !stConf.IsDir()
}

type shellPluginTool struct {
	bin        string
	label      string
	short      string
	args       []string
	failPrefix string
	fixCmd     string
	present    func(home string) bool
}

func hasHomePath(parts ...string) func(string) bool {
	return func(home string) bool {
		if home == "" {
			return false
		}
		_, err := os.Stat(filepath.Join(append([]string{home}, parts...)...))
		return err == nil
	}
}

var shellPluginTools = []shellPluginTool{
	{
		bin: "antidote", label: "antidote", short: "antidote",
		args: []string{"update"}, failPrefix: "antidote update", fixCmd: "antidote update",
		present: hasHomePath(".zsh_plugins.txt"),
	},
	{
		bin: "sheldon", label: "sheldon", short: "sheldon",
		args: []string{"lock", "--update"}, failPrefix: "sheldon lock --update", fixCmd: "sheldon lock --update",
		present: hasHomePath(".config", "sheldon", "plugins.toml"),
	},
	{
		bin: "fish", label: "fisher", short: "fisher",
		args: []string{"-c", "fisher update"}, failPrefix: "fisher update", fixCmd: `fish -c "fisher update"`,
		present: hasHomePath(".config", "fish", "fish_plugins"),
	},
	{
		bin: "fish", label: "oh-my-fish", short: "omf",
		args: []string{"-c", "omf update"}, failPrefix: "omf update", fixCmd: `fish -c "omf update"`,
		present: hasOhMyFish,
	},
}

func runShellPluginTool(ctx context.Context, sc *engine.StepContext, t shellPluginTool, home string) (bool, string) {
	if _, err := sc.Runner.LookPath(t.bin); err != nil || !t.present(home) {
		return false, ""
	}
	if sc.DryRun {
		sc.OK(t.label + " detected (dry-run)")
		return true, t.short + " (dry-run)"
	}
	res := sc.RunCmdSmart(ctx, runner.CmdSpec{Name: t.bin, Args: t.args, Env: nonInteractiveEnv(), Timeout: 90 * time.Second})
	if res.ExitCode == 0 {
		sc.OK(t.label + " plugins updated")
		return true, t.short + " updated"
	}
	sc.Warn(t.failPrefix + " failed: " + firstErrorLine(res.Output, res.ExitCode))
	sc.AddFix(t.fixCmd)
	return true, t.short + " failed"
}

func hasAnyShellPluginManager(r runner.Runner, cfg *config.Config) bool {
	if !cfg.UpdateOMZ {
		return false
	}
	home, _ := os.UserHomeDir()
	if hasUsableGit(r) {
		if _, err := os.Stat(filepath.Join(cfg.ZSHDir, ".git")); err == nil {
			return true
		}
		if home != "" {
			if _, err := os.Stat(filepath.Join(home, ".zprezto", ".git")); err == nil {
				return true
			}
		}
	}
	if home == "" {
		return false
	}
	for _, t := range shellPluginTools {
		if _, err := r.LookPath(t.bin); err == nil && t.present(home) {
			return true
		}
	}
	return false
}

func shellPluginsStep() *engine.Step {
	return &engine.Step{
		ID:              "shell-plugins",
		Name:            "Shell plugins (zsh / fish)",
		ShortName:       "Shell plugins",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"git", "fish", "antidote", "sheldon"},
		Autonomy:        engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateOMZ {
				sc.Note("Skipped (update_omz = false)")
				sc.SetHeadline("skipped")
				return
			}
			home, _ := os.UserHomeDir()
			usableGit := hasUsableGit(sc.Runner)
			var parts []string
			foundAny := false

			// 1. oh-my-zsh + git-backed custom plugins/themes.
			zshDir := sc.Config.ZSHDir
			if usableGit {
				if _, err := os.Stat(filepath.Join(zshDir, ".git")); err == nil {
					foundAny = true
					before := gitShortHEAD(ctx, sc.Runner, zshDir)
					if sc.DryRun {
						sc.OK("oh-my-zsh at " + before + " (dry-run)")
						parts = append(parts, "oh-my-zsh "+before)
					} else {
						upgradeSh := filepath.Join(zshDir, "tools", "upgrade.sh")
						if !isSafeUserScript(upgradeSh) {
							sc.Warn("Refused to execute unsafe oh-my-zsh upgrade.sh: " + upgradeSh)
							parts = append(parts, "oh-my-zsh unsafe script")
						} else {
							res := sc.RunCmdSmart(ctx, runner.CmdSpec{
								Name:    "/bin/zsh",
								Args:    []string{"-f", upgradeSh},
								Env:     nonInteractiveEnv("ZSH=" + zshDir),
								Timeout: 90 * time.Second,
							})
							after := gitShortHEAD(ctx, sc.Runner, zshDir)
							if res.ExitCode == 0 {
								sc.OK("oh-my-zsh at " + after)
								if before != "" && after != "" && before != after {
									sc.AddChange(state.Change{Group: "oh-my-zsh", Old: before, New: after})
									parts = append(parts, fmt.Sprintf("oh-my-zsh %s -> %s", before, after))
								} else {
									sc.AddCurrent("oh-my-zsh", after)
									parts = append(parts, fmt.Sprintf("oh-my-zsh %s", after))
								}
							} else {
								sc.Warn("oh-my-zsh upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
								sc.AddFix("omz update")
								parts = append(parts, "oh-my-zsh failed")
							}
						}
					}

					var repos []string
					for _, pat := range []string{
						filepath.Join(zshDir, "custom", "plugins", "*"),
						filepath.Join(zshDir, "custom", "themes", "*"),
					} {
						matches, _ := filepath.Glob(pat)
						for _, m := range matches {
							if _, err := os.Stat(filepath.Join(m, ".git")); err == nil {
								repos = append(repos, m)
							}
						}
					}
					if len(repos) > 0 && !sc.DryRun {
						pu, pc, fn := pullGitReposParallel(ctx, sc, "oh-my-zsh", repos)
						if pu > 0 {
							pc = 0
						}
						if hl := formatGitPullHeadline("plugin", pu, pc, fn); hl != "" {
							parts = append(parts, hl)
						}
					}
				}
			}

			// 2. Prezto (~/.zprezto/.git) + antidote + sheldon + fisher + oh-my-fish.
			if home != "" {
				preztoDir := filepath.Join(home, ".zprezto")
				if usableGit {
					if _, err := os.Stat(filepath.Join(preztoDir, ".git")); err == nil {
						foundAny = true
						if sc.DryRun {
							before := gitShortHEAD(ctx, sc.Runner, preztoDir)
							sc.OK("Prezto at " + fallbackStr(before, "installed") + " (dry-run)")
							parts = append(parts, "prezto "+fallbackStr(before, "(dry-run)"))
						} else {
							pu, pc, fn := pullGitReposParallel(ctx, sc, "Prezto", []string{preztoDir})
							if pu > 0 {
								parts = append(parts, "prezto updated")
							} else if pc > 0 {
								parts = append(parts, "prezto current")
							}
							if fn > 0 {
								parts = append(parts, "prezto failed")
							}
						}
					}
				}

				for _, t := range shellPluginTools {
					if ok, part := runShellPluginTool(ctx, sc, t, home); ok {
						foundAny = true
						parts = append(parts, part)
					}
				}
			}

			if !foundAny {
				sc.Note("No shell plugin manager detected")
				sc.SetHeadline("not installed")
				return
			}
			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}

func discoverTmuxPluginRepos() []string {
	home, _ := os.UserHomeDir()
	if home == "" {
		return nil
	}
	seen := make(map[string]bool)
	var repos []string
	for _, pat := range []string{
		filepath.Join(home, ".tmux", "plugins", "*"),
		filepath.Join(home, ".config", "tmux", "plugins", "*"),
	} {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			if _, err := os.Stat(filepath.Join(m, ".git")); err == nil && !seen[m] {
				seen[m] = true
				repos = append(repos, m)
			}
		}
	}
	sort.Strings(repos)
	return repos
}

// tmuxPluginsStep updates ~/.tmux/plugins/* and ~/.config/tmux/plugins/* independently of oh-my-zsh.
func tmuxPluginsStep() *engine.Step {
	return &engine.Step{
		ID:              "tmux-plugins",
		Name:            "tmux plugins (TPM)",
		ShortName:       "tmux plugins",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"tmux", "git"},
		Autonomy:        engine.AutonomyIdleOnly,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			return hasUsableGit(r) && len(discoverTmuxPluginRepos()) > 0
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !hasUsableGit(sc.Runner) {
				sc.Note("git not available; skipping tmux plugins")
				sc.SetHeadline("git not available")
				return
			}
			repos := discoverTmuxPluginRepos()
			if len(repos) == 0 {
				sc.Note("No tmux TPM plugin repos found")
				sc.SetHeadline("none installed")
				return
			}
			if sc.DryRun {
				sc.OK(fmt.Sprintf("%d tmux plugin repos detected (dry-run)", len(repos)))
				sc.SetHeadline(fmt.Sprintf("%d plugins (dry-run)", len(repos)))
				return
			}
			pu, pc, fn := pullGitReposParallel(ctx, sc, "tmux plugins", repos)
			sc.SetHeadline(formatGitPullHeadline("plugin", pu, pc, fn))
		},
	}
}

func pullGitReposParallel(ctx context.Context, sc *engine.StepContext, group string, repos []string) (updated, current, failed int) {
	if !hasUsableGit(sc.Runner) {
		return 0, 0, 0
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, 6)
	)
	for _, dir := range repos {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || isSystemOrSIPPath(dir) {
			continue
		}
		wg.Add(1)
		go func(d string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			nm := filepath.Base(d)
			b := gitShortHEAD(ctx, sc.Runner, d)
			r := sc.RunCmdSmart(ctx, runner.CmdSpec{
				Name:    "git",
				Args:    []string{"-C", d, "pull", "--ff-only", "-q"},
				Env:     nonInteractiveEnv(),
				Timeout: 60 * time.Second,
			})
			a := gitShortHEAD(ctx, sc.Runner, d)
			mu.Lock()
			defer mu.Unlock()
			if r.ExitCode == 0 {
				if b != "" && a != "" && b != a {
					sc.OK(fmt.Sprintf("%s %s -> %s", nm, b, a))
					sc.AddChange(state.Change{Group: group, Name: nm, Old: b, New: a})
					updated++
				} else {
					sc.OK(fmt.Sprintf("%s current (%s)", nm, a))
					sc.AddCurrent(nm, a)
					current++
				}
			} else {
				sc.Warn(fmt.Sprintf("%s git pull failed: %s", nm, firstErrorLine(r.Output, r.ExitCode)))
				sc.AddFix("git -C " + runner.ShellQuote(d) + " pull --ff-only")
				failed++
			}
		}(dir)
	}
	wg.Wait()
	return updated, current, failed
}

func resolveEditorBin(r runner.Runner, ed state.EditorSpec) (string, bool) {
	if r != nil {
		if p, err := r.LookPath(ed.Bin); err == nil && p != "" && !isSystemOrSIPPath(p) {
			return p, true
		}
	}
	if ed.AppPath != "" && isExecutableRegularFile(ed.AppPath) {
		return ed.AppPath, true
	}
	if home := userHomeDir(); home != "" && filepath.IsAbs(home) && strings.HasPrefix(ed.AppPath, "/Applications/") {
		userApp := filepath.Join(home, "Applications", strings.TrimPrefix(ed.AppPath, "/Applications/"))
		if isExecutableRegularFile(userApp) {
			return userApp, true
		}
	}
	return "", false
}

func hasAnyKnownEditor(r runner.Runner) bool {
	for _, ed := range state.KnownEditors {
		if _, ok := resolveEditorBin(r, ed); ok {
			return true
		}
	}
	return false
}

func editorExtensionsStep() *engine.Step {
	return &engine.Step{
		ID:        "editor-extensions",
		Name:      "Editor extensions (auto-detected)",
		ShortName: "Editor extensions",
		Lane:      state.LaneToolchains,
		Autonomy:  engine.AutonomyIdleOnly,
		// The editors' CLIs run from their app bundles and would defer the upgrade.
		WaitForAnyOutdatedCask: true,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateEditorExtensions {
				sc.Note("Skipped (update_editor_extensions = false)")
				sc.SetHeadline("skipped")
				return
			}
			type resolvedEditor struct {
				state.EditorSpec
				binPath string
			}
			var active []resolvedEditor
			for _, ed := range state.KnownEditors {
				if binPath, ok := resolveEditorBin(sc.Runner, ed); ok {
					h := sc.Runner.Run(ctx, runner.CmdSpec{Name: binPath, Args: []string{"--help"}, Env: nonInteractiveEnv(), Timeout: 5 * time.Second})
					if strings.Contains(h.Output, "--update-extensions") {
						active = append(active, resolvedEditor{EditorSpec: ed, binPath: binPath})
					}
				}
			}
			if len(active) == 0 {
				sc.Note("No VS Code-family editor CLIs found")
				sc.SetHeadline("none detected")
				return
			}

			type edResult struct {
				ed      resolvedEditor
				total   int
				updated []state.Change
				failed  bool
				errMsg  string
			}
			results := make([]edResult, len(active))
			var wg sync.WaitGroup
			for i, ed := range active {
				wg.Add(1)
				go func(idx int, e resolvedEditor) {
					defer wg.Done()
					before := listEditorExts(ctx, sc.Runner, e.EditorSpec, e.binPath)
					if len(before) == 0 || sc.DryRun {
						results[idx] = edResult{ed: e, total: len(before)}
						return
					}
					sc.SetActivity(fmt.Sprintf("updating %s extensions (%d)…", e.Label, len(before)))
					r := sc.RunCmdSmart(ctx, runner.CmdSpec{
						Name:         e.binPath,
						Args:         []string{"--update-extensions"},
						Env:          nonInteractiveEnv(),
						Timeout:      180 * time.Second,
						DisableStall: true,
					})
					if r.ExitCode != 0 {
						results[idx] = edResult{ed: e, total: len(before), failed: true, errMsg: firstErrorLine(r.Output, r.ExitCode)}
						return
					}
					after := listEditorExts(ctx, sc.Runner, e.EditorSpec, e.binPath)
					var ups []state.Change
					for id, newV := range after {
						if oldV, ok := before[id]; ok && oldV != newV {
							ups = append(ups, state.Change{
								Group: e.Label + " extensions",
								Name:  id,
								Old:   oldV,
								New:   newV,
							})
						}
					}
					sort.Slice(ups, func(a, b int) bool { return ups[a].Name < ups[b].Name })
					results[idx] = edResult{ed: e, total: len(after), updated: ups}
				}(i, ed)
			}
			wg.Wait()

			var parts []string
			for _, r := range results {
				if r.failed {
					sc.Warn(fmt.Sprintf("%s extensions update failed: %s", r.ed.Label, r.errMsg))
					if strings.Contains(r.ed.binPath, " ") {
						sc.AddFix(runner.ShellQuote(r.ed.binPath) + " --update-extensions")
					} else {
						sc.AddFix(r.ed.Bin + " --update-extensions")
					}
					parts = append(parts, r.ed.Label+" failed")
					continue
				}
				if sc.DryRun {
					sc.OK(fmt.Sprintf("%s: %d extensions (dry-run)", r.ed.Label, r.total))
					parts = append(parts, fmt.Sprintf("%s (%d)", r.ed.Label, r.total))
					continue
				}
				for _, u := range r.updated {
					sc.AddChange(u)
				}
				if len(r.updated) > 0 {
					sc.OK(fmt.Sprintf("%s: %d of %d extensions updated", r.ed.Label, len(r.updated), r.total))
					parts = append(parts, fmt.Sprintf("%s %d updated", r.ed.Label, len(r.updated)))
				} else {
					sc.OK(fmt.Sprintf("%s: %d extensions current", r.ed.Label, r.total))
					sc.AddCurrent(r.ed.Label+" extensions", fmt.Sprintf("%d current", r.total))
					parts = append(parts, fmt.Sprintf("%s (%d)", r.ed.Label, r.total))
				}
			}
			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}

// readEditorExtensionsJSON reads extension IDs & versions from ~/.<editor>/extensions/extensions.json
// in <1ms without spawning an Electron CLI process.
func readEditorExtensionsJSON(extDirRel string) (map[string]string, bool) {
	if extDirRel == "" {
		return nil, false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, false
	}
	entries, err := state.ReadEditorExtensionsJSON(filepath.Join(home, filepath.FromSlash(extDirRel), "extensions.json"))
	if err != nil {
		return nil, false
	}
	out := make(map[string]string, len(entries))
	for _, it := range entries {
		if it.ID != "" && it.Version != "" {
			out[it.ID] = it.Version
		}
	}
	return out, true
}

func listEditorExts(ctx context.Context, r runner.Runner, ed state.EditorSpec, binPath string) map[string]string {
	if fast, ok := readEditorExtensionsJSON(ed.ExtDir); ok {
		return fast
	}
	if binPath == "" {
		binPath = ed.Bin
	}
	res := r.Run(ctx, runner.CmdSpec{Name: binPath, Args: []string{"--list-extensions", "--show-versions"}, Env: nonInteractiveEnv(), Timeout: 20 * time.Second})
	out := make(map[string]string)
	for _, line := range strings.Split(res.Output, "\n") {
		line = strings.TrimSpace(line)
		if id, ver, ok := strings.Cut(line, "@"); ok && id != "" {
			out[strings.ToLower(id)] = ver
		}
	}
	return out
}

func nvimDataDir() string {
	appName := strings.TrimSpace(os.Getenv("NVIM_APPNAME"))
	if appName == "" || strings.ContainsAny(appName, "/\\") || appName == "." || strings.Contains(appName, "..") {
		appName = "nvim"
	}
	return xdgOrHomeDir("", "XDG_DATA_HOME", []string{appName}, ".local", "share", appName)
}

func nvimLazyStep() *engine.Step {
	return &engine.Step{
		ID:              "nvim-lazy",
		Name:            "Neovim plugins (lazy.nvim)",
		ShortName:       "Neovim plugins",
		Lane:            state.LaneToolchains,
		WaitForFormulae: []string{"neovim", "git"},
		Autonomy:        engine.AutonomyIdleOnly,
		AutoDiscovered:  true,
		Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
			if _, err := r.LookPath("nvim"); err != nil {
				return false
			}
			dataDir := nvimDataDir()
			if dataDir == "" {
				return false
			}
			_, err := os.Stat(filepath.Join(dataDir, "lazy"))
			return err == nil
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.DryRun {
				sc.OK("lazy.nvim detected (dry-run)")
				return
			}
			// Not `sync`: that also cleans, deleting plugins the config no longer lists.
			res := sc.RunCmdSmart(ctx, runner.CmdSpec{
				Name:         "nvim",
				Args:         []string{"--headless", "+Lazy! update", "+qa"},
				Env:          nonInteractiveEnv(),
				Timeout:      180 * time.Second,
				DisableStall: true,
			})
			if res.ExitCode == 0 {
				sc.OK("Neovim plugins updated")
				sc.SetHeadline("updated")
			} else {
				sc.Warn("Neovim lazy.nvim update failed")
				sc.AddFix(`nvim --headless "+Lazy! update" +qa`)
			}
		},
	}
}

func hasNvimVimPlug(r runner.Runner) bool {
	if _, err := r.LookPath("nvim"); err != nil {
		return false
	}
	dataDir := nvimDataDir()
	if dataDir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(dataDir, "site", "autoload", "plug.vim"))
	return err == nil && !st.IsDir()
}

func findVimRC(home string) string {
	if home == "" {
		return ""
	}
	for _, cand := range []string{
		filepath.Join(home, ".vimrc"),
		filepath.Join(home, ".vim", "vimrc"),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func hasVimVimPlug(r runner.Runner, home string) bool {
	if home == "" {
		return false
	}
	if _, err := r.LookPath("vim"); err != nil {
		return false
	}
	st, err := os.Stat(filepath.Join(home, ".vim", "autoload", "plug.vim"))
	if err != nil || st.IsDir() {
		return false
	}
	return findVimRC(home) != ""
}

func runVimPlugTarget(ctx context.Context, sc *engine.StepContext, label, short, bin string, args []string, e492Hint, fixCmd string) string {
	res := sc.RunCmdSmart(ctx, runner.CmdSpec{
		Name:         bin,
		Args:         args,
		Env:          nonInteractiveEnv(),
		Timeout:      180 * time.Second,
		DisableStall: true,
	})
	if strings.Contains(res.Output, "E492") {
		sc.Warn(fmt.Sprintf("%s vim-plug command not found (E492: %s)", label, e492Hint))
		return short + " inactive (E492)"
	}
	if res.ExitCode == 0 {
		sc.OK(label + " vim-plug plugins updated")
		return short + " updated"
	}
	sc.Warn(label + " vim-plug update failed: " + firstErrorLine(res.Output, res.ExitCode))
	sc.AddFix(fixCmd)
	return short + " failed"
}

func vimPlugStep() *engine.Step {
	return &engine.Step{
		ID:              "vim-plug",
		Name:            "Vim / Neovim plugins (vim-plug)",
		ShortName:       "vim-plug",
		Lane:            state.LaneToolchains,
		DependsOn:       []string{"nvim-lazy"},
		WaitForFormulae: []string{"neovim", "vim", "git"},
		Autonomy:        engine.AutonomyInteractiveOnly,
		AutoDiscovered:  true,
		Detect: func(_ context.Context, r runner.Runner, _ *config.Config) bool {
			home := userHomeDir()
			return hasNvimVimPlug(r) || hasVimVimPlug(r, home)
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			home := userHomeDir()
			hasNvim := hasNvimVimPlug(sc.Runner)
			hasVim := hasVimVimPlug(sc.Runner, home)
			if !hasNvim && !hasVim {
				sc.Note("vim-plug not detected")
				sc.SetHeadline("not installed")
				return
			}
			if sc.DryRun {
				var targets []string
				if hasNvim {
					targets = append(targets, "nvim")
				}
				if hasVim {
					targets = append(targets, "vim")
				}
				label := strings.Join(targets, " & ")
				sc.OK("vim-plug detected for " + label + " (dry-run)")
				sc.SetHeadline(label + " (dry-run)")
				return
			}

			var parts []string
			if hasNvim {
				parts = append(parts, runVimPlugTarget(ctx, sc, "Neovim", "nvim", "nvim",
					[]string{"--headless", "+PlugUpdate --sync", "+qall"},
					"stale plug.vim or unconfigured init",
					`nvim --headless "+PlugUpdate --sync" +qall`))
			}
			if hasVim && ctx.Err() == nil {
				vimrc := findVimRC(home)
				args := []string{"-N", "-e"}
				fixCmd := `vim -N -e -c "PlugUpdate --sync" -c "qall!"`
				if vimrc != "" {
					args = append(args, "-u", vimrc)
					fixRC := "~/.vimrc"
					if strings.HasSuffix(vimrc, filepath.Join(".vim", "vimrc")) {
						fixRC = "~/.vim/vimrc"
					}
					fixCmd = fmt.Sprintf(`vim -N -e -u %s -c "PlugUpdate --sync" -c "qall!"`, fixRC)
				}
				args = append(args, "-c", "PlugUpdate --sync", "-c", "qall!")
				parts = append(parts, runVimPlugTarget(ctx, sc, "Vim", "vim", "vim", args,
					"stale plug.vim or unconfigured vimrc", fixCmd))
			}
			if len(parts) > 0 {
				sc.SetHeadline(strings.Join(parts, " · "))
			} else {
				sc.SetHeadline("cancelled")
			}
		},
	}
}
