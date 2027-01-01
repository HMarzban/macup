package ui

import (
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/config"
	"github.com/charmbracelet/lipgloss"
)

// Unified responsive layout breakpoints across every TUI and static view:
//
//	Narrow:   < 80 cols (split tmux / IDE pane)
//	Compact:  80..93 cols (classic 80-col terminal)
//	Standard: 94..129 cols (laptop / 2-column Bento)
//	Wide:     >= 130 cols (desktop / side-by-side live log inspector & 3-col grids)
const (
	BPNarrow   = 80
	BPStandard = 94
	BPWide     = 130
)

// ShellMarginCols returns the symmetric outer horizontal margin per side for a terminal width:
// 2 cols on standard/wide terminals (>=80), 1 col on compact (64..79), 0 on ultra-narrow (<64).
func ShellMarginCols(termW int) int {
	if termW >= BPNarrow {
		return 2
	}
	if termW >= 64 {
		return 1
	}
	return 0
}

// ShellWidth computes the responsive full-terminal layout width with symmetric outer margins,
// honoring an optional user MaxWidth cap from UIPrefs (0 = full terminal up to 220 cols).
func ShellWidth(termW int) int {
	if termW <= 0 {
		return 100
	}
	m := ShellMarginCols(termW)
	w := termW - m*2
	if w < 58 {
		w = 58
	}
	capW := 220
	if prefCap := ActiveUIPrefs().MaxWidth; prefCap >= 80 && prefCap < capW {
		capW = prefCap
	}
	if w > capW {
		w = capW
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

// ShellMargin indents every line of a rendered shell symmetrically matching ShellMarginCols.
func ShellMargin(view string, termW int) string {
	m := ShellMarginCols(termW)
	if m <= 0 || view == "" {
		return view
	}
	pad := strings.Repeat(" ", m)
	lines := strings.Split(view, "\n")
	for i, ln := range lines {
		if ln != "" {
			lines[i] = pad + ln
		}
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

// RenderHairline draws an extra-quiet inner divider separating card headers from card bodies.
func RenderHairline(theme Theme, w int) string {
	ch := "─"
	if theme.IsASCII() {
		ch = "-"
	}
	if w < 1 {
		w = 1
	}
	return theme.Hairline.Render(strings.Repeat(ch, w))
}

// FitKeyHints joins keycap hints with comfortable spacing, dropping trailing hints if width is tight.
func FitKeyHints(hints []string, maxW int, asciiOpt ...bool) string {
	if len(hints) == 0 || maxW <= 0 {
		return ""
	}
	ascii := false
	if len(asciiOpt) > 0 {
		ascii = asciiOpt[0]
	} else if !strings.Contains(hints[0], "\x1b[") {
		ascii = true
		for _, r := range hints[0] {
			if r > 0x7e {
				ascii = false
				break
			}
		}
	}
	fit := func(sep string) (string, int) {
		var out strings.Builder
		curW := 0
		count := 0
		for i, h := range hints {
			hw := lipgloss.Width(h)
			need := hw
			if i > 0 {
				need += len(sep)
			}
			if curW+need > maxW {
				if i == 0 {
					return TruncateStyled(h, maxW, ascii), 1
				}
				break
			}
			if i > 0 {
				out.WriteString(sep)
			}
			out.WriteString(h)
			curW += need
			count++
		}
		return out.String(), count
	}
	if maxW < 70 {
		s, _ := fit("  ")
		return s
	}
	s3, n3 := fit("   ")
	if n3 < len(hints) {
		if s2, n2 := fit("  "); n2 > n3 {
			return s2
		}
	}
	return s3
}

// renderHintFooter lays out a footer that keeps quit on the right at any width.
// When the hints do not fit, earlier right-hand keys give way first (the last
// one stays), then the hints themselves, and an ellipsis says that some did.
func renderHintFooter(theme Theme, hints []string, quit string, right []string, w int) string {
	ascii := theme.IsASCII()
	join := func(right []string) string {
		if quit != "" {
			right = append(slices.Clip(right), quit)
		}
		return strings.Join(right, "   ")
	}
	fits := func(s string) bool { return len(hints) == 0 || strings.Contains(s, hints[len(hints)-1]) }
	var left, side string
	var avail int
	for {
		side = join(right)
		avail = max(16, w-lipgloss.Width(side)-3)
		left = FitKeyHints(hints, avail, ascii)
		if fits(left) || len(right) < 2 {
			break
		}
		right = right[1:]
	}
	if !fits(left) {
		more := "  …"
		if ascii {
			more = "  ..."
		}
		left = FitKeyHints(hints, avail-lipgloss.Width(more), ascii) + theme.Dim.Render(more)
	}
	return RenderShellFooter(theme, left, side, w)
}
