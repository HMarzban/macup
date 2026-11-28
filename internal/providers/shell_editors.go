package providers

import (
	"context"
	"encoding/json"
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
	data, err := os.ReadFile(packedPath)
	if err != nil {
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

func hasAnyShellPluginManager(r runner.Runner, cfg *config.Config) bool {
	if !cfg.UpdateOMZ {
		return false
	}
	if _, err := os.Stat(filepath.Join(cfg.ZSHDir, ".git")); err == nil {
		return true
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return false
	}
	if _, err := r.LookPath("antidote"); err == nil {
		if _, err := os.Stat(filepath.Join(home, ".zsh_plugins.txt")); err == nil {
			return true
		}
	}
	if _, err := r.LookPath("sheldon"); err == nil {
		if _, err := os.Stat(filepath.Join(home, ".config", "sheldon", "plugins.toml")); err == nil {
			return true
		}
	}
	if _, err := r.LookPath("fish"); err == nil {
		if _, err := os.Stat(filepath.Join(home, ".config", "fish", "fish_plugins")); err == nil {
			return true
		}
	}
	return false
}

func shellPluginsStep() *engine.Step {
	return &engine.Step{
		ID:        "shell-plugins",
		Name:      "Shell plugins (oh-my-zsh / antidote / sheldon / fisher)",
		ShortName: "Shell plugins",
		Lane:      state.LaneToolchains,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateOMZ {
				sc.Note("Skipped (update_omz = false)")
				sc.SetHeadline("skipped")
				return
			}
			home, _ := os.UserHomeDir()
			var parts []string
			foundAny := false

			// 1. oh-my-zsh + git-backed custom plugins/themes.
			zshDir := sc.Config.ZSHDir
			if _, err := os.Stat(filepath.Join(zshDir, ".git")); err == nil {
				foundAny = true
				before := gitShortHEAD(ctx, sc.Runner, zshDir)
				if sc.DryRun {
					sc.OK("oh-my-zsh at " + before + " (dry-run)")
					parts = append(parts, "oh-my-zsh "+before)
				} else {
					res := sc.RunCmd(ctx, runner.CmdSpec{
						Name:    "zsh",
						Args:    []string{"-f", filepath.Join(zshDir, "tools", "upgrade.sh")},
						Env:     []string{"ZSH=" + zshDir},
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
						parts = append(parts, plural(pu, "plugin", "plugins")+" updated")
					}
					if pc > 0 && pu == 0 {
						parts = append(parts, plural(pc, "plugin", "plugins")+" current")
					}
					if fn > 0 {
						parts = append(parts, fmt.Sprintf("%d failed", fn))
					}
				}
			}

			// 2. antidote (~/.zsh_plugins.txt).
			if home != "" {
				if _, err := sc.Runner.LookPath("antidote"); err == nil {
					if _, err := os.Stat(filepath.Join(home, ".zsh_plugins.txt")); err == nil {
						foundAny = true
						if sc.DryRun {
							sc.OK("antidote detected (dry-run)")
							parts = append(parts, "antidote (dry-run)")
						} else {
							res := sc.RunCmd(ctx, runner.CmdSpec{Name: "antidote", Args: []string{"update"}, Timeout: 90 * time.Second})
							if res.ExitCode == 0 {
								sc.OK("antidote plugins updated")
								parts = append(parts, "antidote updated")
							} else {
								sc.Warn("antidote update failed: " + firstErrorLine(res.Output, res.ExitCode))
								sc.AddFix("antidote update")
								parts = append(parts, "antidote failed")
							}
						}
					}
				}

				// 3. sheldon (~/.config/sheldon/plugins.toml).
				if _, err := sc.Runner.LookPath("sheldon"); err == nil {
					if _, err := os.Stat(filepath.Join(home, ".config", "sheldon", "plugins.toml")); err == nil {
						foundAny = true
						if sc.DryRun {
							sc.OK("sheldon detected (dry-run)")
							parts = append(parts, "sheldon (dry-run)")
						} else {
							res := sc.RunCmd(ctx, runner.CmdSpec{Name: "sheldon", Args: []string{"lock", "--update"}, Timeout: 90 * time.Second})
							if res.ExitCode == 0 {
								sc.OK("sheldon plugins updated")
								parts = append(parts, "sheldon updated")
							} else {
								sc.Warn("sheldon lock --update failed: " + firstErrorLine(res.Output, res.ExitCode))
								sc.AddFix("sheldon lock --update")
								parts = append(parts, "sheldon failed")
							}
						}
					}
				}

				// 4. fisher (~/.config/fish/fish_plugins).
				if _, err := sc.Runner.LookPath("fish"); err == nil {
					if _, err := os.Stat(filepath.Join(home, ".config", "fish", "fish_plugins")); err == nil {
						foundAny = true
						if sc.DryRun {
							sc.OK("fisher detected (dry-run)")
							parts = append(parts, "fisher (dry-run)")
						} else {
							res := sc.RunCmd(ctx, runner.CmdSpec{Name: "fish", Args: []string{"-c", "fisher update"}, Timeout: 90 * time.Second})
							if res.ExitCode == 0 {
								sc.OK("fisher plugins updated")
								parts = append(parts, "fisher updated")
							} else {
								sc.Warn("fisher update failed: " + firstErrorLine(res.Output, res.ExitCode))
								sc.AddFix(`fish -c "fisher update"`)
								parts = append(parts, "fisher failed")
							}
						}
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
		ID:             "tmux-plugins",
		Name:           "tmux plugins (TPM)",
		ShortName:      "tmux plugins",
		Lane:           state.LaneToolchains,
		Autonomy:       engine.AutonomySafe,
		AutoDiscovered: true,
		Detect: func(_ context.Context, _ runner.Runner, _ *config.Config) bool {
			return len(discoverTmuxPluginRepos()) > 0
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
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
			var parts []string
			if pu > 0 {
				parts = append(parts, plural(pu, "plugin", "plugins")+" updated")
			}
			if pc > 0 {
				parts = append(parts, plural(pc, "plugin", "plugins")+" current")
			}
			if fn > 0 {
				parts = append(parts, fmt.Sprintf("%d failed", fn))
			}
			sc.SetHeadline(strings.Join(parts, " · "))
		},
	}
}

func pullGitReposParallel(ctx context.Context, sc *engine.StepContext, group string, repos []string) (updated, current, failed int) {
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, dir := range repos {
		wg.Add(1)
		go func(d string) {
			defer wg.Done()
			nm := filepath.Base(d)
			b := gitShortHEAD(ctx, sc.Runner, d)
			r := sc.RunCmd(ctx, runner.CmdSpec{Name: "git", Args: []string{"-C", d, "pull", "--ff-only", "-q"}, Timeout: 60 * time.Second})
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
				sc.Warn(fmt.Sprintf("%s git pull failed", nm))
				sc.AddFix(fmt.Sprintf("git -C %q pull --ff-only", d))
				failed++
			}
		}(dir)
	}
	wg.Wait()
	return updated, current, failed
}

type editorCLI struct {
	Bin    string
	Label  string
	ExtDir string // relative to $HOME, e.g. ".vscode/extensions"
}

var knownEditors = []editorCLI{
	{Bin: "code", Label: "VS Code", ExtDir: ".vscode/extensions"},
	{Bin: "code-insiders", Label: "VS Code Insiders", ExtDir: ".vscode-insiders/extensions"},
	{Bin: "cursor", Label: "Cursor", ExtDir: ".cursor/extensions"},
	{Bin: "windsurf", Label: "Windsurf", ExtDir: ".windsurf/extensions"},
	{Bin: "antigravity", Label: "Antigravity", ExtDir: ".antigravity/extensions"},
	{Bin: "codium", Label: "VSCodium", ExtDir: ".vscode-oss/extensions"},
}

func editorExtensionsStep() *engine.Step {
	return &engine.Step{
		ID:        "editor-extensions",
		Name:      "Editor extensions (auto-detected)",
		ShortName: "Editor extensions",
		Lane:      state.LaneToolchains,
		Autonomy:  engine.AutonomyIdleOnly,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateEditorExtensions {
				sc.Note("Skipped (update_editor_extensions = false)")
				sc.SetHeadline("skipped")
				return
			}
			var active []editorCLI
			for _, ed := range knownEditors {
				if _, err := sc.Runner.LookPath(ed.Bin); err == nil {
					h := sc.Runner.Run(ctx, runner.CmdSpec{Name: ed.Bin, Args: []string{"--help"}, Timeout: 5 * time.Second})
					if strings.Contains(h.Output, "--update-extensions") {
						active = append(active, ed)
					}
				}
			}
			if len(active) == 0 {
				sc.Note("No VS Code-family editor CLIs found")
				sc.SetHeadline("none detected")
				return
			}

			type edResult struct {
				ed      editorCLI
				total   int
				updated []state.Change
				failed  bool
				errMsg  string
			}
			results := make([]edResult, len(active))
			var wg sync.WaitGroup
			for i, ed := range active {
				wg.Add(1)
				go func(idx int, e editorCLI) {
					defer wg.Done()
					before := listEditorExts(ctx, sc.Runner, e)
					if len(before) == 0 || sc.DryRun {
						results[idx] = edResult{ed: e, total: len(before)}
						return
					}
					sc.SetActivity(fmt.Sprintf("updating %s extensions (%d)…", e.Label, len(before)))
					r := sc.RunCmd(ctx, runner.CmdSpec{
						Name:    e.Bin,
						Args:    []string{"--update-extensions"},
						Timeout: 180 * time.Second,
					})
					if r.ExitCode != 0 {
						results[idx] = edResult{ed: e, total: len(before), failed: true, errMsg: firstErrorLine(r.Output, r.ExitCode)}
						return
					}
					after := listEditorExts(ctx, sc.Runner, e)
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
					sc.AddFix(r.ed.Bin + " --update-extensions")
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
	data, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(extDirRel), "extensions.json"))
	if err != nil {
		return nil, false
	}
	var list []struct {
		Identifier struct {
			ID string `json:"id"`
		} `json:"identifier"`
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &list) != nil {
		return nil, false
	}
	out := make(map[string]string, len(list))
	for _, it := range list {
		if id := strings.TrimSpace(it.Identifier.ID); id != "" && strings.TrimSpace(it.Version) != "" {
			out[strings.ToLower(id)] = strings.TrimSpace(it.Version)
		}
	}
	return out, true
}

func listEditorExts(ctx context.Context, r runner.Runner, ed editorCLI) map[string]string {
	if fast, ok := readEditorExtensionsJSON(ed.ExtDir); ok {
		return fast
	}
	res := r.Run(ctx, runner.CmdSpec{Name: ed.Bin, Args: []string{"--list-extensions", "--show-versions"}, Timeout: 20 * time.Second})
	out := make(map[string]string)
	for _, line := range strings.Split(res.Output, "\n") {
		line = strings.TrimSpace(line)
		if id, ver, ok := strings.Cut(line, "@"); ok && id != "" {
			out[strings.ToLower(id)] = ver
		}
	}
	return out
}

func nvimLazyStep() *engine.Step {
	return &engine.Step{
		ID:             "nvim-lazy",
		Name:           "Neovim plugins (lazy.nvim)",
		ShortName:      "Neovim plugins",
		Lane:           state.LaneToolchains,
		Autonomy:       engine.AutonomyIdleOnly,
		AutoDiscovered: true,
		Detect: func(ctx context.Context, r runner.Runner, cfg *config.Config) bool {
			if _, err := r.LookPath("nvim"); err != nil {
				return false
			}
			home, _ := os.UserHomeDir()
			_, err := os.Stat(filepath.Join(home, ".local", "share", "nvim", "lazy"))
			return err == nil
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.DryRun {
				sc.OK("lazy.nvim detected (dry-run)")
				return
			}
			res := sc.RunCmd(ctx, runner.CmdSpec{Name: "nvim", Args: []string{"--headless", "+Lazy! sync", "+qa"}, Timeout: 180 * time.Second})
			if res.ExitCode == 0 {
				sc.OK("Neovim plugins synced")
				sc.SetHeadline("synced")
			} else {
				sc.Warn("Neovim lazy.nvim sync failed")
				sc.AddFix(`nvim --headless "+Lazy! sync" +qa`)
			}
		},
	}
}
