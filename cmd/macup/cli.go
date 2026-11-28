package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

type cliFlags struct {
	subcmd      string
	subArgs     []string
	only        string
	interactive bool
	dryRun      bool
	list        bool
	last        bool
	lastN       int
	full        bool
	md          bool
	jsonOut     bool
	cardMode    string // auto | compact | full
	verbose     bool
	plain       bool
	icons       string // "", "auto", "nerd", "unicode", "ascii"
	serial      bool
	stayOpen    bool
	noStay      bool
	touchID     bool
	enable      bool
	deep        bool
	prompt      bool
	force       bool
	since       string
	complete    bool
	version     bool
	help        bool
}

var errCancelled = errors.New("cancelled")

func printJSON(v any) int {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return 0
}

// persistRunRecord renders and saves the ASCII summary, full ASCII, and Markdown artifacts for rec.
// Returns summaryASCII so callers can append it to the run log file without re-rendering.
func persistRunRecord(store *state.Store, rec *state.RunRecord, saveToStore bool) string {
	summaryASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: false, CardMode: "auto"})
	if !saveToStore {
		return summaryASCII
	}
	fullASCII := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeASCII, Full: true, CardMode: "full"})
	mdReport := ui.RenderReport(rec, ui.ReportOptions{Width: 100, Mode: ui.ModeMD, Full: true})
	_ = store.SaveRun(rec, summaryASCII, fullASCII, mdReport)
	return summaryASCII
}

func firstErrSummary(out string, code int) string {
	for _, l := range strings.Split(out, "\n") {
		low := strings.ToLower(l)
		if strings.Contains(low, "error:") || strings.Contains(low, "failed") {
			c := runner.CleanActivityLine(l)
			if len(c) > 100 {
				c = c[:100]
			}
			if c != "" {
				return c
			}
		}
	}
	return fmt.Sprintf("exit %d", code)
}

func selectSteps(steps []*engine.Step, est map[string]int, host, macos string, theme ui.Theme, fl cliFlags) (map[string]bool, error) {
	sel := make(map[string]bool, len(steps))
	if fl.only != "" {
		tokens := strings.Split(fl.only, ",")
		matchedAny := false
		for _, raw := range tokens {
			tok := strings.TrimSpace(raw)
			if tok == "" {
				continue
			}
			hit := false
			if n, err := strconv.Atoi(tok); err == nil {
				if n >= 1 && n <= len(steps) {
					sel[steps[n-1].ID] = true
					hit = true
				}
			} else {
				lc := strings.ToLower(tok)
				for _, st := range steps {
					if strings.Contains(strings.ToLower(st.ID), lc) ||
						strings.Contains(strings.ToLower(st.Name), lc) ||
						strings.Contains(strings.ToLower(st.ShortName), lc) {
						sel[st.ID] = true
						hit = true
					}
				}
			}
			if !hit {
				return nil, fmt.Errorf("no step matches %q (see 'macup --list')", tok)
			}
			matchedAny = true
		}
		if !matchedAny {
			return nil, fmt.Errorf("--only requires at least one step number or name")
		}
		return sel, nil
	}

	// Native Bubble Tea lane-grouped Step Picker (zero external `gum` dependency!).
	if fl.interactive && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) {
		w, h, _ := term.GetSize(int(os.Stdout.Fd()))
		pm := ui.NewPickerModel(ui.PickerConfig{
			Theme:  theme,
			Steps:  steps,
			Est:    est,
			Host:   host,
			MacOS:  macos,
			DryRun: fl.dryRun,
			Width:  w,
			Height: h,
		})
		prog := tea.NewProgram(pm, tea.WithAltScreen(), tea.WithMouseCellMotion())
		finalModel, err := prog.Run()
		if err != nil {
			return nil, err
		}
		if res, ok := finalModel.(ui.PickerModel); ok {
			if res.Cancelled() || !res.Confirmed() {
				return nil, errCancelled
			}
			return res.Selected(), nil
		}
		return nil, errCancelled
	}

	for _, st := range steps {
		sel[st.ID] = true
	}
	return sel, nil
}

func streamPlainEvents(events <-chan engine.Event, theme ui.Theme, verbose, silent bool) {
	for ev := range events {
		if silent {
			continue
		}
		if ev.Kind == engine.EventStepDone && ev.Record != nil {
			r := ev.Record
			if r.Status == state.StatusSkip && r.Summary == "not selected" {
				continue
			}
			g, gs := theme.StatusGlyph(r.Status)
			dur := ""
			if r.Status != state.StatusSkip {
				dur = ui.FormatDur(r.DurationSec)
			}
			fmt.Printf(" %s %02d %-20s %-48s %8s\n",
				gs.Render(g), r.Index,
				ui.PadRightRunes(r.ShortName, 20, theme.IsASCII()),
				ui.ClipRunes(ui.SanitizeText(r.Summary, theme.IsASCII()), 48, theme.IsASCII()),
				dur)
			for _, p := range r.Problems {
				if p.Message != r.Summary {
					pg, pgs := theme.StatusGlyph(p.Severity)
					fmt.Printf("       %s %s\n", pgs.Render(pg), ui.SanitizeText(p.Message, theme.IsASCII()))
				}
			}
		}
	}
}

func parseFlags(args []string) (cliFlags, error) {
	fl := cliFlags{lastN: 1, cardMode: "auto"}
	if os.Getenv("MACUP_VERBOSE") == "1" {
		fl.verbose = true
	}
	if os.Getenv("MACUP_PARALLEL") == "0" {
		fl.serial = true
	}

	knownSubcmds := map[string]bool{
		"run": true, "init": true, "icons": true, "settings": true, "check": true, "report": true, "audit": true, "adopt": true,
		"diff": true, "doctor": true, "snapshot": true, "providers": true,
		"history": true, "last": true, "list": true, "touchid": true,
		"config": true, "completion": true,
		"status": true, "schedule": true, "daemon": true, "pin": true, "unpin": true,
	}
	subcmdsAcceptingArgs := map[string]bool{
		"adopt": true, "config": true, "icons": true, "settings": true, "last": true, "report": true, "history": true,
		"touchid": true, "diff": true, "completion": true, "schedule": true,
		"daemon": true, "snapshot": true, "pin": true, "unpin": true, "audit": true, "status": true,
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if fl.subcmd == "" && knownSubcmds[arg] {
			fl.subcmd = arg
			continue
		}
		switch {
		case arg == "-i" || arg == "--interactive":
			fl.interactive = true
		case arg == "--dry-run" || arg == "-n":
			fl.dryRun = true
		case arg == "--only":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fl, fmt.Errorf("--only requires a step list (e.g. --only brew,rust)")
			}
			i++
			fl.only = args[i]
		case strings.HasPrefix(arg, "--only="):
			fl.only = strings.TrimPrefix(arg, "--only=")
			if strings.TrimSpace(fl.only) == "" {
				return fl, fmt.Errorf("--only requires a non-empty step list")
			}
		case arg == "--since":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fl, fmt.Errorf("--since requires a duration (e.g. --since 7d)")
			}
			i++
			fl.since = args[i]
		case strings.HasPrefix(arg, "--since="):
			fl.since = strings.TrimPrefix(arg, "--since=")
		case arg == "--complete":
			fl.complete = true
		case arg == "--list":
			fl.list = true
		case arg == "--last":
			fl.last = true
			if i+1 < len(args) {
				if n, err := strconv.Atoi(args[i+1]); err == nil && n >= 1 {
					fl.lastN = n
					i++
				}
			}
		case strings.HasPrefix(arg, "--last="):
			fl.last = true
			v := strings.TrimPrefix(arg, "--last=")
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return fl, fmt.Errorf("--last takes a positive run number")
			}
			fl.lastN = n
		case arg == "--full":
			fl.full = true
		case arg == "--md":
			fl.md = true
		case arg == "--json":
			fl.jsonOut = true
		case arg == "--compact":
			fl.cardMode = "compact"
		case arg == "--full-card":
			fl.cardMode = "full"
		case arg == "-v" || arg == "--verbose":
			fl.verbose = true
		case arg == "--plain":
			fl.plain = true
		case arg == "--icons":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fl, fmt.Errorf("--icons must be one of: auto, nerd, unicode, ascii")
			}
			i++
			if _, ok := ui.ParseIconMode(args[i]); !ok {
				return fl, fmt.Errorf("--icons must be one of: auto, nerd, unicode, ascii")
			}
			fl.icons = strings.ToLower(strings.TrimSpace(args[i]))
		case strings.HasPrefix(arg, "--icons="):
			val := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--icons=")))
			if _, ok := ui.ParseIconMode(val); !ok {
				return fl, fmt.Errorf("--icons must be one of: auto, nerd, unicode, ascii")
			}
			fl.icons = val
		case arg == "--serial":
			fl.serial = true
		case arg == "--stay":
			fl.stayOpen = true
		case arg == "--no-stay":
			fl.noStay = true
		case arg == "--touchid":
			fl.touchID = true
		case arg == "--enable":
			fl.enable = true
		case arg == "--deep":
			fl.deep = true
		case arg == "--prompt":
			fl.prompt = true
		case arg == "--force":
			fl.force = true
			if fl.subcmd == "adopt" {
				fl.subArgs = append(fl.subArgs, arg)
			}
		case arg == "--version" || arg == "-V" || (arg == "version" && fl.subcmd == ""):
			fl.version = true
		case arg == "-h" || arg == "--help" || (arg == "help" && fl.subcmd == ""):
			fl.help = true
		default:
			if subcmdsAcceptingArgs[fl.subcmd] {
				fl.subArgs = append(fl.subArgs, arg)
			} else {
				return fl, fmt.Errorf("unknown option %q", arg)
			}
		}
	}
	return fl, nil
}

func detectRenderMode(fl cliFlags) ui.RenderMode {
	if fl.md {
		return ui.ModeMD
	}
	if fl.plain || !term.IsTerminal(int(os.Stdout.Fd())) || os.Getenv("TERM") == "dumb" {
		return ui.ModeASCII
	}
	if os.Getenv("NO_COLOR") != "" {
		return ui.ModeMono
	}
	return ui.ModeColor
}

// resolveUI is the single resolution entrypoint across every macup subcommand.
func resolveUI(cfg *config.Config, fl cliFlags) (ui.RenderMode, ui.IconResolution, ui.Theme) {
	mode := detectRenderMode(fl)
	cfgIcons := ""
	if cfg != nil {
		cfgIcons = cfg.Icons
		ui.SetUIPrefs(ui.UIPrefs{
			Theme:     cfg.Theme,
			Density:   cfg.UIDensity,
			MaxWidth:  cfg.MaxWidth,
			BrandIcon: cfg.BrandIcon,
		})
	}
	res := ui.ResolveIconMode(ui.IconResolveInput{
		RenderMode: mode,
		PlainFlag:  fl.plain,
		CLIFlag:    fl.icons,
		EnvVar:     os.Getenv("MACUP_ICONS"),
		ConfigVal:  cfgIcons,
		StdoutTTY:  term.IsTerminal(int(os.Stdout.Fd())),
		PromptMode: fl.subcmd == "status" && fl.prompt,
	})
	return mode, res, ui.NewThemeWithIcons(mode, res.Effective)
}

func termWidth() int {
	w, _, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 {
		return 100
	}
	if w > 220 {
		return 220
	}
	if w < 60 {
		return 60
	}
	return w
}

func calcDAGTotalEst(steps []*engine.Step, sel map[string]bool, est map[string]int, parallel bool) int {
	if !parallel {
		sum := 0
		for _, st := range steps {
			if sel[st.ID] {
				sum += est[st.ID]
			}
		}
		return sum
	}
	laneTotals := make(map[state.Lane]int)
	for _, st := range steps {
		if !sel[st.ID] {
			continue
		}
		if st.Lane == state.LaneWrapup || st.Lane == state.LaneBrew {
			laneTotals[st.Lane] += est[st.ID]
		} else if est[st.ID] > laneTotals[st.Lane] {
			laneTotals[st.Lane] = est[st.ID]
		}
	}
	maxParallelLane := laneTotals[state.LaneBrew]
	for _, l := range []state.Lane{state.LaneToolchains, state.LaneSystem, state.LaneServices} {
		if laneTotals[l] > maxParallelLane {
			maxParallelLane = laneTotals[l]
		}
	}
	return maxParallelLane + laneTotals[state.LaneWrapup]
}

var reReboot = regexp.MustCompile(`(?i)(must|need to|should) reboot|re(boot|start) (is )?required|requires? a (reboot|restart)|(must|need to|should) restart (your |the )?(mac|computer|system)`)

func detectRebootNotice(logPath string) string {
	data, err := os.ReadFile(logPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.Contains(line, "restart required)") || strings.Contains(line, "[macos-updates]") {
			continue
		}
		if reReboot.MatchString(line) {
			clean := runner.CleanActivityLine(line)
			if len(clean) > 120 {
				clean = clean[:120]
			}
			return clean
		}
	}
	return ""
}

func readHostName() string {
	if out, err := exec.Command("scutil", "--get", "ComputerName").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return s
		}
	}
	h, _ := os.Hostname()
	return strings.TrimSuffix(h, ".local")
}

func readMacOSVersion() string {
	out, err := exec.Command("sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func sendNotification(title, msg string) {
	if _, err := exec.LookPath("osascript"); err != nil {
		return
	}
	cmd := exec.Command("osascript",
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		title, msg)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	_ = cmd.Start()
}

func notificationSummary(rec *state.RunRecord) string {
	v := "All good"
	if len(rec.Failures) > 0 {
		v = fmt.Sprintf("%d failure(s)", len(rec.Failures))
		if len(rec.Warnings) > 0 {
			v += fmt.Sprintf(", %d warning(s)", len(rec.Warnings))
		}
	} else if len(rec.Warnings) > 0 {
		v = fmt.Sprintf("%d warning(s)", len(rec.Warnings))
	} else if rec.TotalChanges > 0 {
		v = fmt.Sprintf("%d updated", rec.TotalChanges)
	}
	return fmt.Sprintf("%s · %s", v, ui.FormatDur(rec.DurationSec))
}

func printSubcmdUsage(sub string, theme ui.Theme) bool {
	ascii := theme.IsASCII()
	w := ui.StaticWidth(termWidth())
	var title, usage string
	var rows []string
	switch sub {
	case "schedule":
		title = "macup schedule"
		usage = "macup schedule [status|install|pause|resume|uninstall|run-now] [options]"
		rows = []string{
			"status                  Show launchd agent state, guards, and cached pending count",
			"install                 Install LaunchAgent dev.macup.agent (default: prefetch every 6h)",
			"pause / resume          Temporarily pause or resume background runs",
			"uninstall / run-now     Remove LaunchAgent plist or trigger an immediate background pass",
			"",
			"--mode prefetch|safe-apply   Background pass mode (default: prefetch)",
			"--every 6h                   Periodic interval in hours (e.g. 4h, 6h, 12h)",
			"--at HH:MM                   Daily wall-clock schedule (24h, e.g. 08:30)",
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
			"--deep                  Also check deprecated/disabled Brew packages, Rosetta x86_64 apps, and orphaned leaves",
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

func printUsage(mode ui.RenderMode, theme ui.Theme) {
	if mode == ui.ModeASCII {
		fmt.Printf(`macup %s - fast, parallel, auto-discovering Mac update orchestrator

Usage: macup [command] [options]

Daily:
  (default), run          Run DAG-parallel update -> Interactive 7-Tab Report
  check                   Fast parallel read-only check of available updates (--dry-run)
  report [N] / last [N]   Open Interactive 7-Tab Report for run #N (default 1)
  status [--prompt]       Instant (<1ms) cached update status or shell prompt badge

Inspect & Hygiene:
  audit [--deep]          Audit unmanaged apps, Sparkle feeds (--deep: deprecated brew, Rosetta, orphans)
  adopt [cask...]         Adopt unmanaged /Applications apps into Homebrew Cask (--all|--force|--dry-run)
  pin / unpin <pkg...>    Pin/unpin a Homebrew formula or ignore/re-enable a cask
  diff [A] [B]            Show coalesced changes across runs or --since 7d
  history                 Show summary table of recent runs
  snapshot [diff|list]    Export snapshot.json + Brewfile, or diff archived snapshots
  providers / list        Show discovered providers or list active steps in execution order

Automation:
  schedule [install|status|pause|resume|uninstall|run-now]
                          Manage autonomous launchd pre-warm / safe-apply agent
  daemon [--mode prefetch|safe-apply] [--force]
                          Run one background pre-warm or safe-apply pass

Setup:
  init                    Interactive first-run setup (config, icons, completions, Touch ID, schedule)
  settings [theme|...]    Interactive Preferences & Theme Studio (themes, custom icons, density, config)
  icons [status|preview|setup]
                          Inspect, preview, or configure Nerd Font / Unicode / ASCII terminal icons
  doctor                  Environment & shell self-check (config, icons, Touch ID, completions, Brew, Docker)
  config [show|init|edit|path]
                          Inspect, initialize, or edit ~/.config/macup/config.toml (validates TOML)
  touchid [--enable]      Show or enable Touch ID first (password fallback) for sudo
  completion [zsh|bash|fish|install]
                          Output or install native shell completions

Options:
  -i, --interactive       Launch native lane-grouped Step Picker, then interactive report
  -n, --dry-run           Preview what would be updated without making changes
      --only LIST         Run only matching step numbers or IDs/names (comma-separated)
      --since DUR         Window for 'macup diff' (e.g. 7d, 2w, 24h)
      --icons MODE        Icon tier override: auto | nerd | unicode | ascii
      --list / --last [N] List active steps or open/print Nth newest run report
      --full              Static full Bento report (every step, every change, full timings)
      --compact           Force compact Hero+KPI summary card
      --full-card         Force full Bento summary card
      --md / --json       Output GitHub-flavored Markdown or structured JSON
      --stay / --no-stay  Force interactive report open or auto-exit to static Bento card
  -v, --verbose           Stream raw command output directly to terminal
      --plain             Pure 7-bit ASCII, no color, no TUI animation
      --serial            Disable DAG parallelism
      --version           Print version and exit
  -h, --help              Show this help (also works per subcommand: macup schedule --help)

Config:  ~/.config/macup/config.toml  (add custom tools via [[custom_steps]])
State:   ~/.local/share/macup/        (runs/*.json, snapshot.json, Brewfile)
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
		return "  " + theme.Cyan.Render(ui.PadRightRunes(cmd, 26, false)) + "  " + desc
	}
	cmds := []string{
		theme.LaneHdr.Render(ui.IconPrefix(ic.TabOverview, "DAILY")),
		row("(default), run", "Run DAG-parallel update → Interactive 7-Tab Report"),
		row("check", "Fast parallel read-only check of available updates (--dry-run)"),
		row("report [N] / last [N]", "Open Interactive 7-Tab Report for run #N (incl. Apps, History, : palette)"),
		row("status [--prompt]", "Instant (<1ms) cached update summary or shell prompt badge"),
		"",
		theme.LaneHdr.Render(ui.IconPrefix(ic.TabApps, "INSPECT & HYGIENE")),
		row("audit [--deep]", "Unmanaged apps & Sparkle (--deep: deprecated brew, Rosetta, orphans)"),
		row("adopt [cask...]", "Adopt unmanaged apps into Homebrew Cask (--all | --force | --dry-run)"),
		row("pin / unpin <pkg>", "Pin Homebrew formula or ignore cask from automatic upgrades"),
		row("diff [A] [B]", "Show coalesced changes across runs or --since 7d"),
		row("history / snapshot", "Browse recent runs, export Brewfile, or diff archived snapshots"),
		row("providers / list", "List discovered providers or active steps in execution order"),
		"",
		theme.LaneHdr.Render(ui.IconPrefix(ic.Clock, "AUTOMATION")),
		row("schedule [install|...]", "Manage autonomous launchd pre-warm / safe-apply agent"),
		row("daemon [--mode ...]", "Run one background pre-warm or safe-apply pass"),
		"",
		theme.LaneHdr.Render(ui.IconPrefix(ic.Shield, "SETUP")),
		row("init", "Interactive first-run setup (config, icons, completions, Touch ID, schedule)"),
		row("settings [theme|...]", "Interactive Preferences & Theme Studio (6 themes, brand icon, density)"),
		row("icons [status|setup]", "Inspect, preview, or set up Nerd Font / Unicode / ASCII icons"),
		row("doctor", "Environment & shell self-check (config, icons, Touch ID, Brew, schedule)"),
		row("config [show|edit|init]", "Inspect, create, or edit config.toml with TOML validation"),
		row("touchid [--enable]", "Show or enable Touch ID first (password fallback) for sudo"),
		row("completion [zsh|bash|fish]", "Generate or install native shell tab completions"),
	}
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(ic.Terminal, "Commands"), "subcommand help: macup <cmd> --help", cmds, w, 0, theme.Border, theme.BorderFg, theme), termWidth()))

	optRow := func(flag, desc string) string {
		return "  " + theme.Bold.Render(ui.PadRightRunes(flag, 24, false)) + "  " + desc
	}
	opts := []string{
		optRow("-i, --interactive", "Native lane-grouped Step Picker → Live DAG → 7-Tab Report"),
		optRow("-n, --dry-run", "Preview updates without making changes"),
		optRow("--only LIST", "Run only matching step numbers or IDs/names (comma-separated)"),
		optRow("--since DUR", "Time window for 'macup diff' (e.g. 7d, 2w, 24h)"),
		optRow("--icons MODE", "Icon tier override: auto | nerd | unicode | ascii"),
		optRow("--full | --compact", "Full static Bento card or compact Hero+KPI summary (--full-card)"),
		optRow("--json | --md | --plain", "Structured JSON, GitHub Markdown, or pure 7-bit ASCII output"),
		optRow("--stay | --no-stay", "Keep interactive report open or auto-exit after live run"),
		optRow("-v | --serial", "Stream raw command output or disable DAG parallelism"),
		optRow("--version | -h, --help", "Print version or help"),
		"",
		theme.Dim.Render("  Config: ~/.config/macup/config.toml  ·  State: ~/.local/share/macup/  ·  Logs: ~/Library/Logs/macup/"),
	}
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(ic.Palette, "Options"), "v"+config.Version, opts, w, 0, theme.Border, theme.BorderFg, theme), termWidth()))
}
