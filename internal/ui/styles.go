package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type RenderMode int

const (
	ModeColor RenderMode = iota
	ModeMono             // Unicode glyphs, no colors (NO_COLOR)
	ModeASCII            // Pure 7-bit ASCII (--plain or non-TTY)
	ModeMD               // GitHub-flavored Markdown
)

// Theme defines macup's "Quiet Chrome, Loud Signal" adaptive palette.
type Theme struct {
	Mode     RenderMode
	IconMode IconMode
	Icons    IconSet

	// Structural chrome (quiet cool slate — never competes with semantic signal)
	Border       lipgloss.Style
	BorderFg     lipgloss.TerminalColor
	BorderFocus  lipgloss.Style
	BorderFocusC lipgloss.TerminalColor
	BorderWarn   lipgloss.Style
	BorderWarnC  lipgloss.TerminalColor
	BorderDanger lipgloss.Style
	BorderDangC  lipgloss.TerminalColor
	BorderOK     lipgloss.Style
	BorderOKC    lipgloss.TerminalColor
	Hairline     lipgloss.Style
	Track        lipgloss.Style
	Subtle       lipgloss.Style
	BackdropDim  lipgloss.Style
	BackdropDeep lipgloss.Style
	Label        lipgloss.Style
	HeroValue    lipgloss.Style
	CardTitle    lipgloss.Style

	// Core text & semantic colors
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
	DrawerBox lipgloss.Style

	// Two-tier pill, badge, keycap & tab system
	PillOK         lipgloss.Style
	PillWarn       lipgloss.Style
	PillFail       lipgloss.Style
	PillDry        lipgloss.Style
	PillInfo       lipgloss.Style
	PillAction     lipgloss.Style
	PillPar        lipgloss.Style
	PillDryTag     lipgloss.Style
	PillSoftOK     lipgloss.Style
	PillSoftWarn   lipgloss.Style
	PillSoftDanger lipgloss.Style
	PillTag        lipgloss.Style
	KeyCap         lipgloss.Style
	KeyCapAccent   lipgloss.Style
	BadgePar       lipgloss.Style
	BadgeDry       lipgloss.Style
	TabActive      lipgloss.Style
	TabInactive    lipgloss.Style
	ToastOK        lipgloss.Style
	ToastWarn      lipgloss.Style
}

// NewTheme builds a deterministic Theme (Unicode in Color/Mono, pure ASCII in ModeASCII).
// Existing callers and unit tests keep zero env/filesystem side effects.
func NewTheme(mode RenderMode) Theme {
	if mode == ModeASCII {
		return NewThemeWithIcons(mode, IconASCII)
	}
	return NewThemeWithIcons(mode, IconUnicode)
}

// NewThemeWithIcons builds a Theme with an explicit IconMode.
// ModeASCII unconditionally forces IconASCII to preserve 7-bit ASCII purity.
func NewThemeWithIcons(mode RenderMode, iconMode IconMode) Theme {
	if mode == ModeASCII {
		iconMode = IconASCII
	} else if iconMode == IconAuto {
		iconMode = IconUnicode
	}
	icons := IconsFor(iconMode)

	if mode != ModeColor {
		plain := lipgloss.NewStyle()
		bold := plain
		rev := plain
		faint := plain
		if mode == ModeMono {
			bold = lipgloss.NewStyle().Bold(true)
			rev = lipgloss.NewStyle().Reverse(true)
			faint = lipgloss.NewStyle().Faint(true)
		}
		return Theme{
			Mode:           mode,
			IconMode:       iconMode,
			Icons:          icons,
			Border:         plain,
			BorderFocus:    bold,
			BorderWarn:     bold,
			BorderDanger:   bold,
			BorderOK:       bold,
			Hairline:       plain,
			Track:          plain,
			Subtle:         plain,
			BackdropDim:    faint,
			BackdropDeep:   faint,
			Label:          plain,
			HeroValue:      bold,
			CardTitle:      bold,
			Title:          bold,
			Bold:           bold,
			Dim:            plain,
			Green:          plain,
			GreenBold:      bold,
			Yellow:         plain,
			YellowB:        bold,
			Red:            plain,
			RedBold:        bold,
			Cyan:           plain,
			CyanBold:       bold,
			Magenta:        plain,
			Blue:           plain,
			LaneHdr:        bold,
			Selected:       rev,
			DrawerBox:      plain,
			PillOK:         bold,
			PillWarn:       bold,
			PillFail:       bold,
			PillDry:        bold,
			PillInfo:       bold,
			PillAction:     rev,
			PillPar:        plain,
			PillDryTag:     plain,
			PillSoftOK:     bold,
			PillSoftWarn:   bold,
			PillSoftDanger: bold,
			PillTag:        plain,
			KeyCap:         bold,
			KeyCapAccent:   bold,
			BadgePar:       plain,
			BadgeDry:       plain,
			TabActive:      rev,
			TabInactive:    plain,
			ToastOK:        bold,
			ToastWarn:      bold,
		}
	}

	pal := buildAdaptivePalette(DetectTerminalBgRGB(nil))

	pillPar := lipgloss.NewStyle().Bold(true).Foreground(pal.pillParFg).Background(pal.surfacePar)
	pillDryTag := lipgloss.NewStyle().Bold(true).Foreground(pal.warning).Background(pal.surfaceWarn)
	pillInfo := lipgloss.NewStyle().Bold(true).Foreground(pal.pillInfoFg).Background(pal.surfaceInfo)
	pillAction := lipgloss.NewStyle().Bold(true).Foreground(pal.pillActionFg).Background(pal.surfaceAction)
	pillSoftOK := lipgloss.NewStyle().Bold(true).Foreground(pal.success).Background(pal.surfaceOK)
	pillSoftWarn := lipgloss.NewStyle().Bold(true).Foreground(pal.warning).Background(pal.surfaceWarn)
	pillSoftDanger := lipgloss.NewStyle().Bold(true).Foreground(pal.pillDangerFg).Background(pal.surfaceDanger)
	pillTag := lipgloss.NewStyle().Foreground(pal.textMuted).Background(pal.surfaceTag)
	keyCap := lipgloss.NewStyle().Bold(true).Foreground(pal.keyCapFg).Background(pal.surfaceKey)
	keyCapAccent := lipgloss.NewStyle().Bold(true).Foreground(pal.keyCapAccFg).Background(pal.surfaceKeyAcc)

	return Theme{
		Mode:         mode,
		IconMode:     iconMode,
		Icons:        icons,
		Border:       lipgloss.NewStyle().Foreground(pal.borderSubtle),
		BorderFg:     pal.borderSubtle,
		BorderFocus:  lipgloss.NewStyle().Foreground(pal.borderFocus),
		BorderFocusC: pal.borderFocus,
		BorderWarn:   lipgloss.NewStyle().Foreground(pal.borderWarn),
		BorderWarnC:  pal.borderWarn,
		BorderDanger: lipgloss.NewStyle().Foreground(pal.borderDanger),
		BorderDangC:  pal.borderDanger,
		BorderOK:     lipgloss.NewStyle().Foreground(pal.borderOK),
		BorderOKC:    pal.borderOK,
		Hairline:     lipgloss.NewStyle().Foreground(pal.hairline),
		Track:        lipgloss.NewStyle().Foreground(pal.trackMuted),
		Subtle:       lipgloss.NewStyle().Foreground(pal.textSubtle),
		BackdropDim:  lipgloss.NewStyle().Foreground(pal.backdropDim),
		BackdropDeep: lipgloss.NewStyle().Foreground(pal.backdropDeep),
		Label:        lipgloss.NewStyle().Foreground(pal.textMuted),
		HeroValue:    lipgloss.NewStyle().Bold(true).Foreground(pal.textPrimary),
		CardTitle:    lipgloss.NewStyle().Bold(true).Foreground(pal.textPrimary),

		Title:     lipgloss.NewStyle().Bold(true).Foreground(pal.brand),
		Bold:      lipgloss.NewStyle().Bold(true),
		Dim:       lipgloss.NewStyle().Foreground(pal.textMuted),
		Green:     lipgloss.NewStyle().Foreground(pal.success),
		GreenBold: lipgloss.NewStyle().Bold(true).Foreground(pal.success),
		Yellow:    lipgloss.NewStyle().Foreground(pal.warning),
		YellowB:   lipgloss.NewStyle().Bold(true).Foreground(pal.warning),
		Red:       lipgloss.NewStyle().Foreground(pal.danger),
		RedBold:   lipgloss.NewStyle().Bold(true).Foreground(pal.danger),
		Cyan:      lipgloss.NewStyle().Foreground(pal.accent),
		CyanBold:  lipgloss.NewStyle().Bold(true).Foreground(pal.brand),
		Magenta:   lipgloss.NewStyle().Foreground(pal.parallel),
		Blue:      lipgloss.NewStyle().Foreground(pal.blue),
		LaneHdr:   lipgloss.NewStyle().Bold(true).Foreground(pal.textMuted),
		Selected:  lipgloss.NewStyle().Background(pal.surfaceRow),
		DrawerBox: lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, false, true).BorderForeground(pal.borderFocus).PaddingLeft(1),

		PillOK:         lipgloss.NewStyle().Bold(true).Foreground(pal.pillOKFg).Background(pal.pillOKBg),
		PillWarn:       lipgloss.NewStyle().Bold(true).Foreground(pal.pillWarnFg).Background(pal.pillWarnBg),
		PillFail:       lipgloss.NewStyle().Bold(true).Foreground(pal.pillFailFg).Background(pal.pillFailBg),
		PillDry:        lipgloss.NewStyle().Bold(true).Foreground(pal.pillDryFg).Background(pal.pillDryBg),
		PillInfo:       pillInfo,
		PillAction:     pillAction,
		PillPar:        pillPar,
		PillDryTag:     pillDryTag,
		PillSoftOK:     pillSoftOK,
		PillSoftWarn:   pillSoftWarn,
		PillSoftDanger: pillSoftDanger,
		PillTag:        pillTag,
		KeyCap:         keyCap,
		KeyCapAccent:   keyCapAccent,
		BadgePar:       pillPar,
		BadgeDry:       pillDryTag,
		TabActive:      lipgloss.NewStyle().Bold(true).Foreground(pal.brand).Background(pal.surfaceTab),
		TabInactive:    lipgloss.NewStyle().Foreground(pal.textMuted),
		ToastOK:        lipgloss.NewStyle().Bold(true).Foreground(pal.success),
		ToastWarn:      lipgloss.NewStyle().Bold(true).Foreground(pal.warning),
	}
}

func (t Theme) IsASCII() bool     { return t.Mode == ModeASCII }
func (t Theme) IsNerdIcons() bool { return t.IconMode == IconNerd }

// RenderHighlightRow paints a full-width selected list row without Lipgloss inner-reset
// background bleed, optionally prepending a crisp 1-cell cyan focus accent bar.
func (t Theme) RenderHighlightRow(width int, leftBar bool, content string) string {
	if width < 1 {
		return content
	}
	if leftBar {
		bar := t.CyanBold.Render(t.Icons.FocusBar)
		content = bar + " " + content
	}
	padded := PadRightStyled(content, width)
	if t.Mode == ModeASCII {
		return padded
	}
	sample := t.Selected.Render("X")
	prefix, suffix, ok := strings.Cut(sample, "X")
	if !ok || prefix == "" {
		return t.Selected.Render(padded)
	}
	// Re-apply the row's selection background immediately after every inner SGR reset.
	repaired := strings.ReplaceAll(padded, "\x1b[0m", "\x1b[0m"+prefix)
	repaired = strings.ReplaceAll(repaired, "\x1b[m", "\x1b[m"+prefix)
	if suffix == "" {
		suffix = "\x1b[0m"
	}
	return prefix + repaired + suffix
}

// RenderPill formats a badge with solid/tinted padding in color mode, or [brackets] in mono/ASCII.
func (t Theme) RenderPill(text string, style lipgloss.Style) string {
	clean := SanitizeText(text, t.IsASCII())
	if t.Mode == ModeColor {
		return style.Render(" " + clean + " ")
	}
	return style.Render("[" + clean + "]")
}

// RenderKeyHint renders a two-tone keycap pill paired with a contextual action label.
func (t Theme) RenderKeyHint(key, label string, accent bool) string {
	k := SanitizeText(key, t.IsASCII())
	l := SanitizeText(label, t.IsASCII())
	if t.Mode == ModeMono {
		capStr := t.Bold.Render("[" + k + "]")
		if l == "" {
			return capStr
		}
		if accent {
			return capStr + " " + t.Bold.Render(l)
		}
		return capStr + " " + l
	}
	if t.Mode != ModeColor {
		if l == "" {
			return "[" + k + "]"
		}
		return "[" + k + "] " + l
	}
	if accent {
		capStr := t.KeyCapAccent.Render(" " + k + " ")
		if l == "" {
			return capStr
		}
		return capStr + " " + t.CyanBold.Render(l)
	}
	capStr := t.KeyCap.Render(" " + k + " ")
	if l == "" {
		return capStr
	}
	return capStr + " " + t.Dim.Render(l)
}

// ColorizeLogLine applies semantic highlighting to subprocess log output (==> headers,
// CHANGED/✓ success, WARN amber, ERROR/FAIL red, or search match cyan).
func ColorizeLogLine(line string, maxW int, query string, theme Theme) string {
	clean := SanitizeText(line, theme.IsASCII())
	if maxW > 0 {
		clean = ClipRunes(clean, maxW, theme.IsASCII())
	}
	if theme.Mode != ModeColor {
		return clean
	}
	trim := strings.TrimSpace(clean)
	low := strings.ToLower(clean)
	switch {
	case query != "" && strings.Contains(low, strings.ToLower(query)):
		return theme.CyanBold.Render(clean)
	case strings.Contains(low, "fail:") || strings.Contains(low, "error:") || strings.HasPrefix(trim, "✗") || strings.HasPrefix(trim, "✘"):
		return theme.Red.Render(clean)
	case strings.Contains(low, "warn:") || strings.Contains(low, "warning:") || strings.Contains(low, "deferred") ||
		strings.Contains(low, "retrying") || strings.Contains(low, "offline") || strings.Contains(low, "captive portal"):
		return theme.Yellow.Render(clean)
	case strings.Contains(low, "changed:") || strings.HasPrefix(trim, "✓") || strings.HasPrefix(trim, "✔"):
		return theme.Green.Render(clean)
	case strings.HasPrefix(trim, "==>") || strings.HasPrefix(trim, "↻"):
		return theme.Cyan.Render(clean)
	default:
		return theme.Dim.Render(clean)
	}
}

func (t Theme) StatusGlyph(st state.Status) (glyph string, style lipgloss.Style) {
	ic := t.Icons
	if ic.StatusOK == "" {
		ic = IconsFor(t.IconMode)
	}
	switch st {
	case state.StatusOK:
		return ic.StatusOK, t.GreenBold
	case state.StatusWarn:
		return ic.StatusWarn, t.YellowB
	case state.StatusFail:
		return ic.StatusFail, t.RedBold
	case state.StatusSkip:
		return ic.StatusSkip, t.Dim
	case state.StatusRunning:
		return ic.StatusRunning, t.CyanBold
	default:
		return ic.StatusPending, t.Dim
	}
}

// StripTerminalControl removes ALL ANSI/CSI/OSC/DCS/APC escapes, C0/C1 control chars,
// Unicode line separators (U+2028/U+2029), BOM, and Bidi overrides to prevent CWE-150
// terminal escape sequence injection and visual spoofing from untrusted inputs.
func StripTerminalControl(s string) string {
	s = ansi.Strip(s)
	s = strings.ToValidUTF8(s, "")
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\r' || r == '\n' || r == 0x2028 || r == 0x2029 {
			return ' '
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
			r == 0xfeff || r == 0x061c || r == 0x200e || r == 0x200f ||
			(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, s)
}

// EscapeMarkdown strips terminal control chars and escapes Markdown syntax characters
// so untrusted app names, versions, or error messages cannot inject links, HTML, or break lists.
func EscapeMarkdown(s string) string {
	s = StripTerminalControl(s)
	return strings.NewReplacer(
		`\`, `\\`,
		"`", "\\`",
		"[", `\[`,
		"]", `\]`,
		"<", `&lt;`,
		">", `&gt;`,
		"*", `\*`,
		"_", `\_`,
		"!", `\!`,
	).Replace(s)
}

// EscapeMarkdownCell escapes Markdown syntax plus GFM table pipe separators.
func EscapeMarkdownCell(s string) string {
	return strings.ReplaceAll(EscapeMarkdown(s), "|", `\|`)
}

// SanitizeText strips terminal control sequences and normalizes smart quotes and glyphs
// cleanly for the active render mode (both Color/Mono and 7-bit ASCII).
func SanitizeText(s string, ascii bool) string {
	s = StripTerminalControl(s)
	s = strings.NewReplacer(
		"\u2018", "'", "\u2019", "'",
		"\u201C", `"`, "\u201D", `"`,
	).Replace(s)
	if ascii {
		s = strings.NewReplacer(
			"→", "->",
			"←", "<-",
			"·", "|",
			"…", "...",
			"›", ">",
			"—", "-",
			"–", "-",
			"✦", "*",
			"∥", "||",
			"×", "x",
			"▲", "+",
			"▼", "-",
			"↑", "^",
			"↓", "v",
			"━", "=",
			"╸", "-",
			"─", ".",
			"═", "#",
			"✔", "OK",
			"✓", "OK",
			"✘", "XX",
			"○", "[ ]",
			"◉", "[x]",
			"⊘", "--",
			"⊗", "X",
			"▸", ">",
			"▾", "v",
			"◀", "<",
			"▶", ">",
			"▎", "|",
			"◈", "*",
			"◆", "*",
			"◇", "*",
			"△", "!",
			"⌘", "#",
			"⊞", "@",
			"≡", "#",
			"≣", ":",
			"↻", "~",
			"◷", "@",
			"■", "#",
			"✚", "+",
			"◫", "#",
			"▣", "#",
			"◎", "o",
			"❯", ">",
			"↗", "->",
			"Δ", "+",
			"↯", "*",
			"☾", "z",
			"↺", "<-",
			"⇄", "->",
			"●", "*",
			"•", "*",
			"⚡", "*",
			"⏸", "||",
		).Replace(s)
		return strings.Map(func(r rune) rune {
			if r >= 0x20 && r <= 0x7e {
				return r
			}
			// Defense-in-depth: strip any Private Use Area Nerd glyphs cleanly instead of emitting '?'.
			if (r >= 0xE000 && r <= 0xF8FF) || (r >= 0xF0000 && r <= 0xFFFFD) || (r >= 0x100000 && r <= 0x10FFFD) {
				return -1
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
	if width <= 0 {
		return ""
	}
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
		onCh, offCh = "=", "."
	}
	return theme.Cyan.Render(strings.Repeat(onCh, filled)) + theme.Track.Render(strings.Repeat(offCh, width-filled))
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
		// Render prefix in baseStyle and arrow in Subtle so the emerald new version pops.
		out.WriteString(baseStyle.Render(rest[:idx]))
		out.WriteString(theme.Subtle.Render(arrow))
		after := rest[idx+len(arrow):]
		end := strings.IndexAny(after, ", \t)")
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

// EmitOSCProgress emits an OSC 9;4 native terminal progress bar (state: 0=clear, 1=normal, 2=error, 4=paused).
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
// Refuses any URL containing control/escape bytes or non-http/file schemes to prevent OSC 8 breakout.
func OSCLink(rawURL, label string, mode RenderMode) string {
	cleanLabel := StripTerminalControl(label)
	if mode != ModeColor || rawURL == "" || !SupportsOSC() || !utf8.ValidString(rawURL) {
		return cleanLabel
	}
	for _, r := range rawURL {
		if r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || state.IsUnsafeBidiOrLineSep(r) {
			return cleanLabel
		}
	}
	low := strings.ToLower(rawURL)
	if !strings.HasPrefix(low, "file://") && !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "http://") {
		return cleanLabel
	}
	return fmt.Sprintf("\x1b]8;;%s\x1b\\%s\x1b]8;;\x1b\\", rawURL, cleanLabel)
}

// OSCHTTPSLink wraps text in an OSC 8 hyperlink ONLY when rawURL passes strict public HTTPS validation
// (blocking file://, http://, credentials, loopback/private/NAT64 IPs, and C1/Bidi controls).
func OSCHTTPSLink(rawURL, label string, mode RenderMode) string {
	safe, ok := state.ValidatePublicHTTPSURL(rawURL)
	if !ok {
		return StripTerminalControl(label)
	}
	return OSCLink(safe, label, mode)
}

// ClipRunes truncates plain text cleanly to maxW display cells.
func ClipRunes(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	ell := "…"
	if ascii {
		ell = "~"
	}
	ellW := lipgloss.Width(ell)
	if maxW < ellW {
		return ""
	}
	if maxW == ellW {
		return ell
	}
	var b strings.Builder
	curW := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if curW+rw > maxW-ellW {
			break
		}
		b.WriteRune(r)
		curW += rw
	}
	b.WriteString(ell)
	return b.String()
}

// PadRightRunes clips or right-pads plain text to exact display cell width.
func PadRightRunes(s string, width int, ascii bool) string {
	c := ClipRunes(s, width, ascii)
	w := lipgloss.Width(c)
	if w < width {
		return c + strings.Repeat(" ", width-w)
	}
	return c
}

// PadRightStyled clips or right-pads an already ANSI-styled string to exact display width.
func PadRightStyled(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(s)
	if w > width {
		return ansi.Truncate(s, width, "")
	}
	if w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

// TruncateStyled clips an ANSI-styled string cleanly to maxW display cells with ellipsis.
func TruncateStyled(s string, maxW int, ascii bool) string {
	if maxW <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	ell := "…"
	if ascii {
		ell = "~"
	}
	if maxW <= lipgloss.Width(ell) {
		return ansi.Truncate(s, maxW, "")
	}
	return ansi.Truncate(s, maxW, ell)
}

// FitLineLeftRight places left and right styled segments on one line of exact width.
func FitLineLeftRight(left, right string, width int) string {
	lw := lipgloss.Width(left)
	rw := lipgloss.Width(right)
	gap := width - lw - rw
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right
}
