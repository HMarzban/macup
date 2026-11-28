package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

func runDoctorReport(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, brew *providers.BrewEnv) ui.DoctorReport {
	start := time.Now()
	checks := make([]ui.DoctorCheck, 11)
	var wg sync.WaitGroup

	// 0. Binary & version
	wg.Add(1)
	go func() {
		defer wg.Done()
		exe, _ := os.Executable()
		if exe == "" {
			exe = "macup"
		}
		checks[0] = ui.DoctorCheck{
			Name:   "Binary & version",
			Status: state.StatusOK,
			Detail: fmt.Sprintf("v%s · %s", config.BuildVersionString(), state.ShortPath(exe)),
		}
	}()

	// 1. Config TOML
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := os.Stat(cfg.ConfigPath); os.IsNotExist(err) {
			checks[1] = ui.DoctorCheck{
				Name:   "Config (config.toml)",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("Built-in defaults (no file at %s)", state.ShortPath(cfg.ConfigPath)),
				Fix:    "macup config init",
			}
			return
		}
		var tmp config.Config
		if _, err := toml.DecodeFile(cfg.ConfigPath, &tmp); err != nil {
			checks[1] = ui.DoctorCheck{
				Name:   "Config (config.toml)",
				Status: state.StatusFail,
				Detail: fmt.Sprintf("Invalid TOML: %v", err),
				Fix:    "macup config edit",
			}
			return
		}
		checks[1] = ui.DoctorCheck{
			Name:   "Config (config.toml)",
			Status: state.StatusOK,
			Detail: fmt.Sprintf("Valid TOML · fetch_jobs=%d · max_parallel=%d · nvm_prune=%v · touchid=%v",
				cfg.FetchJobs, cfg.MaxParallelSteps, cfg.NvmPruneOld, cfg.PreferTouchID),
		}
	}()

	// 2. Touch ID for sudo
	wg.Add(1)
	go func() {
		defer wg.Done()
		if runner.TouchIDEnabled(cfg.PAMDir) {
			checks[2] = ui.DoctorCheck{
				Name:   "Touch ID for sudo",
				Status: state.StatusOK,
				Detail: "Active in /etc/pam.d/sudo_local (Touch ID first, password fallback)",
			}
		} else {
			checks[2] = ui.DoctorCheck{
				Name:   "Touch ID for sudo",
				Status: state.StatusWarn,
				Detail: "Off — sudo prompts for password instead of Touch ID",
				Fix:    "macup touchid --enable",
			}
		}
	}()

	// 3. Shell PATH & Zsh completion
	wg.Add(1)
	go func() {
		defer wg.Done()
		pathEntries := strings.Split(os.Getenv("PATH"), ":")
		seen := make(map[string]int)
		dups := 0
		for _, p := range pathEntries {
			if p == "" {
				continue
			}
			seen[p]++
			if seen[p] == 2 {
				dups++
			}
		}
		compPath, compSh, compOK := findShellCompletion()
		switch {
		case dups == 0 && compOK:
			checks[3] = ui.DoctorCheck{
				Name:   "PATH & completions",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("PATH clean (%d entries) · %s completion installed (%s)", len(seen), compSh, state.ShortPath(compPath)),
			}
		case !compOK && dups > 0:
			checks[3] = ui.DoctorCheck{
				Name:   "PATH & completions",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("%d duplicate PATH entries · shell completion not installed", dups),
				Fix:    "macup completion install",
			}
		case !compOK:
			checks[3] = ui.DoctorCheck{
				Name:   "PATH & completions",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("PATH clean (%d entries) · shell completion not installed yet", len(seen)),
				Fix:    "macup completion install",
			}
		default:
			checks[3] = ui.DoctorCheck{
				Name:   "PATH & completions",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("%d duplicate PATH entries (add 'typeset -U path PATH' to ~/.zshrc)", dups),
			}
		}
	}()

	// 4. Homebrew & Caskroom
	wg.Add(1)
	go func() {
		defer wg.Done()
		if brew == nil {
			checks[4] = ui.DoctorCheck{
				Name:   "Homebrew & Caskroom",
				Status: state.StatusFail,
				Detail: "brew binary not found in PATH or standard prefixes",
			}
			return
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		ver := "installed"
		if out, err := exec.CommandContext(cctx, brew.Bin, "--version").Output(); err == nil {
			first := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0]
			ver = strings.TrimPrefix(first, "Homebrew ")
		}
		cellarN := countDirEntries(filepath.Join(brew.Prefix, "Cellar"))
		caskN := countDirEntries(filepath.Join(brew.Prefix, "Caskroom"))
		checks[4] = ui.DoctorCheck{
			Name:   "Homebrew & Caskroom",
			Status: state.StatusOK,
			Detail: fmt.Sprintf("Homebrew %s · %d formulae · %d casks (%s)", ver, cellarN, caskN, brew.Prefix),
		}
	}()

	// 5. Container runtime (OrbStack / Docker Desktop / Colima / Podman)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if cfg.SkipDocker {
			checks[5] = ui.DoctorCheck{
				Name:   "Container engine",
				Status: state.StatusOK,
				Detail: "Skipped (skip_docker = true)",
			}
			return
		}
		rt := providers.DetectDockerRuntime(r)
		if rt.Name == "" {
			checks[5] = ui.DoctorCheck{
				Name:   "Container engine",
				Status: state.StatusOK,
				Detail: "No container runtime installed (optional)",
			}
			return
		}
		cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if err := exec.CommandContext(cctx, rt.CLI, "info").Run(); err != nil {
			checks[5] = ui.DoctorCheck{
				Name:   "Container engine",
				Status: state.StatusWarn,
				Detail: rt.Name + " daemon is not running",
				Fix:    rt.FixHint,
			}
			return
		}
		det := rt.Name + " up"
		if filter := cfg.EffectiveContainerFilter(); filter != "" && rt.CLI == "docker" {
			if out, err := exec.CommandContext(cctx, "docker", "ps", "-a", "--filter", "name="+filter, "--format", "{{.State}}").Output(); err == nil {
				lines := nonEmptyLines(string(out))
				running := 0
				for _, l := range lines {
					if strings.EqualFold(l, "running") {
						running++
					}
				}
				if len(lines) > 0 {
					det = fmt.Sprintf("%s up · %d/%d %s containers running", rt.Name, running, len(lines), filter)
				}
			}
		}
		checks[5] = ui.DoctorCheck{
			Name:   "Container engine",
			Status: state.StatusOK,
			Detail: det,
		}
	}()

	// 6. State, Snapshot & Lock health
	wg.Add(1)
	go func() {
		defer wg.Done()
		runs := store.ListRunFiles()
		snapAge := "not generated yet"
		if info, err := os.Stat(store.SnapshotPath()); err == nil {
			snapAge = fmt.Sprintf("updated %s ago", humanAge(time.Since(info.ModTime())))
		}
		// Probe kernel flock directly (never recommend `rm macup.lock`, which would break inode-level flock exclusion).
		if lf, err := os.OpenFile(store.LockPath(), os.O_RDONLY|syscall.O_NOFOLLOW, 0); err == nil {
			locked := false
			if ferr := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); ferr != nil {
				locked = true
			} else {
				_ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
			}
			_ = lf.Close()
			if locked {
				pidDetail := "active"
				if lockBytes, rerr := os.ReadFile(store.LockPath()); rerr == nil {
					if pid, perr := strconv.Atoi(strings.TrimSpace(string(lockBytes))); perr == nil && pid > 0 {
						pidDetail = fmt.Sprintf("PID %d running", pid)
					}
				}
				checks[6] = ui.DoctorCheck{
					Name:   "State & snapshot",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("macup.lock active (%s) · %d saved runs · snapshot %s", pidDetail, len(runs), snapAge),
				}
				return
			}
		}
		checks[6] = ui.DoctorCheck{
			Name:   "State & snapshot",
			Status: state.StatusOK,
			Detail: fmt.Sprintf("%d saved runs · snapshot.json %s · no active lock", len(runs), snapAge),
		}
	}()

	// 7. Unmanaged /Applications drift (fast local check — no network stall!)
	wg.Add(1)
	go func() {
		defer wg.Done()
		apps := providers.ScanUnmanagedApps(ctx, r, cfg, brew, false)
		adoptable := 0
		for _, a := range apps {
			if a.HomebrewCask != "" {
				adoptable++
			}
		}
		// Check latest run for cached Sparkle outdated count so doctor stays sub-second!
		outdated := 0
		if lastRec, err := store.LoadRun(1); err == nil {
			for _, st := range lastRec.Steps {
				outdated += len(st.SparkleUpdates)
			}
		}
		if outdated > 0 {
			checks[7] = ui.DoctorCheck{
				Name:   "Unmanaged apps",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("%d outdated Sparkle apps · %d unmanaged (%d adoptable via Homebrew)", outdated, len(apps), adoptable),
				Fix:    "macup adopt --dry-run (or press 6 in macup report)",
			}
			return
		}
		checks[7] = ui.DoctorCheck{
			Name:   "Unmanaged apps",
			Status: state.StatusOK,
			Detail: fmt.Sprintf("%d unmanaged apps (%d adoptable into Homebrew Cask)", len(apps), adoptable),
		}
	}()

	// 8. Autonomous Background Schedule (launchd)
	wg.Add(1)
	go func() {
		defer wg.Done()
		info := automate.InspectAgent(ctx, r, cfg.LogDir, cfg.Schedule)
		switch {
		case info.Installed && info.StalePath:
			checks[8] = ui.DoctorCheck{
				Name:   "Background schedule",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("LaunchAgent points into versioned Cellar (%s) — will break after brew upgrade", state.ShortPath(info.BinaryPath)),
				Fix:    "macup schedule install",
			}
		case info.Installed && info.Paused:
			checks[8] = ui.DoctorCheck{
				Name:   "Background schedule",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("Paused (%s · %s)", info.Mode, info.Schedule),
				Fix:    "macup autopilot resume",
			}
		case info.Installed && info.Loaded:
			checks[8] = ui.DoctorCheck{
				Name:   "Background schedule",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("Active (%s · %s)", info.Mode, info.Schedule),
			}
		default:
			checks[8] = ui.DoctorCheck{
				Name:   "Background schedule",
				Status: state.StatusOK,
				Detail: "Off (optional — run 'macup autopilot' to enable background pre-warm or smart-apply)",
			}
		}
	}()

	// 9. Deprecated / disabled Homebrew packages (fast local catalog check, ~25ms)
	wg.Add(1)
	go func() {
		defer wg.Done()
		depF, depC := providers.CheckDeprecatedBrew(brew)
		total := len(depF) + len(depC)
		if total > 0 {
			var names []string
			for _, f := range depF {
				names = append(names, f.Name)
			}
			for _, c := range depC {
				names = append(names, c.Name)
			}
			if len(names) > 4 {
				names = append(names[:4], fmt.Sprintf("+%d more", total-4))
			}
			checks[9] = ui.DoctorCheck{
				Name:   "Brew hygiene",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("%d deprecated/disabled installed (%s)", total, strings.Join(names, ", ")),
				Fix:    "macup audit --deep",
			}
			return
		}
		checks[9] = ui.DoctorCheck{
			Name:   "Brew hygiene",
			Status: state.StatusOK,
			Detail: "0 deprecated or disabled Homebrew packages installed",
		}
	}()

	// 10. Terminal & icon font readiness (zero subprocesses, <1ms)
	wg.Add(1)
	go func() {
		defer wg.Done()
		isTTY := term.IsTerminal(int(os.Stdout.Fd()))
		res := ui.ResolveIconMode(ui.IconResolveInput{
			RenderMode: ui.ModeColor,
			EnvVar:     os.Getenv("MACUP_ICONS"),
			ConfigVal:  cfg.Icons,
			StdoutTTY:  isTTY,
		})
		det := res.Detection
		fontTxt := "no local Nerd Fonts"
		if det.BuiltinNerd {
			fontTxt = "built-in Nerd symbols"
		} else if det.SymbolsMonoInstalled {
			fontTxt = fmt.Sprintf("Symbols Nerd Font Mono installed (%d total)", det.TotalNerdFonts)
		} else if det.TotalNerdFonts > 0 {
			fontTxt = fmt.Sprintf("%d Nerd fonts installed", det.TotalNerdFonts)
		}
		// Only warn when user explicitly forced icons="nerd" on a local non-builtin terminal with 0 Nerd Fonts!
		if res.Effective == ui.IconNerd && !det.BuiltinNerd && !det.IsSSH && det.TotalNerdFonts == 0 {
			checks[10] = ui.DoctorCheck{
				Name:   "Terminal & icons",
				Status: state.StatusWarn,
				Detail: fmt.Sprintf("%s · nerd forced (%s), but no Nerd Font found in ~/Library/Fonts", det.Terminal, res.Source),
				Fix:    "macup icons setup",
			}
			return
		}
		checks[10] = ui.DoctorCheck{
			Name:   "Terminal & icons",
			Status: state.StatusOK,
			Detail: fmt.Sprintf("%s · %s (%s) · %s", det.Terminal, res.Effective.String(), res.Source, fontTxt),
		}
	}()

	wg.Wait()

	rep := ui.DoctorReport{
		Checks:     checks,
		DurationMs: time.Since(start).Milliseconds(),
	}
	for _, c := range checks {
		switch c.Status {
		case state.StatusFail:
			rep.Failures++
		case state.StatusWarn:
			rep.Warnings++
		default:
			rep.Healthy++
		}
	}
	return rep
}

func cmdDoctor(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	rep := runDoctorReport(ctx, cfg, store, r, brew)
	if fl.jsonOut {
		printJSON(rep)
		if rep.Failures > 0 {
			return 1
		}
		return 0
	}
	if fl.md {
		var b strings.Builder
		fmt.Fprintf(&b, "# macup doctor (%d/%d healthy)\n\n", rep.Healthy, len(rep.Checks))
		b.WriteString("| Check | Status | Details |\n|---|---|---|\n")
		for _, c := range rep.Checks {
			fmt.Fprintf(&b, "| %s | %s | %s |\n", ui.EscapeMarkdownCell(c.Name), ui.EscapeMarkdownCell(string(c.Status)), ui.EscapeMarkdownCell(c.Detail))
		}
		fmt.Print(b.String())
		if rep.Failures > 0 {
			return 1
		}
		return 0
	}

	_, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	okG, _ := theme.StatusGlyph(state.StatusOK)
	failG, _ := theme.StatusGlyph(state.StatusFail)
	warnG, _ := theme.StatusGlyph(state.StatusWarn)
	pillTxt := fmt.Sprintf("%s %d/%d HEALTHY", okG, rep.Healthy, len(rep.Checks))
	pillSty := theme.PillOK
	if rep.Failures > 0 {
		pillTxt = fmt.Sprintf("%s %d FAILURES", failG, rep.Failures)
		pillSty = theme.PillFail
	} else if rep.Warnings > 0 {
		pillTxt = fmt.Sprintf("%s %d WARNINGS", warnG, rep.Warnings)
		pillSty = theme.PillWarn
	}
	meta := fmt.Sprintf("%s · macOS %s · icons: %s", readHostName(), readMacOSVersion(), theme.IconMode.String())
	fmt.Println()
	banner := ui.RenderBrandBanner(theme, config.Version, pillTxt, pillSty, "Environment & shell self-check", meta, w)
	fmt.Println(ui.ShellMargin(banner, cols))
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderDoctorCard(rep, w, theme), cols))

	// Dynamic next-step tips: respect user's actual shell and skip redundant box when spotless!
	var tips []string
	sh := detectUserShell()
	if _, _, compOK := findShellCompletion(); !compOK {
		tips = append(tips, theme.Dim.Render(fmt.Sprintf("%-18s", sh+" completion"))+theme.Cyan.Render("macup completion install "+sh))
	}
	if theme.IconMode != ui.IconNerd && !theme.IsASCII() {
		tips = append(tips, theme.Dim.Render(fmt.Sprintf("%-18s", "Nerd Font icons"))+theme.Cyan.Render("macup icons setup"))
	}
	if len(tips) > 0 {
		tips = append(tips, theme.Dim.Render(fmt.Sprintf("%-18s", "More commands"))+theme.Cyan.Render("macup diff --since 7d")+
			theme.Dim.Render(ui.SanitizeText(" · ", theme.IsASCII()))+theme.Cyan.Render("macup report")+
			theme.Dim.Render(ui.SanitizeText(" · ", theme.IsASCII()))+theme.Cyan.Render("macup config edit"))
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Terminal, "Quick Actions"), "v"+config.Version, tips, w, 0, theme.Border, theme.BorderFg, theme), cols))
	}

	if rep.Failures > 0 {
		return 1
	}
	return 0
}

func countDirEntries(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return n
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func humanAge(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
