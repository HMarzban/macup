package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

const zshCompletionScript = `#compdef macup
# Native Zsh completion for macup v5.0+
# Generated via: macup completion zsh

_macup_steps() {
  local -a steps
  local line id rest
  while IFS= read -r line; do
    id="${${=line}[2]}"
    rest="${line#*  *  }"
    [[ -n "$id" ]] && steps+=("${id}:${rest}")
  done < <(macup --list --plain 2>/dev/null)
  _describe -t steps 'macup step' steps
}

_macup_adoptable_casks() {
  local -a casks
  local line tok desc
  while IFS=$'\t' read -r tok desc; do
    [[ -n "$tok" ]] && casks+=("${tok}:${desc}")
  done < <(macup adopt --complete 2>/dev/null)
  _describe -t casks 'adoptable Homebrew cask' casks
}

_macup() {
  local -a commands
  commands=(
    'run:Run full DAG-parallel update -> Interactive 7-Tab Report'
    'report:Open Interactive 7-Tab Report for run #N'
    'status:Instant (<1ms) cached update status or shell prompt badge (--prompt)'
    'schedule:Manage autonomous launchd background pre-warm / safe-apply agent'
    'daemon:Execute one background pre-warm or safe-apply pass'
    'check:Fast parallel read-only check of available updates'
    'audit:Audit unmanaged apps, Sparkle updates, deprecated brew & Rosetta apps (--deep)'
    'adopt:Adopt unmanaged /Applications apps into Homebrew Cask'
    'pin:Pin a Homebrew formula or ignore a cask from automatic upgrades'
    'unpin:Unpin a Homebrew formula or re-enable a cask'
    'diff:Show coalesced changes across runs or --since 7d'
    'doctor:Run macup environment & shell self-check'
    'snapshot:Export snapshot.json + Brewfile, or diff archived snapshots'
    'providers:Show built-in, auto-discovered, and config.toml providers'
    'history:Show summary table of recent runs'
    'last:Open/print report #N'
    'list:List active steps in execution order'
    'config:Show, init, edit, or print path of config.toml'
    'touchid:Show or enable Touch ID first (password fallback) for sudo'
    'completion:Generate or install Zsh shell completions'
  )

  _arguments -C \
    '(-n --dry-run)'{-n,--dry-run}'[Preview updates without making changes]' \
    '(-i --interactive)'{-i,--interactive}'[Open native lane-grouped Step Picker]' \
    '--only[Run only matching steps]:steps:_values -s , "step" $(macup --list --plain 2>/dev/null | awk "{print \$2}")' \
    '--list[List active steps and exit]' \
    '--last[Open/print Nth newest run]::run number:' \
    '--since[Time window for macup diff (e.g. 7d, 2w, 24h)]:duration:(24h 3d 7d 14d 30d)' \
    '--deep[Deep hygiene audit: deprecated brew, Rosetta apps, orphaned leaves]' \
    '--prompt[Compact prompt badge for Zsh/Starship (macup status --prompt)]' \
    '--full[Static full Bento report]' \
    '--md[Output GitHub-flavored Markdown]' \
    '--json[Output structured JSON]' \
    '--compact[Force compact Hero+KPI card]' \
    '--full-card[Force full Bento card]' \
    '--no-stay[Auto-exit after live run and print static Bento card]' \
    '(-v --verbose)'{-v,--verbose}'[Stream raw command output]' \
    '--plain[Pure 7-bit ASCII, no color, no TUI]' \
    '--serial[Disable DAG parallelism]' \
    '--enable[Enable Touch ID in /etc/pam.d/sudo_local]' \
    '--all[Adopt all adoptable unmanaged apps]' \
    '--force[Force upgrade or bypass daemon guards]' \
    '--version[Print version and exit]' \
    '(-h --help)'{-h,--help}'[Show help]' \
    '1:command:->cmd' \
    '*::arg:->args'

  case "$state" in
    cmd)
      _describe -t commands 'macup command' commands
      ;;
    args)
      case "$words[1]" in
        schedule)
          local -a sub
          sub=(
            'status:Show launchd agent, environment guards, and pending cache'
            'install:Install and start launchd background agent (--mode, --every, --at)'
            'pause:Temporarily pause background runs'
            'resume:Resume paused background schedule'
            'uninstall:Remove LaunchAgent plist and stop background runs'
            'run-now:Trigger an immediate background pass via launchctl'
          )
          _describe -t sched-sub 'schedule action' sub
          ;;
        status)
          _arguments '--prompt[Compact badge for shell prompt]' '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
          ;;
        daemon)
          _arguments '--mode[Run mode]:mode:(prefetch safe-apply)' '--force[Bypass power/network/call guards]'
          ;;
        audit)
          _arguments '--deep[Include deprecated brew, Rosetta x86_64 apps, and orphaned leaves]' '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
          ;;
        snapshot)
          local -a sub
          sub=(
            'diff:Compare archived snapshots to detect out-of-band machine drift'
            'list:List archived timestamped snapshots'
          )
          _describe -t snap-sub 'snapshot action' sub
          ;;
        adopt)
          _arguments \
            '--all[Adopt all adoptable apps]' \
            '--force[Upgrade version-mismatched apps]' \
            '(-n --dry-run)'{-n,--dry-run}'[Preview adoption commands]' \
            '*:cask:_macup_adoptable_casks'
          ;;
        config)
          local -a sub
          sub=(
            'show:Print config.toml contents'
            'init:Create starter ~/.config/macup/config.toml'
            'edit:Edit config.toml in $EDITOR with TOML validation'
            'path:Print config.toml path'
          )
          _describe -t config-sub 'config action' sub
          ;;
        completion)
          local -a sub
          sub=(
            'zsh:Print Zsh completion script to stdout'
            'install:Install _macup completion into ~/.zsh/completions'
          )
          _describe -t comp-sub 'completion action' sub
          ;;
        diff)
          _arguments \
            '--since[Aggregate changes over duration]:duration:(24h 3d 7d 14d 30d)' \
            '--md[Output Markdown]' \
            '--json[Output JSON]' \
            '--plain[ASCII output]' \
            '1::newest run:(1 2 3 4 5)' \
            '2::oldest run:(2 3 4 5 7 10)'
          ;;
        touchid)
          _arguments '--enable[Configure pam_tid.so in /etc/pam.d/sudo_local]' '--json[Output JSON]'
          ;;
        report|last)
          _arguments '--full[Static full Bento]' '--md[Markdown]' '--json[JSON]' '--plain[ASCII]' '1::run number:(1 2 3 4 5)'
          ;;
      esac
      ;;
  esac
}

compdef _macup macup
`

func findZshCompletion() (string, bool) {
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, ".zsh", "completions", "_macup"),
		filepath.Join(home, ".local", "share", "zsh", "site-functions", "_macup"),
		filepath.Join(home, ".oh-my-zsh", "custom", "completions", "_macup"),
		"/opt/homebrew/share/zsh/site-functions/_macup",
		"/usr/local/share/zsh/site-functions/_macup",
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

func cmdCompletion(fl cliFlags) int {
	sub := "zsh"
	if len(fl.subArgs) > 0 {
		sub = fl.subArgs[0]
	}
	switch sub {
	case "zsh":
		fmt.Print(zshCompletionScript)
		return 0
	case "install":
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup completion install: %v\n", err)
			return 1
		}
		compDir := filepath.Join(home, ".zsh", "completions")
		compPath := filepath.Join(compDir, "_macup")
		if err := state.WriteAtomic(compPath, []byte(zshCompletionScript), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "macup completion install: couldn't write %s: %v\n", compPath, err)
			return 1
		}

		// Check whether ~/.zshrc already mentions ~/.zsh/completions in fpath.
		zshrcPath := filepath.Join(home, ".zshrc")
		zshrcUpdated := false
		if data, err := os.ReadFile(zshrcPath); err == nil {
			txt := string(data)
			if !strings.Contains(txt, ".zsh/completions") {
				snippet := "\n# macup zsh completions\nfpath=(~/.zsh/completions $fpath)\n"
				// Insert before oh-my-zsh.sh or compinit so compinit picks it up automatically!
				if idx := strings.Index(txt, "source $ZSH/oh-my-zsh.sh"); idx >= 0 {
					txt = txt[:idx] + snippet + "\n" + txt[idx:]
				} else if idx := strings.Index(txt, "compinit"); idx >= 0 {
					lineStart := strings.LastIndex(txt[:idx], "\n")
					if lineStart < 0 {
						lineStart = 0
					}
					txt = txt[:lineStart] + snippet + txt[lineStart:]
				} else {
					txt = strings.TrimRight(txt, "\n") + snippet + "autoload -Uz compinit && compinit\n"
				}
				if err := state.WriteAtomic(zshrcPath, []byte(txt), 0o644); err == nil {
					zshrcUpdated = true
				}
			}
		}

		mode := detectRenderMode(fl)
		theme := ui.NewTheme(mode)
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines := []string{
			gs.Render(g) + " Installed Zsh completion to " + theme.Cyan.Render(state.ShortPath(compPath)),
		}
		if zshrcUpdated {
			lines = append(lines, gs.Render(g)+" Added ~/.zsh/completions to fpath in "+theme.Cyan.Render("~/.zshrc"))
		} else {
			lines = append(lines, theme.Dim.Render("fpath already configured in ~/.zshrc"))
		}
		lines = append(lines, theme.Dim.Render("Reload your shell: ")+theme.Cyan.Render("exec zsh"))
		fmt.Println()
		fmt.Println(ui.RenderTitledCard("macup completion install", "zsh", lines, termWidth()-1, 0, theme.Border, theme.BorderFg, theme))
		return 0
	default:
		fmt.Fprintf(os.Stderr, "macup completion: unsupported target %q (supported: zsh, install)\n", sub)
		return 2
	}
}
