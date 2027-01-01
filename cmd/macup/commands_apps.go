package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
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
	var supersededNvm []string
	var hygiene providers.HygieneReport
	if deep {
		hygiene = providers.RunDeepHygieneAudit(ctx, r, cfg, brew)
		supersededNvm = hygiene.StaleNvmVersions
	} else {
		supersededNvm = providers.FindSupersededNvmVersions(cfg.NVMDir, providers.ResolveNVMDefaultVersion(cfg.NVMDir))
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
		fmt.Println("| Application | Version | Source | Update | Homebrew Cask |")
		fmt.Println("|---|---|---|---|---|")
		for _, a := range apps {
			src := a.UpdateSource
			if src == "" || src == "none" {
				src = "untracked"
			}
			upd := "-"
			switch {
			case a.MDMManaged || a.UpdateSource == "mdm":
				src = "mdm"
				upd = "managed"
			case a.Outdated:
				upd = "→ " + a.Latest
			case a.RosettaOnly && a.ARM64CaskAvailable:
				upd = "rosetta → arm64"
			case a.Latest != "":
				upd = "latest"
			case a.HasSparkle:
				upd = "no feed"
			default:
				upd = "manual"
			}
			cask := "-"
			if a.HomebrewCask != "" && !a.MDMManaged {
				cask = "`" + ui.EscapeMarkdownCell(a.HomebrewCask) + "`"
			}
			fmt.Printf("| %s | %s | %s | %s | %s |\n", ui.EscapeMarkdownCell(a.Name), ui.EscapeMarkdownCell(a.Version), ui.EscapeMarkdownCell(src), ui.EscapeMarkdownCell(upd), cask)
		}
		if deep {
			printAuditDeepHygieneMarkdown(hygiene)
		}
		return 0
	}

	adoptable := 0
	outdated := 0
	for _, a := range apps {
		if a.MDMManaged {
			continue
		}
		if a.HomebrewCask != "" {
			adoptable++
		}
		if a.Outdated {
			outdated++
		}
	}

	ascii := theme.IsASCII()
	var lines []string
	lines = append(lines, theme.Label.Render(fmt.Sprintf("%-24s  %-12s  %-12s  %-16s  %s", "Application", "Version", "Source", "Update", "Homebrew Adopt")))
	for _, a := range apps {
		src := a.UpdateSource
		if src == "" || src == "none" {
			src = "untracked"
		}
		updRaw := "manual"
		updSty := theme.Dim
		switch {
		case a.MDMManaged || src == "mdm":
			src = "mdm"
			updRaw = "managed"
			updSty = theme.Subtle
		case a.Outdated:
			updRaw = "-> " + a.Latest
			updSty = theme.YellowB
		case a.RosettaOnly && a.ARM64CaskAvailable:
			updRaw = "rosetta->arm64"
			updSty = theme.CyanBold
		case a.Latest != "":
			updRaw = "latest"
			updSty = theme.Green
		case a.HasSparkle:
			updRaw = "no feed"
		}
		upd := updSty.Render(ui.PadRightRunes(ui.SanitizeText(updRaw, ascii), 16, ascii))
		cask := theme.Dim.Render("-")
		if a.HomebrewCask != "" && !a.MDMManaged {
			cask = theme.Cyan.Render(ui.SanitizeText(a.HomebrewCask, ascii))
		}
		lines = append(lines, fmt.Sprintf("%-24s  %-12s  %s  %s  %s",
			ui.PadRightRunes(ui.SanitizeText(a.Name, ascii), 24, ascii),
			ui.PadRightRunes(ui.SanitizeText(a.Version, ascii), 12, ascii),
			theme.Subtle.Render(ui.PadRightRunes(ui.SanitizeText(src, ascii), 12, ascii)),
			upd, cask))
	}
	if len(supersededNvm) > 0 {
		lines = append(lines, "", theme.Yellow.Render("Superseded nvm Node installs: ")+ui.SanitizeText(strings.Join(supersededNvm, ", "), ascii))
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
		if hygiene.CatalogUnavailable {
			g, gs := theme.StatusGlyph(state.StatusWarn)
			hLines = append(hLines, gs.Render(g)+" "+theme.Yellow.Render(ui.SanitizeText(catalogUnavailableNote, ascii)))
		} else if len(depAll) == 0 {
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
					theme.Bold.Render(ui.PadRightRunes(ui.SanitizeText(d.Name, ascii), 24, ascii)),
					theme.Dim.Render(ui.PadRightRunes(ui.SanitizeText(d.Kind, ascii), 8, ascii)),
					theme.Yellow.Render(ui.SanitizeText(extra, ascii))))
			}
		}

		hLines = append(hLines, "")
		if len(hygiene.RosettaApps) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 Rosetta (x86_64-only) apps in /Applications"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Rosetta x86_64-only Apps (%d)", len(hygiene.RosettaApps))))
			for _, ra := range hygiene.RosettaApps {
				if ra.AdoptHint != "" {
					hLines = append(hLines, "  "+theme.Bold.Render(ui.SanitizeText(ra.Name, ascii))+theme.Dim.Render(ui.SanitizeText(" -> native ARM64: ", ascii))+theme.Cyan.Render(ui.SanitizeText(ra.AdoptHint, ascii)))
				} else {
					hLines = append(hLines, "  "+ui.SanitizeText(ra.Name, ascii)+theme.Dim.Render(" ("+ui.SanitizeText(ra.Path, ascii)+")"))
				}
			}
		}

		if len(hygiene.RosettaGoTools) > 0 {
			hLines = append(hLines, "",
				theme.YellowB.Render(fmt.Sprintf("Rosetta x86_64 Go Tools in $GOBIN (%d)", len(hygiene.RosettaGoTools))),
				"  "+ui.SanitizeText(strings.Join(hygiene.RosettaGoTools, ", "), ascii),
				"  "+theme.Dim.Render("Rebuild native arm64: ")+theme.Cyan.Render("go install <module>@latest"),
			)
		}

		if hygiene.IntelBrewDetected {
			hLines = append(hLines, "",
				theme.YellowB.Render("Intel Homebrew (/usr/local) coexists with Apple Silicon (/opt/homebrew)"),
				"  "+theme.Dim.Render("Audit /usr/local/Cellar and migrate remaining Intel formulae to /opt/homebrew."),
			)
		}

		hLines = append(hLines, "")
		if len(hygiene.OrphanedLeaves) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			hLines = append(hLines, gs.Render(g)+" "+theme.Green.Render("0 orphaned Homebrew leaf dependencies"))
		} else {
			hLines = append(hLines, theme.YellowB.Render(fmt.Sprintf("Orphaned Homebrew Leaves (%d)", len(hygiene.OrphanedLeaves))))
			hLines = append(hLines, "  "+ui.SanitizeText(strings.Join(hygiene.OrphanedLeaves, ", "), ascii))
			hLines = append(hLines, "  "+theme.Dim.Render("Clean: ")+theme.Cyan.Render("brew autoremove")+
				theme.Dim.Render(ui.SanitizeText(" (or set auto_remove_orphans = true in config.toml)", ascii)))
		}

		if len(hygiene.BrokenCaskLinks) > 0 {
			hLines = append(hLines, "", theme.YellowB.Render(fmt.Sprintf("Broken Caskroom / CLI Links (%d)", len(hygiene.BrokenCaskLinks))))
			for _, b := range hygiene.BrokenCaskLinks {
				hLines = append(hLines, fmt.Sprintf("  %s  %s",
					theme.Bold.Render(ui.PadRightRunes(ui.SanitizeText(b.Name, ascii), 24, ascii)),
					theme.Dim.Render("missing "+ui.SanitizeText(state.ShortPath(b.Target), ascii))))
			}
			hLines = append(hLines, "  "+theme.Dim.Render("Repair: ")+theme.Cyan.Render("brew reinstall --cask <token>"))
		}

		if len(hygiene.BrokenDockApps) > 0 {
			hLines = append(hLines, "", theme.YellowB.Render(fmt.Sprintf("Stale Dock App Icons (%d)", len(hygiene.BrokenDockApps))))
			for _, b := range hygiene.BrokenDockApps {
				hLines = append(hLines, fmt.Sprintf("  %s  %s",
					theme.Bold.Render(ui.PadRightRunes(ui.SanitizeText(b.Name, ascii), 24, ascii)),
					theme.Dim.Render("points to missing "+ui.SanitizeText(state.ShortPath(b.Target), ascii))))
			}
			hLines = append(hLines, "  "+theme.Dim.Render("Fix: remove the '?' icon from the Dock and re-add the app from /Applications."))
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

var scanUnmanagedAppsFn = providers.ScanUnmanagedApps

type adoptSudoHooks struct {
	valid   func() bool
	isTTY   func() bool
	prime   func(context.Context, io.Writer)
	stop    func()
	manager *runner.SudoManager
}

var newAdoptSudoFn = func(cfg *config.Config, ascii bool) adoptSudoHooks {
	m := runner.NewSudoManager(cfg.PAMDir, cfg.BrewSudoReset, cfg.PreferTouchID, ascii)
	return adoptSudoHooks{
		valid:   m.Valid,
		isTTY:   m.IsTTY,
		prime:   m.Prime,
		stop:    m.Stop,
		manager: m,
	}
}

func cmdAdopt(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, brew *providers.BrewEnv, fl cliFlags) int {
	wantAll := false
	wantForce := fl.force
	wantTokens := make(map[string]bool)
	if !fl.complete {
		for _, a := range fl.subArgs {
			switch {
			case a == "--all":
				wantAll = true
			case a == "--force":
				wantForce = true
			case strings.HasPrefix(a, "-"):
				fmt.Fprintf(os.Stderr, "macup adopt: unknown flag %q\n", a)
				return 2
			default:
				wantTokens[strings.ToLower(a)] = true
			}
		}
	}

	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup: Homebrew not found")
		return 1
	}
	_, _, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	cols := termWidth()
	w := ui.StaticWidth(cols)
	apps := scanUnmanagedAppsFn(ctx, r, cfg, brew, false)

	// Fast offline completion mode for Zsh/Bash/Fish completion (strictly sanitized against shell injection).
	if fl.complete {
		for _, a := range apps {
			if !a.MDMManaged && providers.IsValidBrewToken(a.HomebrewCask) {
				safeName := ui.SanitizeText(a.Name, true)
				safeVer := ui.SanitizeText(a.Version, true)
				fmt.Printf("%s\t%s %s\n", a.HomebrewCask, safeName, safeVer)
			}
		}
		return 0
	}

	var adoptable []state.UnmanagedApp
	for _, a := range apps {
		if a.MDMManaged || a.HomebrewCask == "" {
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
		appSys := automate.DefaultMacAppSystem(r)
		tx := newCLITxManager(cfg, store, r, appSys, brew, nil, false)
		for _, a := range adoptable {
			appPath, appDirFlag := appSys.ResolveAdoptAppDir(a.Name, a.Path)
			cmdStr := "brew install --cask "
			if appDirFlag != "" {
				cmdStr += runner.ShellQuote(appDirFlag) + " "
			}
			cmdStr += "--adopt " + a.HomebrewCask
			held := ""
			if !wantForce {
				if reason := tx.AdoptNeedsForce(ctx, a.HomebrewCask, appPath); reason != "" {
					held, _, _ = strings.Cut(reason, "; ")
					cmdStr = "macup adopt " + a.HomebrewCask + " --force"
				}
			}
			lines = append(lines, fmt.Sprintf("%s  %s  %s",
				theme.Bold.Render(ui.PadRightRunes(ui.SanitizeText(a.Name, ascii), 26, ascii)),
				theme.Subtle.Render(theme.Icons.Arrow),
				theme.Cyan.Render(ui.SanitizeText(cmdStr, ascii))))
			if held != "" {
				lines = append(lines, theme.Yellow.Render("    "+ui.SanitizeText("needs --force: "+held, ascii)))
			}
		}
		if !fl.dryRun {
			lines = append(lines, "", theme.Dim.Render("Run 'macup adopt <cask>...' to adopt specific apps, '--all' for all, or '--force' to upgrade version-mismatched apps."))
		}
		fmt.Println()
		fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabApps, "macup adopt"), fmt.Sprintf("%d adoptable", len(adoptable)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
		return 0
	}

	releaseLock, err := acquireExecLock(store)
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup adopt: %v\n", err)
		return 3
	}
	defer func() {
		if releaseLock != nil {
			releaseLock()
		}
	}()

	sudoOut := io.Writer(os.Stdout)
	if fl.jsonOut || fl.md {
		sudoOut = os.Stderr
	}
	sudo := newAdoptSudoFn(cfg, ascii)
	defer sudo.stop()
	if !sudo.isTTY() {
		if !sudo.valid() {
			fmt.Fprintln(os.Stderr, "macup adopt needs sudo in an interactive terminal (Homebrew adjusts /Applications ownership during --adopt).")
			fmt.Fprintln(os.Stderr, "Run 'macup adopt <cask>...' or 'macup adopt --all' directly in your terminal.")
			return 1
		}
	} else {
		releaseLock()
		releaseLock = nil
		sudo.prime(ctx, sudoOut)
		if ctx.Err() != nil {
			return 130
		}
		nextRelease, err := acquireExecLock(store)
		if err != nil {
			fmt.Fprintf(os.Stderr, "macup adopt: %v\n", err)
			return 3
		}
		releaseLock = nextRelease
	}

	_, skipped, held, failed := runAdoptTargets(ctx, cfg, store, r, brew, adoptable, wantForce, sudo.manager, theme)
	if skipped > 0 {
		fmt.Printf("\n %s\n", theme.Dim.Render(fmt.Sprintf("%d skipped because the app is currently open; quit and re-run 'macup adopt <cask>'.", skipped)))
	}
	// Under --all, leaving an older self-updating app alone is the expected result.
	if failed > 0 || (held > 0 && !wantAll) {
		return 1
	}
	return 0
}

func runAdoptTargets(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, brew *providers.BrewEnv, adoptable []state.UnmanagedApp, wantForce bool, sudoMgr *runner.SudoManager, theme ui.Theme) (adopted, skipped, held, failed int) {
	ascii := theme.IsASCII()
	neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(stateDirOf(cfg))
	defer cleanupNeutralDir()

	timeoutD := time.Duration(cfg.FetchTimeoutSec) * time.Second
	if timeoutD < 600*time.Second {
		timeoutD = 600 * time.Second
	}

	okGlyph, okSty := theme.StatusGlyph(state.StatusOK)
	failGlyph, failSty := theme.StatusGlyph(state.StatusFail)
	warnGlyph, warnSty := theme.StatusGlyph(state.StatusWarn)
	cat := providers.LoadBrew7Catalog()
	tx := newCLITxManager(cfg, store, r, nil, brew, cat, false)
	forced := false
	var done []ui.CachedUpgradeTarget

	for _, a := range adoptable {
		if ctx.Err() != nil {
			break
		}
		if !providers.IsValidBrewToken(a.HomebrewCask) {
			failed++
			continue
		}
		safeName := ui.SanitizeText(a.Name, ascii)
		appSys := automate.DefaultMacAppSystem(r)
		runningApps := appSys.DetectRunningApps(ctx)
		if runningApps.IsCaskRunning(a.HomebrewCask, a.Name, a.Path) {
			skipped++
			fmt.Printf(" Skipping %s (%s) -- %s\n", theme.Bold.Render(safeName), a.HomebrewCask, theme.Yellow.Render("app is currently running (quit it first, then run: macup adopt "+a.HomebrewCask+")"))
			continue
		}
		fmt.Printf(" Adopting %s (%s)... ", theme.Bold.Render(safeName), a.HomebrewCask)
		var lastRawOut string
		brewExec := func(cctx context.Context, args, extraEnv []string) (string, int, bool) {
			res := runAdoptBrew(cctx, r, brew.Bin, neutralDir, timeoutD, cfg, sudoMgr, args, extraEnv)
			lastRawOut = res.Output
			return res.Output, res.ExitCode, res.TimedOut
		}

		res := tx.AdoptCask(ctx, automate.AdoptReq{
			Token:       a.HomebrewCask,
			AppName:     a.Name,
			AppPath:     a.Path,
			Force:       wantForce,
			QuitOpen:    false,
			RunningApps: &runningApps,
			BrewExec:    brewExec,
		})
		forced = forced || res.UsedForce
		if res.Status == "adopted" {
			adopted++
			done = append(done, ui.CachedUpgradeTarget{Kind: "cask", Name: a.HomebrewCask, AppName: a.Name})
			fmt.Println(okSty.Render(okGlyph + " adopted"))
			continue
		}
		if res.Status == "skipped_open" {
			skipped++
			fmt.Println(warnSty.Render(warnGlyph + " skipped (running)"))
			continue
		}
		if res.HeldOlder {
			held++
		} else {
			failed++
		}
		scrubbed := runner.RedactSecrets(lastRawOut)
		sep := "— "
		if ascii {
			sep = "- "
		}
		switch {
		case res.Status == "disabled":
			fmt.Printf("%s %s\n", warnSty.Render(warnGlyph+" disabled"), theme.Dim.Render(sep+ui.SanitizeText(res.Reason, ascii)))
		case res.KeptInstalled:
			fmt.Printf("%s %s\n", warnSty.Render(warnGlyph+" version mismatch"), theme.Dim.Render("("+ui.SanitizeText(res.Reason, ascii)+")"))
		case !wantForce && strings.Contains(scrubbed, "bundle short version"):
			versions := ui.SanitizeText(fmt.Sprintf("installed %s, Homebrew has %s", res.InstalledVersion, res.CaskVersion), ascii)
			fmt.Printf("%s %s\n", warnSty.Render(warnGlyph+" version mismatch"), theme.Dim.Render("("+versions+"; run: macup adopt --force "+a.HomebrewCask+")"))
		default:
			fmt.Printf("%s (%s)\n", failSty.Render(failGlyph+" failed"), theme.Dim.Render(ui.SanitizeText(res.Reason, ascii)))
		}
	}
	if adopted > 0 && forced {
		fmt.Printf(" %s\n", theme.Dim.Render("Note: first launch after --force adopt may prompt macOS Gatekeeper once."))
	}
	if adopted > 0 && store != nil {
		_ = store.InvalidatePlan()
		reconcilePendingPackages(store, done, time.Now())
	}
	return adopted, skipped, held, failed
}

func runAdoptBrew(ctx context.Context, r runner.Runner, brewBin, neutralDir string, timeout time.Duration, cfg *config.Config, sudoMgr *runner.SudoManager, args, extraEnv []string) runner.Result {
	spec := runner.CmdSpec{
		Name:    brewBin,
		Args:    args,
		Dir:     neutralDir,
		Env:     append([]string(nil), extraEnv...),
		Timeout: timeout,
	}
	var ttyFile *os.File
	switch {
	case sudoMgr == nil:
	case sudoMgr.Valid() && !cfg.BrewSudoReset:
		spec.Env = append(spec.Env, "HOMEBREW_SUDO_CHECKED=1")
	case sudoMgr.IsTTY():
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
	return res
}

const catalogUnavailableNote = "Deprecated / disabled packages not checked: no Homebrew package catalog (run brew update)"

func printAuditDeepHygieneMarkdown(hygiene providers.HygieneReport) {
	fmt.Printf("\n## Deep Hygiene (%d findings)\n\n", hygiene.TotalFindings())
	if hygiene.CatalogUnavailable {
		fmt.Printf("%s\n\n", catalogUnavailableNote)
	}
	if len(hygiene.DeprecatedFormulae) > 0 || len(hygiene.DeprecatedCasks) > 0 {
		fmt.Println("### Deprecated / Disabled Homebrew")
		for _, d := range append(hygiene.DeprecatedFormulae, hygiene.DeprecatedCasks...) {
			fmt.Printf("- `%s` (%s, %s: %s)\n", ui.EscapeMarkdown(d.Name), ui.EscapeMarkdown(d.Kind), ui.EscapeMarkdown(d.Status), ui.EscapeMarkdown(d.Reason))
		}
	}
	if len(hygiene.RosettaApps) > 0 {
		fmt.Println("\n### Rosetta (x86_64-only) Apps")
		for _, ra := range hygiene.RosettaApps {
			if ra.AdoptHint != "" {
				fmt.Printf("- %s (`%s`) — native ARM64 cask: `%s`\n", ui.EscapeMarkdown(ra.Name), ui.EscapeMarkdown(ra.Path), ui.EscapeMarkdown(ra.AdoptHint))
			} else {
				fmt.Printf("- %s (`%s`)\n", ui.EscapeMarkdown(ra.Name), ui.EscapeMarkdown(ra.Path))
			}
		}
	}
	if len(hygiene.RosettaGoTools) > 0 {
		fmt.Printf("\n### Rosetta (x86_64/amd64) Go Tools ($GOBIN)\n- %s (rebuild native arm64 via `go install <pkg>@latest`)\n", ui.EscapeMarkdown(strings.Join(hygiene.RosettaGoTools, ", ")))
	}
	if hygiene.IntelBrewDetected {
		fmt.Println("\n### Intel Homebrew Coexistence\n- `/usr/local` Intel Homebrew coexists alongside `/opt/homebrew` on Apple Silicon; migrate formulae and remove `/usr/local/bin/brew`.")
	}
	if len(hygiene.OrphanedLeaves) > 0 {
		fmt.Printf("\n### Orphaned Homebrew Leaves (%d)\n%s\n", len(hygiene.OrphanedLeaves), ui.EscapeMarkdown(strings.Join(hygiene.OrphanedLeaves, ", ")))
	}
	if len(hygiene.BrokenCaskLinks) > 0 {
		fmt.Println("\n### Broken Caskroom / CLI Links")
		for _, b := range hygiene.BrokenCaskLinks {
			fmt.Printf("- `%s` (%s) -> missing `%s`\n", ui.EscapeMarkdown(b.Name), ui.EscapeMarkdown(b.Kind), ui.EscapeMarkdown(b.Target))
		}
	}
	if len(hygiene.BrokenDockApps) > 0 {
		fmt.Println("\n### Stale Dock App Icons")
		for _, b := range hygiene.BrokenDockApps {
			fmt.Printf("- %s -> missing `%s` (remove the '?' Dock icon and re-add from /Applications)\n", ui.EscapeMarkdown(b.Name), ui.EscapeMarkdown(b.Target))
		}
	}
}

func cmdSnapshot(ctx context.Context, cfg *config.Config, store *state.Store, brew *providers.BrewEnv, r runner.Runner, fl cliFlags) int {
	_, _, theme := resolveUI(cfg, fl)
	ascii := theme.IsASCII()
	cols := termWidth()
	w := ui.StaticWidth(cols)

	if len(fl.subArgs) > 0 {
		switch fl.subArgs[0] {
		case "list":
			if len(fl.subArgs) > 1 {
				fmt.Fprintf(os.Stderr, "macup snapshot list: unexpected extra arguments: %s\n", strings.Join(fl.subArgs[1:], " "))
				return 2
			}
			files := store.ListSnapshotFiles()
			if fl.jsonOut {
				return printJSON(files)
			}
			var lines []string
			if len(files) == 0 {
				lines = append(lines, theme.Dim.Render("No archived snapshots yet. Run 'macup snapshot' to capture one."))
			} else {
				for i, f := range files {
					lines = append(lines, fmt.Sprintf("  %s  %s", theme.Subtle.Render(fmt.Sprintf("#%d", i+1)), ui.SanitizeText(state.ShortPath(f), ascii)))
				}
				lines = append(lines, "", theme.Dim.Render("Compare any two: ")+theme.Cyan.Render("macup snapshot diff 1 2"))
			}
			fmt.Println()
			fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Package, "macup snapshot list"), fmt.Sprintf("%d archived", len(files)), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
			return 0
		case "diff":
			indices := [2]int{1, 2}
			for i, arg := range fl.subArgs[1:] {
				n, err := strconv.Atoi(arg)
				if err != nil || n < 1 || i >= len(indices) {
					fmt.Fprintln(os.Stderr, "macup snapshot diff: expected one or two positive snapshot numbers")
					return 2
				}
				indices[i] = n
			}
			nNew, nOld := indices[0], indices[1]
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
			if len(diff.Skipped) > 0 {
				fmt.Fprintf(os.Stderr, "macup: not compared, one snapshot could not read: %s\n", strings.Join(diff.Skipped, ", "))
			}
			if fl.md {
				fmt.Printf("# macup snapshot diff (#%d -> #%d)\n\n", nOld, nNew)
				fmt.Printf("- **Window:** %s → %s\n", diff.OlderAt.Format("2006-01-02 15:04"), diff.NewerAt.Format("2006-01-02 15:04"))
				fmt.Printf("- **Delta:** +%d added, -%d removed, ~%d changed\n\n", diff.TotalAdded, diff.TotalRemoved, diff.TotalChanged)
				for _, sec := range diff.Sections {
					fmt.Printf("## %s\n", ui.EscapeMarkdown(sec.Category))
					for _, a := range sec.Added {
						fmt.Printf("- `+` %s\n", ui.EscapeMarkdown(a))
					}
					for _, rm := range sec.Removed {
						fmt.Printf("- `-` %s\n", ui.EscapeMarkdown(rm))
					}
					for _, ch := range sec.Changed {
						fmt.Printf("- `~` %s\n", ui.EscapeMarkdown(strings.ReplaceAll(ch, " -> ", " → ")))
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
					lines = append(lines, theme.LaneHdr.Render(strings.ToUpper(ui.SanitizeText(sec.Category, ascii))))
					for _, a := range sec.Added {
						lines = append(lines, "  "+theme.GreenBold.Render("+")+" "+ui.SanitizeText(a, ascii))
					}
					for _, rm := range sec.Removed {
						lines = append(lines, "  "+theme.RedBold.Render("-")+" "+ui.SanitizeText(rm, ascii))
					}
					for _, ch := range sec.Changed {
						lines = append(lines, "  "+theme.Cyan.Render("~")+" "+ui.ColorizeArrows(ui.SanitizeText(ch, ascii), theme, theme.Dim))
					}
					lines = append(lines, "")
				}
			}
			meta := ui.SanitizeText(fmt.Sprintf("+%d -%d ~%d · %s -> %s", diff.TotalAdded, diff.TotalRemoved, diff.TotalChanged,
				diff.OlderAt.Format("02 Jan 15:04"), diff.NewerAt.Format("02 Jan 15:04")), ascii)
			fmt.Println()
			fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.TabChanges, "macup snapshot diff"), meta, lines, w, 0, theme.BorderFocus, theme.BorderFocusC, theme), cols))
			return 0
		default:
			fmt.Fprintf(os.Stderr, "macup snapshot: unknown argument %q (expected: snapshot [list | diff [A] [B]])\n", fl.subArgs[0])
			return 2
		}
	}

	brewBin := ""
	var snapOpts state.SnapshotOptions
	if brew != nil {
		brewBin = brew.Bin
		snapOpts.BrewPrefix = brew.Prefix
		formulae, casks := providers.UntrustedInstalled(ctx, r, brew)
		snapOpts.Untrusted = append(formulae, casks...)
	}
	unmanaged := providers.ScanUnmanagedApps(ctx, r, cfg, brew, false)
	snap, err := state.CaptureSnapshot(ctx, store, brewBin, cfg.NVMDir, readHostName(), readMacOSVersion(), unmanaged, snapOpts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "macup: snapshot failed: %v\n", err)
		return 1
	}
	exit := 0
	if len(snap.Failed) > 0 {
		fmt.Fprintf(os.Stderr, "macup: snapshot is incomplete, could not read: %s\n", strings.Join(snap.Failed, ", "))
		exit = 1
	}
	if len(snap.BrewfileLeftOut) > 0 {
		fmt.Fprintln(os.Stderr, "macup:", ui.SanitizeText(brewfileLeftOutNote(snap.BrewfileLeftOut), ascii))
		exit = 1
	}
	if fl.jsonOut {
		if code := printJSON(snap); code != 0 {
			return code
		}
		return exit
	}
	lines := []string{
		theme.Dim.Render("JSON      ") + theme.Cyan.Render(ui.SanitizeText(state.ShortPath(store.SnapshotPath()), ascii)),
		theme.Dim.Render("Brewfile  ") + theme.Cyan.Render(ui.SanitizeText(state.ShortPath(store.BrewfilePath()), ascii)),
		theme.Dim.Render("Restore   brew bundle installs the latest versions, not the ones recorded here"),
		theme.Dim.Render("Archive   ") + fmt.Sprintf("%d timestamped snapshots (compare: macup snapshot diff)", len(store.ListSnapshotFiles())),
		theme.Dim.Render("Summary   ") + ui.SanitizeText(fmt.Sprintf("%d formulae · %d casks · %d MAS apps · %d unmanaged apps · %d Go tools",
			len(snap.BrewFormulae), len(snap.BrewCasks), len(snap.MASApps), len(snap.UnmanagedApps), len(snap.GoBinaries)), ascii),
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Package, "macup snapshot"), snap.GeneratedAt.Format("Mon 02 Jan 15:04"), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return exit
}

func cmdPin(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, brew *providers.BrewEnv, fl cliFlags, unpin bool) int {
	verb := "pin"
	if unpin {
		verb = "unpin"
	}
	listMode := fl.list
	scope := "brew" // "brew" | "app" | "go" | "mas"
	var targets []string
	for _, a := range fl.subArgs {
		switch a {
		case "--list", "list":
			listMode = true
		case "--app":
			scope = "app"
		case "--go":
			scope = "go"
		case "--mas":
			scope = "mas"
		default:
			if strings.HasPrefix(a, "-") {
				fmt.Fprintf(os.Stderr, "macup %s: unknown flag %q\n", verb, a)
				return 2
			}
			targets = append(targets, a)
		}
	}

	_, _, theme := resolveUI(cfg, fl)
	if listMode {
		return renderPinList(ctx, cfg, store, r, brew, theme, fl)
	}
	if len(targets) == 0 {
		fmt.Fprintf(os.Stderr, "Usage: macup %s [--list | --app | --go | --mas] <name>...\n", verb)
		return 2
	}

	okGlyph, okSty := theme.StatusGlyph(state.StatusOK)
	failGlyph, failSty := theme.StatusGlyph(state.StatusFail)
	okMark := okSty.Render(okGlyph)
	failMark := failSty.Render(failGlyph)

	if scope != "brew" {
		failed := 0
		for _, item := range targets {
			var err error
			var fieldName string
			switch scope {
			case "app":
				if !strings.HasSuffix(strings.ToLower(item), ".app") {
					item += ".app"
				}
				fieldName = "ignore_apps"
				err = config.ToggleIgnoreApp(cfg.ConfigPath, item, !unpin)
			case "go":
				fieldName = "ignore_go_tools"
				err = config.ToggleIgnoreGoTool(cfg.ConfigPath, item, !unpin)
			case "mas":
				fieldName = "ignore_mas"
				err = config.ToggleIgnoreMAS(cfg.ConfigPath, item, !unpin)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "%s %s: %v\n", failMark, item, err)
				failed++
			} else if unpin {
				fmt.Printf("%s Unpinned %s %s (removed from %s in %s)\n", okMark, scope, item, fieldName, state.ShortPath(cfg.ConfigPath))
			} else {
				fmt.Printf("%s Pinned %s %s (added to %s in %s)\n", okMark, scope, item, fieldName, state.ShortPath(cfg.ConfigPath))
			}
		}
		if failed > 0 {
			return 1
		}
		return 0
	}

	if brew == nil {
		fmt.Fprintln(os.Stderr, "macup: Homebrew not found")
		return 1
	}

	// Determine installed casks vs formulae cleanly (zero-fork Caskroom read, with brew fallback).
	caskSet := make(map[string]bool)
	if entries, err := os.ReadDir(filepath.Join(brew.Prefix, "Caskroom")); err == nil {
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				caskSet[strings.ToLower(e.Name())] = true
			}
		}
	} else if res := r.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"list", "--cask"}, Timeout: 10 * time.Second}); res.ExitCode == 0 {
		for _, c := range strings.Fields(res.Output) {
			caskSet[strings.ToLower(c)] = true
		}
	}
	for _, c := range cfg.IgnoreCasks {
		caskSet[strings.ToLower(c)] = true
	}

	failed := 0
	for _, pkg := range targets {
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

func renderPinList(ctx context.Context, cfg *config.Config, store *state.Store, r runner.Runner, brew *providers.BrewEnv, theme ui.Theme, fl cliFlags) int {
	brewPinned := []string{}
	if brew != nil {
		pinnedDir := filepath.Join(brew.Prefix, "var", "homebrew", "pinned")
		if entries, err := os.ReadDir(pinnedDir); err == nil {
			for _, e := range entries {
				if !strings.HasPrefix(e.Name(), ".") {
					brewPinned = append(brewPinned, e.Name())
				}
			}
			sort.Strings(brewPinned)
		} else if !os.IsNotExist(err) && r != nil {
			res := r.Run(ctx, runner.CmdSpec{Name: brew.Bin, Args: []string{"list", "--pinned"}, Timeout: 10 * time.Second})
			if res.ExitCode == 0 {
				brewPinned = strings.Fields(res.Output)
				sort.Strings(brewPinned)
			}
		}
	}
	activeSnoozes := []string{}
	if store != nil {
		if rules, err := store.LoadRules(); err == nil && rules != nil {
			now := time.Now()
			for k, rule := range rules.Snoozes {
				if rule.IgnoreVersion != "" {
					activeSnoozes = append(activeSnoozes, fmt.Sprintf("%s (until > %s)", k, rule.IgnoreVersion))
				} else if !rule.Until.IsZero() && now.Before(rule.Until) {
					activeSnoozes = append(activeSnoozes, fmt.Sprintf("%s (until %s)", k, rule.Until.Format("02 Jan")))
				}
			}
			sort.Strings(activeSnoozes)
		}
	}
	nonNil := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	if fl.jsonOut {
		return printJSON(map[string]any{
			"pinned_formulae": brewPinned,
			"ignore_casks":    nonNil(cfg.IgnoreCasks),
			"ignore_apps":     nonNil(cfg.IgnoreApps),
			"ignore_go_tools": nonNil(cfg.IgnoreGoTools),
			"ignore_mas":      nonNil(cfg.IgnoreMAS),
			"active_snoozes":  activeSnoozes,
		})
	}
	cols := termWidth()
	w := ui.StaticWidth(cols)
	ascii := theme.IsASCII()
	fmtList := func(items []string) string {
		if len(items) == 0 {
			return theme.Subtle.Render("none")
		}
		return ui.SanitizeText(strings.Join(items, ", "), ascii)
	}
	lines := []string{
		theme.Dim.Render("Pinned formulae   ") + fmtList(brewPinned),
		theme.Dim.Render("Ignored casks     ") + fmtList(cfg.IgnoreCasks),
		theme.Dim.Render("Ignored apps      ") + fmtList(cfg.IgnoreApps),
		theme.Dim.Render("Ignored Go tools  ") + fmtList(cfg.IgnoreGoTools),
		theme.Dim.Render("Ignored MAS apps  ") + fmtList(cfg.IgnoreMAS),
		theme.Dim.Render("Active snoozes    ") + fmtList(activeSnoozes),
	}
	total := len(brewPinned) + len(cfg.IgnoreCasks) + len(cfg.IgnoreApps) + len(cfg.IgnoreGoTools) + len(cfg.IgnoreMAS) + len(activeSnoozes)
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Lock, "macup pin --list"), fmt.Sprintf("%d held", total), lines, w, 0, theme.Border, theme.BorderFg, theme), cols))
	return 0
}
