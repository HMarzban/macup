package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

func cmdAudit(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	_, _, theme := resolveUI(cfg, fl)
	cols := termWidth()
	w := ui.StaticWidth(cols)
	deep := fl.deep
	for _, a := range fl.subArgs {
		if a == "--deep" {
			deep = true
		}
	}

	showProgress := !fl.jsonOut && !fl.md && !fl.plain && term.IsTerminal(int(os.Stderr.Fd()))
	if showProgress {
		msg := "Scanning /Applications & Sparkle feeds…"
		if deep {
			msg = "Running deep audit (/Applications, Sparkle, Brew hygiene, Rosetta)…"
		}
		fmt.Fprintf(os.Stderr, "\r%s", theme.Dim.Render(msg))
	}
	apps := providers.ScanUnmanagedApps(ctx, r, cfg, brew, cfg.CheckSparkleUpdates)
	supersededNvm := providers.FindSupersededNvmVersions(cfg.NVMDir, providers.ResolveNVMDefaultVersion(cfg.NVMDir))
	var hygiene providers.HygieneReport
	if deep {
		hygiene = providers.RunDeepHygieneAudit(ctx, r, cfg, brew)
		supersededNvm = hygiene.StaleNvmVersions
	}
	if showProgress {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}

	if fl.jsonOut {
		out := map[string]any{
			"unmanaged_apps":       apps,
			"superseded_nvm_nodes": supersededNvm,
		}
		if deep {
			out["hygiene"] = hygiene
		}
		return printJSON(out)
	}
	if fl.md {
		fmt.Printf("# macup audit (%d unmanaged apps)\n\n", len(apps))
		fmt.Println("| Application | Version | Sparkle | Homebrew Cask |")
		fmt.Println("|---|---|---|---|")
		for _, a := range apps {
			sp := "-"
			if a.Outdated {
				sp = "→ " + a.Latest
			} else if a.Latest != "" {
				sp = "latest"
			} else if a.HasSparkle {
				sp = "no feed"
			}
			cask := "-"
			if a.HomebrewCask != "" {
				cask = "`" + a.HomebrewCask + "`"
			}
			fmt.Printf("| %s | %s | %s | %s |\n", a.Name, a.Version, sp, cask)
		}
		if deep {
			fmt.Printf("\n## Deep Hygiene (%d findings)\n\n", hygiene.TotalFindings())
			if len(hygiene.DeprecatedFormulae) > 0 || len(hygiene.DeprecatedCasks) > 0 {
				fmt.Println("### Deprecated / Disabled Homebrew")
				for _, d := range append(hygiene.DeprecatedFormulae, hygiene.DeprecatedCasks...) {
					fmt.Printf("- `%s` (%s, %s: %s)\n", d.Name, d.Kind, d.Status, d.Reason)
				}
			}
			if len(hygiene.RosettaApps) > 0 {
				fmt.Println("\n### Rosetta (x86_64-only) Apps")
				for _, ra := range hygiene.RosettaApps {
					fmt.Printf("- %s (`%s`)\n", ra.Name, ra.Path)
				}
			}
			if len(hygiene.OrphanedLeaves) > 0 {
				fmt.Printf("\n### Orphaned Homebrew Leaves (%d)\n%s\n", len(hygiene.OrphanedLeaves), strings.Join(hygiene.OrphanedLeaves, ", "))
			}
		}
		return 0
	}

	adoptable := 0
	outdated := 0
	for _, a := range apps {
		if a.HomebrewCask != "" {
			adoptable++
		}
		if a.Outdated {
			outdated++
		}
	}

	ascii := theme.IsASCII()
	var lines []string
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%-26s  %-14s  %-18s  %s", "Application", "Version", "Sparkle", "Homebrew Adopt")))
	for _, a := range apps {
		spRaw := "-"
		spSty := theme.Dim
		if a.Outdated {
			spRaw = "-> " + a.Latest
			spSty = theme.YellowB
		} else if a.Latest != "" {
			spRaw = "latest"
			spSty = theme.Green
		} else if a.HasSparkle {
			spRaw = "sparkle (no feed)"
		}
		sp := spSty.Render(ui.PadRightRunes(ui.SanitizeText(spRaw, ascii), 18, ascii))
		cask := theme.Dim.Render("-")
		if a.HomebrewCask != "" {
			cask = theme.Cyan.Render(a.HomebrewCask)
		}
		lines = append(lines, fmt.Sprintf("%-26s  %-14s  %s  %s",
			ui.PadRightRunes(a.Name, 26, ascii),
			ui.PadRightRunes(a.Version, 14, ascii),
			sp, cask))
	}
	if len(supersededNvm) > 0 {
		lines = append(lines, "", theme.Yellow.Render("Superseded nvm Node installs: ")+strings.Join(supersededNvm, ", "))
	}
	if adoptable > 0 {
		tip := theme.Dim.Render("Tip: adopt via ") + theme.Cyan.Render("macup adopt --dry-run")
		if !deep {
			tip += theme.Dim.Render(ui.SanitizeText(" · Deep hygiene: ", ascii)) + theme.Cyan.Render("macup audit --deep")
		}
		lines = append(lines, "", tip)
	}
	meta := fmt.Sprintf("%d unmanaged · %d adoptable · %d outdated", len(apps), adoptable, outdated)
	bdrSty, bdrCol := theme.Border, theme.BorderFg
	if outdated > 0 {
		bdrSty, bdrCol = theme.BorderWarn, theme.BorderWarnC
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabApps, "macup audit"), meta, lines, w, 0, bdrSty, bdrCol, theme), cols))

	if deep {
		var hLines []string
		depAll := append([]providers.DeprecatedBrewItem(nil), hygiene.DeprecatedFormulae...)
		depAll = append(depAll, hygiene.DeprecatedCasks...)
		if len(depAll) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 deprecated or disabled Homebrew packages"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Deprecated / Disabled Homebrew (%d)", len(depAll))))
			for _, d := range depAll {
				extra := d.Status
				if d.Reason != "" {
					extra += " · " + d.Reason
				}
				if d.Replacement != "" {
					extra += " -> " + d.Replacement
				}
				hLines = append(hLines, fmt.Sprintf("  %s  %s  %s",
					theme.Bold.Render(ui.PadRightRunes(d.Name, 24, ascii)),
					theme.Dim.Render(ui.PadRightRunes(d.Kind, 8, ascii)),
					theme.Yellow.Render(ui.SanitizeText(extra, ascii))))
			}
		}

		hLines = append(hLines, "")
		if len(hygiene.RosettaApps) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 Rosetta (x86_64-only) apps in /Applications"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Rosetta x86_64-only Apps (%d)", len(hygiene.RosettaApps))))
			names := make([]string, len(hygiene.RosettaApps))
			for i, ra := range hygiene.RosettaApps {
				names[i] = ra.Name
			}
			hLines = append(hLines, "  "+strings.Join(names, ", "))
		}

		hLines = append(hLines, "")
		if len(hygiene.OrphanedLeaves) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 orphaned Homebrew leaf dependencies"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Orphaned Homebrew Leaves (%d)", len(hygiene.OrphanedLeaves))))
			hLines = append(hLines, "  "+strings.Join(hygiene.OrphanedLeaves, ", "))
			hLines = append(hLines, "  "+theme.Dim.Render("Clean: ")+theme.Cyan.Render("brew autoremove")+
				theme.Dim.Render(ui.SanitizeText(" (or set auto_remove_orphans = true in config.toml)", ascii)))
		}

		hMeta := fmt.Sprintf("%d findings · %.1fs", hygiene.TotalFindings(), float64(hygiene.DurationMs)/1000.0)
		hb, hc := theme.Border, theme.BorderFg
		if hygiene.TotalFindings() > 0 {
			hb, hc = theme.BorderWarn, theme.BorderWarnC
		}
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Shield, "Deep Hygiene Audit"), hMeta, hLines, w, 0, hb, hc, theme), cols))
	}
	return 0
}

func cmdAdopt(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup: Homebrew not found")
		return 1
	}
	_, _, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	cols := termWidth()
	w := ui.StaticWidth(cols)
	apps := providers.ScanUnmanagedApps(ctx, r, cfg, brew, false)

	// Fast offline completion mode for Zsh/Bash/Fish completion (strictly sanitized against shell injection).
	if fl.complete {
		for _, a := range apps {
			if providers.IsValidBrewToken(a.HomebrewCask) {
				safeName := ui.SanitizeText(a.Name, true)
				safeVer := ui.SanitizeText(a.Version, true)
				fmt.Printf("%s\t%s %s\n", a.HomebrewCask, safeName, safeVer)
			}
		}
		return 0
	}

	wantAll := false
	wantForce := fl.force
	wantTokens := make(map[string]bool)
	for _, a := range fl.subArgs {
		switch {
		case a == "--all":
			wantAll = true
		case a == "--force":
			wantForce = true
		case !strings.HasPrefix(a, "-"):
			wantTokens[strings.ToLower(a)] = true
		}
	}

	var adoptable []state.UnmanagedApp
	for _, a := range apps {
		if a.HomebrewCask == "" {
			continue
		}
		if len(wantTokens) > 0 && !wantTokens[strings.ToLower(a.HomebrewCask)] && !wantTokens[strings.ToLower(a.Name)] {
			continue
		}
		adoptable = append(adoptable, a)
	}
	if len(adoptable) == 0 {
		if fl.jsonOut {
			return printJSON([]state.UnmanagedApp{})
		}
		fmt.Println("No matching adoptable unmanaged apps found.")
		return 0
	}

	if fl.dryRun || (!wantAll && len(wantTokens) == 0) {
		if fl.jsonOut {
			return printJSON(adoptable)
		}
		var lines []string
		for _, a := range adoptable {
			lines = append(lines, fmt.Sprintf("%s  %s  %s",
				theme.Bold.Render(ui.PadRightRunes(a.Name, 26, ascii)),
				theme.Subtle.Render(theme.Icons.Arrow),
				theme.Cyan.Render("brew install --cask --adopt "+a.HomebrewCask)))
		}
		if !fl.dryRun {
			lines = append(lines, "", theme.Dim.Render("Run 'macup adopt <cask>...' to adopt specific apps, '--all' for all, or '--force' to upgrade version-mismatched apps."))
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabApps, "macup adopt"), fmt.Sprintf("%d adoptable", len(adoptable)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	}

	sudoMgr := runner.NewSudoManager(cfg.PAMDir, cfg.BrewSudoReset, cfg.PreferTouchID, ascii)
	if !sudoMgr.Valid() && !sudoMgr.IsTTY() {
		fmt.Fprintln(os.Stderr, "macup adopt needs sudo in an interactive terminal (Homebrew adjusts /Applications ownership during --adopt).")
		fmt.Fprintln(os.Stderr, "Run 'macup adopt <cask>...' or 'macup adopt --all' directly in your terminal.")
		return 1
	}
	sudoMgr.Prime(ctx, os.Stdout)
	defer sudoMgr.Stop()

	runningApps := providers.DetectRunningApps(ctx, r)

	timeoutD := time.Duration(cfg.FetchTimeoutSec) * time.Second
	if timeoutD < 600*time.Second {
		timeoutD = 600 * time.Second
	}

	okGlyph, okSty := theme.StatusGlyph(state.StatusOK)
	failGlyph, failSty := theme.StatusGlyph(state.StatusFail)
	warnGlyph, warnSty := theme.StatusGlyph(state.StatusWarn)

	failed := 0
	skipped := 0
	for _, a := range adoptable {
		if ctx.Err() != nil {
			break
		}
		if !providers.IsValidBrewToken(a.HomebrewCask) {
			failed++
			continue
		}
		safeName := ui.SanitizeText(a.Name, ascii)
		if runningApps[strings.ToLower(a.Name+".app")] {
			skipped++
			fmt.Printf(" Skipping %s (%s) -- %s\n", theme.Bold.Render(safeName), a.HomebrewCask, theme.Yellow.Render("app is currently running (quit it first, then run: macup adopt "+a.HomebrewCask+")"))
			continue
		}
		modeFlag := "--adopt"
		if wantForce {
			modeFlag = "--force"
		}
		fmt.Printf(" Adopting %s (%s)... ", theme.Bold.Render(safeName), a.HomebrewCask)
		spec := runner.CmdSpec{
			Name:    brew.Bin,
			Args:    []string{"install", "--cask", modeFlag, "--", a.HomebrewCask},
			Timeout: timeoutD,
		}
		var ttyFile *os.File
		if sudoMgr.Valid() && !cfg.BrewSudoReset {
			spec.Env = []string{"HOMEBREW_SUDO_CHECKED=1"}
		} else if sudoMgr.IsTTY() {
			if f, err := os.Open("/dev/tty"); err == nil {
				ttyFile = f
				spec.Stdin = f
				spec.AttachTTY = true
				spec.RemoveEnv = []string{"SUDO_ASKPASS"}
			}
		}
		res := r.Run(ctx, spec)
		if ttyFile != nil {
			_ = ttyFile.Close()
		}
		if res.ExitCode == 0 {
			fmt.Println(okSty.Render(okGlyph + " adopted"))
		} else if !wantForce && strings.Contains(res.Output, "bundle short version") {
			failed++
			fmt.Printf("%s %s\n", warnSty.Render(warnGlyph+" version mismatch"), theme.Dim.Render("(older than Homebrew latest; run: macup adopt --force "+a.HomebrewCask+")"))
		} else {
			failed++
			fmt.Printf("%s (%s)\n", failSty.Render(failGlyph+" failed"), theme.Dim.Render(firstErrSummary(res.Output, res.ExitCode)))
		}
	}
	if skipped > 0 {
		fmt.Printf("\n %s\n", theme.Dim.Render(fmt.Sprintf("%d skipped because the app is currently open; quit and re-run 'macup adopt <cask>'.", skipped)))
	}
	if failed > 0 {
		return 1
	}
	return 0
}

func cmdSnapshot(ctx context.Context, cfg *config.Config, store *state.Store, brew *providers.BrewEnv, r runner.Runner, fl cliFlags) int {
	_, _, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	cols := termWidth()
	w := ui.StaticWidth(cols)

	if len(fl.subArgs) > 0 && fl.subArgs[0] == "list" {
		files := store.ListSnapshotFiles()
		if fl.jsonOut {
			return printJSON(files)
		}
		var lines []string
		if len(files) == 0 {
			lines = append(lines, theme.Dim.Render("No archived snapshots yet. Run 'macup snapshot' to capture one."))
		} else {
			for i, f := range files {
				lines = append(lines, fmt.Sprintf("  %s  %s", theme.Subtle.Render(fmt.Sprintf("#%d", i+1)), state.ShortPath(f)))
			}
			lines = append(lines, "", theme.Dim.Render("Compare any two: ")+theme.Cyan.Render("macup snapshot diff 1 2"))
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Package, "macup snapshot list"), fmt.Sprintf("%d archived", len(files)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	}

	if len(fl.subArgs) > 0 && fl.subArgs[0] == "diff" {
		nNew, nOld := 1, 2
		if len(fl.subArgs) >= 2 {
			if v, err := strconv.Atoi(fl.subArgs[1]); err == nil && v >= 1 {
				nNew = v
			}
		}
		if len(fl.subArgs) >= 3 {
			if v, err := strconv.Atoi(fl.subArgs[2]); err == nil && v >= 1 {
				nOld = v
			}
		}
		if nNew > nOld {
			nNew, nOld = nOld, nNew
		}
		newer, err1 := store.LoadSnapshot(nNew)
		older, err2 := store.LoadSnapshot(nOld)
		if err1 != nil || err2 != nil {
			if fl.jsonOut {
				return printJSON(state.SnapshotDiff{})
			}
			fmt.Println("Need at least 2 archived snapshots to diff (run 'macup snapshot' again after changes).")
			return 0
		}
		diff := state.ComputeSnapshotDiff(older, newer)
		if fl.jsonOut {
			return printJSON(diff)
		}
		if fl.md {
			fmt.Printf("# macup snapshot diff (#%d -> #%d)\n\n", nOld, nNew)
			fmt.Printf("- **Window:** %s → %s\n", diff.OlderAt.Format("2006-01-02 15:04"), diff.NewerAt.Format("2006-01-02 15:04"))
			fmt.Printf("- **Delta:** +%d added, -%d removed, ~%d changed\n\n", diff.TotalAdded, diff.TotalRemoved, diff.TotalChanged)
			for _, sec := range diff.Sections {
				fmt.Printf("## %s\n", sec.Category)
				for _, a := range sec.Added {
					fmt.Printf("- `+` %s\n", a)
				}
				for _, rm := range sec.Removed {
					fmt.Printf("- `-` %s\n", rm)
				}
				for _, ch := range sec.Changed {
					fmt.Printf("- `~` %s\n", strings.ReplaceAll(ch, " -> ", " → "))
				}
				fmt.Println()
			}
			return 0
		}
		var lines []string
		if len(diff.Sections) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, gs.Render(g)+" "+theme.Green.Render("No machine drift between snapshot #"+strconv.Itoa(nOld)+" and #"+strconv.Itoa(nNew)+"."))
		} else {
			for _, sec := range diff.Sections {
				lines = append(lines, theme.LaneHdr.Render(strings.ToUpper(sec.Category)))
				for _, a := range sec.Added {
					lines = append(lines, "  "+theme.GreenBold.Render("+")+" "+a)
				}
				for _, rm := range sec.Removed {
					lines = append(lines, "  "+theme.RedBold.Render("-")+" "+rm)
				}
				for _, ch := range sec.Changed {
					lines = append(lines, "  "+theme.Cyan.Render("~")+" "+ui.ColorizeArrows(ui.SanitizeText(ch, ascii), theme, theme.Dim))
				}
				lines = append(lines, "")
			}
		}
		meta := fmt.Sprintf("+%d -%d ~%d · %s -> %s", diff.TotalAdded, diff.TotalRemoved, diff.TotalChanged,
			diff.OlderAt.Format("02 Jan 15:04"), diff.NewerAt.Format("02 Jan 15:04"))
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabChanges, "macup snapshot diff"), meta, lines, w, 0, theme.BorderFocus, theme.BorderFocusC, theme), cols))
		return 0
	}

	brewBin := ""
	if brew != nil {
		brewBin = brew.Bin
	}
	unmanaged := providers.ScanUnmanagedApps(ctx, r, cfg, brew, false)
	snap, err := state.CaptureSnapshot(ctx, store, brewBin, cfg.NVMDir, readHostName(), readMacOSVersion(), unmanaged)
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: snapshot failed: %v\n", err)
		return 1
	}
	if fl.jsonOut {
		return printJSON(snap)
	}
	lines := []string{
		theme.Dim.Render("JSON      ") + theme.Cyan.Render(state.ShortPath(store.SnapshotPath())),
		theme.Dim.Render("Brewfile  ") + theme.Cyan.Render(state.ShortPath(store.BrewfilePath())),
		theme.Dim.Render("Archive   ") + fmt.Sprintf("%d timestamped snapshots (compare: macup snapshot diff)", len(store.ListSnapshotFiles())),
		theme.Dim.Render("Summary   ") + ui.SanitizeText(fmt.Sprintf("%d formulae · %d casks · %d MAS apps · %d unmanaged apps · %d Go tools",
			len(snap.BrewFormulae), len(snap.BrewCasks), len(snap.MASApps), len(snap.UnmanagedApps), len(snap.GoBinaries)), ascii),
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Package, "macup snapshot"), snap.GeneratedAt.Format("Mon 02 Jan 15:04"), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}

func cmdPin(ctx context.Context, cfg *config.Config, r runner.Runner, brew *providers.BrewEnv, fl cliFlags, unpin bool) int {
	verb := "pin"
	if unpin {
		verb = "unpin"
	}
	if len(fl.subArgs) == 0 {
		fmt.Fprintf(os.Stderr, "Usage: macup %s <formula-or-cask>...\n", verb)
		return 2
	}
	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup: Homebrew not found")
		return 1
	}
	_, _, theme := resolveUI(cfg, fl)
	okGlyph, okSty := theme.StatusGlyph(state.StatusOK)
	failGlyph, failSty := theme.StatusGlyph(state.StatusFail)
	okMark := okSty.Render(okGlyph)
	failMark := failSty.Render(failGlyph)

	// Determine installed casks vs formulae cleanly.
	caskSet := make(map[string]bool)
	if res := r.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"list", "--cask"}, Timeout: 10 * time.Second}); res.ExitCode == 0 {
		for _, c := range strings.Fields(res.Output) {
			caskSet[strings.ToLower(c)] = true
		}
	}
	for _, c := range cfg.IgnoreCasks {
		caskSet[strings.ToLower(c)] = true
	}

	failed := 0
	for _, pkg := range fl.subArgs {
		if strings.HasPrefix(pkg, "-") {
			fmt.Fprintf(os.Stderr, "macup %s: unknown flag %q\n", verb, pkg)
			return 2
		}
		if !providers.IsValidBrewToken(pkg) {
			fmt.Fprintf(os.Stderr, "%s %s: invalid package name\n", failMark, ui.SanitizeText(pkg, true))
			failed++
			continue
		}
		if caskSet[strings.ToLower(pkg)] {
			if err := config.ToggleIgnoreCask(cfg.ConfigPath, pkg, !unpin); err != nil {
				fmt.Fprintf(os.Stderr, "%s %s: %v\n", failMark, pkg, err)
				failed++
			} else if unpin {
				fmt.Printf("%s Unpinned cask %s (removed from ignore_casks in %s)\n", okMark, pkg, state.ShortPath(cfg.ConfigPath))
			} else {
				fmt.Printf("%s Pinned cask %s (added to ignore_casks in %s)\n", okMark, pkg, state.ShortPath(cfg.ConfigPath))
			}
			continue
		}
		res := r.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{verb, "--", pkg}, Timeout: 15 * time.Second})
		if res.ExitCode == 0 {
			if unpin {
				fmt.Printf("%s Unpinned formula %s (brew unpin)\n", okMark, pkg)
			} else {
				fmt.Printf("%s Pinned formula %s (brew pin)\n", okMark, pkg)
			}
		} else {
			fmt.Fprintf(os.Stderr, "%s %s: %s\n", failMark, pkg, firstErrSummary(res.Output, res.ExitCode))
			failed++
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}
