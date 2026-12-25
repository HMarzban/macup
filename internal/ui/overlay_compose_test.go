package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestAdaptiveScrimContrastTokens(t *testing.T) {
	t.Cleanup(func() { SetTerminalBgOverride("") })

	cases := []struct {
		name string
		bg   string
	}{
		{"dark_default", "#161B26"},
		{"dark_onedark", "#262A33"},
		{"light_slate", "#F8FAFC"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			SetTerminalBgOverride(tc.bg)
			bgRGB, ok := parseHexRGB(tc.bg)
			if !ok {
				t.Fatalf("bad test bg %q", tc.bg)
			}
			pal := buildAdaptivePaletteNamed(bgRGB, "cyberwarm")
			dimRGB, ok1 := parseHexRGB(string(pal.backdropDim))
			deepRGB, ok2 := parseHexRGB(string(pal.backdropDeep))
			mutedRGB, ok3 := parseHexRGB(string(pal.textMuted))
			subtleRGB, ok4 := parseHexRGB(string(pal.textSubtle))
			if !ok1 || !ok2 || !ok3 || !ok4 {
				t.Fatalf("invalid hex colors: dim=%q deep=%q muted=%q subtle=%q",
					pal.backdropDim, pal.backdropDeep, pal.textMuted, pal.textSubtle)
			}

			cDeep := contrastRatio(deepRGB, bgRGB)
			cDim := contrastRatio(dimRGB, bgRGB)
			cSubtle := contrastRatio(subtleRGB, bgRGB)
			cMuted := contrastRatio(mutedRGB, bgRGB)

			if !(1.05 < cDeep && cDeep < cDim && cDim < cSubtle && cSubtle < cMuted) {
				t.Fatalf("%s: expected 1.05 < deep(%.2f) < dim(%.2f) < subtle(%.2f) < muted(%.2f)",
					tc.name, cDeep, cDim, cSubtle, cMuted)
			}
			if pal.backdropDim == pal.backdropDeep {
				t.Fatalf("%s: backdropDim and backdropDeep must be distinct", tc.name)
			}

			th := NewTheme(ModeColor)
			if th.BackdropDim.GetForeground() != pal.backdropDim {
				t.Fatalf("%s: Theme.BackdropDim fg=%v want %v", tc.name, th.BackdropDim.GetForeground(), pal.backdropDim)
			}
			if th.BackdropDeep.GetForeground() != pal.backdropDeep {
				t.Fatalf("%s: Theme.BackdropDeep fg=%v want %v", tc.name, th.BackdropDeep.GetForeground(), pal.backdropDeep)
			}
		})
	}

	// ModeASCII must emit zero ANSI escapes from DimBackdrop.
	asciiTheme := NewTheme(ModeASCII)
	dimmedASCII := DimBackdrop("\x1b[31mhello\x1b[0m → world", asciiTheme.BackdropDim, true)
	for i := 0; i < len(dimmedASCII); i++ {
		if dimmedASCII[i] == 0x1b || dimmedASCII[i] > 0x7f {
			t.Fatalf("ModeASCII DimBackdrop leaked byte 0x%02x at %d: %q", dimmedASCII[i], i, dimmedASCII)
		}
	}
}

func TestCompositeModalExactWidthAndBlankMoat(t *testing.T) {
	t.Cleanup(func() { SetTerminalBgOverride("") })
	SetTerminalBgOverride("#161B26")
	theme := NewTheme(ModeColor)

	const W, H = 120, 26
	// Build an ANSI-colored 120x26 backdrop with 2-cell wide glyphs (中文, ⌘, ✔) placed across boundaries
	// (including one row with a truncated UTF-8 byte sequence to verify exact-width resilience).
	bgLines := make([]string, H)
	for i := 0; i < H; i++ {
		raw := strings.Repeat("中文⌘✔abc", 15)
		if i == 0 {
			raw = raw[:160] // intentionally mid-rune invalid UTF-8 tail
		}
		bgLines[i] = theme.CyanBold.Render(raw)
	}
	bg := strings.Join(bgLines, "\n")

	// Build a 58x10 modal box using RenderTitledCard.
	fgBody := make([]string, 6)
	for i := range fgBody {
		fgBody[i] = theme.GreenBold.Render("Modal row " + strings.Repeat("x", 20))
	}
	fg := RenderTitledCard("Floating Modal", "58x10", fgBody, 58, 6, theme.BorderFocus, theme.BorderFocusC, theme)

	out, rect := CompositeModal(bg, fg, W, H, theme.BackdropDim, false)
	if rect.W != 58 || rect.H != 10 {
		t.Fatalf("expected ModalRect 58x10, got %+v", rect)
	}
	if rect.X != (W-58)/2 || rect.Y != (H-10)/2 {
		t.Fatalf("expected centered rect (%d,%d), got (%d,%d)", (W-58)/2, (H-10)/2, rect.X, rect.Y)
	}

	outLines := strings.Split(out, "\n")
	if len(outLines) != H {
		t.Fatalf("expected %d output lines, got %d", H, len(outLines))
	}

	for row, ln := range outLines {
		gotW := lipgloss.Width(ln)
		if gotW != W {
			t.Fatalf("row %d: visual width=%d, want exact %d (zero W+1 wrap)\nline=%q", row, gotW, W, ansi.Strip(ln))
		}
		// Check 1-cell clean blank moat on modal rows and exact border column alignment.
		if row >= rect.Y && row < rect.Y+rect.H {
			plain := ansi.Strip(ln)
			leftMoat := ansi.Cut(plain, rect.X-1, rect.X)
			rightMoat := ansi.Cut(plain, rect.X+rect.W, rect.X+rect.W+1)
			if leftMoat != " " {
				t.Fatalf("row %d: expected 1-cell blank left moat at col %d, got %q", row, rect.X-1, leftMoat)
			}
			if rightMoat != " " {
				t.Fatalf("row %d: expected 1-cell blank right moat at col %d, got %q", row, rect.X+rect.W, rightMoat)
			}
			// Explicit SGR reset after fgLine prevents color bleed into right dimmed backdrop.
			if !strings.Contains(ln, "\x1b[0m ") {
				t.Fatalf("row %d: expected explicit \\x1b[0m reset before right moat", row)
			}
			// Modal left border aligns at exact col rect.X.
			borderCh := ansi.Cut(plain, rect.X, rect.X+1)
			if borderCh != "╭" && borderCh != "│" && borderCh != "╰" {
				t.Fatalf("row %d: expected rounded border at col %d, got %q", row, rect.X, borderCh)
			}
		} else {
			// Non-modal rows must NOT contain any original cyan/green SGR from backdrop;
			// stripping and re-rendering with BackdropDim should match.
			if strings.Contains(ln, "\x1b[1m") {
				t.Fatalf("row %d: original bold SGR leaked into dimmed backdrop: %q", row, ln)
			}
		}
	}
}

func TestCompositeModalNarrowClampAndASCII(t *testing.T) {
	// 1. Narrow 60x18 terminal clamps modal cleanly (moat disabled when width < 64) with exact width.
	theme := NewTheme(ModeColor)
	bg := strings.Repeat(strings.Repeat("中文A", 25)+"\n", 18)
	fg := RenderTitledCard("Wide Modal", "clamp", []string{"body line 1", "body line 2"}, 70, 6, theme.BorderFocus, theme.BorderFocusC, theme)

	out, rect := CompositeModal(strings.TrimSuffix(bg, "\n"), fg, 60, 18, theme.BackdropDim, false)
	if rect.W > 60 || rect.H > 18 || rect.X < 0 || rect.Y < 0 {
		t.Fatalf("narrow rect out of bounds: %+v", rect)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 18 {
		t.Fatalf("expected 18 lines on 60x18 viewport, got %d", len(lines))
	}
	for i, ln := range lines {
		if gw := lipgloss.Width(ln); gw != 60 {
			t.Fatalf("narrow row %d: width=%d, want 60", i, gw)
		}
	}

	// 2. ModeASCII output contains ZERO bytes > 0x7F and ZERO ANSI escapes.
	asciiTheme := NewTheme(ModeASCII)
	asciiBG := strings.Repeat("\x1b[33mHomebrew → 1.0 · ✔\x1b[0m\n", 18)
	asciiFG := RenderTitledCard("Confirm", "ASCII", []string{"Adopt App → cask"}, 44, 4, asciiTheme.BorderFocus, nil, asciiTheme)
	asciiOut, asciiRect := CompositeModal(strings.TrimSuffix(asciiBG, "\n"), asciiFG, 80, 18, asciiTheme.BackdropDim, true)
	if asciiRect.W != 44 {
		t.Fatalf("expected ASCII modal width 44, got %d", asciiRect.W)
	}
	for i := 0; i < len(asciiOut); i++ {
		if asciiOut[i] == 0x1b || asciiOut[i] > 0x7f {
			t.Fatalf("ASCII composite leaked byte 0x%02x at offset %d", asciiOut[i], i)
		}
	}
	for row, ln := range strings.Split(asciiOut, "\n") {
		if gw := lipgloss.Width(ln); gw != 80 {
			t.Fatalf("ASCII row %d: width=%d, want 80", row, gw)
		}
	}
}

func TestModalRectHitTest(t *testing.T) {
	r := ModalRect{
		X: 10, Y: 5, W: 40, H: 10,
		HitBoxes: []HitBox{
			{ID: "confirm:yes", X: 12, Y: 13, W: 14, H: 1},
			{ID: "confirm:no", X: 36, Y: 13, W: 12, H: 1},
		},
	}

	if !r.Contains(10, 5) || !r.Contains(49, 14) {
		t.Fatal("expected boundary points inside ModalRect")
	}
	if r.Contains(9, 5) || r.Contains(50, 5) || r.Contains(10, 4) || r.Contains(10, 15) {
		t.Fatal("expected outside points not contained in ModalRect")
	}

	if id, inside := r.HitTest(15, 13); !inside || id != "confirm:yes" {
		t.Fatalf("HitTest(15,13) = (%q, %v), want (confirm:yes, true)", id, inside)
	}
	if id, inside := r.HitTest(40, 13); !inside || id != "confirm:no" {
		t.Fatalf("HitTest(40,13) = (%q, %v), want (confirm:no, true)", id, inside)
	}
	if id, inside := r.HitTest(20, 8); !inside || id != "" {
		t.Fatalf("HitTest(20,8) = (%q, %v), want (\"\", true)", id, inside)
	}
	if id, inside := r.HitTest(2, 2); inside || id != "" {
		t.Fatalf("HitTest(2,2) = (%q, %v), want (\"\", false)", id, inside)
	}
}

func TestLayer1OverlayDimmedBackdropAndClickOutsideDismisses(t *testing.T) {
	t.Cleanup(func() { SetTerminalBgOverride("") })
	SetTerminalBgOverride("#161B26")

	rec := &state.RunRecord{
		Version: "6.4.0",
		Result:  "ok",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusOK,
			Changes:   []state.Change{{Group: "Formulae", Name: "jq", Old: "1.7.0", New: "1.7.1", Display: "jq 1.7.0 -> 1.7.1"}},
		}},
	}
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 32, ReportActions{
		LoadSettings: func() AppSettings { return AppSettingsFromConfig(nil) },
	})
	m.activeTab = tabChanges
	m.chgCursor = 1

	// Open Palette (floating 80-col modal inside 116-col shell): underlying Changes tab remains dimmed behind it!
	mod, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{':'}})
	m = mod.(ReportModel)
	if m.overlay != overlayPalette {
		t.Fatalf("expected overlayPalette, got %v", m.overlay)
	}
	view := m.View()
	plain := ansi.Strip(view)
	if !strings.Contains(plain, "Command Palette") {
		t.Fatalf("expected Command Palette in composited view:\n%s", plain)
	}
	if !strings.Contains(plain, "Changes") {
		t.Fatalf("expected underlying dimmed Changes tab chrome/body to remain visible behind Palette:\n%s", plain)
	}

	// Click outside Palette rect (top-left margin of body at X=3, Y=5) -> closes Palette without mutating tab!
	mod2, _ := m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 3, Y: 5})
	m = mod2.(ReportModel)
	if m.overlay != overlayNone {
		t.Fatalf("expected click outside Palette to close overlay, got %v", m.overlay)
	}
	if m.activeTab != tabChanges || m.chgCursor != 1 {
		t.Fatalf("click outside Palette leaked to underlying tab: tab=%v cursor=%d", m.activeTab, m.chgCursor)
	}
}
