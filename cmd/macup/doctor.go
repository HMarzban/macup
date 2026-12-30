package main

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	fns := []func() ui.DoctorCheck{
		// 0. Binary & version
		func() ui.DoctorCheck {
			exe, _ := os.Executable()
			if exe == "" {
				exe = "macup"
			}
			return ui.DoctorCheck{
				Name:   "Binary & version",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("v%s · %s · %s", config.BuildVersionString(), runtime.Version(), state.ShortPath(exe)),
			}
		},
		// 1. Config TOML
		func() ui.DoctorCheck {
			if _, err := os.Stat(cfg.ConfigPath); os.IsNotExist(err) {
				return ui.DoctorCheck{
					Name:   "Config (config.toml)",
					Status: state.StatusOK,
					Detail: fmt.Sprintf("Built-in defaults (no file at %s)", state.ShortPath(cfg.ConfigPath)),
					Fix:    "macup config init",
				}
			}
			var tmp config.Config
			if _, err := toml.DecodeFile(cfg.ConfigPath, &tmp); err != nil {
				return ui.DoctorCheck{
					Name:   "Config (config.toml)",
					Status: state.StatusFail,
					Detail: fmt.Sprintf("Invalid TOML: %v", err),
					Fix:    "macup config edit",
				}
			}
			return ui.DoctorCheck{
				Name:   "Config (config.toml)",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("Valid TOML · fetch_jobs=%d · max_parallel=%d · nvm_prune=%v · touchid=%v",
					cfg.FetchJobs, cfg.MaxParallelSteps, cfg.NvmPruneOld, cfg.PreferTouchID),
			}
		},
		// 2. Touch ID for sudo
		func() ui.DoctorCheck {
			if runner.TouchIDEnabled(cfg.PAMDir) {
				return ui.DoctorCheck{
					Name:   "Touch ID for sudo",
					Status: state.StatusOK,
					Detail: "Active in /etc/pam.d/sudo_local (Touch ID first, password fallback)",
				}
			}
			return ui.DoctorCheck{
				Name:   "Touch ID for sudo",
				Status: state.StatusWarn,
				Detail: "Off — sudo prompts for password instead of Touch ID",
				Fix:    "macup touchid --enable",
			}
		},
		// 3. Shell PATH & Zsh completion
		func() ui.DoctorCheck {
			seen := make(map[string]int)
			dups := 0
			for _, p := range strings.Split(os.Getenv("PATH"), ":") {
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
				return ui.DoctorCheck{
					Name:   "PATH & completions",
					Status: state.StatusOK,
					Detail: fmt.Sprintf("PATH clean (%d entries) · %s completion installed (%s)", len(seen), compSh, state.ShortPath(compPath)),
				}
			case !compOK && dups > 0:
				return ui.DoctorCheck{
					Name:   "PATH & completions",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("%d duplicate PATH entries · shell completion not installed", dups),
					Fix:    "macup completion install",
				}
			case !compOK:
				return ui.DoctorCheck{
					Name:   "PATH & completions",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("PATH clean (%d entries) · shell completion not installed yet", len(seen)),
					Fix:    "macup completion install",
				}
			default:
				return ui.DoctorCheck{
					Name:   "PATH & completions",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("%d duplicate PATH entries (add 'typeset -U path PATH' to ~/.zshrc)", dups),
				}
			}
		},
		// 4. Homebrew & Caskroom
		func() ui.DoctorCheck { return doctorBrewCheck(ctx, cfg, brew) },
		// 5. Container runtime (OrbStack / Docker Desktop / Colima / Podman)
		func() ui.DoctorCheck {
			if cfg.SkipDocker {
				return ui.DoctorCheck{
					Name:   "Container engine",
					Status: state.StatusOK,
					Detail: "Skipped (skip_docker = true)",
				}
			}
			rt := providers.DetectDockerRuntime(r)
			if rt.Name == "" {
				return ui.DoctorCheck{
					Name:   "Container engine",
					Status: state.StatusOK,
					Detail: "No container runtime installed (optional)",
				}
			}
			cli := rt.CLI
			if cli == "" {
				cli = "docker"
			}
			infoRes := r.Run(ctx, runner.CmdSpec{
				Name:    cli,
				Args:    []string{"info"},
				Timeout: 4 * time.Second,
			})
			if infoRes.ExitCode != 0 {
				return ui.DoctorCheck{
					Name:   "Container engine",
					Status: state.StatusWarn,
					Detail: rt.Name + " daemon is not running",
					Fix:    rt.FixHint,
				}
			}
			det := rt.Name + " up"
			if filter := cfg.EffectiveContainerFilter(); filter != "" {
				psRes := r.Run(ctx, runner.CmdSpec{
					Name:    cli,
					Args:    []string{"ps", "-a", "--filter", "name=" + filter, "--format", "{{.State}}"},
					Timeout: 4 * time.Second,
				})
				if psRes.ExitCode == 0 {
					lines := nonEmptyLines(psRes.Output)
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
			return ui.DoctorCheck{
				Name:   "Container engine",
				Status: state.StatusOK,
				Detail: det,
			}
		},
		// 6. State, Snapshot, Lock & APFS CoW readiness (strictly read-only)
		func() ui.DoctorCheck {
			runs := store.ListRunFiles()
			snapAge := "not generated yet"
			if info, err := os.Stat(store.SnapshotPath()); err == nil {
				snapAge = fmt.Sprintf("updated %s ago", ui.HumanAge(time.Since(info.ModTime())))
			}
			appDir := automate.ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS"))
			if appDir == "" {
				appDir = "/Applications"
			}
			cowOK, cowReason := automate.CheckCoWPathReadiness(appDir, store.RollbacksDir())
			cowNote := "APFS CoW ready"
			cowFix := ""
			if !cowOK {
				cowNote = fmt.Sprintf("cask CoW off (%s)", cowReason)
				cowFix = "Use the same APFS volume for Applications & MACUP_STATE_DIR"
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
					return ui.DoctorCheck{
						Name:   "State & snapshot",
						Status: state.StatusWarn,
						Detail: fmt.Sprintf("macup.lock active (%s) · %d saved runs · snapshot %s · %s", pidDetail, len(runs), snapAge, cowNote),
						Fix:    cowFix,
					}
				}
			}
			status := state.StatusOK
			if !cowOK {
				status = state.StatusWarn
			}
			return ui.DoctorCheck{
				Name:   "State & snapshot",
				Status: status,
				Detail: fmt.Sprintf("%d saved runs · snapshot.json %s · no active lock · %s", len(runs), snapAge, cowNote),
				Fix:    cowFix,
			}
		},
		// 7. Unmanaged /Applications drift (fast local check — no network stall!)
		func() ui.DoctorCheck {
			apps := providers.ScanUnmanagedApps(ctx, r, cfg, brew, false)
			adoptable, mdmN := 0, 0
			for _, a := range apps {
				if a.MDMManaged {
					mdmN++
					continue
				}
				if a.HomebrewCask != "" {
					adoptable++
				}
			}
			mdmSuffix := ""
			if mdmN > 0 {
				mdmSuffix = fmt.Sprintf(" · %d MDM-protected", mdmN)
			}
			// Check latest run for cached Sparkle outdated count so doctor stays sub-second!
			outdated := 0
			if lastRec, err := store.LoadRun(1); err == nil {
				for _, st := range lastRec.Steps {
					outdated += len(st.SparkleUpdates)
				}
			}
			if outdated > 0 {
				return ui.DoctorCheck{
					Name:   "Unmanaged apps",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("%d outdated Sparkle apps · %d unmanaged (%d adoptable via Homebrew)%s", outdated, len(apps), adoptable, mdmSuffix),
					Fix:    "macup adopt --dry-run (or press 6 in macup report)",
				}
			}
			return ui.DoctorCheck{
				Name:   "Unmanaged apps",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("%d unmanaged apps (%d adoptable into Homebrew Cask)%s", len(apps), adoptable, mdmSuffix),
			}
		},
		// 8. Autonomous Background Schedule (launchd)
		func() ui.DoctorCheck {
			info := automate.InspectAgent(ctx, r, cfg.LogDir, cfg.Schedule)
			switch {
			case info.Installed && info.StalePath:
				return ui.DoctorCheck{
					Name:   "Background schedule",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("LaunchAgent points into versioned Cellar (%s) — will break after brew upgrade", state.ShortPath(info.BinaryPath)),
					Fix:    "macup schedule install",
				}
			case info.Installed && info.Paused:
				return ui.DoctorCheck{
					Name:   "Background schedule",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("Paused (%s · %s)", info.Mode, info.Schedule),
					Fix:    "macup autopilot resume",
				}
			case info.Installed && info.Loaded && info.LastExit != 0:
				return ui.DoctorCheck{
					Name:   "Background schedule",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("Active (%s · %s) but last daemon run exited %d — inspect %s", info.Mode, info.Schedule, info.LastExit, state.ShortPath(info.LogPath)),
					Fix:    fmt.Sprintf("tail -n 50 %s", state.ShortPath(info.LogPath)),
				}
			case info.Installed && info.Loaded:
				notifyNote := " · macup.app notifier ready"
				if !automate.NotifierInstalled("") {
					notifyNote = " · notifier registers on first alert (or 'macup notify setup')"
				}
				return ui.DoctorCheck{
					Name:   "Background schedule",
					Status: state.StatusOK,
					Detail: fmt.Sprintf("Active (%s · %s)%s", info.Mode, info.Schedule, notifyNote),
				}
			default:
				return ui.DoctorCheck{
					Name:   "Background schedule",
					Status: state.StatusOK,
					Detail: "Off (optional — run 'macup autopilot' to enable background pre-warm or smart-apply)",
				}
			}
		},
		// 9. Deprecated / disabled Homebrew packages, dangling Caskroom links & stale Dock icons (fast local checks, ~25ms)
		func() ui.DoctorCheck {
			depF, depC := providers.CheckDeprecatedBrew(brew)
			brokenLinks := providers.FindBrokenCaskLinks(brew)
			brokenDock := providers.FindBrokenDockApps("")
			total := len(depF) + len(depC)
			unchecked := providers.BrewCatalogUnavailable(brew)
			if unchecked || total > 0 || len(brokenLinks) > 0 || len(brokenDock) > 0 {
				var parts []string
				fix := "macup audit --deep"
				if unchecked {
					parts = append(parts, "deprecated/disabled packages not checked (no Homebrew package catalog)")
					fix = "brew update"
				}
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
					parts = append(parts, fmt.Sprintf("%d deprecated/disabled (%s)", total, strings.Join(names, ", ")))
				}
				if len(brokenLinks) > 0 {
					var bnames []string
					for _, b := range brokenLinks {
						bnames = append(bnames, b.Name)
					}
					if len(bnames) > 3 {
						bnames = append(bnames[:3], fmt.Sprintf("+%d more", len(brokenLinks)-3))
					}
					parts = append(parts, fmt.Sprintf("%d broken Caskroom/CLI link(s) (%s)", len(brokenLinks), strings.Join(bnames, ", ")))
				}
				if len(brokenDock) > 0 {
					var dnames []string
					for _, b := range brokenDock {
						dnames = append(dnames, b.Name)
					}
					if len(dnames) > 3 {
						dnames = append(dnames[:3], fmt.Sprintf("+%d more", len(brokenDock)-3))
					}
					parts = append(parts, fmt.Sprintf("%d stale Dock icon(s) (%s)", len(brokenDock), strings.Join(dnames, ", ")))
				}
				return ui.DoctorCheck{
					Name:   "Brew hygiene",
					Status: state.StatusWarn,
					Detail: strings.Join(parts, " · "),
					Fix:    fix,
				}
			}
			return ui.DoctorCheck{
				Name:   "Brew hygiene",
				Status: state.StatusOK,
				Detail: "0 deprecated/disabled packages, 0 broken links, 0 stale Dock icons",
			}
		},
		// 10. Terminal & icon font readiness (zero subprocesses, <1ms)
		func() ui.DoctorCheck {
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
				return ui.DoctorCheck{
					Name:   "Terminal & icons",
					Status: state.StatusWarn,
					Detail: fmt.Sprintf("%s · nerd forced (%s), but no Nerd Font found in ~/Library/Fonts", det.Terminal, res.Source),
					Fix:    "macup icons setup",
				}
			}
			return ui.DoctorCheck{
				Name:   "Terminal & icons",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("%s · %s (%s) · %s", det.Terminal, res.Effective.String(), res.Source, fontTxt),
			}
		},
		// 11. $PATH binary shadowing check (zero subprocesses, <1ms)
		func() ui.DoctorCheck {
			pathTools := []string{"brew", "node", "npm", "python3", "uv", "go", "git", "ruby", "gem", "java", "cargo", "kubectl", "claude"}
			shadows := detectPathShadows(os.Getenv("PATH"), pathTools)
			if len(shadows) > 0 {
				brewPath := "/opt/homebrew/bin/brew"
				if runtime.GOARCH != "arm64" {
					brewPath = "/usr/local/bin/brew"
				}
				if brew != nil && brew.Bin != "" {
					brewPath = brew.Bin
				}
				return ui.DoctorCheck{
					Name:   "PATH shadowing",
					Status: state.StatusWarn,
					Detail: strings.Join(shadows, " · "),
					Fix:    fmt.Sprintf(`eval "$(%s shellenv)"`, brewPath),
				}
			}
			return ui.DoctorCheck{
				Name:   "PATH shadowing",
				Status: state.StatusOK,
				Detail: fmt.Sprintf("No conflicting shadows across %d checked binaries in $PATH", len(pathTools)),
			}
		},
		// 12. Corporate TLS / Proxy diagnostics (read-only; never mutates Keychain or shell profiles)
		func() ui.DoctorCheck {
			return diagnoseCorporateTLS(ctx, r)
		},
	}

	checks := make([]ui.DoctorCheck, len(fns))
	var wg sync.WaitGroup
	wg.Add(len(fns))
	for i, fn := range fns {
		go func(idx int, run func() ui.DoctorCheck) {
			defer wg.Done()
			checks[idx] = run()
		}(i, fn)
	}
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

	// Dynamic next-step tips: reuse Check #3 completion result instead of re-probing filesystem!
	var tips []string
	sh := detectUserShell()
	compOK := true
	for _, c := range rep.Checks {
		if strings.Contains(strings.ToLower(c.Name), "completion") && c.Status != state.StatusOK {
			compOK = false
			break
		}
	}
	if !compOK {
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

// detectPathShadows finds duplicate executable paths in $PATH where an earlier directory shadows
// a later Homebrew/system binary (e.g. /usr/local/bin/brew preceding /opt/homebrew/bin/brew).
func detectPathShadows(pathEnv string, tools []string) []string {
	dirs := strings.Split(pathEnv, ":")
	seenDirs := make(map[string]bool)
	var cleanDirs []string
	for _, d := range dirs {
		d = strings.TrimSpace(d)
		if d == "" || !filepath.IsAbs(d) || seenDirs[d] {
			continue
		}
		seenDirs[d] = true
		cleanDirs = append(cleanDirs, d)
	}
	var warnings []string
	for _, tool := range tools {
		var hits []string
		seenReal := make(map[string]bool)
		for _, d := range cleanDirs {
			cand := filepath.Join(d, tool)
			st, err := os.Stat(cand)
			if err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
				continue
			}
			real, err := filepath.EvalSymlinks(cand)
			if err != nil || real == "" {
				real = cand
			}
			if seenReal[real] {
				continue
			}
			seenReal[real] = true
			hits = append(hits, cand)
		}
		if len(hits) < 2 {
			continue
		}
		first := hits[0]
		for _, other := range hits[1:] {
			if isPathShadowPair(first, other, runtime.GOARCH) {
				warnings = append(warnings, fmt.Sprintf("%s shadowed (%s precedes %s)", tool, first, other))
				break
			}
		}
	}
	return warnings
}

func isPathShadowPair(first, second, arch string) bool {
	if arch == "arm64" && strings.HasPrefix(first, "/usr/local/") && strings.HasPrefix(second, "/opt/homebrew/") {
		return true
	}
	return strings.HasPrefix(first, "/usr/bin/") && (strings.HasPrefix(second, "/opt/homebrew/") || strings.HasPrefix(second, "/usr/local/"))
}

type corpNetAgentSpec struct {
	name         string
	tlsIntercept bool
	paths        []string
}

var corpNetAgents = []corpNetAgentSpec{
	{name: "Zscaler", tlsIntercept: true, paths: []string{"/Applications/Zscaler/Zscaler.app", "/Applications/Zscaler.app"}},
	{name: "Netskope", tlsIntercept: true, paths: []string{"/Applications/Netskope Client.app", "/Library/Application Support/Netskope/STAgent"}},
	{name: "Cloudflare WARP", paths: []string{"/Applications/Cloudflare WARP.app"}},
	{name: "GlobalProtect", paths: []string{"/Applications/GlobalProtect.app"}},
	{name: "Cisco Secure Client", paths: []string{"/Applications/Cisco/Cisco Secure Client.app", "/Applications/Cisco/Cisco AnyConnect Secure Mobility Client.app"}},
	{name: "FortiClient", paths: []string{"/Applications/FortiClient.app", "/Applications/FortiClientVPN.app"}},
	{name: "Tailscale", paths: []string{"/Applications/Tailscale.app"}},
}

func firstNonEmptyEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func tlsCheck(status state.Status, detail, fix string) ui.DoctorCheck {
	return ui.DoctorCheck{Name: "Corporate TLS / Proxy", Status: status, Detail: detail, Fix: fix}
}

func pacWarnCheck(pacURL, suffix string) ui.DoctorCheck {
	const pacFixHint = "export HTTPS_PROXY=http://<proxy>:<port> (or run a local PAC forwarder like px/alpaca)"
	det := fmt.Sprintf("macOS PAC auto-proxy active (%s); CLI tools don't execute .pac scripts — set HTTPS_PROXY or use a local forwarder like px/alpaca if updates fail", pacURL)
	if suffix != "" {
		det += " (" + suffix + ")"
	}
	return tlsCheck(state.StatusWarn, det, pacFixHint)
}

func proxyAuth407Check() ui.DoctorCheck {
	return tlsCheck(state.StatusWarn,
		"Proxy authentication required (HTTP 407) — configure corporate proxy credentials or local proxy helper",
		"Verify HTTPS_PROXY / corporate proxy authentication",
	)
}

func diagnoseCorporateTLS(ctx context.Context, r runner.Runner) ui.DoctorCheck {
	const corpCAHint = `security find-certificate -a -p /Library/Keychains/System.keychain > ~/.config/macup/corp-ca.pem && export SSL_CERT_FILE=~/.config/macup/corp-ca.pem NODE_EXTRA_CA_CERTS=~/.config/macup/corp-ca.pem REQUESTS_CA_BUNDLE=~/.config/macup/corp-ca.pem CURL_CA_BUNDLE=~/.config/macup/corp-ca.pem GIT_SSL_CAINFO=~/.config/macup/corp-ca.pem UV_NATIVE_TLS=true`
	caEnvVars := []string{"SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "UV_NATIVE_TLS"}

	proxy := firstNonEmptyEnv("HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy")
	caVals := make(map[string]string, len(caEnvVars))
	var caParts []string
	for _, k := range caEnvVars {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			caVals[k] = v
			caParts = append(caParts, k+" set")
		}
	}
	sslCert, nodeCA := caVals["SSL_CERT_FILE"], caVals["NODE_EXTRA_CA_CERTS"]
	pacURL := automate.DetectMacOSPACURL(ctx, r)

	var detectedAgents, interceptAgents []string
	for _, agent := range corpNetAgents {
		for _, p := range agent.paths {
			if _, err := os.Stat(p); err == nil {
				detectedAgents = append(detectedAgents, agent.name)
				if agent.tlsIntercept {
					interceptAgents = append(interceptAgents, agent.name)
				}
				break
			}
		}
	}

	// Fast zero-network path when no corporate proxy/TLS/VPN agent or CA override is present.
	if proxy == "" && len(caParts) == 0 && len(detectedAgents) == 0 {
		if pacURL != "" {
			return pacWarnCheck(pacURL, "")
		}
		return tlsCheck(state.StatusOK, "No corporate proxy or TLS-intercepting agent detected (standard macOS roots)", "")
	}

	if sslCert != "" {
		if st, err := os.Stat(sslCert); err != nil || st.IsDir() {
			return tlsCheck(state.StatusWarn, "SSL_CERT_FILE points to a missing or unreadable certificate bundle", corpCAHint)
		}
	}

	// Read-only TLS probe (2s timeout, no redirects) using corporate CA pool + dynamic proxy env.
	tr := &http.Transport{
		TLSClientConfig: runner.TLSConfigWithCorpCA(),
		Proxy:           func(req *http.Request) (*url.URL, error) { return runner.ParseProxyEnvForURL(req.URL) },
	}
	defer tr.CloseIdleConnections()

	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	probeOK := false
	if req, err := http.NewRequestWithContext(pctx, http.MethodHead, "https://formulae.brew.sh/api/formula.jws.json", nil); err == nil {
		cl := &http.Client{
			Timeout:       2 * time.Second,
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		resp, derr := cl.Do(req)
		if derr != nil {
			if warnCheck, handled := classifyTLSProbeError(derr, proxy, corpCAHint); handled {
				return warnCheck
			}
		} else if resp != nil {
			statusCode := resp.StatusCode
			_ = resp.Body.Close()
			if statusCode == http.StatusProxyAuthRequired {
				return proxyAuth407Check()
			}
			probeOK = true
		}
	}

	if len(interceptAgents) > 0 && sslCert == "" && nodeCA == "" {
		det := fmt.Sprintf("Corporate security proxy detected (%s) without SSL_CERT_FILE / NODE_EXTRA_CA_CERTS", strings.Join(interceptAgents, "/"))
		if pacURL != "" {
			det += fmt.Sprintf(" · macOS PAC auto-proxy active (%s)", pacURL)
		}
		return tlsCheck(state.StatusWarn, det, corpCAHint)
	}

	var parts []string
	if proxy != "" {
		parts = append(parts, "proxy env set")
		if pacURL != "" {
			parts = append(parts, fmt.Sprintf("macOS PAC auto-proxy active (%s)", pacURL))
		}
	}
	parts = append(parts, caParts...)
	if len(detectedAgents) > 0 {
		parts = append(parts, strings.Join(detectedAgents, ", ")+" detected")
	}
	joined := strings.Join(parts, " · ")
	if pacURL != "" && proxy == "" {
		return pacWarnCheck(pacURL, joined)
	}
	if !probeOK {
		return tlsCheck(state.StatusOK, "TLS probe offline/skipped ("+joined+")", "")
	}
	return tlsCheck(state.StatusOK, "TLS verified ("+joined+")", "")
}

func classifyTLSProbeError(derr error, proxy, corpCAHint string) (ui.DoctorCheck, bool) {
	var ua x509.UnknownAuthorityError
	if errors.As(derr, &ua) {
		return tlsCheck(state.StatusWarn, "TLS interception (x509 UnknownAuthorityError) detected — export System.keychain corporate root CA PEM", corpCAHint), true
	}
	var ci x509.CertificateInvalidError
	if errors.As(derr, &ci) {
		return tlsCheck(state.StatusWarn, fmt.Sprintf("TLS certificate invalid (%s) — check corporate root CA bundle or system clock", ci.Error()), corpCAHint), true
	}
	var he x509.HostnameError
	if errors.As(derr, &he) {
		return tlsCheck(state.StatusWarn, fmt.Sprintf("TLS hostname mismatch (%s) — check corporate proxy or captive portal", he.Error()), corpCAHint), true
	}
	redacted := runner.RedactSecrets(derr.Error())
	errLow := strings.ToLower(redacted)
	if strings.Contains(errLow, "proxy authentication required") || strings.Contains(errLow, "407") {
		return proxyAuth407Check(), true
	}
	if strings.Contains(errLow, "proxyconnect") || strings.Contains(errLow, "proxy") || proxy != "" {
		return tlsCheck(state.StatusWarn, fmt.Sprintf("Proxy connection failed (%s) — verify proxy env and VPN connectivity", redacted), "Check HTTPS_PROXY / HTTP_PROXY / NO_PROXY and corporate VPN state"), true
	}
	return ui.DoctorCheck{}, false
}

// doctorBrewCheck reports whether Homebrew can actually be run.
func doctorBrewCheck(ctx context.Context, cfg *config.Config, brew *providers.BrewEnv) ui.DoctorCheck {
	broken := func(status state.Status, detail string) ui.DoctorCheck {
		check := ui.DoctorCheck{Name: "Homebrew & Caskroom", Status: status, Detail: detail}
		if strings.TrimSpace(cfg.BrewBin) != "" {
			check.Fix = "macup config edit"
		}
		return check
	}
	if brew == nil {
		if bin := strings.TrimSpace(cfg.BrewBin); bin != "" {
			return broken(state.StatusFail, fmt.Sprintf("brew_bin %+q is not an executable file", bin))
		}
		return broken(state.StatusFail, "brew binary not found in PATH or standard prefixes")
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, brew.Bin, "--version").Output()
	if err != nil {
		return broken(state.StatusFail, fmt.Sprintf("%s --version failed: %v", brew.Bin, err))
	}
	ver, isBrew := strings.CutPrefix(strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0], "Homebrew ")
	if !isBrew {
		return broken(state.StatusWarn, fmt.Sprintf("%s --version does not report a Homebrew version", brew.Bin))
	}
	cellarN := countDirEntries(filepath.Join(brew.Prefix, "Cellar"))
	caskN := countDirEntries(filepath.Join(brew.Prefix, "Caskroom"))
	prefixNote := brew.Prefix
	if brew.IsWorkbrew {
		prefixNote = fmt.Sprintf("Workbrew (%s -> %s)", brew.Bin, brew.Prefix)
	}
	if providers.DetectIntelBrewCoexistence() {
		return ui.DoctorCheck{
			Name:   "Homebrew & Caskroom",
			Status: state.StatusWarn,
			Detail: fmt.Sprintf("Homebrew %s (%s) · Intel /usr/local Homebrew also present on Apple Silicon", ver, prefixNote),
			Fix:    "macup audit --deep",
		}
	}
	return ui.DoctorCheck{
		Name:   "Homebrew & Caskroom",
		Status: state.StatusOK,
		Detail: fmt.Sprintf("Homebrew %s · %d formulae · %d casks (%s)", ver, cellarN, caskN, prefixNote),
	}
}
