package ui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const notesFetchTimeout = 10 * time.Second

type notesModalState struct {
	reqID       int
	req         state.ReleaseNoteRequest
	loading     bool
	spinFrame   int
	cancel      context.CancelFunc
	result      state.ReleaseNoteResult
	scroll      int
	cachedW     int
	cachedVer   int
	cachedLines []string
}

type notesLoadedMsg struct {
	reqID  int
	result state.ReleaseNoteResult
}

type notesSpinTickMsg struct {
	reqID int
}

// selectedReleaseNoteRequest performs a pure O(1) in-memory check for the currently focused row
// on Tabs 2 (Changes), 3 (Attention), or 6 (Apps). Never performs filesystem or network I/O.
func (m ReportModel) selectedReleaseNoteRequest() (state.ReleaseNoteRequest, bool) {
	if m.actions.FetchReleaseNotes == nil {
		return state.ReleaseNoteRequest{}, false
	}
	var req state.ReleaseNoteRequest
	switch m.activeTab {
	case tabChanges:
		if m.digest.TotalChanges == 0 || m.chgCursor < 0 || m.chgCursor >= len(m.chgRows) {
			return state.ReleaseNoteRequest{}, false
		}
		r := m.chgRows[m.chgCursor]
		if r.isGroup || strings.TrimSpace(r.change.Name) == "" {
			return state.ReleaseNoteRequest{}, false
		}
		kind := changeKindForGroup(r.group)
		if kind == "" {
			return state.ReleaseNoteRequest{}, false
		}
		req = state.ReleaseNoteRequest{
			Kind:         kind,
			Name:         r.change.Name,
			DisplayName:  r.change.Name,
			Group:        r.group,
			OldVersion:   r.change.Old,
			NewVersion:   r.change.New,
			SourceTab:    "changes",
			SecurityCVEs: append([]string(nil), r.change.FixedCVEs...),
		}

	case tabAttention:
		items := m.visibleAttentionItems()
		if m.attnCursor < 0 || m.attnCursor >= len(items) {
			return state.ReleaseNoteRequest{}, false
		}
		it := items[m.attnCursor]
		switch it.Kind {
		case AttnDeferred, AttnSecurity:
			pkg := fallbackStr(it.PackageName, it.HomebrewCask)
			if pkg == "" {
				return state.ReleaseNoteRequest{}, false
			}
			req = state.ReleaseNoteRequest{
				Kind:         fallbackStr(it.PackageKind, "cask"),
				Name:         pkg,
				DisplayName:  fallbackStr(it.AppName, pkg),
				OldVersion:   it.OldVer,
				NewVersion:   it.NewVer,
				HomebrewCask: it.HomebrewCask,
				AppPath:      it.AppPath,
				SourceTab:    "attention",
				SecurityCVEs: append([]string(nil), it.SecurityCVEs...),
				SecurityKEV:  it.HasKEV,
			}
		case AttnSparkle:
			if it.HomebrewCask == "" && it.FeedURL == "" && it.ReleaseNotesURL == "" && it.DownloadURL == "" && it.AppPath == "" {
				return state.ReleaseNoteRequest{}, false
			}
			req = state.ReleaseNoteRequest{
				Kind:            "app",
				Name:            fallbackStr(it.AppName, it.PackageName),
				DisplayName:     fallbackStr(it.AppName, it.PackageName),
				OldVersion:      it.OldVer,
				NewVersion:      it.NewVer,
				HomebrewCask:    it.HomebrewCask,
				FeedURL:         it.FeedURL,
				ReleaseNotesURL: it.ReleaseNotesURL,
				DownloadURL:     it.DownloadURL,
				AppPath:         it.AppPath,
				SourceTab:       "attention",
			}
		default:
			return state.ReleaseNoteRequest{}, false
		}

	case tabApps:
		apps := m.filteredApps()
		if m.appsLoading || m.appsCursor < 0 || m.appsCursor >= len(apps) {
			return state.ReleaseNoteRequest{}, false
		}
		a := apps[m.appsCursor]
		isElectron := strings.EqualFold(strings.TrimSpace(a.UpdateSource), "electron")
		if a.HomebrewCask == "" && a.FeedURL == "" && a.ReleaseNotesURL == "" && a.DownloadURL == "" && !isElectron {
			return state.ReleaseNoteRequest{}, false
		}
		req = state.ReleaseNoteRequest{
			Kind:            "app",
			Name:            a.Name,
			DisplayName:     a.Name,
			OldVersion:      a.Version,
			NewVersion:      a.Latest,
			HomebrewCask:    a.HomebrewCask,
			FeedURL:         a.FeedURL,
			ReleaseNotesURL: a.ReleaseNotesURL,
			DownloadURL:     a.DownloadURL,
			AppPath:         a.Path,
			SourceTab:       "apps",
		}

	default:
		return state.ReleaseNoteRequest{}, false
	}

	if m.actions.HasReleaseNotesTarget != nil && !m.actions.HasReleaseNotesTarget(req) {
		return state.ReleaseNoteRequest{}, false
	}
	return req, true
}

func (m ReportModel) canOpenReleaseNotes() bool {
	_, ok := m.selectedReleaseNoteRequest()
	return ok
}

func (m *ReportModel) openSelectedReleaseNotes() tea.Cmd {
	req, ok := m.selectedReleaseNoteRequest()
	if !ok {
		return nil
	}
	return m.openNotesModal(req)
}

func (m *ReportModel) openNotesModal(req state.ReleaseNoteRequest) tea.Cmd {
	if m.notes.cancel != nil {
		m.notes.cancel()
		m.notes.cancel = nil
	}
	m.notes.reqID++
	reqID := m.notes.reqID

	// Deep-copy slice fields before capturing inside the async tea.Cmd goroutine.
	reqCopy := req
	reqCopy.SecurityCVEs = append([]string(nil), req.SecurityCVEs...)

	ctx, cancel := context.WithTimeout(context.Background(), notesFetchTimeout)
	m.setOverlay(overlayNotes)
	m.notes.req = reqCopy
	m.notes.loading = true
	m.notes.spinFrame = 0
	m.notes.cancel = cancel
	m.notes.result = state.ReleaseNoteResult{}
	m.notes.scroll = 0
	m.notes.cachedLines = nil
	m.notes.cachedVer++

	fetchFn := m.actions.FetchReleaseNotes
	fetchCmd := func() tea.Msg {
		defer cancel()
		if fetchFn == nil {
			return notesLoadedMsg{
				reqID:  reqID,
				result: state.ReleaseNoteResult{Status: state.NotesStatusError, Err: "release notes fetcher unavailable"},
			}
		}
		return notesLoadedMsg{reqID: reqID, result: fetchFn(ctx, reqCopy)}
	}
	return tea.Batch(fetchCmd, notesSpinTickCmd(reqID))
}

func notesSpinTickCmd(reqID int) tea.Cmd {
	return tea.Tick(110*time.Millisecond, func(time.Time) tea.Msg {
		return notesSpinTickMsg{reqID: reqID}
	})
}

func (m *ReportModel) resetNotesModalState() {
	if m.notes.cancel != nil {
		m.notes.cancel()
		m.notes.cancel = nil
	}
	m.notes.loading = false
	m.notes.scroll = 0
	m.notes.cachedLines = nil
}

func (m *ReportModel) closeNotesModal() {
	m.resetNotesModalState()
	if m.overlay == overlayNotes {
		m.overlay = overlayNone
	}
}

func (m ReportModel) notesBestURL() string {
	for _, cand := range []string{m.notes.result.ChangelogURL, m.notes.result.HomepageURL, m.notes.req.ReleaseNotesURL} {
		if safe, ok := state.ValidatePublicHTTPSURL(cand); ok {
			return safe
		}
	}
	return ""
}

func (m ReportModel) notesModalWidth(shellW int) int {
	if shellW > 112 {
		return 108
	}
	return shellW
}

func (m ReportModel) handleNotesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		m.closeNotesModal()
		m.quitting = true
		return m, tea.Quit
	}
	switch key {
	case "esc", "q", "n":
		m.closeNotesModal()
		return m, nil
	case "o":
		if !m.notes.loading {
			if safeURL := m.notesBestURL(); safeURL != "" {
				lbl := SanitizeText(fallbackStr(m.notes.req.DisplayName, m.notes.req.Name), true)
				return m, func() tea.Msg {
					return openNotesToast(safeURL, lbl, startOpenURL)
				}
			}
		}
		return m, nil
	case "y":
		if !m.notes.loading {
			if safeURL := m.notesBestURL(); safeURL != "" {
				return m, copyToClipboardCmd(safeURL, "✔ Copied release notes URL")
			}
		}
		return m, nil
	case "r":
		if !m.notes.loading && (m.notes.result.Status == state.NotesStatusOffline || m.notes.result.Status == state.NotesStatusError) {
			return m, m.openNotesModal(m.notes.req)
		}
		return m, nil
	}
	if !m.notes.loading {
		maxOff := m.notesMaxScroll()
		scrollOffset(&m.notes.scroll, maxOff, 8, key)
	}
	return m, nil
}

func startOpenURL(safeURL string) error {
	cmd := exec.Command("/usr/bin/open", "--", safeURL)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func openNotesToast(safeURL, lbl string, openFn func(string) error) toastMsg {
	if err := openFn(safeURL); err != nil {
		return toastMsg{text: "Failed to open release notes for " + lbl + ": " + SanitizeText(err.Error(), true), warn: true}
	}
	return toastMsg{text: "Opened release notes for " + lbl}
}

func (m ReportModel) handleNotesMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.notes.loading {
		return m, nil
	}
	if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown) {
		maxOff := m.notesMaxScroll()
		if msg.Button == tea.MouseButtonWheelUp {
			m.notes.scroll = maxInt(0, m.notes.scroll-3)
		} else {
			m.notes.scroll = minInt(maxOff, m.notes.scroll+3)
		}
	}
	return m, nil
}

func (m ReportModel) notesMaxScroll() int {
	w := m.notesModalWidth(ShellWidth(m.width))
	iw := CardInnerWidth(w, m.theme)
	viewH := maxInt(4, m.bodyHeight()-CardChromeRows(m.theme))
	lines := m.getNotesBodyLines(iw)
	return maxInt(0, len(lines)-viewH)
}

func (m *ReportModel) primeNotesCache() {
	if m.overlay != overlayNotes || m.notes.loading {
		return
	}
	iw := CardInnerWidth(m.notesModalWidth(ShellWidth(m.width)), m.theme)
	m.notes.cachedW = iw
	m.notes.cachedVer = m.notes.reqID
	m.notes.cachedLines = m.buildNotesBodyLines(iw)
}

func (m ReportModel) getNotesBodyLines(iw int) []string {
	if !m.notes.loading && m.notes.cachedLines != nil && m.notes.cachedW == iw && m.notes.cachedVer == m.notes.reqID {
		return m.notes.cachedLines
	}
	return m.buildNotesBodyLines(iw)
}

func (m ReportModel) buildNotesBodyLines(iw int) []string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	var lines []string

	// Optional pinned security callout header when the package carries CVEs/KEVs.
	if m.notes.req.SecurityKEV || len(m.notes.req.SecurityCVEs) > 0 {
		label := "CVE"
		sty := m.theme.RedBold
		if m.notes.req.SecurityKEV {
			label = "KEV"
		} else if m.notes.req.SourceTab == "changes" {
			label = "SECURITY FIX"
			sty = m.theme.GreenBold
		}
		detail := strings.Join(m.notes.req.SecurityCVEs[:minInt(3, len(m.notes.req.SecurityCVEs))], ", ")
		if len(m.notes.req.SecurityCVEs) > 3 {
			detail += fmt.Sprintf(" (+%d more)", len(m.notes.req.SecurityCVEs)-3)
		}
		banner := label
		if detail != "" {
			banner += ": " + detail
		}
		if m.notes.req.NewVersion != "" {
			banner += " · fixed in " + m.notes.req.NewVersion
		}
		lines = append(lines, sty.Render(ClipRunes(SanitizeText(IconPrefix(ic.Shield, banner), ascii), iw, ascii)))
		lines = append(lines, RenderHairline(m.theme, iw))
	}

	if m.notes.loading {
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		if ascii {
			frames = []string{"|", "/", "-", "\\"}
		}
		sp := frames[m.notes.spinFrame%len(frames)]
		target := fallbackStr(m.notes.req.DisplayName, m.notes.req.Name)
		ellipsis := "…"
		if ascii || m.theme.IconMode == IconASCII {
			ellipsis = "..."
		}
		lines = append(lines,
			"",
			"  "+m.theme.CyanBold.Render(sp)+"  "+m.theme.Bold.Render("Fetching release notes for "+ClipRunes(SanitizeText(target, ascii), maxInt(10, iw-32), ascii)+ellipsis),
			"",
			"  "+m.theme.Dim.Render("Checking Sparkle appcast / GitHub releases feed."),
		)
		return lines
	}

	res := m.notes.result
	if res.Status != state.NotesStatusOK || len(res.Entries) == 0 {
		title := "No inline release notes available"
		reason := fallbackStr(res.FallbackReason, "No structured changelog feed published for this package.")
		if res.Status == state.NotesStatusOffline {
			title = "Offline — could not fetch release notes"
			reason = fallbackStr(res.FallbackReason, "Check your network connection and press [r] to retry.")
		} else if res.Status == state.NotesStatusError {
			title = "Could not load release notes"
			reason = fallbackStr(res.Err, "Press [r] to retry or [o] to open in your browser.")
		}
		lines = append(lines, "", "  "+m.theme.YellowB.Render(ClipRunes(SanitizeText(title, ascii), maxInt(10, iw-2), ascii)), "")
		for _, wl := range wrapText(reason, maxInt(12, iw-2), ascii) {
			lines = append(lines, "  "+m.theme.Dim.Render(wl))
		}
		if safeURL := m.notesBestURL(); safeURL != "" {
			lbl := ClipRunes(SanitizeText(safeURL, ascii), maxInt(12, iw-10), ascii)
			lines = append(lines, "", "  "+m.theme.Subtle.Render("Link: ")+m.theme.Cyan.Render(OSCHTTPSLink(safeURL, lbl, m.theme.Mode)))
		}
		return lines
	}

	for idx, entry := range res.Entries {
		if idx > 0 {
			lines = append(lines, "", RenderHairline(m.theme, iw), "")
		}
		metaParts := []string{}
		if res.SourceLabel != "" {
			metaParts = append(metaParts, res.SourceLabel)
		}
		if entry.Tag != "" {
			metaParts = append(metaParts, entry.Tag)
		}
		if !entry.PublishedAt.IsZero() {
			metaParts = append(metaParts, formatRelativeAge(entry.PublishedAt))
		}
		if res.StaleOffline {
			metaParts = append(metaParts, "cached (offline)")
		} else if res.FromCache {
			metaParts = append(metaParts, "cached")
		}
		if len(metaParts) > 0 {
			lines = append(lines, m.theme.Subtle.Render(ClipRunes(SanitizeText(strings.Join(metaParts, " · "), ascii), iw, ascii)))
		}
		if entry.Title != "" && entry.Title != entry.Tag {
			lines = append(lines, m.theme.CardTitle.Render(ClipRunes(SanitizeText(entry.Title, ascii), iw, ascii)))
		}
		lines = append(lines, "")
		if strings.TrimSpace(entry.Body) == "" {
			lines = append(lines, m.theme.Dim.Render("(No release description provided for this tag.)"))
			continue
		}
		lines = append(lines, formatNotesMarkdownBody(entry.Body, iw, m.theme)...)
	}

	if res.Truncated {
		note := fmt.Sprintf("Showing latest %d releases — press [o] for full changelog", len(res.Entries))
		lines = append(lines, "", m.theme.Subtle.Render(ClipRunes(SanitizeText(note, ascii), iw, ascii)))
	}
	return lines
}

func formatNotesMarkdownBody(body string, iw int, theme Theme) []string {
	ascii := theme.IsASCII()
	bullet := "• "
	if ascii {
		bullet = "- "
	}
	var out []string
	inCode := false
	for _, rawLine := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trim, "```") {
			inCode = !inCode
			continue
		}
		if trim == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		if inCode {
			out = append(out, "  "+theme.Cyan.Render(ClipRunes(SanitizeText(rawLine, ascii), maxInt(10, iw-2), ascii)))
			continue
		}
		switch {
		case strings.HasPrefix(trim, "## "):
			hdr := strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(trim, "## ")))
			out = append(out, theme.LaneHdr.Render(ClipRunes(SanitizeText(hdr, ascii), iw, ascii)))
		case strings.HasPrefix(trim, "### "):
			hdr := strings.TrimSpace(strings.TrimPrefix(trim, "### "))
			out = append(out, theme.Bold.Render(ClipRunes(SanitizeText(hdr, ascii), iw, ascii)))
		case strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* "):
			txt := strings.TrimSpace(trim[2:])
			for wi, wl := range wrapText(txt, maxInt(12, iw-4), ascii) {
				if wi == 0 {
					out = append(out, "  "+theme.Subtle.Render(bullet)+wl)
				} else {
					out = append(out, "    "+wl)
				}
			}
		case strings.HasPrefix(trim, "> "):
			txt := strings.TrimSpace(trim[2:])
			for _, wl := range wrapText(txt, maxInt(12, iw-4), ascii) {
				out = append(out, "  "+theme.Dim.Render("| "+wl))
			}
		case trim == "---":
			out = append(out, RenderHairline(theme, maxInt(8, iw)))
		default:
			for _, wl := range wrapText(trim, maxInt(12, iw), ascii) {
				out = append(out, wl)
			}
		}
	}
	return out
}

func formatRelativeAge(ts time.Time) string {
	d := time.Since(ts)
	if d < 0 {
		return ts.Format("2006-01-02")
	}
	switch {
	case d < time.Hour:
		return "just now"
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return ts.Format("2006-01-02")
	}
}

func (m ReportModel) renderNotesOverlay(shellW, bodyH int) string {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	mw := m.notesModalWidth(shellW)
	iw := CardInnerWidth(mw, m.theme)
	viewH := maxInt(4, bodyH-CardChromeRows(m.theme))

	lines := m.getNotesBodyLines(iw)
	scroll := clampScroll(m.notes.scroll, len(lines), viewH)
	vis := slicePlain(lines, scroll, viewH)

	target := fallbackStr(m.notes.req.DisplayName, m.notes.req.Name)
	dash := " — "
	if ascii || m.theme.IconMode == IconASCII {
		dash = " - "
	}
	title := IconPrefix(ic.TabLogs, "Release Notes"+dash+ClipRunes(SanitizeText(target, ascii), maxInt(12, mw/2), ascii))

	verMeta := ""
	if m.notes.req.OldVersion != "" && m.notes.req.NewVersion != "" && m.notes.req.OldVersion != m.notes.req.NewVersion {
		verMeta = fmt.Sprintf("%s -> %s", m.notes.req.OldVersion, m.notes.req.NewVersion)
	} else if m.notes.req.NewVersion != "" {
		verMeta = m.notes.req.NewVersion
	}
	meta := SanitizeText(verMeta, ascii)
	if !m.notes.loading {
		meta = prependScrollRange(meta, scroll, viewH, len(lines), m.theme)
	} else {
		meta = "loading…"
		if ascii {
			meta = "loading..."
		}
	}

	bdrSty, bdrCol := m.theme.BorderFocus, m.theme.BorderFocusC
	if m.notes.req.SecurityKEV || (len(m.notes.req.SecurityCVEs) > 0 && m.notes.req.SourceTab != "changes") {
		bdrSty, bdrCol = m.theme.BorderDanger, m.theme.BorderDangC
	}
	compactCard := m.notes.loading || m.notes.result.Status != state.NotesStatusOK || len(m.notes.result.Entries) == 0
	cardMinH := viewH
	if compactCard {
		cardMinH = 0
	}
	card := RenderTitledCard(title, meta, vis, mw, cardMinH, bdrSty, bdrCol, m.theme)
	if compactCard {
		return centerOverlayCard(card, shellW, mw, bodyH)
	}
	if mw < shellW {
		pad := strings.Repeat(" ", (shellW-mw)/2)
		raw := strings.Split(card, "\n")
		for i := range raw {
			raw[i] = pad + raw[i]
		}
		card = strings.Join(raw, "\n")
	}
	return padToHeight(card, bodyH)
}

func (m ReportModel) renderNotesFooter(w int) string {
	kh := func(k, l string) string { return m.theme.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return m.theme.RenderKeyHint(k, l, true) }
	if m.notes.loading {
		return RenderShellFooter(m.theme, "", kh("Esc", "cancel"), w)
	}
	right := kh("Esc", "close")

	var hints []string
	if m.notesMaxScroll() > 0 {
		hints = append(hints, kh("↑/↓", "scroll"))
	}
	if m.notesBestURL() != "" {
		if m.notes.result.Status == state.NotesStatusFallback {
			hints = append(hints, kha("o", "open in browser"), kh("y", "copy url"))
		} else {
			hints = append(hints, kh("o", "open in browser"), kh("y", "copy url"))
		}
	}
	if m.notes.result.Status == state.NotesStatusOffline || m.notes.result.Status == state.NotesStatusError {
		hints = append(hints, kha("r", "retry"))
	}
	left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
	return RenderShellFooter(m.theme, left, right, w)
}
