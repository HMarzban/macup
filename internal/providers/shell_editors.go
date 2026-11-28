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

func shellPluginsStep() *engine.Step {
	return &engine.Step{
		ID:        "shell-plugins",
		Name:      "oh-my-zsh & shell plugins",
		ShortName: "oh-my-zsh",
		Lane:      state.LaneToolchains,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateOMZ {
				sc.Note("Skipped (update_omz = false)")
				sc.SetHeadline("skipped")
				return
			}
			zshDir := sc.Config.ZSHDir
			if _, err := os.Stat(filepath.Join(zshDir, ".git")); err != nil {
				sc.Note("oh-my-zsh not installed")
				sc.SetHeadline("not installed")
				return
			}

			gitHead := func(dir string) string {
				return firstLine(sc.Runner.Run(ctx, runner.CmdSpec{
					Name: "git", Args: []string{"-C", dir, "rev-parse", "--short", "HEAD"}, Timeout: 5 * time.Second,
				}).Output)
			}

			before := gitHead(zshDir)
			var hl string
			if sc.DryRun {
				sc.OK("oh-my-zsh at " + before + " (dry-run)")
				hl = "oh-my-zsh " + before
			} else {
				res := sc.RunCmd(ctx, runner.CmdSpec{
					Name:    "zsh",
					Args:    []string{"-f", filepath.Join(zshDir, "tools", "upgrade.sh")},
					Env:     []string{"ZSH=" + zshDir},
					Timeout: 90 * time.Second,
				})
				after := gitHead(zshDir)
				if res.ExitCode == 0 {
					sc.OK("oh-my-zsh at " + after)
					if before != "" && after != "" && before != after {
						sc.AddChange(state.Change{Group: "oh-my-zsh", Old: before, New: after})
						hl = fmt.Sprintf("oh-my-zsh %s -> %s", before, after)
					} else {
						sc.AddCurrent("oh-my-zsh", after)
						hl = fmt.Sprintf("oh-my-zsh %s (current)", after)
					}
				} else {
					sc.Warn("oh-my-zsh upgrade failed: " + firstErrorLine(res.Output, res.ExitCode))
					sc.AddFix("omz update")
					hl = "oh-my-zsh upgrade failed"
				}
			}

			// Dynamically discover all git-backed custom plugins & themes (and tmux TPM if present).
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
			home, _ := os.UserHomeDir()
			if tpmMatches, _ := filepath.Glob(filepath.Join(home, ".tmux", "plugins", "*")); len(tpmMatches) > 0 {
				for _, m := range tpmMatches {
					if _, err := os.Stat(filepath.Join(m, ".git")); err == nil {
						repos = append(repos, m)
					}
				}
			}

			if len(repos) > 0 && !sc.DryRun {
				var (
					mu      sync.Mutex
					wg      sync.WaitGroup
					pu, pc  int
					failedN int
				)
				for _, dir := range repos {
					wg.Add(1)
					go func(d string) {
						defer wg.Done()
						nm := filepath.Base(d)
						b := gitHead(d)
						r := sc.RunCmd(ctx, runner.CmdSpec{Name: "git", Args: []string{"-C", d, "pull", "--ff-only", "-q"}, Timeout: 60 * time.Second})
						a := gitHead(d)
						mu.Lock()
						defer mu.Unlock()
						if r.ExitCode == 0 {
							if b != "" && a != "" && b != a {
								sc.OK(fmt.Sprintf("%s %s -> %s", nm, b, a))
								sc.AddChange(state.Change{Group: "oh-my-zsh", Name: nm, Old: b, New: a})
								pu++
							} else {
								sc.OK(fmt.Sprintf("%s current (%s)", nm, a))
								sc.AddCurrent(nm, a)
								pc++
							}
						} else {
							sc.Warn(fmt.Sprintf("%s git pull failed", nm))
							sc.AddFix(fmt.Sprintf("git -C %q pull --ff-only", d))
							failedN++
						}
					}(dir)
				}
				wg.Wait()
				if pu > 0 {
					hl += " · " + plural(pu, "plugin", "plugins") + " updated"
				}
				if pc > 0 {
					hl += " · " + plural(pc, "plugin", "plugins") + " current"
				}
				if failedN > 0 {
					hl += fmt.Sprintf(" · %d failed", failedN)
				}
			}
			sc.SetHeadline(hl)
		},
	}
}

type editorCLI struct {
	Bin   string
	Label string
}

var knownEditors = []editorCLI{
	{Bin: "code", Label: "VS Code"},
	{Bin: "code-insiders", Label: "VS Code Insiders"},
	{Bin: "cursor", Label: "Cursor"},
	{Bin: "windsurf", Label: "Windsurf"},
	{Bin: "antigravity", Label: "Antigravity"},
	{Bin: "codium", Label: "VSCodium"},
}

func editorExtensionsStep() *engine.Step {
	return &engine.Step{
		ID:        "editor-extensions",
		Name:      "Editor extensions (auto-detected)",
		ShortName: "Editor extensions",
		Lane:      state.LaneToolchains,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.UpdateEditorExtensions {
				sc.Note("Skipped (update_editor_extensions = false)")
				sc.SetHeadline("skipped")
				return
			}
			var active []editorCLI
			for _, ed := range knownEditors {
				if _, err := sc.Runner.LookPath(ed.Bin); err == nil {
					// Confirm CLI supports --update-extensions (some shims don't).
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
					before := listEditorExts(ctx, sc.Runner, e.Bin)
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
					after := listEditorExts(ctx, sc.Runner, e.Bin)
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

func listEditorExts(ctx context.Context, r runner.Runner, bin string) map[string]string {
	res := r.Run(ctx, runner.CmdSpec{Name: bin, Args: []string{"--list-extensions", "--show-versions"}, Timeout: 20 * time.Second})
	out := make(map[string]string)
	for _, line := range strings.Split(res.Output, "\n") {
		line = strings.TrimSpace(line)
		if id, ver, ok := strings.Cut(line, "@"); ok && id != "" {
			out[id] = ver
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
