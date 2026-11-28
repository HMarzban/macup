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

func selectSteps(steps []*engine.Step, est map[string]int, host, macos string, fl cliFlags) (map[string]bool, error) {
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
			Theme:  ui.NewTheme(detectRenderMode(fl)),
			Steps:  steps,
			Est:    est,
			Host:   host,
			MacOS:  macos,
			DryRun: fl.dryRun,
			Width:  w,
			Height: h,
		})
		prog := tea.NewProgram(pm, tea.WithAltScreen())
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

func streamPlainEvents(events <-chan engine.Event, mode ui.RenderMode, verbose, silent bool) {
	theme := ui.NewTheme(mode)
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
		"run": true, "init": true, "check": true, "report": true, "audit": true, "adopt": true,
		"diff": true, "doctor": true, "snapshot": true, "providers": true,
		"history": true, "last": true, "list": true, "touchid": true,
		"config": true, "completion": true,
		"status": true, "schedule": true, "daemon": true, "pin": true, "unpin": true,
	}
	subcmdsAcceptingArgs := map[string]bool{
		"adopt": true, "config": true, "last": true, "report": true, "history": true,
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
		case arg == "--version":
			fl.version = true
		case arg == "-h" || arg == "--help":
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

func printUsage(mode ui.RenderMode) {
	if mode == ui.ModeASCII {
		fmt.Printf(`macup %s - fast, parallel, auto-discovering Mac update orchestrator

Usage: macup [command] [options]

Commands:
  (default)               Run DAG-parallel update -> Interactive 7-Tab Report
  init                    Interactive first-run setup (config, completions, Touch ID, schedule)
  report [N]              Open Interactive 7-Tab Report for run #N (default 1)
  status [--prompt]       Instant (<1ms) cached update status or shell prompt badge
  schedule [install|status|pause|resume|uninstall|run-now]
                          Manage autonomous launchd pre-warm / safe-apply agent
  daemon [--mode prefetch|safe-apply] [--force]
                          Run one background pre-warm or safe-apply pass
  check                   Fast parallel read-only check of available updates (--dry-run)
  audit [--deep]          Audit unmanaged apps, Sparkle feeds (--deep: deprecated brew, Rosetta, orphans)
  adopt [cask...]         Adopt unmanaged /Applications apps into Homebrew Cask (--all|--force|--dry-run)
  pin / unpin <pkg...>    Pin/unpin a Homebrew formula or ignore/re-enable a cask
  diff [A] [B]            Show coalesced changes across runs or --since 7d
  doctor                  Run environment & shell self-check (config, Touch ID, Zsh, Brew, Docker, schedule)
  snapshot [diff|list]    Export snapshot.json + Brewfile, or diff archived snapshots
  providers               Show built-in, auto-discovered, and config.toml providers
  history                 Show summary table of recent runs
  last [N]                Open report #N (interactive on TTY; static with --full/--plain/--md/--json)
  list                    List active steps in execution order
  config [show|init|edit|path]  Inspect, initialize, or edit ~/.config/macup/config.toml (validates TOML)
  touchid [--enable]      Show or enable Touch ID first (password fallback) for sudo
  completion [zsh|bash|fish|install]  Output or install native shell completions

Options:
  -n, --dry-run           Preview what would be updated without making changes
  -i, --interactive       Launch native lane-grouped Step Picker, then interactive report
      --only LIST         Run only matching step numbers or IDs/names (comma-separated)
      --since DUR         Window for 'macup diff' (e.g. 7d, 2w, 24h)
      --list              List active steps in order and exit
      --last [N]          Open/print the Nth newest run report (default 1)
      --full              Static full Bento report (every step, every change, full timings)
      --md                Output GitHub-flavored Markdown
      --json              Output structured JSON (works across subcommands)
      --compact           Force compact Hero+KPI summary card
      --full-card         Force full Bento summary card
      --no-stay           Auto-exit after live run and print static Bento card
  -v, --verbose           Stream raw command output directly to terminal
      --plain             Pure 7-bit ASCII, no color, no TUI animation
      --serial            Disable DAG parallelism
      --version           Print version and exit
  -h, --help              Show this help

Config:  ~/.config/macup/config.toml  (add custom tools via [[custom_steps]])
State:   ~/.local/share/macup/        (runs/*.json, snapshot.json, Brewfile)
Logs:    ~/Library/Logs/macup/
`, config.Version)
		return
	}

	theme := ui.NewTheme(mode)
	w := termWidth() - 1
	fmt.Println()
	fmt.Println(ui.RenderShellMasthead(theme, config.Version, "UNIFIED SHELL", theme.TabActive, "", "Usage: macup [command] [options]", w))

	cmds := []string{
		theme.Cyan.Render(ui.PadRightRunes("(default)", 24, false)) + "Run DAG-parallel update → Interactive 7-Tab Report",
		theme.Cyan.Render(ui.PadRightRunes("init", 24, false)) + "Interactive first-run setup (config, completions, Touch ID, schedule)",
		theme.Cyan.Render(ui.PadRightRunes("report [N]", 24, false)) + "Open Interactive 7-Tab Report for run #N (incl. Apps, History, : palette)",
		theme.Cyan.Render(ui.PadRightRunes("status [--prompt]", 24, false)) + "Instant (<1ms) cached update summary or shell prompt badge",
		theme.Cyan.Render(ui.PadRightRunes("schedule [install|...]", 24, false)) + "Manage autonomous launchd pre-warm / safe-apply agent",
		theme.Cyan.Render(ui.PadRightRunes("check", 24, false)) + "Fast parallel read-only check of available updates (--dry-run)",
		theme.Cyan.Render(ui.PadRightRunes("audit [--deep]", 24, false)) + "Unmanaged apps & Sparkle (--deep: deprecated brew, Rosetta, orphans)",
		theme.Cyan.Render(ui.PadRightRunes("adopt [cask...]", 24, false)) + "Adopt unmanaged apps into Homebrew Cask (--all | --force | --dry-run)",
		theme.Cyan.Render(ui.PadRightRunes("pin / unpin <pkg>", 24, false)) + "Pin Homebrew formula or ignore cask from automatic upgrades",
		theme.Cyan.Render(ui.PadRightRunes("diff [A] [B]", 24, false)) + "Show coalesced changes across runs or --since 7d",
		theme.Cyan.Render(ui.PadRightRunes("doctor", 24, false)) + "Environment & shell self-check (config, Touch ID, Zsh, Brew, schedule)",
		theme.Cyan.Render(ui.PadRightRunes("snapshot [diff|list]", 24, false)) + "Export snapshot.json + Brewfile, or diff archived snapshots",
		theme.Cyan.Render(ui.PadRightRunes("providers", 24, false)) + "List built-in, auto-discovered, and config.toml providers",
		theme.Cyan.Render(ui.PadRightRunes("history / last [N]", 24, false)) + "Browse recent runs or open run #N",
		theme.Cyan.Render(ui.PadRightRunes("config [show|edit|init]", 24, false)) + "Inspect, create, or edit config.toml with TOML validation",
		theme.Cyan.Render(ui.PadRightRunes("touchid [--enable]", 24, false)) + "Show or enable Touch ID first (password fallback) for sudo",
		theme.Cyan.Render(ui.PadRightRunes("completion [zsh|bash|fish]", 26, false)) + "Generate or install native shell tab completions",
	}
	fmt.Println(ui.RenderTitledCard("Commands", "universal --json · --md · --plain", cmds, w, 0, theme.Border, theme.BorderFg, theme))

	opts := []string{
		theme.Bold.Render(ui.PadRightRunes("-i, --interactive", 22, false)) + "Native lane-grouped Step Picker → Live DAG → 7-Tab Report",
		theme.Bold.Render(ui.PadRightRunes("-n, --dry-run", 22, false)) + "Preview updates without making changes",
		theme.Bold.Render(ui.PadRightRunes("--only LIST", 22, false)) + "Run only matching step numbers or IDs/names (comma-separated)",
		theme.Bold.Render(ui.PadRightRunes("--since DUR", 22, false)) + "Time window for 'macup diff' (e.g. 7d, 2w, 24h)",
		theme.Bold.Render(ui.PadRightRunes("--full | --md | --json", 22, false)) + "Full Bento card, Markdown report, or structured JSON",
		theme.Bold.Render(ui.PadRightRunes("--plain | --no-stay", 22, false)) + "Pure 7-bit ASCII mode or auto-exit after live run",
		theme.Bold.Render(ui.PadRightRunes("-v | --serial", 22, false)) + "Stream raw command output or disable DAG parallelism",
	}
	fmt.Println(ui.RenderTitledCard("Options", "config.toml · ~/.local/share/macup", opts, w, 0, theme.Border, theme.BorderFg, theme))
}
