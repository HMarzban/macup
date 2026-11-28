package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/config"
)

// Unified responsive layout breakpoints across every TUI and static view:
//   Narrow:   < 80 cols (split tmux / IDE pane)
//   Compact:  80..93 cols (classic 80-col terminal)
//   Standard: 94..129 cols (laptop / 2-column Bento)
//   Wide:     >= 130 cols (desktop / side-by-side live log inspector & 3-col grids)
const (
	BPNarrow   = 80
	BPStandard = 94
	BPWide     = 130
)

// ShellWidth computes the responsive full-terminal layout width with symmetric 1-col outer
// margins on normal/wide terminals.
func ShellWidth(termW int) int {
	if termW <= 0 {
		return 100
	}
	w := termW - 2
	if termW < 64 {
		w = termW
	}
	if w < 58 {
		w = 58
	}
	if w > 220 {
		w = 220
	}
	return w
}

// StaticWidth caps prose/card width for static CLI screens so ultrawide terminals stay scannable.
func StaticWidth(termW int) int {
	w := ShellWidth(termW)
	if w > 140 {
		w = 140
	}
	return w
}

// ShellMargin indents every line of a rendered full-screen shell by 1 cell when the terminal
// has breathing room, keeping left and right outer margins symmetrically balanced.
func ShellMargin(view string, termW int) string {
	if termW < 64 || view == "" {
		return view
	}
	lines := strings.Split(view, "\n")
	for i, ln := range lines {
		lines[i] = " " + ln
	}
	return strings.Join(lines, "\n")
}

// RenderBrandBanner renders a crisp 7x3 half-block chevron-M brand emblem paired with
// title, mode badge, subtitle, and environment metadata for entry screens (--help, init,
// doctor, icons). Uses only native block characters (no Nerd Font needed) and degrades
// cleanly to an exact 7x3 ASCII emblem in ModeASCII.
func RenderBrandBanner(theme Theme, version, badge string, badgeStyle lipgloss.Style, subtitle, meta string, w int) string {
	ascii := theme.IsASCII()
	if version == "" {
		version = config.Version
	}

	var emblem [3]string
	if ascii {
		emblem = [3]string{
			"  /^\\  ",
			" /   \\ ",
			"|| | ||",
		}
	} else {
		raw := [3]string{
			"  ▄█▄  ",
			"▄█▀ ▀█▄",
			"██ █ ██",
		}
		if theme.Mode == ModeColor {
			stops := [3]lipgloss.AdaptiveColor{
				{Light: "#0284C7", Dark: "#38BDF8"},
				{Light: "#1D4ED8", Dark: "#60A5FA"},
				{Light: "#4F46E5", Dark: "#818CF8"},
			}
			for i := 0; i < 3; i++ {
				emblem[i] = lipgloss.NewStyle().Foreground(stops[i]).Render(raw[i])
			}
		} else {
			for i := 0; i < 3; i++ {
				emblem[i] = theme.Bold.Render(raw[i])
			}
		}
	}

	textW := w - 9 // 7 emblem + 2 gap
	if textW < 24 {
		textW = 24
	}
	line0 := theme.Title.Render(IconPrefix(theme.Icons.Brand, "macup "+version))
	if badge != "" {
		line0 += "  " + theme.RenderPill(badge, badgeStyle)
	}
	line0 = TruncateStyled(line0, textW, ascii)
	line1 := theme.Dim.Render(ClipRunes(SanitizeText(subtitle, ascii), textW, ascii))
	line2 := theme.Subtle.Render(ClipRunes(SanitizeText(meta, ascii), textW, ascii))

	return strings.Join([]string{
		emblem[0] + "  " + line0,
		emblem[1] + "  " + line1,
		emblem[2] + "  " + line2,
	}, "\n")
}

// RenderShellMasthead renders the single persistent top line shared identically across
// Step Picker (-i), Live DAG Run, and the 7-Tab Interactive Report.
func RenderShellMasthead(theme Theme, version, pillText string, pillStyle lipgloss.Style, extraBadge, rightMeta string, w int) string {
	ascii := theme.IsASCII()
	if version == "" {
		version = config.Version
	}
	left := theme.Title.Render(IconPrefix(theme.Icons.Brand, "macup "+version))
	if pillText != "" {
		left += "  " + theme.RenderPill(pillText, pillStyle)
	}
	if extraBadge != "" {
		left += " " + extraBadge
	}
	maxMeta := w - lipgloss.Width(left) - 2
	right := ""
	if rightMeta != "" && maxMeta > 6 {
		right = theme.Dim.Render(ClipRunes(SanitizeText(rightMeta, ascii), maxMeta, ascii))
	}
	return FitLineLeftRight(left, right, w)
}

// RenderShellFooter draws the quiet bottom divider rule and pinned status/keymap bar
// with left-aligned contextual hints and right-aligned global shortcuts.
func RenderShellFooter(theme Theme, leftStyled, rightStyled string, w int) string {
	rule := RenderRule(theme, w)
	if rightStyled == "" {
		return rule + "\n" + TruncateStyled(leftStyled, w, theme.IsASCII())
	}
	rw := lipgloss.Width(rightStyled)
	if rw+2 >= w {
		return rule + "\n" + TruncateStyled(leftStyled, w, theme.IsASCII())
	}
	leftMax := w - rw - 2
	if lipgloss.Width(leftStyled) > leftMax {
		leftStyled = TruncateStyled(leftStyled, leftMax, theme.IsASCII())
	}
	return rule + "\n" + FitLineLeftRight(leftStyled, rightStyled, w)
}

// RenderRule draws a quiet horizontal structural divider of exact width w.
func RenderRule(theme Theme, w int) string {
	ch := "─"
	if theme.IsASCII() {
		ch = "-"
	}
	if w < 1 {
		w = 1
	}
	return theme.Border.Render(strings.Repeat(ch, w))
}
