package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// HitBox identifies a clickable region in 0-indexed coordinates relative to its container.
type HitBox struct {
	ID string
	X  int
	Y  int
	W  int
	H  int
}

// ModalRect records the bounding box and clickable hitboxes of a composited floating modal.
type ModalRect struct {
	X        int
	Y        int
	W        int
	H        int
	HitBoxes []HitBox
}

// Contains reports whether (x, y) lies inside the modal bounding rectangle.
func (r ModalRect) Contains(x, y int) bool {
	if r.W <= 0 || r.H <= 0 {
		return false
	}
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// HitTest returns the matching HitBox ID (if any) and whether (x, y) lies inside the modal.
func (r ModalRect) HitTest(x, y int) (id string, inside bool) {
	if !r.Contains(x, y) {
		return "", false
	}
	for _, hb := range r.HitBoxes {
		if hb.W > 0 && hb.H > 0 && x >= hb.X && x < hb.X+hb.W && y >= hb.Y && y < hb.Y+hb.H {
			return hb.ID, true
		}
	}
	return "", true
}

// DimBackdrop strips existing ANSI styling from every line of bg and renders it with style
// (or pure 7-bit ASCII without ANSI escapes when ascii == true).
func DimBackdrop(bg string, style lipgloss.Style, ascii bool) string {
	if bg == "" {
		return ""
	}
	lines := strings.Split(bg, "\n")
	for i, ln := range lines {
		plain := strings.ToValidUTF8(ansi.Strip(ln), "")
		if ascii {
			lines[i] = SanitizeText(plain, true)
		} else if plain != "" {
			lines[i] = style.Render(plain)
		} else {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

// CompositeModal dims bg with scrim and splices fg centered within a (width x height) viewport.
// It strips ANSI from the backdrop before slicing with ansi.Cut, guarantees exact visual width == width
// on every row (zero W+1 wrapping), inserts a 1-cell clean blank moat when space allows, and returns
// the composited frame along with the modal's bounding ModalRect.
func CompositeModal(bg, fg string, width, height int, scrim lipgloss.Style, ascii bool) (string, ModalRect) {
	return compositeModalWithHits(bg, fg, nil, width, height, scrim, ascii)
}

func compositeModalWithHits(bg, fg string, hits []HitBox, width, height int, scrim lipgloss.Style, ascii bool) (string, ModalRect) {
	fgLines := strings.Split(fg, "\n")
	fgW := maxVisualWidth(fgLines)
	if width <= 0 {
		width = maxInt(maxVisualWidth(strings.Split(bg, "\n")), fgW)
		if width < 1 {
			width = 1
		}
	}
	if height <= 0 {
		height = maxInt(strings.Count(bg, "\n")+1, len(fgLines))
		if height < 1 {
			height = 1
		}
	}
	if fgW > width {
		fgW = width
	}
	if len(fgLines) > height {
		fgLines = fgLines[:height]
	}
	x := (width - fgW) / 2
	y := (height - len(fgLines)) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	out, rect := compositeAt(bg, fgLines, width, height, x, y, fgW, scrim, ascii)
	if len(hits) > 0 {
		shifted := make([]HitBox, len(hits))
		for i, hb := range hits {
			hb.X += rect.X
			hb.Y += rect.Y
			shifted[i] = hb
		}
		rect.HitBoxes = shifted
	}
	return out, rect
}

// extractOverlayBox extracts the non-empty bounding box of a pre-padded Layer-1 overlay string
// while preserving its exact (x, y) placement so existing overlay mouse coordinate math stays intact.
func extractOverlayBox(ovBody string) (lines []string, x, y, w, h int) {
	raw := strings.Split(ovBody, "\n")
	top, bot := -1, -1
	for i, ln := range raw {
		if strings.TrimSpace(ansi.Strip(ln)) != "" {
			if top < 0 {
				top = i
			}
			bot = i
		}
	}
	if top < 0 {
		return nil, 0, 0, 0, 0
	}
	slice := raw[top : bot+1]
	minLead := -1
	for _, ln := range slice {
		if strings.TrimSpace(ansi.Strip(ln)) == "" {
			continue
		}
		lead := 0
		for lead < len(ln) && ln[lead] == ' ' {
			lead++
		}
		if minLead < 0 || lead < minLead {
			minLead = lead
		}
	}
	if minLead < 0 {
		minLead = 0
	}
	trimmed := make([]string, len(slice))
	maxW := 0
	for i, ln := range slice {
		if len(ln) >= minLead && allSpaces(ln[:minLead]) {
			trimmed[i] = ln[minLead:]
		} else {
			trimmed[i] = ln
		}
		if lw := lipgloss.Width(trimmed[i]); lw > maxW {
			maxW = lw
		}
	}
	return trimmed, minLead, top, maxW, len(trimmed)
}

func allSpaces(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != ' ' {
			return false
		}
	}
	return true
}

// compositeOverlayInBody composites a Layer-1 overlay (rendered by renderActiveOverlay)
// into the dimmed tab body at its exact extracted (x, y) box.
func compositeOverlayInBody(bgBody, ovBody string, width, bodyH int, scrim lipgloss.Style, ascii bool) (string, ModalRect) {
	fgLines, x, y, fgW, _ := extractOverlayBox(ovBody)
	if len(fgLines) == 0 || fgW <= 0 {
		return DimBackdrop(bgBody, scrim, ascii), ModalRect{}
	}
	if x+fgW > width {
		if fgW >= width {
			x = 0
			fgW = width
		} else {
			x = maxInt(0, width-fgW)
		}
	}
	if y >= bodyH {
		y = 0
	}
	if y+len(fgLines) > bodyH {
		fgLines = fgLines[:bodyH-y]
	}
	return compositeAt(bgBody, fgLines, width, bodyH, x, y, fgW, scrim, ascii)
}

func compositeAt(bg string, fgLines []string, width, height, x, y, fgW int, scrim lipgloss.Style, ascii bool) (string, ModalRect) {
	bgLines := strings.Split(bg, "\n")
	if len(bgLines) < height {
		extra := make([]string, height-len(bgLines))
		bgLines = append(bgLines, extra...)
	} else if len(bgLines) > height {
		bgLines = bgLines[:height]
	}

	fgH := len(fgLines)
	if y+fgH > height {
		fgH = maxInt(0, height-y)
		fgLines = fgLines[:fgH]
	}
	if fgW > width {
		fgW = width
	}
	if x+fgW > width {
		x = maxInt(0, width-fgW)
	}

	moat := 0
	if width >= 64 && x >= 1 && x+fgW < width {
		moat = 1
	}
	leftW := x - moat
	rightStart := x + fgW + moat
	rightW := width - rightStart
	if rightW < 0 {
		rightW = 0
	}

	out := make([]string, height)
	for row := 0; row < height; row++ {
		stripped := strings.ToValidUTF8(ansi.Strip(bgLines[row]), "")
		if ascii {
			stripped = SanitizeText(stripped, true)
		}
		if row < y || row >= y+fgH {
			full := padPlainExact(stripped, width)
			if ascii {
				out[row] = full
			} else {
				out[row] = scrim.Render(full)
			}
			continue
		}

		leftPlain := padPlainExact(stripped, leftW)
		rightPlain := cutPlainExact(stripped, rightStart, rightW)

		fgLine := strings.ToValidUTF8(fgLines[row-y], "")
		if ascii {
			fgLine = SanitizeText(fgLine, true)
		}
		fgFit := padStyledExact(fgLine, fgW)

		if ascii {
			var sb strings.Builder
			sb.WriteString(leftPlain)
			if moat > 0 {
				sb.WriteByte(' ')
			}
			sb.WriteString(fgFit)
			if moat > 0 {
				sb.WriteByte(' ')
			}
			sb.WriteString(rightPlain)
			out[row] = sb.String()
			continue
		}

		var sb strings.Builder
		if leftW > 0 {
			sb.WriteString(scrim.Render(leftPlain))
		}
		if moat > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(fgFit)
		sb.WriteString("\x1b[0m")
		if moat > 0 {
			sb.WriteByte(' ')
		}
		if rightW > 0 {
			sb.WriteString(scrim.Render(rightPlain))
		}
		out[row] = sb.String()
	}

	return strings.Join(out, "\n"), ModalRect{
		X: x,
		Y: y,
		W: fgW,
		H: fgH,
	}
}

func maxVisualWidth(lines []string) int {
	maxW := 0
	for _, ln := range lines {
		if w := lipgloss.Width(ln); w > maxW {
			maxW = w
		}
	}
	return maxW
}

func padPlainExact(s string, targetW int) string {
	if targetW <= 0 {
		return ""
	}
	cut := ansi.Cut(s, 0, targetW)
	if w := lipgloss.Width(cut); w < targetW {
		return cut + strings.Repeat(" ", targetW-w)
	}
	return cut
}

func cutPlainExact(s string, startCol, targetW int) string {
	if targetW <= 0 {
		return ""
	}
	cut := ansi.Cut(s, startCol, startCol+targetW)
	if lipgloss.Width(cut) > targetW {
		cut = ansi.Cut(cut, 0, targetW)
	}
	if w := lipgloss.Width(cut); w < targetW {
		return cut + strings.Repeat(" ", targetW-w)
	}
	return cut
}

func padStyledExact(s string, targetW int) string {
	if targetW <= 0 {
		return ""
	}
	if lipgloss.Width(s) > targetW {
		s = ansi.Truncate(s, targetW, "")
	}
	if w := lipgloss.Width(s); w < targetW {
		s += strings.Repeat(" ", targetW-w)
	}
	return s
}
