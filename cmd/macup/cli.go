package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
	"golang.org/x/term"
)

type cliFlags struct {
	subcmd         string
	subArgs        []string
	only           string
	interactive    bool
	dryRun         bool
	list           bool
	last           bool
	lastN          int
	full           bool
	md             bool
	jsonOut        bool
	cardMode       string // auto | compact | full
	verbose        bool
	plain          bool
	icons          string // "", "auto", "nerd", "unicode", "ascii"
	serial         bool
	stayOpen       bool
	noStay         bool
	touchID        bool
	enable         bool
	disable        bool
	deep           bool
	prompt         bool
	greeting       bool
	explain        bool
	prune          bool
	unquarantine   string
	force          bool
	includeSnoozed bool
	exitCode       bool
	since          string
	complete       bool
	version        bool
	help           bool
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
			c := runner.RedactSecrets(runner.CleanActivityLine(l))
			if runes := []rune(c); len(runes) > 100 {
				c = string(runes[:100])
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
				ui.PadRightRunes(ui.SanitizeText(r.ShortName, theme.IsASCII()), 20, theme.IsASCII()),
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
		"status": true, "schedule": true, "daemon": true, "autopilot": true, "rollback": true, "pin": true, "unpin": true,
	}
	subcmdsAcceptingArgs := map[string]bool{
		"adopt": true, "config": true, "icons": true, "settings": true, "last": true, "report": true, "history": true,
		"touchid": true, "diff": true, "completion": true, "schedule": true,
		"daemon": true, "autopilot": true, "rollback": true, "snapshot": true, "pin": true, "unpin": true, "audit": true, "status": true,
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
		case arg == "--disable":
			fl.disable = true
		case arg == "--deep":
			fl.deep = true
		case arg == "--prompt":
			fl.prompt = true
		case arg == "--greeting":
			fl.greeting = true
		case arg == "--explain":
			fl.explain = true
		case arg == "--prune":
			fl.prune = true
		case arg == "--unquarantine":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				return fl, fmt.Errorf("--unquarantine requires a package name")
			}
			i++
			fl.unquarantine = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--unquarantine="):
			fl.unquarantine = strings.TrimSpace(strings.TrimPrefix(arg, "--unquarantine="))
			if fl.unquarantine == "" {
				return fl, fmt.Errorf("--unquarantine requires a non-empty package name")
			}
		case arg == "--force":
			fl.force = true
		case arg == "--include-snoozed":
			fl.includeSnoozed = true
		case arg == "--exit-code":
			fl.exitCode = true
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
	if out, err := exec.Command("/usr/sbin/scutil", "--get", "ComputerName").Output(); err == nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return s
		}
	}
	h, _ := os.Hostname()
	return strings.TrimSuffix(h, ".local")
}

func readMacOSVersion() string {
	out, err := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func sendNotification(ctx context.Context, r runner.Runner, title, msg string) {
	_ = automate.SendNotification(ctx, r, title, msg)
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
