package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	"golang.org/x/term"
)

const symbolsNerdFontZipURL = "https://github.com/ryanoasis/nerd-fonts/releases/latest/download/NerdFontsSymbolsOnly.zip"

func cmdIcons(ctx context.Context, cfg *config.Config, fl cliFlags) int {
	sub := "status"
	explicitSub := false
	modeArg := ""
	for i := 0; i < len(fl.subArgs); i++ {
		a := fl.subArgs[i]
		switch {
		case a == "status" || a == "preview" || a == "setup":
			sub = a
			explicitSub = true
		case a == "--mode" && i+1 < len(fl.subArgs):
			i++
			modeArg = fl.subArgs[i]
		case strings.HasPrefix(a, "--mode="):
			modeArg = strings.TrimPrefix(a, "--mode=")
		default:
			if !strings.HasPrefix(a, "-") {
				fmt.Fprintf(os.Stderr, "macup icons: unknown action %q (supported: status, preview, setup)\n", a)
				return 2
			}
		}
	}
	if !explicitSub && modeArg != "" {
		sub = "setup"
	}

	mode, res, theme := resolveUI(cfg, fl)
	switch sub {
	case "status":
		return cmdIconsStatus(cfg, res, theme, fl)
	case "preview":
		return cmdIconsPreview(res, theme, fl)
	case "setup":
		if modeArg != "" {
			parsed, ok := ui.ParseIconMode(modeArg)
			if !ok {
				fmt.Fprintf(os.Stderr, "macup icons setup: --mode must be one of: auto, nerd, unicode, ascii\n")
				return 2
			}
			if err := config.SetTOMLString(cfg.ConfigPath, "icons", parsed.String()); err != nil {
				fmt.Fprintf(os.Stderr, "macup icons setup: couldn't update %s: %v\n", cfg.ConfigPath, err)
				return 1
			}
			g, gs := theme.StatusGlyph(state.StatusOK)
			fmt.Printf("%s Saved icons = %q in %s\n", gs.Render(g), parsed.String(), state.ShortPath(cfg.ConfigPath))
			return 0
		}
		isTTY := mode != ui.ModeASCII && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) && !fl.plain
		if !isTTY {
			return printIconsSetupNonInteractive(cfg, theme)
		}
		rd := bufio.NewReader(os.Stdin)
		_, ok := runIconsSetupInteractive(ctx, cfg, fl, rd)
		if !ok {
			return 1
		}
		return 0
	default:
		fmt.Fprintf(os.Stderr, "macup icons: unknown action %q (supported: status, preview, setup)\n", sub)
		return 2
	}
}

func cmdIconsStatus(cfg *config.Config, res ui.IconResolution, theme ui.Theme, fl cliFlags) int {
	if fl.jsonOut {
		return printJSON(map[string]any{
			"effective":   res.Effective.String(),
			"requested":   res.Requested.String(),
			"source":      res.Source,
			"detail":      res.Detail,
			"config_val":  cfg.Icons,
			"env_val":     os.Getenv("MACUP_ICONS"),
			"detection":   res.Detection,
			"config_path": cfg.ConfigPath,
		})
	}
	if fl.md {
		fmt.Printf("# macup icons\n\n")
		fmt.Printf("- **Effective:** `%s` (%s)\n", res.Effective.String(), res.Detail)
		fmt.Printf("- **Terminal:** %s\n", res.Detection.Terminal)
		fmt.Printf("- **Config (`icons`):** `%s` (%s)\n", cfg.Icons, state.ShortPath(cfg.ConfigPath))
		fmt.Printf("- **Installed Nerd Fonts:** %d (Symbols Mono: %v)\n", res.Detection.TotalNerdFonts, res.Detection.SymbolsMonoInstalled)
		return 0
	}

	ascii := theme.IsASCII()
	ic := theme.Icons
	w := ui.StaticWidth(termWidth())
	det := res.Detection

	fontSummary := "none detected in ~/Library/Fonts"
	if det.SymbolsMonoInstalled {
		fontSummary = fmt.Sprintf("Symbols Nerd Font Mono installed (%d Nerd fonts total)", det.TotalNerdFonts)
	} else if det.TotalNerdFonts > 0 {
		fontSummary = fmt.Sprintf("%d installed (%s)", det.TotalNerdFonts, strings.Join(det.NerdFontSamples[:min(3, len(det.NerdFontSamples))], ", "))
	}
	if det.BuiltinNerd {
		fontSummary = "built-in terminal fallback (" + det.Terminal + ")"
	}

	cfgSummary := fmt.Sprintf("icons = %q (%s)", cfg.Icons, state.ShortPath(cfg.ConfigPath))
	if env := strings.TrimSpace(os.Getenv("MACUP_ICONS")); env != "" {
		cfgSummary += " · MACUP_ICONS=" + env
	}

	effSty := theme.CyanBold
	if res.Effective == ui.IconNerd {
		effSty = theme.GreenBold
	}

	sample := strings.Join([]string{
		ic.Brand, ic.StatusOK, ic.StatusWarn, ic.StatusFail,
		ic.LaneBrew, ic.LaneToolchains, ic.Apple, ic.Docker, ic.Shield,
	}, "  ")
	if ascii {
		sample = "*  OK  !!  XX  [x]  ->  ||"
	}

	lines := []string{
		theme.Dim.Render("Terminal     ") + theme.Bold.Render(det.Terminal),
		theme.Dim.Render("Active mode  ") + effSty.Render(res.Effective.String()) + theme.Dim.Render("  ("+string(res.Source)+": "+ui.SanitizeText(res.Detail, ascii)+")"),
		theme.Dim.Render("Config       ") + ui.SanitizeText(cfgSummary, ascii),
		theme.Dim.Render("Nerd Fonts   ") + ui.SanitizeText(fontSummary, ascii),
		theme.Dim.Render("Active strip ") + theme.Cyan.Render(sample),
	}
	if det.EastAsianAmbiguous {
		lines = append(lines, theme.Yellow.Render("Note: RUNEWIDTH_EASTASIAN is set; auto mode caps at unicode so borders stay aligned."))
	}
	lines = append(lines, "",
		theme.Dim.Render("Preview      ")+theme.Cyan.Render("macup icons preview")+
			theme.Dim.Render(ui.SanitizeText("  ·  Setup: ", ascii))+theme.Cyan.Render("macup icons setup"))

	fmt.Println()
	if !ascii {
		banner := ui.RenderBrandBanner(theme, config.Version, strings.ToUpper(res.Effective.String())+" ICONS", theme.PillInfo,
			"Zero-breakage terminal iconography (Nerd Font / Unicode / ASCII)",
			fmt.Sprintf("%s · %s", det.Terminal, state.ShortPath(cfg.ConfigPath)), w)
		fmt.Println(ui.ShellMargin(banner, termWidth()))
		fmt.Println()
	}
	card := ui.RenderTitledCard(ui.IconPrefix(ic.Brand, "macup icons"), res.Effective.String(), lines, w, 0, theme.Border, theme.BorderFg, theme)
	fmt.Println(ui.ShellMargin(card, termWidth()))
	return 0
}

func cmdIconsPreview(res ui.IconResolution, theme ui.Theme, fl cliFlags) int {
	ascii := theme.IsASCII()
	w := ui.StaticWidth(termWidth())
	nerd := ui.NerdIcons()
	uni := ui.UnicodeIcons()
	asc := ui.ASCIIIcons()

	type row struct {
		cat string
		n   string
		u   string
		a   string
	}
	rows := []row{
		{"Brand / Masthead", nerd.Brand, uni.Brand, asc.Brand},
		{"Status OK / Warn / Fail", nerd.StatusOK + "  " + nerd.StatusWarn + "  " + nerd.StatusFail, uni.StatusOK + "  " + uni.StatusWarn + "  " + uni.StatusFail, "OK  !!  XX"},
		{"Status Deferred / Parallel", nerd.StatusDeferred + "  " + nerd.StatusParallel, uni.StatusDeferred + "  " + uni.StatusParallel, "~~  ||"},
		{"Tabs (Overview..History)", nerd.TabOverview + " " + nerd.TabChanges + " " + nerd.TabAttention + " " + nerd.TabSteps + " " + nerd.TabLogs + " " + nerd.TabApps + " " + nerd.TabHistory, uni.TabOverview + " " + uni.TabChanges + " " + uni.TabAttention + " " + uni.TabSteps + " " + uni.TabLogs + " " + uni.TabApps + " " + uni.TabHistory, "= + ! # : @ ~"},
		{"Lanes (Brew..Wrap-up)", nerd.LaneBrew + " " + nerd.LaneToolchains + " " + nerd.LaneSystem + " " + nerd.LaneServices + " " + nerd.LaneWrapup, uni.LaneBrew + " " + uni.LaneToolchains + " " + uni.LaneSystem + " " + uni.LaneServices + " " + uni.LaneWrapup, "B T S V W"},
		{"Brew / Rust / Node / Go", nerd.Step("brew-update", state.LaneBrew) + " " + nerd.Step("rust", state.LaneToolchains) + " " + nerd.Step("nvm", state.LaneToolchains) + " " + nerd.Step("go-tools", state.LaneToolchains), uni.Step("brew-update", state.LaneBrew) + " " + uni.Step("rust", state.LaneToolchains) + " " + uni.Step("nvm", state.LaneToolchains) + " " + uni.Step("go-tools", state.LaneToolchains), "hb rs nd go"},
		{"Python / Docker / Apple / ID", nerd.Step("uv", state.LaneToolchains) + " " + nerd.Docker + " " + nerd.Apple + " " + nerd.TouchID, uni.Step("uv", state.LaneToolchains) + " " + uni.Docker + " " + uni.Apple + " " + uni.TouchID, "uv dk os ID"},
		{"Controls (Check / Palette)", nerd.Checked + " " + nerd.Unchecked + " " + nerd.Palette + " " + nerd.Search, uni.Checked + " " + uni.Unchecked + " " + uni.Palette + " " + uni.Search, "[x] [ ] : /"},
	}

	var lines []string
	if ascii {
		lines = append(lines, fmt.Sprintf("%-28s  %-16s", "Category", "ASCII (--plain)"))
		for _, r := range rows {
			lines = append(lines, fmt.Sprintf("%-28s  %-16s", r.cat, r.a))
		}
		lines = append(lines, "", "Run without --plain on an interactive TTY to preview Nerd Font and Unicode tiers.")
	} else {
		iw := ui.CardInnerWidth(w, theme)
		lines = append(lines, theme.Subtle.Render(fmt.Sprintf("%-28s  %-18s  %-18s  %s", "CATEGORY", "NERD FONT", "UNICODE (SAFE)", "ASCII")))
		lines = append(lines, ui.RenderHairline(theme, iw))
		for _, r := range rows {
			lines = append(lines, fmt.Sprintf("%s  %s  %s  %s",
				theme.Bold.Render(ui.PadRightRunes(r.cat, 28, false)),
				theme.Cyan.Render(ui.PadRightRunes(r.n, 18, false)),
				theme.Green.Render(ui.PadRightRunes(r.u, 18, false)),
				theme.Dim.Render(r.a),
			))
		}
		lines = append(lines, ui.RenderHairline(theme, iw),
			theme.Dim.Render("Active: ")+theme.RenderPill(res.Effective.String(), theme.PillInfo)+
				theme.Dim.Render("   ·   Configure: ")+theme.Cyan.Render("macup icons setup"))
	}

	fmt.Println()
	if !ascii {
		banner := ui.RenderBrandBanner(theme, config.Version, strings.ToUpper(res.Effective.String())+" ICONS", theme.PillInfo,
			"Zero-breakage 3-tier terminal iconography (Nerd Font / Unicode / ASCII)",
			fmt.Sprintf("active: %s · ~/.config/macup/config.toml", res.Effective.String()), w)
		fmt.Println(ui.ShellMargin(banner, termWidth()))
		fmt.Println()
	}
	meta := "active: " + res.Effective.String()
	if !ascii {
		meta = theme.RenderPill(meta, theme.PillInfo)
	}
	card := ui.RenderTitledCard(ui.IconPrefix(theme.Icons.Brand, "macup icons preview"), meta, lines, w, 0, theme.Border, theme.BorderFg, theme)
	fmt.Println(ui.ShellMargin(card, termWidth()))
	return 0
}

func printIconsSetupNonInteractive(cfg *config.Config, theme ui.Theme) int {
	w := ui.StaticWidth(termWidth())
	lines := []string{
		theme.Dim.Render("Non-interactive mode detected — run 'macup icons setup' in a TTY for the visual check, or:"),
		"",
		theme.Dim.Render("1. Install Symbols Nerd Font Mono (~1.9 MB):  ") + theme.Cyan.Render("brew install --cask font-symbols-only-nerd-font"),
		theme.Dim.Render("2. Enable Nerd icons in config.toml:          ") + theme.Cyan.Render("macup icons setup --mode nerd"),
		theme.Dim.Render("   (or stay on safe Unicode:                  ") + theme.Cyan.Render("macup icons setup --mode unicode") + theme.Dim.Render(")"),
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard("macup icons setup", state.ShortPath(cfg.ConfigPath), lines, w, 0, theme.Border, theme.BorderFg, theme), termWidth()))
	return 0
}

// runIconsSetupInteractive runs the guided 5-step Nerd Font setup with live visual verification,
// opt-in Symbols Nerd Font Mono install, opt-in VS Code/Cursor fallback wiring, and atomic config save.
func runIconsSetupInteractive(ctx context.Context, cfg *config.Config, fl cliFlags, rd *bufio.Reader) (ui.IconMode, bool) {
	_, res, theme := resolveUI(cfg, fl)
	w := ui.StaticWidth(termWidth())
	nerd := ui.NerdIcons()
	uni := ui.UnicodeIcons()
	det := res.Detection

	askYN := func(prompt string, defaultYes bool) bool {
		hint := "[y/N]"
		if defaultYes {
			hint = "[Y/n]"
		}
		fmt.Printf("\n  %s %s ", prompt, theme.Dim.Render(hint))
		ans, _ := rd.ReadString('\n')
		ans = strings.TrimSpace(strings.ToLower(ans))
		if ans == "" {
			return defaultYes
		}
		return ans == "y" || ans == "yes"
	}

	// Step 1: Live visual specimen directly inside the user's terminal.
	specimen := []string{
		theme.Dim.Render("Terminal detected: ") + theme.Bold.Render(det.Terminal) + theme.Dim.Render("  ("+det.Reason+")"),
		"",
		theme.Label.Render("  Column A — Nerd Font Icons                Column B — Standard Unicode"),
		fmt.Sprintf("  %s  %-38s %s  %s", theme.CyanBold.Render(nerd.LaneBrew+" "+nerd.Apple+" "+nerd.Docker), "Brew · Apple · Docker", theme.Green.Render(uni.LaneBrew+" "+uni.Apple+" "+uni.Docker), "Brew · Apple · Docker"),
		fmt.Sprintf("  %s  %-38s %s  %s", theme.CyanBold.Render(nerd.Step("rust", state.LaneToolchains)+" "+nerd.Step("nvm", state.LaneToolchains)+" "+nerd.Step("go-tools", state.LaneToolchains)), "Rust · Node · Go", theme.Green.Render(uni.Step("rust", state.LaneToolchains)+" "+uni.Step("nvm", state.LaneToolchains)+" "+uni.Step("go-tools", state.LaneToolchains)), "Rust · Node · Go"),
		fmt.Sprintf("  %s  %-38s %s  %s", theme.CyanBold.Render(nerd.StatusOK+" "+nerd.StatusWarn+" "+nerd.TouchID), "Check · Warn · Touch ID", theme.Green.Render(uni.StatusOK+" "+uni.StatusWarn+" "+uni.TouchID), "Check · Warn · Touch ID"),
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard("Live Nerd Icon Test", "visual verification", specimen, w, 0, theme.BorderFocus, theme.BorderFocusC, theme), termWidth()))

	defaultCrisp := det.AutoMode == ui.IconNerd
	if askYN("Do the icons in Column A look crisp (not boxes or '?')?", defaultCrisp) {
		if askYN("Save icons = \"nerd\" in "+state.ShortPath(cfg.ConfigPath)+"?", true) {
			if err := config.SetTOMLString(cfg.ConfigPath, "icons", "nerd"); err != nil {
				fmt.Fprintf(os.Stderr, "  Couldn't save config: %v\n", err)
				return res.Effective, false
			}
			cfg.Icons = "nerd"
			okG, okS := ui.NewThemeWithIcons(theme.Mode, ui.IconNerd).StatusGlyph(state.StatusOK)
			fmt.Printf("  %s Enabled Nerd Font icons in %s\n", okS.Render(okG), state.ShortPath(cfg.ConfigPath))
		}
		return ui.IconNerd, true
	}

	// Step 2: Opt-in Symbols Nerd Font Mono install (~1.9 MB fallback font; keeps primary coding font!).
	if det.SymbolsMonoInstalled {
		okG, okS := theme.StatusGlyph(state.StatusOK)
		fmt.Printf("\n  %s Symbols Nerd Font Mono is already installed in ~/Library/Fonts.\n", okS.Render(okG))
	} else if askYN("Install Symbols Nerd Font Mono (~1.9 MB icon-only fallback — keeps your coding font unchanged)?", true) {
		if err := installSymbolsNerdFontMono(ctx, cfg, os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "  Couldn't install Symbols Nerd Font Mono: %v\n", err)
			fmt.Println("  You can install manually anytime: brew install --cask font-symbols-only-nerd-font")
		} else {
			okG, okS := theme.StatusGlyph(state.StatusOK)
			fmt.Printf("  %s Installed Symbols Nerd Font Mono.\n", okS.Render(okG))
		}
	} else {
		if askYN("Stay on safe Standard Unicode icons (zero boxes) and save icons = \"unicode\"?", true) {
			_ = config.SetTOMLString(cfg.ConfigPath, "icons", "unicode")
			cfg.Icons = "unicode"
		}
		return ui.IconUnicode, true
	}

	// Step 3: Terminal-specific wiring (explicit opt-in for VS Code/Cursor; 1-step instructions for all others).
	printOrWireTerminalFallback(det, theme, rd, askYN)

	// Step 4: Save preference in config.toml.
	if askYN("Enable icons = \"nerd\" in "+state.ShortPath(cfg.ConfigPath)+" now (takes effect after terminal font reload)?", true) {
		if err := config.SetTOMLString(cfg.ConfigPath, "icons", "nerd"); err != nil {
			fmt.Fprintf(os.Stderr, "  Couldn't save config: %v\n", err)
			return res.Effective, false
		}
		cfg.Icons = "nerd"
		okG, okS := ui.NewThemeWithIcons(theme.Mode, ui.IconNerd).StatusGlyph(state.StatusOK)
		fmt.Printf("  %s Saved icons = \"nerd\" in %s (run 'macup icons preview' after reloading terminal).\n", okS.Render(okG), state.ShortPath(cfg.ConfigPath))
		return ui.IconNerd, true
	}
	return ui.IconUnicode, true
}

func installSymbolsNerdFontMono(ctx context.Context, cfg *config.Config, out io.Writer) error {
	// Primary path: Homebrew cask if brew is installed.
	execR := runner.NewExecRunner(nil)
	if brew, baseEnv, err := providers.FindBrew(cfg, execR); err == nil && brew != nil {
		fmt.Fprintln(out, "\n  Installing via Homebrew: brew install --cask font-symbols-only-nerd-font …")
		cctx, cancel := context.WithTimeout(ctx, 180*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, brew.Bin, "install", "--cask", "font-symbols-only-nerd-font")
		cmd.Env = baseEnv
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err == nil {
			return nil
		}
		fmt.Fprintln(out, "  Homebrew cask install did not succeed; falling back to direct official TTF download…")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	destDir := filepath.Join(home, "Library", "Fonts")
	fmt.Fprintln(out, "  Downloading SymbolsNerdFontMono-Regular.ttf from ryanoasis/nerd-fonts…")
	return downloadSymbolsNerdFontMono(ctx, symbolsNerdFontZipURL, destDir)
}

// downloadSymbolsNerdFontMono securely downloads NerdFontsSymbolsOnly.zip over HTTPS,
// extracts SymbolsNerdFontMono-Regular.ttf with strict size caps & sfnt magic-byte validation,
// and atomically writes it into destDir.
func downloadSymbolsNerdFontMono(ctx context.Context, urlStr, destDir string) error {
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" {
				return fmt.Errorf("refusing non-HTTPS redirect to %s", req.URL.Scheme)
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "macup/"+config.Version)

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with HTTP %d", resp.StatusCode)
	}

	const maxZipBytes = 16 * 1024 * 1024
	zipBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxZipBytes+1))
	if err != nil {
		return err
	}
	if len(zipBytes) > maxZipBytes {
		return errors.New("archive exceeded 16 MiB safety limit")
	}
	ttf, err := extractSymbolsMonoTTF(zipBytes)
	if err != nil {
		return err
	}
	return state.WriteAtomic(filepath.Join(destDir, "SymbolsNerdFontMono-Regular.ttf"), ttf, 0o644)
}

func extractSymbolsMonoTTF(zipBytes []byte) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("invalid zip archive: %w", err)
	}
	const (
		minTTFBytes = 1024
		maxTTFBytes = 8 * 1024 * 1024
	)
	for _, f := range zr.File {
		if filepath.Base(f.Name) != "SymbolsNerdFontMono-Regular.ttf" {
			continue
		}
		if strings.Contains(f.Name, "..") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, rerr := io.ReadAll(io.LimitReader(rc, maxTTFBytes+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, rerr
		}
		if len(data) < minTTFBytes || len(data) > maxTTFBytes {
			return nil, fmt.Errorf("unexpected TTF size (%d bytes)", len(data))
		}
		if !isValidSFNTFont(data) {
			return nil, errors.New("downloaded file failed TTF/OTF magic-byte validation")
		}
		return data, nil
	}
	return nil, errors.New("SymbolsNerdFontMono-Regular.ttf not found in release archive")
}

func isValidSFNTFont(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	// Standard TrueType (\x00\x01\x00\x00), Apple TrueType ("true"), or OpenType CFF ("OTTO").
	return (data[0] == 0x00 && data[1] == 0x01 && data[2] == 0x00 && data[3] == 0x00) ||
		string(data[:4]) == "true" || string(data[:4]) == "OTTO"
}

func printOrWireTerminalFallback(det ui.TerminalIconReport, theme ui.Theme, rd *bufio.Reader, askYN func(string, bool) bool) {
	w := ui.StaticWidth(termWidth())
	if strings.EqualFold(det.TermProgram, "vscode") {
		editorName, settingsPath := ui.DetectVSCodeSettingsPath(nil)
		if settingsPath != "" && askYN("Add 'Symbols Nerd Font Mono' as a fallback font in "+editorName+" settings.json?", true) {
			statusMsg, err := addSymbolsFontToVSCodeSettings(settingsPath)
			if err == nil {
				okG, okS := theme.StatusGlyph(state.StatusOK)
				fmt.Printf("  %s %s\n", okS.Render(okG), statusMsg)
				return
			}
			fmt.Printf("  Skipped auto-edit (%v) — add this 1 line to %s:\n", err, state.ShortPath(settingsPath))
			fmt.Printf("    %s\n", theme.Cyan.Render(`"terminal.integrated.fontFamily": "Menlo, 'Symbols Nerd Font Mono'"`))
			return
		}
	}

	var tip []string
	switch det.Terminal {
	case "iTerm2":
		tip = []string{
			"1. Open iTerm2 -> Settings (⌘,) -> Profiles -> Text",
			"2. Check 'Use a different font for non-ASCII text'",
			"3. Set Non-ASCII Font to: " + theme.Cyan.Render("Symbols Nerd Font Mono"),
		}
	case "Terminal.app":
		tip = []string{
			"1. Open Terminal -> Settings (⌘,) -> Profiles -> Font -> Change…",
			"2. Pick any Nerd Font (e.g. " + theme.Cyan.Render("brew install --cask font-meslo-lg-nerd-font") + "), or",
			"   use Ghostty / WezTerm which ship Nerd Font symbols built-in with zero config.",
		}
	case "Warp":
		tip = []string{
			"1. Open Warp -> Settings -> Appearance -> Text",
			"2. Select a Nerd Font or enable Nerd Font fallback.",
		}
	case "Kitty":
		tip = []string{
			"Add to ~/.config/kitty/kitty.conf and reload (Ctrl+Cmd+,):",
			"  " + theme.Cyan.Render("symbol_map U+E000-U+F8FF Symbols Nerd Font Mono"),
		}
	case "Alacritty":
		tip = []string{
			"Set in ~/.config/alacritty/alacritty.toml:",
			"  " + theme.Cyan.Render(`[font.normal] family = "MesloLGS Nerd Font Mono"`),
		}
	default:
		tip = []string{
			"Configure your terminal's fallback or primary font to " + theme.Cyan.Render("Symbols Nerd Font Mono") + ".",
		}
	}
	fmt.Println()
	fmt.Println(ui.ShellMargin(ui.RenderTitledCard("1-Step Terminal Font Setup ("+det.Terminal+")", "no silent edits", tip, w, 0, theme.Border, theme.BorderFg, theme), termWidth()))
}

// addSymbolsFontToVSCodeSettings safely appends 'Symbols Nerd Font Mono' to
// terminal.integrated.fontFamily ONLY if settingsPath is strict valid JSON (zero JSONC comment stripping!).
// Creates settings.json.macup.bak atomically before writing.
func addSymbolsFontToVSCodeSettings(settingsPath string) (string, error) {
	const maxSettingsBytes = 2 * 1024 * 1024
	perm := os.FileMode(0o600)
	existed := false
	var raw []byte
	f, err := os.Open(settingsPath)
	if err != nil {
		if os.IsNotExist(err) {
			raw = []byte("{}\n")
		} else {
			return "", err
		}
	} else {
		defer f.Close()
		st, serr := f.Stat()
		if serr != nil {
			return "", serr
		}
		if !st.Mode().IsRegular() {
			return "", errors.New("settings.json is not a regular file")
		}
		if st.Size() > maxSettingsBytes {
			return "", errors.New("settings.json exceeds 2 MiB safety cap")
		}
		data, rerr := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
		if rerr != nil {
			return "", rerr
		}
		if int64(len(data)) > maxSettingsBytes {
			return "", errors.New("settings.json exceeds 2 MiB safety cap")
		}
		raw = data
		perm = st.Mode().Perm()
		existed = true
	}
	// Strict json.Unmarshal: refuses to mutate files with // or /* */ JSONC comments or trailing commas!
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", errors.New("settings.json contains JSONC comments or trailing commas; leaving untouched")
	}
	if doc == nil {
		doc = make(map[string]any)
	}
	cur, _ := doc["terminal.integrated.fontFamily"].(string)
	if ui.ContainsNerdFontName(cur) {
		return "terminal.integrated.fontFamily already includes a Nerd Font (" + ui.SanitizeText(cur, true) + ")", nil
	}
	var updated string
	if strings.TrimSpace(cur) != "" {
		updated = strings.TrimSpace(cur) + ", 'Symbols Nerd Font Mono'"
	} else if ed, _ := doc["editor.fontFamily"].(string); strings.TrimSpace(ed) != "" {
		updated = strings.TrimSpace(ed) + ", 'Symbols Nerd Font Mono'"
	} else {
		updated = "Menlo, 'Symbols Nerd Font Mono'"
	}

	if existed {
		if berr := state.WriteAtomic(settingsPath+".macup.bak", raw, perm); berr != nil {
			return "", fmt.Errorf("backup settings.json: %w", berr)
		}
	}
	doc["terminal.integrated.fontFamily"] = updated
	out, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		return "", err
	}
	out = append(out, '\n')
	// Validate output before atomic commit.
	var verify map[string]any
	if err := json.Unmarshal(out, &verify); err != nil {
		return "", err
	}
	if err := state.WriteAtomic(settingsPath, out, perm); err != nil {
		return "", err
	}
	return fmt.Sprintf("Updated %s (backup saved as settings.json.macup.bak)", state.ShortPath(settingsPath)), nil
}
