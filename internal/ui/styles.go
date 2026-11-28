package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/harvey/macup/internal/state"
)

type RenderMode int

const (
	ModeColor RenderMode = iota
	ModeMono             // Unicode glyphs, no colors (NO_COLOR)
	ModeASCII            // Pure 7-bit ASCII (--plain or non-TTY)
	ModeMD               // GitHub-flavored Markdown
)

type Theme struct {
	Mode RenderMode

	Border    lipgloss.Style
	Title     lipgloss.Style
	Bold      lipgloss.Style
	Dim       lipgloss.Style
	Green     lipgloss.Style
	GreenBold lipgloss.Style
	Yellow    lipgloss.Style
	YellowB   lipgloss.Style
	Red       lipgloss.Style
	RedBold   lipgloss.Style
	Cyan      lipgloss.Style
	CyanBold  lipgloss.Style
	Magenta   lipgloss.Style
	Blue      lipgloss.Style
	LaneHdr   lipgloss.Style
	Selected  lipgloss.Style
	BadgePar  lipgloss.Style
	BadgeDry  lipgloss.Style
	DrawerBox lipgloss.Style
}

func NewTheme(mode RenderMode) Theme {
	if mode != ModeColor {
		plain := lipgloss.NewStyle()
		return Theme{
			Mode:      mode,
			Border:    plain,
			Title:     plain,
			Bold:      plain,
			Dim:       plain,
			Green:     plain,
			GreenBold: plain,
			Yellow:    plain,
			YellowB:   plain,
			Red:       plain,
			RedBold:   plain,
			Cyan:      plain,
			CyanBold:  plain,
			Magenta:   plain,
			Blue:      plain,
			LaneHdr:   plain,
			Selected:  plain,
			BadgePar:  plain,
			BadgeDry:  plain,
			DrawerBox: plain,
		}
	}

	cAccent := lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"}
	cGreen := lipgloss.AdaptiveColor{Light: "#15803D", Dark: "#4ADE80"}
	cYellow := lipgloss.AdaptiveColor{Light: "#B45309", Dark: "#FBBF24"}
	cRed := lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#F87171"}
	cMagenta := lipgloss.AdaptiveColor{Light: "#9333EA", Dark: "#C084FC"}
	cBlue := lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#60A5FA"}
	cDim := lipgloss.AdaptiveColor{Light: "#6B7280", Dark: "#94A3B8"}
	cSelBg := lipgloss.AdaptiveColor{Light: "#E0F2FE", Dark: "#1E293B"}

	return Theme{
		Mode:      mode,
		Border:    lipgloss.NewStyle().Foreground(cAccent),
		Title:     lipgloss.NewStyle().Bold(true).Foreground(cAccent),
		Bold:      lipgloss.NewStyle().Bold(true),
		Dim:       lipgloss.NewStyle().Foreground(cDim),
		Green:     lipgloss.NewStyle().Foreground(cGreen),
		GreenBold: lipgloss.NewStyle().Bold(true).Foreground(cGreen),
		Yellow:    lipgloss.NewStyle().Foreground(cYellow),
		YellowB:   lipgloss.NewStyle().Bold(true).Foreground(cYellow),
		Red:       lipgloss.NewStyle().Foreground(cRed),
		RedBold:   lipgloss.NewStyle().Bold(true).Foreground(cRed),
		Cyan:      lipgloss.NewStyle().Foreground(cAccent),
		CyanBold:  lipgloss.NewStyle().Bold(true).Foreground(cAccent),
		Magenta:   lipgloss.NewStyle().Foreground(cMagenta),
		Blue:      lipgloss.NewStyle().Foreground(cBlue),
		LaneHdr:   lipgloss.NewStyle().Bold(true).Foreground(cAccent),
		Selected:  lipgloss.NewStyle().Background(cSelBg),
		BadgePar:  lipgloss.NewStyle().Bold(true).Foreground(cMagenta),
		BadgeDry:  lipgloss.NewStyle().Bold(true).Foreground(cYellow),
		DrawerBox: lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, false, true).BorderForeground(cAccent).PaddingLeft(1),
	}
}

func (t Theme) IsASCII() bool { return t.Mode == ModeASCII }

func (t Theme) StatusGlyph(st state.Status) (glyph string, style lipgloss.Style) {
	if t.IsASCII() {
		switch st {
		case state.StatusOK:
			return "OK", t.GreenBold
		case state.StatusWarn:
			return "!!", t.YellowB
		case state.StatusFail:
			return "XX", t.RedBold
		case state.StatusSkip:
			return "--", t.Dim
		case state.StatusRunning:
			return ">>", t.CyanBold
		default:
			return "..", t.Dim
		}
	}
	switch st {
	case state.StatusOK:
		return "✔", t.GreenBold
	case state.StatusWarn:
		return "!", t.YellowB
	case state.StatusFail:
		return "✘", t.RedBold
	case state.StatusSkip:
		return "○", t.Dim
	case state.StatusRunning:
		return "⠋", t.CyanBold
	default:
		return "·", t.Dim
	}
}

// SanitizeText normalizes Unicode punctuation and arrows according to render mode.
// Converts smart/curly quotes cleanly so macOS hostnames never become "Harvey?s MacBook".
func SanitizeText(s string, ascii bool) string {
	s = strings.NewReplacer(
		"\u2018", "'", "\u2019", "'",
		"\u201C", `"`, "\u201D", `"`,
	).Replace(s)
	if ascii {
		s = strings.NewReplacer(
			"→", "->",
			"·", "|",
			"…", "...",
			"›", ">",
			"—", "-",
			"–", "-",
		).Replace(s)
		return strings.Map(func(r rune) rune {
			if r >= 0x20 && r <= 0x7e {
				return r
			}
			return '?'
		}, s)
	}
	return strings.ReplaceAll(s, " -> ", " → ")
}

func FormatDur(secs int) string {
	if secs < 0 {
		secs = 0
	}
	if secs >= 60 {
		return fmt.Sprintf("%dm%02ds", secs/60, secs%60)
	}
	return fmt.Sprintf("%ds", secs)
}

func FormatEst(secs int) string {
	if secs <= 0 {
		return ""
	}
	if secs < 60 {
		return fmt.Sprintf("~%ds", secs)
	}
	return fmt.Sprintf("~%dm", (secs+30)/60)
}

func RenderProgressBar(done, total, width int, theme Theme) string {
	if total <= 0 {
		total = 1
	}
	if done < 0 {
		done = 0
	}
	if done > total {
		done = total
	}
	filled := done * width / total
	onCh, offCh := "━", "─"
	if theme.IsASCII() {
		onCh, offCh = "#", "-"
	}
	return theme.Cyan.Render(strings.Repeat(onCh, filled)) + theme.Dim.Render(strings.Repeat(offCh, width-filled))
}

// ColorizeArrows highlights the new version token after "->" / "→" in emerald green.
func ColorizeArrows(s string, theme Theme, baseStyle lipgloss.Style) string {
	s = SanitizeText(s, theme.IsASCII())
	if theme.Mode != ModeColor {
		return s
	}
	arrow := "→ "
	if theme.IsASCII() {
		arrow = "-> "
	}
	if !strings.Contains(s, arrow) {
		return baseStyle.Render(s)
	}
	var out strings.Builder
	rest := s
	for {
		idx := strings.Index(rest, arrow)
		if idx < 0 {
			out.WriteString(baseStyle.Render(rest))
			break
		}
		out.WriteString(baseStyle.Render(rest[:idx+len(arrow)]))
		after := rest[idx+len(arrow):]
		end := strings.IndexAny(after, ", \t")
		if end < 0 {
			out.WriteString(theme.Green.Render(after))
			break
		}
		out.WriteString(theme.Green.Render(after[:end]))
		rest = after[end:]
	}
	return out.String()
}

// SupportsOSC checks whether the terminal likely supports OSC 9;4 progress and OSC 8 hyperlinks.
func SupportsOSC() bool {
	tp := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	if strings.Contains(tp, "iterm") || strings.Contains(tp, "ghostty") || strings.Contains(tp, "wezterm") || strings.Contains(tp, "vscode") {
		return true
	}
	return os.Getenv("KITTY_WINDOW_ID") != ""
}

// EmitOSCProgress emits an OSC 9;4 native terminal progress bar (state: 0=clear, 1=normal, 2=error).
func EmitOSCProgress(w io.Writer, stateCode, pct int) {
	if w == nil || !SupportsOSC() {
		return
	}
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	if stateCode == 0 {
		_, _ = fmt.Fprint(w, "\x1b]9;4;0\x07")
	} else {
		_, _ = fmt.Fprintf(w, "\x1b]9;4;%d;%d\x07", stateCode, pct)
	}
}

// OSCLink wraps text in an OSC 8 clickable hyperlink when in color mode on a supported terminal.
func OSCLink(url, label string, mode RenderMode) string {
	if mode != ModeColor || url == "" || !SupportsOSC() {
		return label
	}
	return fmt.Sprintf("\x1b]8;;%s\x1b\\%s\x1b]8;;\x1b\\", url, label)
}

func ClipRunes(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxW {
		return s
	}
	ell := "…"
	if ascii {
		ell = "~"
	}
	if maxW == 1 {
		return ell
	}
	return string(r[:maxW-1]) + ell
}

func PadRightRunes(s string, width int, ascii bool) string {
	c := ClipRunes(s, width, ascii)
	n := len([]rune(c))
	if n < width {
		return c + strings.Repeat(" ", width-n)
	}
	return c
}
