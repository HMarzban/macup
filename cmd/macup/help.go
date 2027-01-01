package main

import (
	"fmt"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/ui"
)

func printSubcmdUsage(sub string, theme ui.Theme) bool {
	ascii := theme.IsASCII()
	w := ui.StaticWidth(termWidth())
	var title, usage string
	var rows []string
	switch sub {
	case "autopilot":
		title = "macup autopilot"
		usage = "macup autopilot [off|prefetch|smart-apply|pause|resume|run-now|status] [--explain] [--json|--plain]"
		rows = []string{
			"(default)               Open interactive Autopilot Control Plane (live guards, mode bar, staged queue)",
			"off|prefetch|smart-apply Switch Autopilot mode in [schedule] and reconcile the LaunchAgent",
			"pause / resume          Temporarily pause or resume autonomous background passes",
			"run-now                 Trigger an immediate background Autopilot pass via launchctl",
			"status                  Print static Autopilot Control Plane summary card",
			"--explain               Explain per-package risk tier & policy verdict without making changes",
		}
	case "rollback":
		title = "macup rollback"
		usage = "macup rollback [pkg|--list|--last|--prune|--unquarantine <pkg>] [--dry-run] [--force] [--no-pin] [--yes] [--json|--plain]"
		rows = []string{
			"--list                  List reversible formula keg & APFS CoW cask snapshots + quarantined packages",
			"<pkg>                   Restore the latest reversible snapshot for <pkg> offline",
			"--last                  Restore the most recent reversible snapshot across all packages",
			"--prune                 Delete expired snapshots while keeping retryable failed restores",
			"-n, --dry-run           Preview a restore, cleanup or quarantine change without applying it",
			"--unquarantine <pkg>    Clear 3-strike quarantine so Autopilot retries <pkg> again",
			"--force                 Cask rollback even if the app is running or was updated since",
			"--no-pin                Do not pin restored formula after rollback",
			"--yes                   With --last, restore without asking",
			"",
			"Scope: " + rollbackScopeHint,
			"Limit: " + rollbackLimitHint,
		}
	case "status":
		title = "macup status"
		usage = "macup status [--prompt|--greeting] [--json|--md|--plain]"
		rows = []string{
			"(default)               Cached 'While You Worked' and 'Needs Your Call' summary",
			"--prompt                Ultra-fast compact badge for shell prompts (excludes snoozed items)",
			"--greeting              Single-line login greeting when updates or autonomous work occurred",
		}
	case "schedule":
		title = "macup schedule"
		usage = "macup schedule [status|install|pause|resume|uninstall|run-now] [options]"
		rows = []string{
			"status                  Show launchd agent state, guards, and cached pending count",
			"install                 Install LaunchAgent dev.macup.agent (persists mode/cadence to config.toml)",
			"pause / resume          Temporarily pause or resume background runs",
			"uninstall / run-now     Remove LaunchAgent plist or trigger an immediate background pass",
			"",
			"--mode off|prefetch|smart-apply   Autopilot mode (default: prefetch)",
			"--every 6h                        Periodic scan interval in hours (e.g. 4h, 6h, 12h)",
			"--at HH:MM                        Daily wall-clock schedule (24h, e.g. 08:30)",
		}
	case "adopt":
		title = "macup adopt"
		usage = "macup adopt [cask...] [--all] [--force] [--dry-run] [--json]"
		rows = []string{
			"<cask>...               Adopt specific unmanaged /Applications apps into Homebrew Cask",
			"--all                   Adopt every adoptable unmanaged app (skips currently open apps)",
			"--force                 Upgrade version-mismatched apps cleanly during adoption",
			"-n, --dry-run           Preview exact brew install --cask --adopt commands",
		}
	case "audit":
		title = "macup audit"
		usage = "macup audit [--deep] [--json|--md|--plain]"
		rows = []string{
			"(default)               Audit unmanaged /Applications apps & Sparkle appcast updates",
			"--deep                  Also check deprecated/disabled Brew packages, Rosetta x86_64 apps & Go tools, Intel Brew, and orphaned leaves",
		}
	case "check":
		title = "macup check"
		usage = "macup check [--only LIST] [--exit-code] [--include-snoozed] [--stay|--no-stay] [--json|--md|--plain]"
		rows = []string{
			"(default)               Fast parallel read-only check of available updates (equivalent to --dry-run)",
			"--only LIST             Check only matching step numbers, IDs, aliases (e.g. go,python), or lanes",
			"--exit-code             Exit 10 if updates are pending, 0 if clean, 1 on failure (disables TUI)",
			"--include-snoozed       Bypass active rules.json snoozes for this check",
			"--stay / --no-stay      Keep interactive report open or auto-exit to static Bento card",
			"--json / --md / --plain Output structured JSON, GitHub Markdown, or pure 7-bit ASCII",
		}
	case "providers":
		title = "macup providers"
		usage = "macup providers [--active] [--json|--md|--plain]"
		rows = []string{
			"(default)               List built-in, auto-discovered, and config.toml providers with status & autonomy",
			"--active                Show only providers currently active on this Mac",
			"--json / --md / --plain Output structured JSON, GitHub Markdown table, or pure 7-bit ASCII",
			"",
			`Tip: disable any step via disable_steps = ["<id>"] in ~/.config/macup/config.toml`,
		}
	case "snapshot":
		title = "macup snapshot"
		usage = "macup snapshot [list|diff [A] [B]] [--json|--md|--plain]"
		rows = []string{
			"(default)               Export snapshot.json + Brewfile (Brew, MAS, unmanaged apps, Go/npm/editor inventory)",
			"list                    List archived timestamped snapshots",
			"diff [A] [B]            Compare two archived snapshots for out-of-band machine drift (default: 1 vs 2)",
			"--json / --md / --plain Output structured JSON, GitHub Markdown, or pure 7-bit ASCII",
		}
	case "doctor":
		title = "macup doctor"
		usage = "macup doctor [--json|--md|--plain]"
		rows = []string{
			"(default)               Run 13-check environment & shell self-check (binary, config, Touch ID, completions,",
			"                        Homebrew/Workbrew, container engine, state/logs, disk space, schedule, Brew hygiene,",
			"                        terminal icons, $PATH binary shadowing, corporate TLS/proxy)",
			"--json / --md / --plain Output structured JSON, GitHub Markdown, or pure 7-bit ASCII",
		}
	case "config":
		title = "macup config"
		usage = "macup config [show|init|edit|path] [--json|--plain]"
		rows = []string{
			"show (default)          Print ~/.config/macup/config.toml (or built-in defaults if not created yet)",
			"init                    Create starter ~/.config/macup/config.toml (never overwrites an existing file)",
			"edit                    Edit config.toml in $VISUAL/$EDITOR with automatic TOML validation",
			"path                    Print resolved path to config.toml",
			"--json                  Print effective parsed configuration as JSON",
		}
	case "plan":
		title = "macup plan"
		usage = "macup plan [--json|--plain]"
		rows = []string{"Review cached updates by urgency, impact, upgrade risk and rollback requirements.",
			"Run macup check to refresh. No packages are changed."}
	case "menubar":
		title = "macup menubar"
		usage = "macup menubar [-n|--dry-run] [--plain|--json]"
		rows = []string{
			"Show a macOS menu bar item until you quit. Reads local status every minute.",
			"-n, --dry-run           Print one snapshot without opening the menu",
			"--plain / --json        Print one snapshot as 7-bit ASCII or JSON",
		}
	case "fleet":
		title = "macup fleet"
		usage = "macup fleet report <alias> | macup fleet summary [--json] [--exit-code]"
		rows = []string{"report <alias>          Check this Mac against [team] and use a non-identifying label",
			"summary                 Combine JSON reports from stdin under the local policy",
			"--json                  Print JSON without host names, paths or package lists",
			"--exit-code             Exit 10 for review, 0 within policy, 1 on read errors",
			"Aliases use 1-48 letters, digits, dots, dashes or underscores. Start with a letter or digit."}
	case "init":
		title = "macup init"
		usage = "macup init [--quick] [--dry-run] [--plain|--json]"
		rows = []string{
			"--quick                 Create only a missing starter config, without prompts",
			"--dry-run               Preview quick setup without writing files",
			"--json                  Use quick setup and return a structured result",
			"(default)               Interactive first-run setup wizard (zero silent system edits)",
			"                        Initializes config.toml if absent and offers opt-in setup for icons,",
			"                        shell completions, Touch ID sudo, and background schedule",
			"--plain                 Non-interactive 7-bit ASCII summary (initializes config.toml if missing)",
		}
	case "diff":
		title = "macup diff"
		usage = "macup diff [A] [B] [--since DUR] [--json|--md|--plain]"
		rows = []string{
			"(default)               Compare run #1 vs #2",
			"A B                     Coalesce changes across runs #A through #B (e.g. macup diff 1 5)",
			"--since DUR             Aggregate changes over a window (e.g. 24h, 7d, 2w)",
		}
	case "icons":
		title = "macup icons"
		usage = "macup icons [status|preview|setup] [--mode auto|nerd|unicode|ascii]"
		rows = []string{
			"status                  Show detected terminal, effective icon tier, and installed Nerd Fonts",
			"preview                 Compare Nerd Font, Standard Unicode, and ASCII icon tiers side-by-side",
			"setup                   Guided visual test + optional Symbols Nerd Font Mono install & config",
			"--mode MODE             Non-interactively persist icons = MODE in ~/.config/macup/config.toml",
		}
	case "pin", "unpin":
		title = "macup " + sub
		usage = "macup " + sub + " [--list | --app <App> | --go <tool> | --mas <id> | <formula|cask>...]"
		rows = []string{
			"--list                  Show all pinned formulae, ignored casks/apps/Go/MAS tools, and active snoozes",
			"<pkg>...                Pin/unpin a Homebrew formula or toggle a cask in ignore_casks",
			"--app <App>             Toggle an unmanaged app in ignore_apps",
			"--go <tool>             Toggle a Go tool binary in ignore_go_tools",
			"--mas <id>              Toggle a Mac App Store app ID in ignore_mas",
		}
	case "settings":
		title = "macup settings"
		usage = "macup settings [theme|brand|icons|density|width|font|show] [value]"
		rows = []string{
			"(default)               Launch interactive Preferences & Theme Studio with live preview",
			"theme [NAME]            List or set color theme (cyberwarm, midnight, tokyo, gruvbox, catppuccin, mono)",
			"brand [NAME]            List or set custom brand icon (sparkle, bolt, rocket, fire, apple, terminal)",
			"icons [MODE]            Set icon tier (auto, nerd, unicode, ascii)",
			"density [NAME]          Set layout density (compact, comfortable, spacious)",
			"width [0|80..220]       Set max layout width cap (0 = auto full terminal width)",
			"font                    Show detected terminal/font/bg telemetry and font sizing guide",
			"show / --plain / --json Print current preference summary",
		}
	case "touchid":
		title = "macup touchid"
		usage = "macup touchid [--enable|--disable] [--json|--plain]"
		rows = []string{
			"(default)               Show current Touch ID sudo status in /etc/pam.d/sudo_local",
			"--enable                Enable Touch ID first (password fallback) atomically in /etc/pam.d/sudo_local",
			"--disable               Disable pam_tid.so in /etc/pam.d/sudo_local (preserves other PAM entries)",
		}
	case "notify":
		title = "macup notify"
		usage = "macup notify [status|setup|test] [--test] [--json|--plain]"
		rows = []string{
			"status (default)        Show native macup.app notifier bundle status, terminal & deeplink scheme",
			"setup                   Create and ad-hoc sign ~/Library/Application Support/macup/macup.app (AppIcon + macup://)",
			"test / --test           Send a test banner. All Macup banners open the latest alert.",
		}
	case "open":
		title = "macup open"
		usage = "macup open [macup://<route>]"
		rows = []string{
			"(default)               Open the last notification's deeplink in your preferred terminal",
			"macup://plan            Open the cached update plan",
			"macup://check           Run a fresh update check",
			"macup://attention       Open the 7-tab report directly on Tab 3 Attention",
			"macup://report          Open the latest 7-tab report (also changes, steps, logs, apps, history)",
			"macup://rollback        Open offline rollback inspector (also autopilot, doctor, settings, status)",
		}
	case "report", "last":
		title = "macup report"
		usage = "macup report [N] [--tab NAME] [--full|--compact] [--md|--json|--plain]"
		rows = []string{
			"(default)               Open the report of the last run (1); N counts back from it",
			"last [N]                The same, by another name",
			"--tab NAME              overview, changes, attention, steps, logs, apps or history",
		}
	case "daemon":
		title = "macup daemon"
		usage = "macup daemon [--explain] [--mode off|prefetch|smart-apply] [--json|--plain]"
		rows = []string{
			"(default)               Run one background pass now, as the launchd agent does",
			"--explain               Say what a pass would do for each package, without doing it",
			"Turn background work on or off with: macup autopilot",
		}
	case "history":
		title = "macup history"
		usage = "macup history [--json|--plain]"
		rows = []string{
			"(default)               List recent runs; open one with: macup report N",
		}
	case "completion":
		title = "macup completion"
		usage = "macup completion [zsh|bash|fish|install]"
		rows = []string{
			"zsh | bash | fish       Print the completion script",
			"install [shell]         Write it where your shell looks for it",
		}
	default:
		return false
	}
	if ascii {
		fmt.Printf("%s\n\nUsage: %s\n\n", title, usage)
		for _, r := range rows {
			fmt.Println("  " + r)
		}
		return true
	}
	body := []string{theme.Dim.Render("Usage  ") + theme.Cyan.Render(usage), ""}
	for _, r := range rows {
		if r == "" {
			body = append(body, "")
		} else {
			body = append(body, "  "+r)
		}
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Brand, title), "subcommand help", body, w, 0, theme.BorderFocus, theme.BorderFocusC, theme), termWidth()))
	return true
}

// printAllUsage lists every command and option.
func printAllUsage(mode ui.RenderMode, theme ui.Theme) {
	if mode == ui.ModeASCII {
		fmt.Printf(`macup %s - fast, parallel, auto-discovering Mac update orchestrator

Usage: macup [command] [options]

Daily:
  (default), run          Run DAG-parallel update -> Interactive 7-Tab Report
  plan                    Review cached update priorities, impact and rollback options
  menubar                 Show local status in the macOS menu bar
  fleet report|summary    Check team policy or combine offline reports
  check                   Fast parallel read-only check of available updates (--dry-run)
  report [N] / last [N]   Open Interactive 7-Tab Report for run #N (default 1)
  status [--prompt|--greeting]
                          Cached 'While You Worked' summary, prompt badge, or login line

Autopilot & Safety:
  autopilot [mode|...]    Interactive Autopilot Control Plane (live guards, modes, --explain)
  rollback [pkg|--list]   Instant offline rollback for formula kegs & APFS CoW cask backups
  schedule [install|...]  Manage launchd background agent (off | prefetch | smart-apply)
  daemon [--explain]      Run one background pass (or --explain policy verdicts dry-run)

Inspect & Hygiene:
  audit [--deep]          Audit unmanaged apps & Sparkle (--deep: deprecated brew, Rosetta apps & Go tools, orphans)
  adopt [cask...]         Adopt unmanaged /Applications apps into Homebrew Cask (--all|--force|--dry-run)
  pin / unpin <pkg...>    Pin/unpin formula, cask, --app, --go, --mas (or pin --list)
  diff [A] [B]            Show coalesced changes across runs or --since 7d
  history                 Show summary table of recent runs
  snapshot [diff|list]    Export snapshot.json + Brewfile, or diff archived snapshots
  providers [--active]    Show discovered providers with status & autonomy (or 'list' active steps)

Setup:
  init [--quick]          Guided setup or create only the starter config
  settings [theme|...]    Interactive Preferences & Theme Studio (themes, Autopilot, icons, density)
  icons [status|preview|setup]
                          Inspect, preview, or configure Nerd Font / Unicode / ASCII terminal icons
  doctor                  13-check environment & shell self-check (Brew/Workbrew, PATH, TLS/proxy, schedule)
  config [show|init|edit|path]
                          Inspect, initialize, or edit ~/.config/macup/config.toml (validates TOML)
  touchid [--enable|--disable]
                          Show, enable, or disable Touch ID first (password fallback) for sudo
  notify [status|setup|--test]
                          Manage native macup.app notifications (AppIcon + macup:// click deeplinks)
  open [macup://<route>]  Open a macup:// deeplink route in your preferred terminal
  completion [zsh|bash|fish|install]
                          Output or install native shell completions

Options:
  -i, --interactive       Launch native lane-grouped Step Picker, then interactive report
  -n, --dry-run           Preview what would be updated without making changes
      --only LIST         Run only matching step numbers, IDs, aliases (go,python), or lanes (comma-separated)
      --since DUR         Window for 'macup diff' (e.g. 7d, 2w, 24h)
      --icons MODE        Icon tier override: auto | nerd | unicode | ascii
      --include-snoozed   Bypass active rules.json snoozes for this run
      --force             Bypass offline pre-flight check (also used by adopt, rollback, daemon)
      --exit-code         Exit 10 for pending updates (check) or policy review (fleet), 1 on error
      --explain           Explain per-package Autopilot risk & policy verdicts without executing
      --greeting          Single-line login greeting for 'macup status --greeting'
      --list / --last [N] List active steps/snapshots or open/print Nth newest run report
      --full              Static full Bento report (every step, every change, full timings)
      --compact           Force compact Hero+KPI summary card
      --full-card         Force full Bento summary card
      --md / --json       Output GitHub-flavored Markdown or structured JSON
      --stay / --no-stay  Force interactive report open or auto-exit to static Bento card
  -v, --verbose           Stream raw command output (-v on its own prints the version)
      --plain             Pure 7-bit ASCII, no color, no TUI animation
      --serial            Disable DAG parallelism
  -V, --version           Print version and exit
  -h, --help              Show this help (also works per subcommand: macup autopilot --help)

Exit status: 0 ok, 1 update/command/pre_run failed, 130 interrupted

Config:  ~/.config/macup/config.toml  (add custom tools via [[custom_steps]])
State:   ~/.local/share/macup/        (runs/*.json, rollbacks/, rules.json, snapshot.json)
Logs:    ~/Library/Logs/macup/
`, config.Version)
		return
	}

	w := ui.StaticWidth(termWidth())
	ic := theme.Icons
	fmt.Println()
	banner := ui.RenderBrandBanner(theme, config.Version, "UNIFIED SHELL", theme.PillInfo,
		"fast, parallel, auto-discovering macOS update orchestrator",
		fmt.Sprintf("Usage: macup [command] [options] · icons: %s", theme.IconMode.String()), w)
	fmt.Println(ui.ShellMargin(banner, termWidth()))
	fmt.Println()

	row := func(cmd, desc string) string {
		return "  " + theme.Cyan.Render(ui.PadRightRunes(cmd, 28, false)) + "  " + desc
	}
	cmds := []string{
		theme.LaneHdr.Render(ui.IconPrefix(ic.TabOverview, "DAILY")),
		row("(default), run", "Run DAG-parallel update → Interactive 7-Tab Report"),
		row("plan", "Review cached update priorities, impact and rollback options"),
		row("menubar", "Show local status in the macOS menu bar"),
		row("fleet report|summary", "Check team policy or combine offline reports"),
		row("check", "Fast parallel read-only check of available updates (--dry-run)"),
		row("report [N] / last [N]", "Open Interactive 7-Tab Report for run #N (incl. [P] Autopilot, [b] Rollback)"),
		row("status [--prompt|--greeting]", "Cached 'While You Worked' summary, prompt badge, or login line"),
		"",
		theme.LaneHdr.Render(ui.IconPrefix(ic.Autopilot, "AUTOPILOT & SAFETY")),
		row("autopilot [mode|...]", "Interactive Autopilot Control Plane (live guards, modes, --explain)"),
		row("rollback [pkg|--list]", "Instant offline rollback for formula kegs & APFS CoW cask backups"),
		row("schedule [install|...]", "Manage launchd agent (off | prefetch | smart-apply)"),
		row("daemon [--explain]", "Run one background pass (or --explain policy verdicts dry-run)"),
		"",
		theme.LaneHdr.Render(ui.IconPrefix(ic.TabApps, "INSPECT & HYGIENE")),
		row("audit [--deep]", "Unmanaged apps & Sparkle (--deep: deprecated brew, Rosetta apps & Go, orphans)"),
		row("adopt [cask...]", "Adopt unmanaged apps into Homebrew Cask (--all | --force | --dry-run)"),
		row("pin / unpin <pkg>", "Pin/unpin formula, cask, --app, --go, --mas (or pin --list)"),
		row("diff [A] [B]", "Show coalesced changes across runs or --since 7d"),
		row("history / snapshot", "Browse recent runs, export Brewfile, or diff archived snapshots"),
		row("providers [--active]", "List discovered providers with status & autonomy (or 'list' active steps)"),
		"",
		theme.LaneHdr.Render(ui.IconPrefix(ic.Shield, "SETUP")),
		row("init [--quick]", "Guided setup or create only the starter config"),
		row("settings [theme|...]", "Interactive Preferences & Theme Studio (6 themes, Autopilot, brand icon)"),
		row("icons [status|setup]", "Inspect, preview, or set up Nerd Font / Unicode / ASCII icons"),
		row("doctor", "13-check environment & shell self-check (Brew/Workbrew, PATH, TLS/proxy)"),
		row("config [show|edit|init]", "Inspect, create, or edit config.toml with TOML validation"),
		row("touchid [--enable|--disable]", "Show, enable, or disable Touch ID first (password fallback) for sudo"),
		row("notify [status|setup|--test]", "Native macup.app notifications (AppIcon + macup:// click deeplinks)"),
		row("open [macup://<route>]", "Open a macup:// deeplink route in your preferred terminal"),
		row("completion [zsh|bash|fish]", "Generate or install native shell tab completions"),
	}
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(ic.Terminal, "Commands"), "subcommand help: macup <cmd> --help", cmds, w, 0, theme.Border, theme.BorderFg, theme), termWidth()))

	optRow := func(flag, desc string) string {
		return "  " + theme.Bold.Render(ui.PadRightRunes(flag, 24, false)) + "  " + desc
	}
	opts := []string{
		optRow("-i, --interactive", "Native lane-grouped Step Picker → Live DAG → 7-Tab Report"),
		optRow("-n, --dry-run", "Preview updates without making changes"),
		optRow("--only LIST", "Run matching step numbers, IDs, aliases (go,python), or lanes"),
		optRow("--since DUR", "Time window for 'macup diff' (e.g. 7d, 2w, 24h)"),
		optRow("--icons MODE", "Icon tier override: auto | nerd | unicode | ascii"),
		optRow("--include-snoozed", "Bypass active rules.json snoozes for this run"),
		optRow("--force", "Bypass offline pre-flight check (also adopt, rollback, daemon)"),
		optRow("--exit-code", "Exit 10 for pending updates (check) or policy review (fleet)"),
		optRow("--explain | --greeting", "Explain Autopilot policy verdicts or print 1-line status greeting"),
		optRow("--full | --compact", "Full static Bento card or compact Hero+KPI summary (--full-card)"),
		optRow("--json | --md | --plain", "Structured JSON, GitHub Markdown, or pure 7-bit ASCII output"),
		optRow("--stay | --no-stay", "Keep interactive report open or auto-exit after live run"),
		optRow("-v | --serial", "Stream raw command output or disable DAG parallelism"),
		optRow("-v | --version | -h", "Print version (-v, --version) or help (-h, --help)"),
		"",
		theme.Dim.Render("  Exit status: 0 ok, 1 update/command/pre_run failed, 130 interrupted"),
		theme.Dim.Render("  Config: ~/.config/macup/config.toml  ·  State: ~/.local/share/macup/  ·  Logs: ~/Library/Logs/macup/"),
	}
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(ic.Palette, "Options"), "v"+config.Version, opts, w, 0, theme.Border, theme.BorderFg, theme), termWidth()))
}
