package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type providersFilterMode int

const (
	providersFilterAll providersFilterMode = iota
	providersFilterActive
	providersFilterDormant
	providersFilterDisabled
)

func (f providersFilterMode) label() string {
	switch f {
	case providersFilterActive:
		return "active"
	case providersFilterDormant:
		return "dormant"
	case providersFilterDisabled:
		return "disabled"
	default:
		return "all"
	}
}

// ProvidersLoadedMsg delivers async-loaded ProviderRow items to ProvidersOverlay.
type ProvidersLoadedMsg struct {
	Rows []ProviderRow
}

// LoadProvidersCmd fetches ProviderRow slices asynchronously for the read-only Providers overlay.
func LoadProvidersCmd(loadFn func() []ProviderRow) tea.Cmd {
	if loadFn == nil {
		return nil
	}
	return func() tea.Msg {
		return ProvidersLoadedMsg{Rows: loadFn()}
	}
}

// ProvidersOverlay is a self-contained read-only directory modal displaying all macup providers
// (active, dormant, disabled) with live / search and f filter cycling.
type ProvidersOverlay struct {
	theme     Theme
	rows      []ProviderRow
	loading   bool
	filter    providersFilterMode
	searching bool
	searchIn  textinput.Model
	query     string
	cursor    int
	scroll    int
}

// NewProvidersOverlay creates a read-only ProvidersOverlay initialized with rows or loading state.
func NewProvidersOverlay(rows []ProviderRow, loading bool, theme Theme) ProvidersOverlay {
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "filter providers by name, lane, or tier…"
	ti.CharLimit = 64
	if theme.IsASCII() {
		ti.Placeholder = "filter providers..."
	}
	return ProvidersOverlay{
		theme:    theme,
		rows:     append([]ProviderRow(nil), rows...),
		loading:  loading,
		searchIn: ti,
	}
}

// SetRows populates rows after an async LoadProvidersCmd completes.
func (o *ProvidersOverlay) SetRows(rows []ProviderRow) {
	o.loading = false
	o.rows = append([]ProviderRow(nil), rows...)
	o.clampCursor(o.listHeight(24, o.theme))
}

// FilterLabel returns the active filter label ("all", "active", "dormant", "disabled").
func (o ProvidersOverlay) FilterLabel() string { return o.filter.label() }

// Searching reports whether the live search input currently has focus.
func (o ProvidersOverlay) Searching() bool { return o.searching }

// Query returns the active filter query string.
func (o ProvidersOverlay) Query() string { return o.query }

// Counts tallies active, dormant, and disabled providers across all loaded rows.
func (o ProvidersOverlay) Counts() (active, dormant, disabled int) {
	for _, r := range o.rows {
		switch {
		case r.Disabled:
			disabled++
		case r.Active:
			active++
		default:
			dormant++
		}
	}
	return active, dormant, disabled
}

// FilteredRows returns the rows matching the current filter mode and search query.
func (o ProvidersOverlay) FilteredRows() []ProviderRow {
	q := strings.ToLower(strings.TrimSpace(o.query))
	out := make([]ProviderRow, 0, len(o.rows))
	for _, r := range o.rows {
		switch o.filter {
		case providersFilterActive:
			if !r.Active || r.Disabled {
				continue
			}
		case providersFilterDormant:
			if r.Active || r.Disabled {
				continue
			}
		case providersFilterDisabled:
			if !r.Disabled {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(r.ID + " " + r.Name + " " + r.ShortName + " " + string(r.Lane) + " " + r.Autonomy.String() + " " + r.DisabledReason)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (o *ProvidersOverlay) clampCursor(viewRows int) {
	n := len(o.FilteredRows())
	if n == 0 {
		o.cursor = 0
		o.scroll = 0
		return
	}
	if o.cursor >= n {
		o.cursor = n - 1
	}
	if o.cursor < 0 {
		o.cursor = 0
	}
	o.scroll = clampScroll(keepCursorVisible(o.cursor, o.scroll, maxInt(1, viewRows)), n, maxInt(1, viewRows))
}

func (o ProvidersOverlay) listHeight(bodyH int, theme Theme) int {
	viewH := maxInt(6, bodyH-CardChromeRows(theme))
	if len(o.FilteredRows()) > 0 && viewH >= 10 {
		return maxInt(1, viewH-5)
	}
	return maxInt(1, viewH-3)
}

// HandleKey processes keyboard input for the read-only ProvidersOverlay.
// Returns closed=true when the user dismisses the modal.
func (o *ProvidersOverlay) HandleKey(msg tea.KeyMsg, bodyH ...int) (closed bool) {
	key := msg.String()
	if o.searching {
		switch key {
		case "esc", "ctrl+c":
			o.searching = false
			o.query = ""
			o.searchIn.SetValue("")
			o.searchIn.Blur()
			o.cursor = 0
			o.scroll = 0
		case "enter":
			o.searching = false
			o.query = o.searchIn.Value()
			o.searchIn.Blur()
			o.cursor = 0
			o.scroll = 0
		default:
			o.searchIn, _ = o.searchIn.Update(msg)
			o.query = o.searchIn.Value()
			o.cursor = 0
			o.scroll = 0
		}
		return false
	}

	bh := 24
	if len(bodyH) > 0 && bodyH[0] > 0 {
		bh = bodyH[0]
	}
	listH := o.listHeight(bh, o.theme)
	rows := o.FilteredRows()
	if moveCursor(&o.cursor, len(rows), key) {
		o.scroll = keepCursorVisible(o.cursor, o.scroll, listH)
		return false
	}
	switch key {
	case "q", "ctrl+c":
		return true
	case "esc":
		if o.query != "" {
			o.query = ""
			o.searchIn.SetValue("")
			o.cursor = 0
			o.scroll = 0
			return false
		}
		return true
	case "/":
		o.searching = true
		o.searchIn.Focus()
	case "f", "F":
		o.filter = (o.filter + 1) % 4
		o.cursor = 0
		o.scroll = 0
	}
	return false
}

// Render renders the centered read-only Providers directory modal card.
func (o ProvidersOverlay) Render(w, bodyH int, theme Theme) string {
	ascii := theme.IsASCII()
	ic := theme.Icons
	mw := w
	if w >= 86 {
		mw = minInt(92, w-6)
	}
	iw := CardInnerWidth(mw, theme)
	viewH := maxInt(6, bodyH-CardChromeRows(theme))

	activeN, dormantN, disabledN := o.Counts()
	meta := fmt.Sprintf("%d active · %d dormant · %d disabled", activeN, dormantN, disabledN)
	if o.loading {
		body := []string{
			"",
			"  " + theme.Cyan.Render(SanitizeText("Loading providers directory…", ascii)),
		}
		return centerOverlayCard(RenderTitledCard(IconPrefix(ic.TabSteps, "Providers Directory"), "loading", body, mw, minInt(viewH, 8), theme.BorderFocus, theme.BorderFocusC, theme), w, mw, bodyH)
	}

	rows := o.FilteredRows()
	cur := o.cursor
	if cur >= len(rows) && len(rows) > 0 {
		cur = len(rows) - 1
	}

	var lines []string
	// Toolbar line: filter badge + search input/query.
	fPill := "[" + o.filter.label() + "]"
	if theme.Mode == ModeColor {
		fPill = theme.RenderPill(o.filter.label(), theme.PillTag)
	}
	leftTool := theme.Dim.Render(IconPrefix(ic.Filter, "Filter:")) + " " + fPill
	rightTool := theme.Subtle.Render(SanitizeText(fmt.Sprintf("%d/%d shown · read-only", len(rows), len(o.rows)), ascii))
	if o.searching {
		leftTool = o.searchIn.View()
	} else if o.query != "" {
		leftTool += "  " + theme.Yellow.Render(SanitizeText(fmt.Sprintf("/ %q", o.query), ascii))
	}
	lines = append(lines, FitLineLeftRight(leftTool, rightTool, iw))
	lines = append(lines, RenderHairline(theme, iw))

	// Responsive columns: STATUS, PROVIDER, LANE (when iw >= 62), AUTONOMY.
	stW := 9
	laneW := 10
	autoW := 16
	showLane := iw >= 62
	var nameW int
	var hdr string
	if showLane {
		nameW = maxInt(14, iw-2-stW-laneW-autoW-6)
		hdr = "  " + PadRightRunes("STATUS", stW, ascii) + "  " +
			PadRightRunes("PROVIDER", nameW, ascii) + "  " +
			PadRightRunes("LANE", laneW, ascii) + "  " +
			PadRightRunes("AUTONOMY", autoW, ascii)
	} else {
		nameW = maxInt(14, iw-2-stW-autoW-4)
		hdr = "  " + PadRightRunes("STATUS", stW, ascii) + "  " +
			PadRightRunes("PROVIDER", nameW, ascii) + "  " +
			PadRightRunes("AUTONOMY", autoW, ascii)
	}
	lines = append(lines, theme.Subtle.Render(ClipRunes(hdr, iw, ascii)))

	// Reserve 2 lines at bottom for inspector strip when rows > 0 and viewH >= 10.
	showInspector := len(rows) > 0 && viewH >= 10
	listH := o.listHeight(bodyH, theme)

	var rowLines []string
	for i, r := range rows {
		sel := i == cur
		stTxt, stSty := "dormant", theme.Dim
		switch {
		case r.Disabled:
			stTxt, stSty = "disabled", theme.Red
		case r.Active:
			stTxt, stSty = "active", theme.Green
		}
		name := fallbackStr(r.Name, fallbackStr(r.ShortName, r.ID))
		lane := fallbackStr(string(r.Lane), "—")
		auto := r.Autonomy.String()
		var core string
		if showLane {
			core = fmt.Sprintf("%s  %s  %s  %s",
				stSty.Render(PadRightRunes(stTxt, stW, ascii)),
				theme.Bold.Render(PadRightRunes(SanitizeText(name, ascii), nameW, ascii)),
				theme.Dim.Render(PadRightRunes(SanitizeText(lane, ascii), laneW, ascii)),
				theme.Subtle.Render(PadRightRunes(SanitizeText(auto, ascii), autoW, ascii)),
			)
		} else {
			core = fmt.Sprintf("%s  %s  %s",
				stSty.Render(PadRightRunes(stTxt, stW, ascii)),
				theme.Bold.Render(PadRightRunes(SanitizeText(name, ascii), nameW, ascii)),
				theme.Subtle.Render(PadRightRunes(SanitizeText(auto, ascii), autoW, ascii)),
			)
		}
		if sel {
			rowLines = append(rowLines, theme.RenderHighlightRow(iw, true, core))
		} else {
			rowLines = append(rowLines, "  "+core)
		}
	}
	if len(rowLines) == 0 {
		hint := "Press [f] to cycle filters."
		if o.query != "" && o.filter != providersFilterAll {
			hint = "Press [Esc] to clear search or [f] to cycle filters."
		} else if o.query != "" {
			hint = "Press [Esc] to clear search."
		}
		rowLines = append(rowLines,
			theme.Dim.Render("  No providers match the current filter."),
			theme.Subtle.Render("  "+ClipRunes(SanitizeText(hint, ascii), maxInt(12, iw-2), ascii)),
		)
	}

	scroll := clampScroll(keepCursorVisible(cur, o.scroll, listH), len(rowLines), listH)
	lines = append(lines, slicePlain(rowLines, scroll, listH)...)

	if showInspector && cur >= 0 && cur < len(rows) {
		sel := rows[cur]
		lines = append(lines, RenderHairline(theme, iw))
		left := theme.Subtle.Render("ID: ") + theme.Dim.Render(SanitizeText(sel.ID, ascii))
		hintAvail := maxInt(16, iw-lipgloss.Width(left)-3)
		right := theme.Subtle.Render(ClipRunes(SanitizeText("Read-only · close to pick steps or open Settings", ascii), hintAvail, ascii))
		if sel.Disabled && sel.DisabledReason != "" {
			right = theme.Red.Render(ClipRunes(SanitizeText("Reason: "+sel.DisabledReason, ascii), hintAvail, ascii))
		}
		lines = append(lines, FitLineLeftRight(left, right, iw))
	}

	meta = prependScrollRange(SanitizeText(meta, ascii), scroll, listH, len(rowLines), theme)
	card := RenderTitledCard(IconPrefix(ic.TabSteps, "Providers Directory"), meta, lines, mw, viewH, theme.BorderFocus, theme.BorderFocusC, theme)
	return centerOverlayCard(card, w, mw, bodyH)
}

// RenderFooter renders the context-aware bottom keycap footer for ProvidersOverlay.
func (o ProvidersOverlay) RenderFooter(theme Theme, w int) string {
	kh := func(k, l string) string { return theme.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return theme.RenderKeyHint(k, l, true) }
	if o.searching {
		right := kh("Esc", "clear")
		left := FitKeyHints([]string{kha("Enter", "apply"), kh("type", "search providers")}, maxInt(16, w-lipgloss.Width(right)-3))
		return RenderShellFooter(theme, left, right, w)
	}
	right := kh("Esc", "close")
	if o.query != "" {
		right = kh("Esc", "clear")
	}
	left := FitKeyHints([]string{
		kh("↑/↓", "nav"),
		kh("f", "filter: "+o.filter.label()),
		kh("/", "search"),
	}, maxInt(16, w-lipgloss.Width(right)-3))
	return RenderShellFooter(theme, left, right, w)
}

func centerOverlayCard(card string, w, mw, bodyH int) string {
	cardLines := strings.Split(card, "\n")
	padLeft := ""
	if mw < w {
		padLeft = strings.Repeat(" ", (w-mw)/2)
	}
	topPad := 0
	if len(cardLines) < bodyH {
		topPad = (bodyH - len(cardLines)) / 2
		if topPad > 3 {
			topPad = 2
		}
	}
	var out []string
	for i := 0; i < topPad; i++ {
		out = append(out, "")
	}
	for _, cl := range cardLines {
		if len(out) >= bodyH {
			break
		}
		out = append(out, padLeft+cl)
	}
	return padToHeight(strings.Join(out, "\n"), bodyH)
}
