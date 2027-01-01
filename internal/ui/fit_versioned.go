package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// fitVersioned fits an attention title into width. In "name old -> new" the
// name gives way first and the old version second: the version you would get
// is never cut.
func fitVersioned(it AttentionItem, width int, ascii bool) string {
	title := SanitizeText(it.Title, ascii)
	if lipgloss.Width(title) <= width || it.OldVer == "" || it.NewVer == "" {
		return ClipRunes(title, width, ascii)
	}
	head, ok := strings.CutSuffix(title, SanitizeText(" "+it.OldVer+" -> "+it.NewVer, ascii))
	if !ok {
		return ClipRunes(title, width, ascii)
	}
	for _, tail := range []string{" " + it.OldVer + " -> " + it.NewVer, " -> " + it.NewVer} {
		tail = SanitizeText(tail, ascii)
		if room := width - lipgloss.Width(tail); room >= 8 {
			return ClipRunes(head, room, ascii) + tail
		}
	}
	return ClipRunes(title, width, ascii)
}
