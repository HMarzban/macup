package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

const completionDeepLinks = "macup://plan macup://check macup://attention macup://report macup://rollback macup://autopilot macup://doctor macup://settings macup://status macup://changes macup://steps macup://logs macup://apps macup://history"

const zshCompletionScript = `#compdef macup
# Native Zsh completion for macup v6.0+
# Generated via: macup completion zsh

_macup_steps() {
  local -a steps
  local line id rest
  while IFS= read -r line; do
    id="${${=line}[2]}"
    rest="${line#*  *  }"
    [[ -n "$id" ]] && steps+=("${id//:/\\:}:${rest}")
  done < <(macup --list --plain 2>/dev/null)
  _describe -t steps 'macup step' steps
}

_macup_only_steps() {
  local -aU ids
  local id
  while IFS= read -r id; do
    [[ -n "$id" && "$id" != -* ]] && ids+=("${id//:/\\:}")
  done < <(macup list --complete 2>/dev/null)
  (( $#ids )) && _values -s , "step" "${ids[@]}"
}

_macup_rollback_packages() {
  local -a names
  local name
  while IFS= read -r name; do
    [[ -n "$name" && "$name" != -* ]] && names+=("$name")
  done < <(macup rollback --complete 2>/dev/null)
  compadd -a names
}

_macup_adoptable_casks() {
  local -a casks
  local line tok desc
  while IFS=$'\t' read -r tok desc; do
    [[ -n "$tok" && "$tok" != -* ]] && casks+=("${tok//:/\\:}:${desc}")
  done < <(macup adopt --complete 2>/dev/null)
  _describe -t casks 'adoptable Homebrew cask' casks
}

_macup() {
  local -a commands
  commands=(
    'run:Run full DAG-parallel update -> Interactive 7-Tab Report'
    'plan:Review cached update priorities and rollback options'
    'menubar:Show local status in the macOS menu bar'
    'fleet:Check team policy or combine offline reports'
    'init:Interactive first-run setup (config, icons, completions, Touch ID, schedule)'
    'settings:Interactive Preferences & Theme Studio (themes, brand icons, density, config)'
    'icons:Inspect, preview, or set up Nerd Font / Unicode / ASCII terminal icons'
    'report:Open Interactive 7-Tab Report for run #N'
    'status:Cached While You Worked status, prompt badge (--prompt), or login greeting (--greeting)'
    'autopilot:Interactive Autopilot Control Plane (live guards, off/prefetch/smart-apply, --explain)'
    'rollback:Instant offline rollback for Homebrew formulae & eligible pure-.app casks'
    'schedule:Manage autonomous launchd background pre-warm / smart-apply agent'
    'daemon:Execute one background pre-warm or smart-apply pass (--explain)'
    'check:Fast parallel read-only check of available updates'
    'audit:Audit unmanaged apps, Sparkle feeds, deprecated brew, Rosetta apps & Go tools (--deep)'
    'adopt:Adopt unmanaged /Applications apps into Homebrew Cask'
    'pin:Pin formula, cask, --app, --go, --mas (or pin --list)'
    'unpin:Unpin formula, cask, --app, --go, or --mas'
    'diff:Show coalesced changes across runs or --since 7d'
    'doctor:Run 13-check environment & shell self-check (Brew/Workbrew, PATH, TLS/proxy, schedule)'
    'snapshot:Export snapshot.json + Brewfile, or diff archived snapshots'
    'providers:Show built-in, auto-discovered, and config.toml providers (--active)'
    'history:Show summary table of recent runs'
    'last:Open/print report #N'
    'list:List active steps in execution order'
    'config:Show, init, edit, or print path of config.toml'
    'touchid:Show, enable, or disable Touch ID first (password fallback) for sudo'
    'notify:Manage native macup.app notifications (AppIcon + macup:// click deeplinks)'
    'open:Open a macup:// deeplink in your preferred terminal'
    'completion:Generate or install Zsh, Bash, or Fish shell completions'
  )

  _arguments -C \
    '(-n --dry-run)'{-n,--dry-run}'[Preview updates without making changes]' \
    '(-i --interactive)'{-i,--interactive}'[Open native lane-grouped Step Picker]' \
    '--only[Run only matching steps]:steps:_macup_only_steps' \
    '--list[List active steps and exit]' \
    '--last[Open/print Nth newest run]::run number:' \
    '--full[Static full Bento report]' \
    '--md[Output GitHub-flavored Markdown]' \
    '--json[Output structured JSON]' \
    '--compact[Force compact Hero+KPI card]' \
    '--full-card[Force full Bento card]' \
    '--stay[Keep interactive report open after live run]' \
    '--no-stay[Auto-exit after live run and print static Bento card]' \
    '(-v --verbose)'{-v,--verbose}'[Stream raw command output]' \
    '--plain[Pure 7-bit ASCII, no color, no TUI]' \
    '--icons[Icon tier override]:mode:(auto nerd unicode ascii)' \
    '--serial[Disable DAG parallelism]' \
    '--force[Force upgrade, bypass offline pre-flight, or bypass daemon guards]' \
    '--include-snoozed[Bypass active rules.json snoozes for this run]' \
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
        icons)
          if (( CURRENT > 2 )); then
            _arguments '--mode[Icon tier]:mode:(auto nerd unicode ascii)' '--json[JSON]' '--plain[ASCII]'
            return
          fi
          local -a sub
          sub=(
            'status:Show detected terminal, effective icon tier, and installed Nerd Fonts'
            'preview:Compare Nerd Font, Unicode, and ASCII icon tiers side-by-side'
            'setup:Guided live visual test and optional Symbols Nerd Font Mono setup'
          )
          _describe -t icons-sub 'icons action' sub
          ;;
        settings)
          if (( CURRENT > 2 )); then
            case "$words[2]" in
              theme) _values 'theme' cyberwarm midnight tokyo gruvbox catppuccin mono ;;
              brand) _values 'brand' sparkle bolt rocket fire apple terminal ;;
              icons) _values 'icons' auto nerd unicode ascii ;;
              density) _values 'density' compact comfortable spacious ;;
              width) _values 'width' 0 80 100 120 ;;
            esac
            return
          fi
          local -a sub
          sub=(
            'theme:List or set background-adaptive color theme'
            'brand:List or set custom brand icon'
            'icons:Set icon tier (auto, nerd, unicode, ascii)'
            'density:Set layout density (compact, comfortable, spacious)'
            'width:Set max layout width cap (0 = auto, or 80..220)'
            'font:Show terminal/font/bg telemetry and font sizing guide'
            'show:Print current settings summary'
          )
          _describe -t settings-sub 'settings action' sub
          ;;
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
          _arguments '--mode[Schedule mode]:mode:(off prefetch smart-apply)' '--every[Scan every N hours]:interval:(4h 6h 12h)' \
            '--at[Daily time, 24h HH:MM]:time:' '--json[JSON]' '--plain[ASCII]' '1:schedule action:{_describe -t sched-sub "schedule action" sub}'
          ;;
        autopilot)
          local -a sub
          sub=(
            'off:Turn Autopilot off and pause background runs'
            'prefetch:Pre-warm downloads in background without applying'
            'smart-apply:Silently apply low-risk updates (offline rollback for Homebrew formulae & pure-.app casks)'
            'pause:Temporarily pause background runs'
            'resume:Resume paused Autopilot schedule'
            'run-now:Trigger an immediate background pass via launchctl'
            'status:Print static Autopilot status card'
          )
          _arguments '--explain[Explain policy verdicts without applying]' '--json[JSON]' '--plain[ASCII]' '1:action:->auto_sub'
          [[ "$state" == "auto_sub" ]] && _describe -t autopilot-sub 'autopilot action' sub
          ;;
        rollback)
          _arguments \
            '--list[List reversible snapshots & quarantined packages]' \
            '--last[Restore the most recent reversible snapshot]' \
            '--prune[Delete expired rollback snapshots]' \
            '--unquarantine[Clear 3-strike quarantine for a package]:package:' \
            '--force[Allow cask rollback even if app is running]' \
            '--no-pin[Do not pin restored formula after rollback]' \
            '(-y --yes)'{-y,--yes}'[With --last, restore without asking]' \
            '(-n --dry-run)'{-n,--dry-run}'[Preview offline rollback without mutating]' \
            '--json[JSON]' '--md[Markdown]' '--plain[ASCII]' \
            '1:package:_macup_rollback_packages'
          ;;
        init)
          _arguments '--quick[Create only the starter config]' '--dry-run[Preview without writes]' '--json[JSON]' '--plain[ASCII]'
          ;;
        plan)
          _arguments '--json[JSON]' '--plain[ASCII]'
          ;;
        menubar)
          _arguments '(-n --dry-run)'{-n,--dry-run}'[Print cached snapshot without starting the menu bar]' '--json[JSON]' '--plain[ASCII]'
          ;;
        fleet)
          _arguments '1:action:(report summary)' '2:device alias:' '--json[JSON]' '--plain[ASCII]' '--exit-code[Exit 10 for review]'
          ;;
        status)
          _arguments '--prompt[Compact badge for shell prompt]' '--greeting[Single-line login greeting]' '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
          ;;
        daemon)
          _arguments '--mode[Run mode]:mode:(off prefetch smart-apply)' '--explain[Explain policy verdicts dry-run]' '--force[Bypass power/network/call guards]'
          ;;
        audit)
          _arguments '--deep[Include deprecated brew, Rosetta x86_64 apps & Go tools, Intel Brew, and orphaned leaves]' '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
          ;;
        doctor)
          _arguments '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
          ;;
        providers)
          _arguments '--active[Show only active providers on this Mac]' '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
          ;;
        run)
          _arguments \
            '(-n --dry-run)'{-n,--dry-run}'[Preview updates without making changes]' \
            '(-i --interactive)'{-i,--interactive}'[Open native lane-grouped Step Picker]' \
            '--only[Run only matching steps or groups]:steps:_macup_only_steps' \
            '--include-snoozed[Bypass active rules.json snoozes for this run]' \
            '--force[Bypass offline pre-flight check]' \
            '--stay[Keep interactive report open after live run]' \
            '--no-stay[Auto-exit after live run and print static Bento card]' \
            '--serial[Disable DAG parallelism]' \
            '(-v --verbose)'{-v,--verbose}'[Stream raw command output]' \
            '--full[Static full Bento report]' '--compact[Force compact Hero+KPI card]' '--full-card[Force full Bento card]' \
            '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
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
            'bash:Print Bash completion script to stdout'
            'fish:Print Fish completion script to stdout'
            'install:Install completion for detected shell (or specify zsh/bash/fish)'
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
          _arguments '--enable[Configure pam_tid.so in /etc/pam.d/sudo_local]' '--disable[Remove pam_tid.so from /etc/pam.d/sudo_local]' '--json[Output JSON]' '--plain[ASCII]'
          ;;
        report|last)
          _arguments '--tab[Open report on specific tab]:tab:(overview changes attention steps logs apps history)' '--full[Static full Bento]' '--compact[Compact Hero+KPI card]' '--full-card[Full Bento card]' '--no-stay[Print static Bento card]' '--md[Markdown]' '--json[JSON]' '--plain[ASCII]' '1::run number:(1 2 3 4 5)'
          ;;
        notify)
          _arguments '--test[Send a test macOS notification banner]' '--json[JSON]' '--plain[ASCII]' '1::action:(status setup test)'
          ;;
        open)
          _arguments '1::deeplink:(` + completionDeepLinks + `)'
          ;;
        check)
          _arguments '--exit-code[For check or fleet: exit 10 for pending updates or policy review, 0 if clean]' '--include-snoozed[Bypass active snoozes]' '--force[Bypass offline pre-flight check]' '--only[Steps or groups]:steps:_macup_only_steps' '--stay[Keep interactive report open]' '--no-stay[Auto-exit to static Bento card]' '--serial[Disable DAG parallelism]' '--json[JSON]' '--md[Markdown]' '--plain[ASCII]'
          ;;
        pin|unpin)
          _arguments '--list[Show all pinned/ignored items & active snoozes]' '--app[Unmanaged app name]:app:' '--go[Go tool binary]:tool:' '--mas[Mac App Store numeric ID]:id:' '--json[JSON]' '--plain[ASCII]'
          ;;
      esac
      ;;
  esac
}

if [ "$funcstack[1]" = "_macup" ]; then
  _macup "$@"
else
  compdef _macup macup
fi
`

// bashRunFlags are the flags a bare macup accepts, taken from the list the
// parser checks. The last five show something else instead of starting a run.
var bashRunFlags = strings.Join(slices.Concat(runFlags, []string{"--list", "--last", "--version", "-h", "--help"}), " ")

var bashCompletionScript = `# Native Bash completion for macup v6.0+
# Generated via: macup completion bash

_macup_complete() {
  local cur prev cmd
  COMPREPLY=()
  cur="${COMP_WORDS[COMP_CWORD]}"
  prev="${COMP_WORDS[COMP_CWORD-1]}"
  cmd="${COMP_WORDS[1]}"

  local commands="run init plan menubar fleet settings icons report status autopilot rollback schedule daemon check audit adopt pin unpin diff doctor snapshot providers history last list config touchid notify open completion"
  local run_flags="` + bashRunFlags + `"

  if [[ $COMP_CWORD -eq 1 ]]; then
    if [[ "$cur" == -* ]]; then
      COMPREPLY=( $(compgen -W "$run_flags" -- "$cur") )
    else
      COMPREPLY=( $(compgen -W "$commands" -- "$cur") )
    fi
    return 0
  fi

  # Flags may come before the command.
  if [[ "$cmd" == -* ]]; then
    local word
    for word in "${COMP_WORDS[@]:2:COMP_CWORD-2}"; do
      [[ " $commands " == *" $word "* ]] && cmd="$word" && break
    done
  fi

  case "$prev" in
    --only)
      local item
      COMPREPLY=()
      while IFS= read -r item; do
        [[ -n "$item" && "$item" == "$cur"* ]] && COMPREPLY+=("$item")
      done < <(macup list --complete 2>/dev/null)
      return 0
      ;;
    --since)
      COMPREPLY=( $(compgen -W "24h 3d 7d 14d 30d" -- "$cur") )
      return 0
      ;;
    --tab)
      COMPREPLY=( $(compgen -W "overview changes attention steps logs apps history" -- "$cur") )
      return 0
      ;;
    --icons)
      COMPREPLY=( $(compgen -W "auto nerd unicode ascii" -- "$cur") )
      return 0
      ;;
    --mode)
      if [[ "$cmd" == "icons" ]]; then
        COMPREPLY=( $(compgen -W "auto nerd unicode ascii" -- "$cur") )
      else
        COMPREPLY=( $(compgen -W "off prefetch smart-apply" -- "$cur") )
      fi
      return 0
      ;;
  esac

  case "$cmd" in
    run|-*)
      COMPREPLY=( $(compgen -W "$run_flags" -- "$cur") )
      ;;
    icons)
      COMPREPLY=( $(compgen -W "status preview setup --mode --json --md --plain --icons" -- "$cur") )
      ;;
    settings)
      case "$prev" in
        theme) COMPREPLY=( $(compgen -W "cyberwarm midnight tokyo gruvbox catppuccin mono" -- "$cur") ) ;;
        brand) COMPREPLY=( $(compgen -W "sparkle bolt rocket fire apple terminal" -- "$cur") ) ;;
        icons) COMPREPLY=( $(compgen -W "auto nerd unicode ascii" -- "$cur") ) ;;
        density) COMPREPLY=( $(compgen -W "compact comfortable spacious" -- "$cur") ) ;;
        width) COMPREPLY=( $(compgen -W "0 80 100 120" -- "$cur") ) ;;
        *) COMPREPLY=( $(compgen -W "theme brand icons density width font show --json --plain" -- "$cur") ) ;;
      esac
      ;;
    autopilot)
      COMPREPLY=( $(compgen -W "off prefetch smart-apply pause resume run-now status --explain --json --plain" -- "$cur") )
      ;;
    rollback)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--list --last --prune --unquarantine --force --no-pin --yes --dry-run --json --md --plain" -- "$cur") )
      else
        local item
        while IFS= read -r item; do
          [[ -n "$item" && "$item" == "$cur"* ]] && COMPREPLY+=("$item")
        done < <(macup rollback --complete 2>/dev/null)
      fi
      ;;
    schedule)
      COMPREPLY=( $(compgen -W "status install pause resume uninstall run-now --mode --every --at --json --plain" -- "$cur") )
      ;;
    init)
      COMPREPLY=( $(compgen -W "--quick --dry-run --json --plain" -- "$cur") )
      ;;
    plan)
      COMPREPLY=( $(compgen -W "--json --plain" -- "$cur") )
      ;;
    menubar)
      COMPREPLY=( $(compgen -W "--dry-run --json --plain" -- "$cur") )
      ;;
    fleet)
      local actions="report summary" word
      for word in "${COMP_WORDS[@]:2:COMP_CWORD-2}"; do
        [[ "$word" == report || "$word" == summary ]] && actions=""
      done
      COMPREPLY=( $(compgen -W "$actions --json --plain --exit-code" -- "$cur") )
      ;;
    status)
      COMPREPLY=( $(compgen -W "--prompt --greeting --json --md --plain" -- "$cur") )
      ;;
    daemon)
      COMPREPLY=( $(compgen -W "--mode --explain --force" -- "$cur") )
      ;;
    audit)
      COMPREPLY=( $(compgen -W "--deep --json --md --plain" -- "$cur") )
      ;;
    doctor)
      COMPREPLY=( $(compgen -W "--json --md --plain" -- "$cur") )
      ;;
    providers)
      COMPREPLY=( $(compgen -W "--active --json --md --plain" -- "$cur") )
      ;;
    check)
      COMPREPLY=( $(compgen -W "--exit-code --include-snoozed --force --only --stay --no-stay --serial --json --md --plain" -- "$cur") )
      ;;
    pin|unpin)
      COMPREPLY=( $(compgen -W "--list --app --go --mas --json --plain" -- "$cur") )
      ;;
    snapshot)
      COMPREPLY=( $(compgen -W "diff list --json --md --plain" -- "$cur") )
      ;;
    config)
      COMPREPLY=( $(compgen -W "show init edit path --json" -- "$cur") )
      ;;
    completion)
      COMPREPLY=( $(compgen -W "zsh bash fish install" -- "$cur") )
      ;;
    touchid)
      COMPREPLY=( $(compgen -W "--enable --disable --json --plain" -- "$cur") )
      ;;
    notify)
      COMPREPLY=( $(compgen -W "status setup test --test --json --plain" -- "$cur") )
      ;;
    open)
      # Bash splits words at ':', so match the whole word and trim what is typed.
      local word="${COMP_LINE:0:COMP_POINT}"
      word="${word##* }"
      COMPREPLY=( $(compgen -W "` + completionDeepLinks + `" -- "$word") )
      if [[ "$word" == *:* && "$COMP_WORDBREAKS" == *:* ]]; then
        local trim="${word%"${word##*:}"}"
        COMPREPLY=( "${COMPREPLY[@]#"$trim"}" )
      fi
      ;;
    report|last)
      COMPREPLY=( $(compgen -W "--tab --full --compact --full-card --no-stay --md --json --plain" -- "$cur") )
      ;;
    adopt)
      if [[ "$cur" == -* ]]; then
        COMPREPLY=( $(compgen -W "--all --force --dry-run --json" -- "$cur") )
      else
        local item
        COMPREPLY=()
        while IFS= read -r item; do
          [[ -n "$item" && "$item" == "$cur"* ]] && COMPREPLY+=("$item")
        done < <(macup adopt --complete 2>/dev/null | cut -s -f1)
      fi
      ;;
    diff)
      COMPREPLY=( $(compgen -W "--since --json --md --plain" -- "$cur") )
      ;;
    history|list)
      COMPREPLY=( $(compgen -W "--json --md --plain" -- "$cur") )
      ;;
    *)
      COMPREPLY=( $(compgen -W "--help" -- "$cur") )
      ;;
  esac
}

complete -F _macup_complete macup
`

const fishCompletionScript = `# Native Fish completion for macup v6.0+
# Generated via: macup completion fish

complete -c macup -f

# Subcommands
complete -c macup -n "__fish_use_subcommand" -a "run" -d "Run full DAG-parallel update -> Interactive 7-Tab Report"
complete -c macup -n "__fish_use_subcommand" -a "plan" -d "Review cached update priorities and rollback options"
complete -c macup -n "__fish_use_subcommand" -a "menubar" -d "Show local status in the macOS menu bar"
complete -c macup -n "__fish_use_subcommand" -a "fleet" -d "Check team policy or combine offline reports"
complete -c macup -n "__fish_seen_subcommand_from fleet; and not __fish_seen_subcommand_from report summary" -a "report summary"
complete -c macup -n "__fish_seen_subcommand_from init" -l quick -d "Create only the starter config"
complete -c macup -n "__fish_use_subcommand" -a "init" -d "Interactive first-run setup wizard"
complete -c macup -n "__fish_use_subcommand" -a "settings" -d "Interactive Preferences & Theme Studio"
complete -c macup -n "__fish_use_subcommand" -a "icons" -d "Inspect, preview, or set up terminal icons"
complete -c macup -n "__fish_use_subcommand" -a "report" -d "Open Interactive 7-Tab Report for run #N"
complete -c macup -n "__fish_use_subcommand" -a "status" -d "Instant While You Worked status, prompt badge (--prompt), or login greeting (--greeting)"
complete -c macup -n "__fish_use_subcommand" -a "autopilot" -d "Interactive Autopilot Control Plane (live guards, modes, --explain)"
complete -c macup -n "__fish_use_subcommand" -a "rollback" -d "Instant offline rollback for Homebrew formulae & eligible pure-.app casks"
complete -c macup -n "__fish_use_subcommand" -a "schedule" -d "Manage launchd background agent"
complete -c macup -n "__fish_use_subcommand" -a "daemon" -d "Execute one background pre-warm or smart-apply pass"
complete -c macup -n "__fish_use_subcommand" -a "check" -d "Fast parallel read-only update check"
complete -c macup -n "__fish_use_subcommand" -a "audit" -d "Audit unmanaged apps, Sparkle feeds, Rosetta apps & Go tools (--deep)"
complete -c macup -n "__fish_use_subcommand" -a "adopt" -d "Adopt unmanaged apps into Homebrew Cask"
complete -c macup -n "__fish_use_subcommand" -a "pin" -d "Pin formula, cask, --app, --go, --mas (or pin --list)"
complete -c macup -n "__fish_use_subcommand" -a "unpin" -d "Unpin formula, cask, --app, --go, or --mas"
complete -c macup -n "__fish_use_subcommand" -a "diff" -d "Show coalesced changes across runs or --since 7d"
complete -c macup -n "__fish_use_subcommand" -a "doctor" -d "13-check environment & shell self-check (Brew/Workbrew, PATH, TLS/proxy, schedule)"
complete -c macup -n "__fish_use_subcommand" -a "snapshot" -d "Export snapshot.json + Brewfile, or diff snapshots"
complete -c macup -n "__fish_use_subcommand" -a "providers" -d "List built-in, auto-discovered, and custom providers (--active)"
complete -c macup -n "__fish_use_subcommand" -a "history" -d "Show summary table of recent runs"
complete -c macup -n "__fish_use_subcommand" -a "last" -d "Open/print report #N"
complete -c macup -n "__fish_use_subcommand" -a "list" -d "List active steps in execution order"
complete -c macup -n "__fish_use_subcommand" -a "config" -d "Show, init, edit, or print path of config.toml"
complete -c macup -n "__fish_use_subcommand" -a "touchid" -d "Show, enable, or disable Touch ID first for sudo"
complete -c macup -n "__fish_use_subcommand" -a "notify" -d "Manage native macup.app notifications (AppIcon + macup:// deeplinks)"
complete -c macup -n "__fish_use_subcommand" -a "open" -d "Open a macup:// deeplink in your preferred terminal"
complete -c macup -n "__fish_use_subcommand" -a "completion" -d "Generate or install shell completions"

# Subcommand arguments
complete -c macup -n "__fish_seen_subcommand_from icons; and not __fish_seen_subcommand_from settings" -a "status preview setup"
complete -c macup -n "__fish_seen_subcommand_from icons; and not __fish_seen_subcommand_from settings" -l mode -d "Icon tier" -xa "auto nerd unicode ascii"
complete -c macup -n "__fish_seen_subcommand_from settings; and not __fish_seen_subcommand_from theme brand icons density width font show" -a "theme brand icons density width font show"
complete -c macup -n "__fish_seen_subcommand_from settings; and __fish_seen_subcommand_from theme" -a "cyberwarm midnight tokyo gruvbox catppuccin mono"
complete -c macup -n "__fish_seen_subcommand_from settings; and __fish_seen_subcommand_from brand" -a "sparkle bolt rocket fire apple terminal"
complete -c macup -n "__fish_seen_subcommand_from settings; and __fish_seen_subcommand_from icons" -a "auto nerd unicode ascii"
complete -c macup -n "__fish_seen_subcommand_from settings; and __fish_seen_subcommand_from density" -a "compact comfortable spacious"
complete -c macup -n "__fish_seen_subcommand_from settings; and __fish_seen_subcommand_from width" -a "0 80 100 120"
complete -c macup -n "__fish_seen_subcommand_from autopilot" -a "off prefetch smart-apply pause resume run-now status"
complete -c macup -n "__fish_seen_subcommand_from schedule" -a "status install pause resume uninstall run-now"
complete -c macup -n "__fish_seen_subcommand_from schedule daemon" -l mode -d "Schedule mode" -xa "off prefetch smart-apply"
complete -c macup -n "__fish_seen_subcommand_from schedule" -l every -d "Scan every N hours" -xa "4h 6h 12h"
complete -c macup -n "__fish_seen_subcommand_from schedule" -l at -d "Daily time, 24h HH:MM" -x
complete -c macup -n "__fish_seen_subcommand_from rollback" -a "(macup rollback --complete 2>/dev/null)"
complete -c macup -n "__fish_seen_subcommand_from snapshot" -a "diff list"
complete -c macup -n "__fish_seen_subcommand_from config" -a "show init edit path"
complete -c macup -n "__fish_seen_subcommand_from completion" -a "zsh bash fish install"
complete -c macup -n "__fish_seen_subcommand_from adopt" -a "(macup adopt --complete 2>/dev/null)"
complete -c macup -n "__fish_seen_subcommand_from pin unpin" -l list -d "List all held/pinned/snoozed items"
complete -c macup -n "__fish_seen_subcommand_from pin unpin" -l app -d "Target unmanaged app"
complete -c macup -n "__fish_seen_subcommand_from pin unpin" -l go -d "Target Go tool binary"
complete -c macup -n "__fish_seen_subcommand_from pin unpin" -l mas -d "Target Mac App Store ID"
complete -c macup -n "__fish_seen_subcommand_from providers" -l active -d "Show only active providers on this Mac"
complete -c macup -n "__fish_seen_subcommand_from rollback" -l no-pin -d "Do not pin restored formula after rollback"
complete -c macup -n "__fish_seen_subcommand_from rollback" -s y -l yes -d "With --last, restore without asking"
complete -c macup -n "__fish_seen_subcommand_from report last; and not __fish_seen_subcommand_from fleet" -l tab -d "Open report on specific tab" -xa "overview changes attention steps logs apps history"
complete -c macup -n "__fish_seen_subcommand_from notify" -a "status setup test"
complete -c macup -n "__fish_seen_subcommand_from notify" -l test -d "Send a test macOS notification banner"
complete -c macup -n "__fish_seen_subcommand_from open" -xa "` + completionDeepLinks + `"

# Offer a flag only where macup reads it; every other command refuses it.
set -l general -c macup -n "not __fish_seen_subcommand_from init plan menubar fleet snapshot"
set -l runs -c macup -n "not __fish_seen_subcommand_from init plan menubar fleet settings icons report status autopilot rollback schedule daemon audit adopt pin unpin diff doctor snapshot providers history last list config touchid notify open completion"
complete -c macup -n "not __fish_seen_subcommand_from fleet snapshot config settings icons open notify schedule pin unpin touchid report last autopilot daemon completion" -s n -l dry-run -d "Preview updates without making changes"
complete $runs -s i -l interactive -d "Open native Step Picker"
complete $runs -l only -d "Run only matching steps or groups" -xa "(macup list --complete 2>/dev/null)"
complete -c macup -n "not __fish_seen_subcommand_from init plan menubar fleet settings icons report status autopilot schedule daemon audit adopt pin unpin diff doctor snapshot history last config touchid notify open completion" -l list -d "List active steps or rollback snapshots"
complete -c macup -n "not __fish_seen_subcommand_from init plan menubar fleet settings icons status autopilot schedule daemon audit adopt pin unpin diff doctor snapshot providers history list config touchid notify open completion" -l last -d "Open or print Nth newest run (or roll back latest snapshot)"
complete -c macup -n "__fish_seen_subcommand_from diff" -l since -d "Time window for diff" -xa "24h 3d 7d 14d 30d"
complete -c macup -n "__fish_seen_subcommand_from audit" -l deep -d "Deep hygiene audit (deprecated brew, Rosetta apps & Go tools, orphans)"
complete -c macup -n "__fish_seen_subcommand_from status" -l prompt -d "Compact shell prompt badge"
complete -c macup -n "__fish_seen_subcommand_from status" -l greeting -d "Single-line login greeting for status"
complete -c macup -n "__fish_seen_subcommand_from autopilot daemon" -l explain -d "Explain Autopilot risk & policy verdicts without applying"
complete -c macup -n "__fish_seen_subcommand_from rollback" -l prune -d "Delete expired rollback snapshots"
complete -c macup -n "__fish_seen_subcommand_from rollback" -l unquarantine -d "Clear 3-strike quarantine for a package"
complete $general -l full -d "Static full Bento report"
complete $general -l compact -d "Force compact Hero+KPI card"
complete $general -l full-card -d "Force full Bento card"
complete $general -l stay -d "Keep interactive report open after live run"
complete $general -l no-stay -d "Auto-exit after live run and print static Bento card"
complete -c macup -n "not __fish_seen_subcommand_from init plan menubar fleet" -l md -d "Output GitHub-flavored Markdown"
complete -c macup -l json -d "Output structured JSON"
complete -c macup -l plain -d "Pure 7-bit ASCII, no color"
complete -c macup -l icons -d "Icon tier override" -xa "auto nerd unicode ascii"
complete -c macup -s v -l verbose -d "Stream raw command output"
complete $runs -l serial -d "Disable DAG parallelism"
complete -c macup -n "__fish_seen_subcommand_from touchid" -l enable -d "Enable Touch ID in /etc/pam.d/sudo_local"
complete -c macup -n "__fish_seen_subcommand_from touchid" -l disable -d "Disable Touch ID in /etc/pam.d/sudo_local"
complete -c macup -n "__fish_seen_subcommand_from adopt" -l all -d "Adopt all adoptable apps"
complete -c macup -n "not __fish_seen_subcommand_from init plan menubar fleet settings icons report status autopilot schedule audit pin unpin diff doctor snapshot providers history last list config touchid notify open completion" -l force -d "Force upgrade, bypass offline pre-flight, or bypass daemon guards"
complete $runs -l include-snoozed -d "Bypass active rules.json snoozes for this run"
complete -c macup -n "__fish_seen_subcommand_from check fleet" -l exit-code -d "For check or fleet, exit 10 for pending items or policy review"
complete -c macup -l version -d "Print version and exit"
complete -c macup -s h -l help -d "Show help"
`

func detectUserShell() string {
	sh := filepath.Base(strings.TrimSpace(os.Getenv("SHELL")))
	switch sh {
	case "bash", "fish", "zsh":
		return sh
	default:
		return "zsh"
	}
}

func findShellCompletion() (path string, shellName string, ok bool) {
	home, _ := os.UserHomeDir()
	type cand struct {
		path  string
		shell string
	}
	candidates := []cand{
		{filepath.Join(home, ".zsh", "completions", "_macup"), "zsh"},
		{filepath.Join(home, ".local", "share", "zsh", "site-functions", "_macup"), "zsh"},
		{filepath.Join(home, ".oh-my-zsh", "custom", "completions", "_macup"), "zsh"},
		{"/opt/homebrew/share/zsh/site-functions/_macup", "zsh"},
		{"/usr/local/share/zsh/site-functions/_macup", "zsh"},
		{filepath.Join(home, ".config", "fish", "completions", "macup.fish"), "fish"},
		{"/opt/homebrew/share/fish/vendor_completions.d/macup.fish", "fish"},
		{"/usr/local/share/fish/vendor_completions.d/macup.fish", "fish"},
		{filepath.Join(home, ".local", "share", "bash-completion", "completions", "macup"), "bash"},
		{"/opt/homebrew/etc/bash_completion.d/macup", "bash"},
		{"/usr/local/etc/bash_completion.d/macup", "bash"},
	}
	for _, c := range candidates {
		if _, err := os.Stat(c.path); err == nil {
			return c.path, c.shell, true
		}
	}
	return "", "", false
}

// staleShellCompletion returns the first copy in the home folder that differs
// from this version's script. `completion install` copies never update.
func staleShellCompletion() (path, shellName string, ok bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", false
	}
	for _, c := range []struct{ rel, shell, script string }{
		{".zsh/completions/_macup", "zsh", zshCompletionScript},
		{".local/share/bash-completion/completions/macup", "bash", bashCompletionScript},
		{".config/fish/completions/macup.fish", "fish", fishCompletionScript},
	} {
		p := filepath.Join(home, c.rel)
		if data, err := os.ReadFile(p); err == nil && string(data) != c.script {
			return p, c.shell, true
		}
	}
	return "", "", false
}

// bashSourceLine loads the installed completion in a bash without bash-completion.
const bashSourceLine = `source "$HOME/.local/share/bash-completion/completions/macup"`

// installShellCompletion writes the completion file for zsh, bash, or fish and returns
// the destination path, any profile update note, and any error.
func installShellCompletion(targetShell string) (destPath string, rcNote string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	switch targetShell {
	case "bash":
		destPath = filepath.Join(home, ".local", "share", "bash-completion", "completions", "macup")
		if err := state.WriteAtomic(destPath, []byte(bashCompletionScript), 0o644); err != nil {
			return "", "", err
		}
		return destPath, "Stock macOS bash does not load it. Add this line to ~/.bash_profile:", nil

	case "fish":
		destPath = filepath.Join(home, ".config", "fish", "completions", "macup.fish")
		if err := state.WriteAtomic(destPath, []byte(fishCompletionScript), 0o644); err != nil {
			return "", "", err
		}
		return destPath, "Fish auto-loads ~/.config/fish/completions/macup.fish immediately", nil

	default: // zsh
		destPath = filepath.Join(home, ".zsh", "completions", "_macup")
		if err := state.WriteAtomic(destPath, []byte(zshCompletionScript), 0o644); err != nil {
			return "", "", err
		}
		rcDir := os.Getenv("ZDOTDIR")
		if !filepath.IsAbs(rcDir) {
			rcDir = home
		}
		return destPath, ensureZshCompletionFpath(filepath.Join(rcDir, ".zshrc")), nil
	}
}

// ensureZshCompletionFpath adds the completion folder to fpath ahead of
// compinit, or says which line to add when zshrc cannot be changed.
func ensureZshCompletionFpath(zshrcPath string) string {
	shown := state.ShortPath(zshrcPath)
	manual := "Add to " + shown + " before compinit: fpath=(~/.zsh/completions $fpath)"
	writeTarget := zshrcPath
	if resolved, rerr := filepath.EvalSymlinks(zshrcPath); rerr == nil && resolved != "" {
		writeTarget = resolved
	}
	data, rerr := os.ReadFile(writeTarget)
	if rerr != nil && !os.IsNotExist(rerr) {
		return manual
	}
	lines := strings.SplitAfter(string(data), "\n")
	insert := -1
	for i, ln := range lines {
		// Only live code counts; a comment may mention either word.
		code, _, _ := strings.Cut(strings.TrimSpace(ln), " #")
		if strings.HasPrefix(code, "#") {
			continue
		}
		if strings.Contains(code, ".zsh/completions") {
			return "fpath already configured in " + shown
		}
		if insert < 0 && (strings.Contains(code, "compinit") || strings.Contains(code, "source $ZSH/oh-my-zsh.sh")) {
			insert = i
		}
	}
	snippet := "# macup zsh completions\nfpath=(~/.zsh/completions $fpath)\n"
	var txt string
	if insert >= 0 {
		txt = strings.Join(lines[:insert], "") + snippet + "\n" + strings.Join(lines[insert:], "")
	} else {
		if txt = strings.TrimRight(string(data), "\n"); txt != "" {
			txt += "\n\n"
		}
		txt += snippet + "autoload -Uz compinit && compinit\n"
	}
	perm := os.FileMode(0o600)
	if st, serr := os.Stat(writeTarget); serr == nil {
		perm = st.Mode().Perm()
	}
	if err := state.WriteAtomic(writeTarget, []byte(txt), perm); err != nil {
		return manual
	}
	return "Added ~/.zsh/completions to fpath in " + shown
}

func cmdCompletion(fl cliFlags) int {
	sub := detectUserShell()
	if len(fl.subArgs) > 0 {
		sub = strings.ToLower(fl.subArgs[0])
	}
	switch sub {
	case "zsh":
		fmt.Print(zshCompletionScript)
		return 0
	case "bash":
		fmt.Print(bashCompletionScript)
		return 0
	case "fish":
		fmt.Print(fishCompletionScript)
		return 0
	case "install":
		target := detectUserShell()
		if len(fl.subArgs) > 1 {
			cand := strings.ToLower(fl.subArgs[1])
			if cand == "zsh" || cand == "bash" || cand == "fish" {
				target = cand
			} else {
				fmt.Fprintf(os.Stderr, "macup completion install: unsupported shell %q (supported: zsh, bash, fish)\n", cand)
				return 2
			}
		}
		destPath, rcNote, err := installShellCompletion(target)
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup completion install: %v\n", err)
			return 1
		}
		_, _, theme := resolveUI(nil, fl)
		cols := termWidth()
		w := ui.StaticWidth(cols)
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines := []string{
			gs.Render(g) + fmt.Sprintf(" Installed %s completion to ", target) + theme.Cyan.Render(state.ShortPath(destPath)),
			theme.Dim.Render(rcNote),
		}
		if target == "zsh" {
			lines = append(lines, theme.Dim.Render("Reload your shell: ")+theme.Cyan.Render("exec zsh"))
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Terminal, "macup completion install"), target, lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		if target == "bash" {
			// Outside the card, so a narrow terminal cannot cut the line.
			fmt.Println(bashSourceLine)
		}
		return 0
	default:
		fmt.Fprintf(os.Stderr, "macup completion: unsupported target %q (supported: zsh, bash, fish, install)\n", sub)
		return 2
	}
}
