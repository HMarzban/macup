package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
)

func TestIconCatalogWidthAndPurityInvariants(t *testing.T) {
	// 1. Every Nerd glyph MUST be a single BMP PUA rune (\uE000-\uF8FF) with lipgloss.Width == 1.
	for _, entry := range AllNerdGlyphs() {
		runes := []rune(entry.Glyph)
		if len(runes) != 1 {
			t.Errorf("nerd glyph %s (%q) has %d runes, want 1", entry.Name, entry.Glyph, len(runes))
			continue
		}
		r := runes[0]
		if r < 0xE000 || r > 0xF8FF {
			t.Errorf("nerd glyph %s (U+%04X) is outside BMP PUA (U+E000..U+F8FF)", entry.Name, r)
		}
		if w := lipgloss.Width(entry.Glyph); w != 1 {
			t.Errorf("nerd glyph %s (U+%04X) has lipgloss.Width=%d, want 1", entry.Name, r, w)
		}
	}

	// 2. Every Unicode glyph MUST be non-PUA and width 1.
	u := UnicodeIcons()
	uniChecks := map[string]string{
		"Brand": u.Brand, "TabOverview": u.TabOverview, "TabChanges": u.TabChanges,
		"TabAttention": u.TabAttention, "TabSteps": u.TabSteps, "TabLogs": u.TabLogs,
		"TabApps": u.TabApps, "TabHistory": u.TabHistory, "LaneBrew": u.LaneBrew,
		"LaneToolchains": u.LaneToolchains, "LaneSystem": u.LaneSystem,
		"LaneServices": u.LaneServices, "LaneWrapup": u.LaneWrapup,
		"KPIUpdates": u.KPIUpdates, "KPIDuration": u.KPIDuration,
		"KPISpace": u.KPISpace, "KPIHealth": u.KPIHealth,
		"StatusOK": u.StatusOK, "StatusWarn": u.StatusWarn, "StatusFail": u.StatusFail,
		"StatusDeferred": u.StatusDeferred,
		"Checked":        u.Checked, "Unchecked": u.Unchecked, "Cursor": u.Cursor,
		"Autopilot": u.Autopilot, "Play": u.Play, "Snooze": u.Snooze, "Pin": u.Pin,
		"Rollback": u.Rollback, "Migrate": u.Migrate, "Cached": u.Cached, "Blocked": u.Blocked,
		"Battery": u.Battery, "Wifi": u.Wifi, "Call": u.Call, "Therm": u.Therm, "CPU": u.CPU,
	}
	for name, g := range uniChecks {
		for _, r := range g {
			if r >= 0xE000 && r <= 0xF8FF {
				t.Errorf("unicode glyph %s contains PUA rune U+%04X", name, r)
			}
		}
		if w := lipgloss.Width(g); w != 1 {
			t.Errorf("unicode glyph %s (%q) has lipgloss.Width=%d, want 1", name, g, w)
		}
	}
	for id, g := range u.steps {
		for _, r := range g {
			if r >= 0xE000 && r <= 0xF8FF {
				t.Errorf("unicode step glyph %s contains PUA rune U+%04X", id, r)
			}
		}
		if w := lipgloss.Width(g); w != 1 {
			t.Errorf("unicode step glyph %s (%q) has lipgloss.Width=%d, want 1", id, g, w)
		}
	}

	// 3. Every ASCII glyph MUST be pure 7-bit printable ASCII (0x20..0x7E).
	a := ASCIIIcons()
	asciiChecks := []string{
		a.Brand, a.StatusOK, a.StatusChanged, a.StatusWarn, a.StatusFail,
		a.StatusRunning, a.StatusPending, a.StatusSkip, a.StatusDeferred,
		a.StatusParallel, a.Cursor, a.Expanded, a.Collapsed, a.Checked,
		a.Unchecked, a.Arrow, a.Filter, a.Search, a.Palette, a.Lock, a.TouchID, a.FocusBar, a.Blocked,
	}
	for _, g := range asciiChecks {
		for i := 0; i < len(g); i++ {
			if g[i] < 0x20 || g[i] > 0x7e {
				t.Errorf("ASCII glyph %q contains non-7-bit byte 0x%02x", g, g[i])
			}
		}
	}
}

func TestResolveIconModePrecedence(t *testing.T) {
	ghosttyProbe := &TerminalProbe{
		Getenv: func(k string) string {
			if k == "TERM_PROGRAM" {
				return "ghostty"
			}
			return ""
		},
		HomeDir: func() (string, error) { return "/nonexistent", nil },
	}

	// 1. --plain unconditionally forces IconASCII even with --icons=nerd & Ghostty.
	res := ResolveIconMode(IconResolveInput{
		RenderMode: ModeColor,
		PlainFlag:  true,
		CLIFlag:    "nerd",
		EnvVar:     "nerd",
		ConfigVal:  "nerd",
		StdoutTTY:  true,
		Probe:      ghosttyProbe,
	})
	if res.Effective != IconASCII || res.Source != IconSourcePlainFlag {
		t.Fatalf("--plain should force IconASCII, got %v (%s)", res.Effective, res.Source)
	}

	// 2. Non-TTY pipe forces IconASCII (unless PromptMode is true).
	res = ResolveIconMode(IconResolveInput{
		RenderMode: ModeASCII,
		CLIFlag:    "nerd",
		StdoutTTY:  false,
		Probe:      ghosttyProbe,
	})
	if res.Effective != IconASCII || res.Source != IconSourceNonTTY {
		t.Fatalf("non-TTY should force IconASCII, got %v (%s)", res.Effective, res.Source)
	}

	// 3. PromptMode allows non-TTY pipe unless --plain / TERM=dumb.
	res = ResolveIconMode(IconResolveInput{
		RenderMode: ModeASCII,
		StdoutTTY:  false,
		PromptMode: true,
		Probe:      ghosttyProbe,
	})
	if res.Effective != IconNerd {
		t.Fatalf("PromptMode should resolve icons cleanly on Ghostty, got %v", res.Effective)
	}

	// 4. --icons=auto overrides config.toml and MACUP_ICONS.
	termAppProbe := &TerminalProbe{
		Getenv: func(k string) string {
			if k == "TERM_PROGRAM" {
				return "Apple_Terminal"
			}
			return ""
		},
		HomeDir: func() (string, error) { return "/nonexistent", nil },
	}
	res = ResolveIconMode(IconResolveInput{
		RenderMode: ModeColor,
		CLIFlag:    "auto",
		EnvVar:     "nerd",
		ConfigVal:  "nerd",
		StdoutTTY:  true,
		Probe:      termAppProbe,
	})
	if res.Effective != IconUnicode || res.Source != IconSourceAutoDetect {
		t.Fatalf("--icons=auto should short-circuit env/config to auto-detect Unicode, got %v (%s)", res.Effective, res.Source)
	}

	// 5. Invalid MACUP_ICONS is ignored and falls through to config.toml.
	res = ResolveIconMode(IconResolveInput{
		RenderMode: ModeColor,
		EnvVar:     "bogus-tier",
		ConfigVal:  "nerd",
		StdoutTTY:  true,
		Probe:      termAppProbe,
	})
	if res.Effective != IconNerd || res.Source != IconSourceConfig {
		t.Fatalf("invalid env should fall through to config, got %v (%s)", res.Effective, res.Source)
	}

	// 6. NO_COLOR (ModeMono) preserves Nerd icons cleanly!
	res = ResolveIconMode(IconResolveInput{
		RenderMode: ModeMono,
		StdoutTTY:  true,
		Probe:      ghosttyProbe,
	})
	if res.Effective != IconNerd {
		t.Fatalf("ModeMono should preserve icons, got %v", res.Effective)
	}
}

func TestDetectTerminalIconSupportZeroFalsePositives(t *testing.T) {
	tmpHome := t.TempDir()
	fontDir := filepath.Join(tmpHome, "Library", "Fonts")
	if err := os.MkdirAll(fontDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fontDir, "SymbolsNerdFontMono-Regular.ttf"), []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	mkProbe := func(env map[string]string, withFonts bool) *TerminalProbe {
		dirs := []string{filepath.Join(tmpHome, "no-fonts")}
		if withFonts {
			dirs = []string{fontDir}
		}
		return &TerminalProbe{
			Getenv:   func(k string) string { return env[k] },
			HomeDir:  func() (string, error) { return tmpHome, nil },
			FontDirs: dirs,
		}
	}

	// Ghostty & WezTerm auto-enable Nerd even with zero local fonts!
	if rep := DetectTerminalIconSupport(mkProbe(map[string]string{"TERM_PROGRAM": "ghostty"}, false)); rep.AutoMode != IconNerd || !rep.BuiltinNerd {
		t.Errorf("Ghostty expected IconNerd, got %+v", rep)
	}
	if rep := DetectTerminalIconSupport(mkProbe(map[string]string{"TERM_PROGRAM": "WezTerm"}, false)); rep.AutoMode != IconNerd || !rep.BuiltinNerd {
		t.Errorf("WezTerm expected IconNerd, got %+v", rep)
	}

	// iTerm2, Warp, Apple Terminal MUST stay Unicode even when SymbolsNerdFontMono is installed!
	for _, tp := range []string{"iTerm.app", "WarpTerminal", "Apple_Terminal"} {
		rep := DetectTerminalIconSupport(mkProbe(map[string]string{"TERM_PROGRAM": tp}, true))
		if rep.AutoMode != IconUnicode {
			t.Errorf("%s with installed font must stay IconUnicode in auto mode, got %v", tp, rep.AutoMode)
		}
		if !rep.SymbolsMonoInstalled {
			t.Errorf("%s expected SymbolsMonoInstalled=true", tp)
		}
	}

	// tmux with stale GHOSTTY_RESOURCES_DIR MUST fall back safely to Unicode!
	rep := DetectTerminalIconSupport(mkProbe(map[string]string{
		"TMUX":                  "/tmp/tmux-501/default,123,0",
		"GHOSTTY_RESOURCES_DIR": "/Applications/Ghostty.app/Contents/Resources",
	}, true))
	if rep.AutoMode != IconUnicode || !rep.IsMultiplexer {
		t.Errorf("tmux must fall back to IconUnicode, got %+v", rep)
	}

	// SSH ignores local fonts and stays Unicode (except xterm-ghostty).
	if rep := DetectTerminalIconSupport(mkProbe(map[string]string{"SSH_CONNECTION": "1 2 3 4", "TERM": "xterm-256color"}, true)); rep.AutoMode != IconUnicode {
		t.Errorf("generic SSH must stay IconUnicode, got %+v", rep)
	}
	if rep := DetectTerminalIconSupport(mkProbe(map[string]string{"SSH_CONNECTION": "1 2 3 4", "TERM": "xterm-ghostty"}, false)); rep.AutoMode != IconNerd {
		t.Errorf("SSH xterm-ghostty should enable IconNerd, got %+v", rep)
	}

	// CI always resolves to IconASCII.
	if rep := DetectTerminalIconSupport(mkProbe(map[string]string{"CI": "true", "TERM_PROGRAM": "ghostty"}, true)); rep.AutoMode != IconASCII {
		t.Errorf("CI must resolve to IconASCII, got %+v", rep)
	}

	// RUNEWIDTH_EASTASIAN=1 caps Ghostty at IconUnicode.
	if rep := DetectTerminalIconSupport(mkProbe(map[string]string{"TERM_PROGRAM": "ghostty", "RUNEWIDTH_EASTASIAN": "1"}, true)); rep.AutoMode != IconUnicode || !rep.EastAsianAmbiguous {
		t.Errorf("RUNEWIDTH_EASTASIAN=1 must cap at IconUnicode, got %+v", rep)
	}

	// VS Code / Cursor JSONC settings.json with comments & trailing comma -> Nerd ONLY when local fonts exist!
	cursorDir := filepath.Join(tmpHome, "Library", "Application Support", "Cursor", "User")
	if err := os.MkdirAll(cursorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonc := `{
		// user terminal config
		"terminal.integrated.fontFamily": "JetBrains Mono, 'Symbols Nerd Font Mono'", /* fallback */
	}`
	if err := os.WriteFile(filepath.Join(cursorDir, "settings.json"), []byte(jsonc), 0o644); err != nil {
		t.Fatal(err)
	}
	cursorEnv := map[string]string{"TERM_PROGRAM": "vscode", "CURSOR_CLI": "1"}
	if rep := DetectTerminalIconSupport(mkProbe(cursorEnv, true)); rep.AutoMode != IconNerd || rep.Terminal != "Cursor" {
		t.Errorf("Cursor with Nerd font configured & installed expected IconNerd, got %+v", rep)
	}
	if rep := DetectTerminalIconSupport(mkProbe(cursorEnv, false)); rep.AutoMode != IconUnicode {
		t.Errorf("Cursor with Nerd font configured but NOT installed must stay IconUnicode, got %+v", rep)
	}
}

func TestPlainModeForcesASCIIAndZeroNonASCIIBytes(t *testing.T) {
	theme := NewThemeWithIcons(ModeASCII, IconNerd)
	if theme.IconMode != IconASCII {
		t.Fatalf("ModeASCII must force IconASCII, got %v", theme.IconMode)
	}

	rec := sampleTestRunRecord()
	rendered := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Icons: IconNerd, Full: true})
	for i := 0; i < len(rendered); i++ {
		b := rendered[i]
		if b == 0x1b {
			t.Fatalf("ModeASCII output contains ANSI escape byte at offset %d", i)
		}
		if b >= 0x80 {
			t.Fatalf("ModeASCII output contains non-ASCII byte 0x%02x near %q", b, rendered[maxInt(0, i-12):minInt(len(rendered), i+12)])
		}
	}

	// SanitizeText strips stray BMP PUA without emitting '?'.
	if got := SanitizeText("hello \uF0FC world ↑↓", true); got != "hello  world ^v" {
		t.Fatalf("SanitizeText PUA/arrows = %q, want %q", got, "hello  world ^v")
	}
	// ClipRunes(1, unicode) must return valid UTF-8 ellipsis, never sliced byte 0xe2.
	if got := ClipRunes("hello", 1, false); got != "…" {
		t.Fatalf("ClipRunes(\"hello\", 1, false) = %q, want \"…\"", got)
	}
}

func TestBorderWidthsZeroDriftAcrossIconModes(t *testing.T) {
	rec := sampleTestRunRecord()
	widths := []int{60, 80, 94, 120, 144}
	modes := []struct {
		rm RenderMode
		im IconMode
	}{
		{ModeColor, IconNerd},
		{ModeMono, IconNerd},
		{ModeColor, IconUnicode},
		{ModeASCII, IconASCII},
	}

	for _, m := range modes {
		for _, w := range widths {
			out := RenderReport(rec, ReportOptions{Width: w, Mode: m.rm, Icons: m.im, Full: true, CardMode: "full"})
			for li, ln := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				// Check bordered lines only (exclude unboxed footer rail).
				if strings.HasPrefix(ln, "╭") || strings.HasPrefix(ln, "│") || strings.HasPrefix(ln, "├") || strings.HasPrefix(ln, "╰") ||
					strings.HasPrefix(ln, "+") || strings.HasPrefix(ln, "|") {
					if gw := lipgloss.Width(ln); gw != w {
						t.Errorf("RenderReport(mode=%v,icons=%v,w=%d) line %d width=%d != %d: %q", m.rm, m.im, w, li, gw, w, ln)
						break
					}
				}
			}

			// Verify Interactive Report TUI 3-line top bar (masthead + tabs + underline rail) never wraps!
			theme := NewThemeWithIcons(m.rm, m.im)
			rm := NewReportModel(rec, theme, w+4, 34, ReportActions{Standalone: true})
			topBar := rm.renderTopBar(w)
			if gotLines := strings.Count(topBar, "\n") + 1; gotLines != 3 {
				t.Errorf("renderTopBar(mode=%v,icons=%v,w=%d) produced %d lines, want 3", m.rm, m.im, w, gotLines)
			}

			// Verify PickerModel renders cleanly without panic or overflow.
			pm := NewPickerModel(PickerConfig{
				Theme: theme,
				Steps: []*engine.Step{
					{ID: "brew-update", Name: "Homebrew update", ShortName: "Brew", Lane: state.LaneBrew},
					{ID: "rust", Name: "Rust & Cargo", ShortName: "Rust", Lane: state.LaneToolchains},
					{ID: "macos-updates", Name: "macOS Updates", ShortName: "macOS", Lane: state.LaneSystem, NeedsSudo: true},
				},
				Width: w + 2, Height: 30,
			})
			if view := pm.View(); view == "" {
				t.Errorf("PickerModel empty view at w=%d", w)
			}
		}
	}
}

func sampleTestRunRecord() *state.RunRecord {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	return &state.RunRecord{
		Version:       "5.1.0",
		Host:          "MacBook Pro",
		MacOS:         "15.2",
		Start:         now,
		End:           now.Add(69 * time.Second),
		DurationSec:   69,
		EstTotalSec:   180,
		Parallel:      true,
		Result:        "warnings",
		TotalChanges:  3,
		SelectedSteps: 4,
		TotalSteps:    4,
		DiskBeforeKiB: 500 * 1024 * 1024,
		DiskAfterKiB:  501 * 1024 * 1024,
		LogShort:      "~/Library/Logs/macup/macup-test.log",
		Warnings:      []string{"1 deferred running cask"},
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
				Status: state.StatusWarn, Summary: "2 upgraded, 1 deferred", StartOffsetSec: 0, DurationSec: 45,
				Changes: []state.Change{
					{Group: "Formulae", Name: "ripgrep", Display: "ripgrep 14.0 -> 14.1"},
					{Group: "Casks", Name: "ghostty", Display: "ghostty 1.0 -> 2.0", MajorBump: true},
				},
				DeferredCasks: []state.DeferredCask{
					{Cask: "slack", AppName: "Slack", Old: "4.39", New: "4.40", Reason: "running", Cached: true},
				},
				Health: []state.HealthEntry{{Key: "Homebrew", Value: "0 outdated"}},
			},
			{
				Index: 2, ID: "rust", ShortName: "Rust", Lane: state.LaneToolchains,
				Status: state.StatusOK, Summary: "rustc 1.85.0 -> 1.86.0", StartOffsetSec: 2, DurationSec: 18,
				Changes: []state.Change{{Group: "Rust", Name: "rustc", Display: "rustc 1.85.0 -> 1.86.0"}},
			},
			{
				Index: 3, ID: "apps-audit", ShortName: "Apps audit", Lane: state.LaneSystem,
				Status: state.StatusWarn, Summary: "1 unmanaged app outdated", StartOffsetSec: 5, DurationSec: 8,
				SparkleUpdates: []state.SparkleUpdate{
					{AppName: "AppCleaner", Current: "3.6.8", Latest: "3.7.0", HomebrewCask: "appcleaner"},
				},
			},
			{
				Index: 4, ID: "housekeeping", ShortName: "Housekeeping", Lane: state.LaneWrapup,
				Status: state.StatusOK, Summary: "freed ~937 MB", StartOffsetSec: 60, DurationSec: 9,
				Health: []state.HealthEntry{{Key: "freed", Value: "~937 MB"}},
			},
		},
	}
}

func TestITerm2PlistNerdFontDetection(t *testing.T) {
	tmp := t.TempDir()
	fontDir := filepath.Join(tmp, "Library", "Fonts")
	prefDir := filepath.Join(tmp, "Library", "Preferences")
	if err := os.MkdirAll(fontDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(prefDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fontDir, "MesloLGS NF Regular.ttf"), []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	plistPath := filepath.Join(prefDir, "com.googlecode.iterm2.plist")
	xmlPlist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>Default Bookmark Guid</key>
	<string>GUID-NERD</string>
	<key>New Bookmarks</key>
	<array>
		<dict>
			<key>Name</key><string>Default</string>
			<key>Guid</key><string>GUID-NERD</string>
			<key>Normal Font</key><string>MesloLGS-NF-Regular 15</string>
			<key>Use Non-ASCII Font</key><false/>
			<key>Non Ascii Font</key><string>Monaco 12</string>
		</dict>
		<dict>
			<key>Name</key><string>SplitNonASCII</string>
			<key>Guid</key><string>GUID-SPLIT</string>
			<key>Normal Font</key><string>MesloLGS-NF-Regular 15</string>
			<key>Use Non-ASCII Font</key><true/>
			<key>Non Ascii Font</key><string>Monaco 12</string>
		</dict>
	</array>
</dict>
</plist>`
	if err := os.WriteFile(plistPath, []byte(xmlPlist), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default profile has MesloLGS-NF-Regular + Use Non-ASCII Font=false -> IconNerd!
	rep := DetectTerminalIconSupport(&TerminalProbe{
		Getenv: func(k string) string {
			if k == "TERM_PROGRAM" {
				return "iTerm.app"
			}
			return ""
		},
		HomeDir:  func() (string, error) { return tmp, nil },
		FontDirs: []string{fontDir},
	})
	if rep.AutoMode != IconNerd || !rep.ConfiguredNerd {
		t.Fatalf("expected iTerm2 with MesloLGS-NF-Regular to auto-detect IconNerd, got %v (%s)", rep.AutoMode, rep.Reason)
	}

	// Profile with Use Non-ASCII Font=true & Monaco -> MUST safely fall back to IconUnicode (zero tofu)!
	repSplit := DetectTerminalIconSupport(&TerminalProbe{
		Getenv: func(k string) string {
			switch k {
			case "TERM_PROGRAM":
				return "iTerm.app"
			case "ITERM_PROFILE":
				return "SplitNonASCII"
			}
			return ""
		},
		HomeDir:  func() (string, error) { return tmp, nil },
		FontDirs: []string{fontDir},
	})
	if repSplit.AutoMode != IconUnicode || repSplit.ConfiguredNerd {
		t.Fatalf("expected iTerm2 SplitNonASCII (Monaco Non-ASCII font) to fall back to IconUnicode, got %v (%s)", repSplit.AutoMode, repSplit.Reason)
	}
}
