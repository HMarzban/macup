package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/config"
)

// ShellWidth computes the responsive full-terminal layout width with symmetric 1-col outer
// margins on normal/wide terminals (and no artificial 120-column ceiling).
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

// RenderShellMasthead renders the single persistent top line shared identically across
// Step Picker (-i), Live DAG Run, and the 7-Tab Interactive Report.
func RenderShellMasthead(theme Theme, version, pillText string, pillStyle lipgloss.Style, extraBadge, rightMeta string, w int) string {
	ascii := theme.IsASCII()
	if version == "" {
		version = config.Version
	}
	brandGlyph := "✦"
	if ascii {
		brandGlyph = "*"
	}
	left := theme.Title.Render(brandGlyph+" macup "+version)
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
		return rule + "\n" + leftStyled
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
