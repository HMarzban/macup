package ui

import (
	"strings"
	"unicode"

	"github.com/HMarzban/macup/internal/state"
)

// isShellCommand tells a command you can paste from a sentence about where to
// click. Instructions start with a capital; commands do not, unless they open
// with an environment assignment.
func isShellCommand(s string) bool {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	return strings.Contains(fields[0], "=") || !unicode.IsUpper([]rune(fields[0])[0])
}

// firstCommand is the fix that may be copied, or "" when every fix is prose.
func firstCommand(fixes []string) string {
	for _, f := range fixes {
		if isShellCommand(f) {
			return f
		}
	}
	return ""
}

// staticFixLines prints one command per line, so that pasting a line never runs
// two things, and wraps a long one rather than cutting it.
func staticFixLines(st state.StepRecord, iw int, theme Theme) []string {
	ascii := theme.IsASCII()
	var out []string
	for i, fix := range collectFixes(st) {
		label := "  fix    "
		if i > 0 && fix == retryCommand(st) {
			label = "  then   "
		}
		for j, line := range wrapText(fix, iw-len(label), ascii) {
			if j > 0 {
				label = strings.Repeat(" ", len(label))
			}
			out = append(out, theme.Dim.Render(label)+theme.Cyan.Render(ClipRunes(line, iw-len(label), ascii)))
		}
	}
	return out
}
