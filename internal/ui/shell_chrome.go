package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/harvey/macup/internal/config"
)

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
	left := " " + theme.Title.Render(brandGlyph+" macup "+version)
	if pillText != "" {
		left += "  " + theme.RenderPill(pillText, pillStyle)
	}
	if extraBadge != "" {
		left += " " + extraBadge
	}
	maxMeta := w - lipgloss.Width(left) - 2
	right := ""
	if rightMeta != "" && maxMeta > 6 {
		right = theme.Dim.Render(ClipRunes(SanitizeText(rightMeta, ascii), maxMeta, ascii)) + " "
	}
	return FitLineLeftRight(left, right, w)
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
