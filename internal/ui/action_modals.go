package ui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	passwordBufCap = 256
	authBoxWidth   = 58
	authBoxHeight  = 10
)

// PasswordBuf holds a zeroable pre-allocated []byte password buffer so credentials never
// escape into immutable Go strings.
type PasswordBuf struct {
	buf []byte
}

// NewPasswordBuf allocates a 256-byte capacity password buffer.
func NewPasswordBuf() *PasswordBuf {
	return &PasswordBuf{buf: make([]byte, 0, passwordBufCap)}
}

func (p *PasswordBuf) ensureCap() {
	if cap(p.buf) == 0 {
		p.buf = make([]byte, 0, passwordBufCap)
	}
}

// HandleKey processes a Bubble Tea key event directly into the []byte buffer.
// Esc / Ctrl+C zeroes the entire backing array before returning cancelled=true.
func (p *PasswordBuf) HandleKey(msg tea.KeyMsg) (submitted, cancelled bool) {
	p.ensureCap()
	switch msg.Type {
	case tea.KeyEnter:
		return true, false
	case tea.KeyEsc, tea.KeyCtrlC:
		p.Clear()
		return false, true
	case tea.KeyCtrlU:
		p.Clear()
		return false, false
	case tea.KeyBackspace, tea.KeyCtrlH:
		if len(p.buf) > 0 {
			_, sz := utf8.DecodeLastRune(p.buf)
			if sz <= 0 {
				sz = 1
			}
			oldLen := len(p.buf)
			newLen := oldLen - sz
			clear(p.buf[newLen:oldLen])
			p.buf = p.buf[:newLen]
		}
		return false, false
	case tea.KeySpace:
		if len(p.buf)+1 <= cap(p.buf) {
			p.buf = append(p.buf, ' ')
		}
		return false, false
	case tea.KeyRunes:
		var tmp [utf8.UTFMax]byte
		for _, r := range msg.Runes {
			if r < 0x20 || r == 0x7f {
				continue
			}
			n := utf8.EncodeRune(tmp[:], r)
			if len(p.buf)+n > cap(p.buf) {
				break
			}
			p.buf = append(p.buf, tmp[:n]...)
		}
		clear(tmp[:])
		return false, false
	}
	return false, false
}

// TakeAndClear returns a fresh copy of the entered password bytes and zeroes the full backing array.
func (p *PasswordBuf) TakeAndClear() []byte {
	out := make([]byte, len(p.buf))
	copy(out, p.buf)
	p.Clear()
	return out
}

// Clear zeroes the entire backing array (buf[:cap(buf)]) and resets length to 0.
func (p *PasswordBuf) Clear() {
	if cap(p.buf) > 0 {
		full := p.buf[:cap(p.buf)]
		clear(full)
		p.buf = p.buf[:0]
	}
}

// Len returns the number of UTF-8 characters currently in the buffer without string conversion.
func (p *PasswordBuf) Len() int {
	if p == nil {
		return 0
	}
	return utf8.RuneCount(p.buf)
}

// MaskedDots returns a bullet/asterisk mask matching Len() without reading the password bytes.
func (p *PasswordBuf) MaskedDots(ascii bool) string {
	n := p.Len()
	if n <= 0 {
		return ""
	}
	if ascii {
		return strings.Repeat("*", n)
	}
	return strings.Repeat("•", n)
}

// AuthPromptMode identifies the inline authentication state inside RenderAuthBox.
type AuthPromptMode uint8

const (
	AuthTouchID AuthPromptMode = iota
	AuthPassword
	AuthVerifying
)

// AuthPromptReq describes the state to render inside the fixed 58x10 inline Auth box.
type AuthPromptReq struct {
	Mode      AuthPromptMode
	Reason    string
	Attempt   int
	ErrorText string
	HintText  string
	PhaseLive bool
}

// RenderAuthBox renders a fixed 58x10 administrator authentication box that morphs cleanly
// across Touch ID, Password, and Verifying states with zero layout jump.
func RenderAuthBox(req AuthPromptReq, pw *PasswordBuf, spinView string, theme Theme) (string, []HitBox) {
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(authBoxWidth, theme)

	sp := SanitizeText(strings.TrimSpace(spinView), ascii)
	if sp == "" || sp == "?" {
		sp = "⠋"
		if ascii {
			sp = "*"
		}
	}

	meta := "Touch ID"
	bdrS, bdrC := theme.BorderFocus, theme.BorderFocusC
	switch req.Mode {
	case AuthPassword:
		meta = "Password"
		if req.Attempt > 1 {
			meta = fmt.Sprintf("Attempt %d/3", req.Attempt)
			bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
		}
		if req.ErrorText != "" {
			bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
		}
	case AuthVerifying:
		meta = "Verifying"
	}

	reason := fallbackStr(strings.TrimSpace(req.Reason), "Administrator permission required")
	reasonLine := theme.Bold.Render(ClipRunes(SanitizeText(reason, ascii), iw, ascii))

	var primaryLine, statusLine string
	switch req.Mode {
	case AuthTouchID:
		msg := "Waiting for Touch ID…"
		guide := "Approve on your Mac (or click \"Use Password…\")"
		if ascii {
			msg = "Waiting for Touch ID..."
			guide = "Approve on your Mac (or use password fallback)"
		}
		primaryLine = theme.CyanBold.Render(sp) + "  " + theme.Bold.Render(ClipRunes(msg, iw-3, ascii))
		statusLine = theme.Dim.Render(ClipRunes(guide, iw, ascii))

	case AuthPassword:
		dots := ""
		if pw != nil {
			dots = pw.MaskedDots(ascii)
		}
		caret := "▎"
		if ascii {
			caret = "_"
		}
		maxDots := maxInt(8, iw-12)
		if lipgloss.Width(dots) > maxDots {
			ch := "•"
			if ascii {
				ch = "*"
			}
			dots = strings.Repeat(ch, maxDots)
		}
		primaryLine = theme.Label.Render("Password: ") + theme.HeroValue.Render(dots) + theme.CyanBold.Render(caret)
		switch {
		case strings.TrimSpace(req.ErrorText) != "":
			errTxt := SanitizeText(strings.TrimSpace(req.ErrorText), ascii)
			if theme.Mode != ModeColor && !strings.HasPrefix(errTxt, "! ") {
				errTxt = "! " + errTxt
			}
			statusLine = theme.Red.Render(ClipRunes(errTxt, iw, ascii))
		case strings.TrimSpace(req.HintText) != "":
			statusLine = theme.Yellow.Render(ClipRunes(SanitizeText(strings.TrimSpace(req.HintText), ascii), iw, ascii))
		case req.Attempt > 1:
			statusLine = theme.Yellow.Render(ClipRunes(fmt.Sprintf("Incorrect password — try again (attempt %d of 3)", req.Attempt), iw, ascii))
		default:
			statusLine = theme.Subtle.Render(ClipRunes("Enter your macOS login password (input is hidden)", iw, ascii))
		}

	case AuthVerifying:
		msg := "Verifying credentials…"
		guide := "Checking credentials with macOS…"
		if ascii {
			msg = "Verifying credentials..."
			guide = "Checking credentials with macOS..."
		}
		primaryLine = theme.CyanBold.Render(sp) + "  " + theme.Bold.Render(ClipRunes(msg, iw-3, ascii))
		statusLine = theme.Subtle.Render(ClipRunes(guide, iw, ascii))
	}

	cancelLbl := "Cancel"
	if req.PhaseLive {
		cancelLbl = "Continue without sudo"
	}

	var btns []modalBtnSpec
	if req.Mode == AuthPassword {
		btns = append(btns, modalBtnSpec{id: "auth:submit", key: "Enter", label: "Authenticate", accent: true})
	}
	btns = append(btns, modalBtnSpec{id: "auth:cancel", key: "Esc", label: cancelLbl, accent: false})

	footerLine, relHits := renderModalButtonBar(btns, iw, theme)

	// Build exact fixed height (authBoxHeight == 10) for both Color/Mono (4 chrome + 6 body) and ASCII (2 chrome + 8 body).
	var body []string
	footerBodyIdx := 5
	if ascii {
		body = []string{
			theme.Dim.Render(ClipRunes("Mode: "+meta, iw, true)),
			reasonLine,
			"",
			primaryLine,
			statusLine,
			"",
			RenderHairline(theme, iw),
			footerLine,
		}
		footerBodyIdx = 7
	} else {
		body = []string{
			reasonLine,
			"",
			primaryLine,
			statusLine,
			RenderHairline(theme, iw),
			footerLine,
		}
		footerBodyIdx = 5
	}

	title := IconPrefix(ic.Shield, "Administrator Authentication")
	card := RenderTitledCard(title, meta, body, authBoxWidth, len(body), bdrS, bdrC, theme)

	// Translate button HitBoxes into box coordinates (0-indexed relative to card top-left).
	padLeft := 1 + CardPadX(authBoxWidth, theme)
	footerY := CardHeaderRows(theme) + footerBodyIdx
	hits := make([]HitBox, 0, len(relHits))
	for _, hb := range relHits {
		hits = append(hits, HitBox{
			ID: hb.ID,
			X:  padLeft + hb.X,
			Y:  footerY,
			W:  hb.W,
			H:  1,
		})
	}
	return card, hits
}

type modalBtnSpec struct {
	id     string
	key    string
	label  string
	accent bool
}

func isRightAlignedSingleBtn(id string) bool {
	return strings.HasSuffix(id, ":cancel") || strings.HasSuffix(id, ":no") || strings.HasSuffix(id, ":close")
}

func renderModalButtonBar(btns []modalBtnSpec, iw int, theme Theme) (string, []HitBox) {
	if len(btns) == 0 {
		return "", nil
	}
	rendered := make([]string, len(btns))
	widths := make([]int, len(btns))
	for i, b := range btns {
		rendered[i] = theme.RenderKeyHint(b.key, b.label, b.accent)
		widths[i] = lipgloss.Width(rendered[i])
	}

	if len(btns) == 1 {
		seg := rendered[0]
		w := widths[0]
		if w > iw {
			seg = TruncateStyled(seg, maxInt(4, iw), theme.IsASCII())
			w = lipgloss.Width(seg)
		}
		if isRightAlignedSingleBtn(btns[0].id) && w < iw {
			gap := iw - w
			return strings.Repeat(" ", gap) + seg, []HitBox{{ID: btns[0].id, X: gap, Y: 0, W: w, H: 1}}
		}
		return seg, []HitBox{{ID: btns[0].id, X: 0, Y: 0, W: w, H: 1}}
	}

	tryLayout := func(indices []int, sep string) (string, []HitBox, bool) {
		n := len(indices)
		if n < 2 {
			return "", nil, false
		}
		leftParts := make([]string, n-1)
		lw := 0
		for i := 0; i < n-1; i++ {
			idx := indices[i]
			leftParts[i] = rendered[idx]
			if i > 0 {
				lw += len(sep)
			}
			lw += widths[idx]
		}
		rightIdx := indices[n-1]
		rw := widths[rightIdx]
		if lw+rw+len(sep) > iw {
			return "", nil, false
		}
		gap := iw - lw - rw
		line := strings.Join(leftParts, sep) + strings.Repeat(" ", gap) + rendered[rightIdx]
		hits := make([]HitBox, 0, n)
		x := 0
		for i := 0; i < n-1; i++ {
			idx := indices[i]
			hits = append(hits, HitBox{ID: btns[idx].id, X: x, Y: 0, W: widths[idx], H: 1})
			x += widths[idx] + len(sep)
		}
		hits = append(hits, HitBox{ID: btns[rightIdx].id, X: lw + gap, Y: 0, W: rw, H: 1})
		return line, hits, true
	}

	kept := make([]int, len(btns))
	for i := range btns {
		kept[i] = i
	}
	for {
		if line, hits, ok := tryLayout(kept, "  "); ok {
			return line, hits
		}
		if line, hits, ok := tryLayout(kept, " "); ok {
			return line, hits
		}
		if len(kept) <= 2 {
			break
		}
		// Drop middle optional buttons before ever dropping the rightmost Cancel/Close button.
		dropAt := len(kept) - 2
		kept = append(kept[:dropAt], kept[dropAt+1:]...)
	}

	// Even [primary, rightmost] exceeds iw: truncate primary if room permits, always preserving rightmost.
	lastIdx := len(btns) - 1
	rightSeg := rendered[lastIdx]
	rw := widths[lastIdx]
	if rw+5 <= iw {
		availLeft := iw - rw - 1
		leftSeg := TruncateStyled(rendered[0], availLeft, theme.IsASCII())
		lw := lipgloss.Width(leftSeg)
		gap := maxInt(1, iw-lw-rw)
		return leftSeg + strings.Repeat(" ", gap) + rightSeg, []HitBox{
			{ID: btns[0].id, X: 0, Y: 0, W: lw, H: 1},
			{ID: btns[lastIdx].id, X: lw + gap, Y: 0, W: rw, H: 1},
		}
	}
	if rw > iw {
		rightSeg = TruncateStyled(rightSeg, maxInt(4, iw), theme.IsASCII())
		rw = lipgloss.Width(rightSeg)
	}
	gap := maxInt(0, iw-rw)
	return strings.Repeat(" ", gap) + rightSeg, []HitBox{{ID: btns[lastIdx].id, X: gap, Y: 0, W: rw, H: 1}}
}

// RenderPromptModal renders any active confirmState as a centered floating popover card
// with self-contained clickable pills and returns both the rendered box and relative HitBoxes.
func RenderPromptModal(cs confirmState, theme Theme, w int) (string, []HitBox) {
	ascii := theme.IsASCII()
	ic := theme.Icons

	mw := 66
	if w < 68 {
		mw = maxInt(28, minInt(66, w))
	} else if mw > w-4 {
		mw = w - 4
	}
	iw := CardInnerWidth(mw, theme)
	padLeft := 1 + CardPadX(mw, theme)
	hdrRows := CardHeaderRows(theme)

	title := "Confirm Action"
	meta := ""
	bdrS, bdrC := theme.BorderFocus, theme.BorderFocusC
	var body []string
	var rowHits []HitBox
	var btns []modalBtnSpec

	addAuthLine := func() {
		if strings.TrimSpace(cs.authBadge) == "" {
			return
		}
		badge := SanitizeText(cs.authBadge, ascii)
		pillSty := theme.PillTag
		low := strings.ToLower(badge)
		switch {
		case strings.Contains(low, "no sudo"), strings.Contains(low, "warm"):
			pillSty = theme.PillSoftOK
		case strings.Contains(low, "touch id"), strings.Contains(low, "password"):
			pillSty = theme.PillSoftWarn
		}
		body = append(body, theme.Label.Render("Auth: ")+theme.RenderPill(badge, pillSty))
	}

	addCmdLine := func(fallbackCmd string) {
		cmd := strings.TrimSpace(cs.cmdPreview)
		if cmd == "" {
			cmd = strings.TrimSpace(fallbackCmd)
		}
		if cmd == "" {
			return
		}
		body = append(body, theme.Subtle.Render("$ ")+theme.Cyan.Render(ClipRunes(SanitizeText(cmd, ascii), maxInt(10, iw-2), ascii)))
	}

	addOpenWarning := func(fallbackWarn string) {
		warn := strings.TrimSpace(cs.openWarning)
		if warn == "" {
			warn = strings.TrimSpace(fallbackWarn)
		}
		if warn == "" {
			return
		}
		prefix := "! "
		if !ascii {
			prefix = ic.StatusWarn + " "
		}
		for _, ln := range wrapText(prefix+warn, iw, ascii) {
			body = append(body, theme.Yellow.Render(ln))
		}
	}

	switch cs.kind {
	case confirmAdopt:
		title = IconPrefix(ic.TabApps, "Confirm App Adoption")
		meta = "Apps"
		lbl := fallbackStr(cs.appName, cs.cask)
		target := theme.Bold.Render(SanitizeText(lbl, ascii))
		if cs.cask != "" && !strings.EqualFold(cs.cask, lbl) {
			target += " " + theme.Dim.Render("("+SanitizeText(cs.cask, ascii)+")")
		}
		body = append(body, TruncateStyled(target, iw, ascii))
		if len(cs.targets) == 1 && adoptVersionText(cs.targets[0]) != "" {
			for _, l := range wrapText(adoptVersionText(cs.targets[0]), iw, ascii) {
				body = append(body, ColorizeArrows(l, theme, theme.Bold))
			}
		}
		if cs.mayReplace {
			for _, l := range wrapText("If Homebrew's version is newer, linking may replace the app, unless Homebrew marks it as self-updating.", iw, ascii) {
				body = append(body, theme.Yellow.Render(l))
			}
		}
		if cs.adoptPrimary.quitOpen {
			bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
			addOpenWarning(lbl + " is running and will be quit and reopened")
		} else if cs.adoptAltKey == "u" {
			addOpenWarning(lbl + " is open — link safely or press [u] to quit & reinstall")
		} else {
			addOpenWarning("")
		}
		cmd := ""
		if cs.cask != "" {
			if cs.adoptPrimary.force {
				cmd = "brew install --cask --force " + cs.cask
			} else {
				cmd = "brew install --cask --adopt " + cs.cask
			}
		}
		addCmdLine(cmd)
		addAuthLine()

		priLbl := "Link"
		switch {
		case cs.adoptPrimary.force && cs.adoptPrimary.quitOpen:
			priLbl = "Quit & reopen"
		case cs.adoptPrimary.force:
			priLbl = "Update"
		case cs.adoptAltKey == "u":
			priLbl = "Link safely"
		}
		btns = append(btns, modalBtnSpec{id: "confirm:yes", key: cs.yesKey(), label: priLbl, accent: true})
		if cs.adoptAltKey == "u" {
			btns = append(btns, modalBtnSpec{id: "confirm:alt", key: "u", label: "Quit+reinstall"})
		} else if cs.adoptAltKey == "f" {
			btns = append(btns, modalBtnSpec{id: "confirm:alt", key: "f", label: "Reinstall"})
		}
		btns = append(btns, modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"})

	case confirmBatchAdopt:
		title = IconPrefix(ic.TabApps, fmt.Sprintf("Approve %d Apps", len(cs.targets)))
		meta = "Batch Adopt"
		maxShow := minInt(4, len(cs.targets))
		bullet := "• "
		if ascii {
			bullet = "- "
		}
		anyExplicitOpen := false
		for _, t := range cs.targets {
			if t.Open {
				anyExplicitOpen = true
				break
			}
		}
		readyCount := len(cs.targets)
		if anyExplicitOpen {
			needQuit := 0
			for _, t := range cs.targets {
				if t.Open && t.Outdated {
					needQuit++
				}
			}
			if needQuit > 0 && needQuit < len(cs.targets) {
				readyCount = len(cs.targets) - needQuit
			}
		}
		hasOpenWarn := strings.TrimSpace(cs.openWarning) != ""
		// Every app being approved is named; past four they share lines.
		var packed []string
		for i := 0; i < len(cs.targets); i++ {
			t := cs.targets[i]
			nm := fallbackStr(t.AppName, t.Cask)
			ver := ""
			if t.Outdated {
				ver = SanitizeText(adoptVersionText(t), ascii)
			}
			if len(cs.targets) > maxShow {
				if t.Outdated {
					nm += strings.TrimRight(" [outdated] "+ver, " ")
				}
				if t.Open || (hasOpenWarn && !anyExplicitOpen && (cs.adoptPrimary.quitOpen || t.Outdated)) {
					nm += " (open)"
				}
				packed = append(packed, SanitizeText(nm, ascii))
				continue
			}
			row := "  " + theme.Subtle.Render(bullet) + theme.Bold.Render(SanitizeText(nm, ascii))
			if t.Cask != "" && !strings.EqualFold(t.Cask, nm) {
				row += " " + theme.Dim.Render("("+SanitizeText(t.Cask, ascii)+")")
			}
			if t.Outdated {
				row += " " + theme.Yellow.Render("[outdated]")
			}
			if t.Open || (hasOpenWarn && !anyExplicitOpen && (cs.adoptPrimary.quitOpen || t.Outdated)) {
				row += " " + theme.Yellow.Render("(open)")
			}
			if ver != "" && lipgloss.Width(row)+1+lipgloss.Width(ver) <= iw {
				row, ver = row+" "+theme.Dim.Render(ver), ""
			}
			body = append(body, TruncateStyled(row, iw, ascii))
			if ver != "" {
				for _, l := range wrapText(ver, iw-4, ascii) {
					body = append(body, "    "+theme.Dim.Render(l))
				}
			}
		}
		for _, ln := range packCSV(packed, iw-2, ascii) {
			body = append(body, "  "+ln)
		}
		if cs.adoptPrimary.quitOpen {
			bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
			addOpenWarning("Open apps will be quit and reopened during update")
		} else {
			if hasOpenWarn {
				bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
			}
			addOpenWarning("")
		}
		addCmdLine("")
		addAuthLine()
		priLbl := fmt.Sprintf("Approve %d", readyCount)
		if len(cs.targets) == 0 {
			priLbl = "Approve"
		}
		if cs.adoptPrimary.quitOpen {
			priLbl = "Quit & reopen"
		}
		btns = append(btns, modalBtnSpec{id: "confirm:yes", key: cs.yesKey(), label: priLbl, accent: true})
		if cs.adoptAltKey == "u" {
			btns = append(btns, modalBtnSpec{id: "confirm:alt", key: "u", label: "Quit & all"})
		} else if cs.adoptAltKey == "f" {
			btns = append(btns, modalBtnSpec{id: "confirm:alt", key: "f", label: "Reinstall all"})
		}
		btns = append(btns, modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"})

	case confirmDeferredUpgrade:
		title = IconPrefix(ic.StatusRunning, "Confirm Upgrade")
		kind := fallbackStr(cs.pkgKind, "cask")
		meta = kind
		lbl := fallbackStr(cs.appName, cs.cask)
		line := theme.Bold.Render(SanitizeText(lbl, ascii))
		if cs.cask != "" && !strings.EqualFold(cs.cask, lbl) {
			line += " " + theme.Dim.Render("("+SanitizeText(cs.cask, ascii)+")")
		}
		body = append(body, TruncateStyled(line, iw, ascii))
		for _, t := range cs.cachedTargets {
			if v := versionArrow(t); v != "" {
				body = append(body, ColorizeArrows(ClipRunes(SanitizeText(v, ascii), iw, ascii), theme, theme.Bold))
			}
			if notes := changeNotes(t, false); len(notes) > 0 {
				for _, l := range wrapText(strings.Join(notes, ", "), iw, ascii) {
					body = append(body, theme.YellowB.Render(l))
				}
			}
		}
		addOpenWarning("")
		cmd := "brew upgrade --cask " + cs.cask
		if kind == "formula" {
			cmd = "brew upgrade " + cs.cask
		}
		addCmdLine(cmd)
		addAuthLine()
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: cs.yesKey(), label: "Upgrade now", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	case confirmBatchCached:
		n := len(includedTargets(cs.cachedTargets))
		title = IconPrefix(ic.Cached, "Apply "+pluralStr(n, "downloaded update", "downloaded updates"))
		if n == 0 {
			title = IconPrefix(ic.Cached, "Nothing selected")
		}
		rows, hits := reviewBody(cs, theme, iw)
		for _, hb := range hits {
			hb.X, hb.Y = padLeft, hdrRows+len(body)+hb.Y
			rowHits = append(rowHits, hb)
		}
		body = append(body, rows...)
		addAuthLine()
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: "y", label: fmt.Sprintf("Apply %d", n), accent: n > 0},
			modalBtnSpec{id: "review:toggle", key: "space", label: "include/leave out"},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	case confirmMigrate:
		title = IconPrefix(ic.StatusRunning, "Confirm Package Migration")
		kind := fallbackStr(cs.pkgKind, "formula")
		meta = kind
		delta := fmt.Sprintf("%s -> %s", cs.migrateOld, cs.migrateNew)
		body = append(body, ColorizeArrows(ClipRunes(SanitizeText(delta, ascii), iw, ascii), theme, theme.Bold))
		note := "Installs replacement first, then removes deprecated package."
		if kind == "cask" {
			note = "Backs up the app, removes the old cask, installs the replacement. The backup is deleted when it succeeds."
			bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
		}
		for _, ln := range wrapText(note, iw, ascii) {
			body = append(body, theme.Dim.Render(ln))
		}
		addCmdLine("")
		addAuthLine()
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: cs.yesKey(), label: "Migrate", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	case confirmRollback:
		title = IconPrefix(ic.Rollback, "Confirm Offline Rollback")
		bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
		if cs.rollbackRec != nil {
			r := cs.rollbackRec
			mech := "Cellar"
			if r.Kind == "cask" {
				mech = "APFS snapshot"
			}
			meta = mech
			delta := fmt.Sprintf("%s  %s -> %s", r.Name, r.NewVer, r.OldVer)
			body = append(body, ColorizeArrows(ClipRunes(SanitizeText(delta, ascii), iw, ascii), theme, theme.Bold))
		} else if cs.prompt != "" {
			for _, ln := range wrapText(cs.prompt, iw, ascii) {
				body = append(body, theme.Bold.Render(ln))
			}
		}
		for _, ln := range wrapText("Restores the saved copy. No download.", iw, ascii) {
			body = append(body, theme.Dim.Render(ln))
		}
		if r := cs.rollbackRec; r != nil {
			after := fmt.Sprintf("macup then skips %s until a newer version ships.", r.NewVer)
			if r.Kind == "formula" {
				after = fmt.Sprintf("%s stays pinned at %s and stops updating until you unpin it.", r.Name, r.OldVer)
			}
			if cs.securityFix {
				after = "This removes a security fix. " + after
			}
			for _, ln := range wrapText(SanitizeText(after, ascii), iw, ascii) {
				body = append(body, theme.Yellow.Render(ln))
			}
		}
		addAuthLine()
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: cs.yesKey(), label: "Restore", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	case confirmRetry, confirmRetryAll:
		isReCheck := strings.Contains(strings.ToLower(cs.prompt), "re-check")
		if isReCheck {
			title = IconPrefix(ic.Search, "Confirm Re-check")
		} else {
			title = IconPrefix(ic.StatusRunning, "Confirm Step Retry")
		}
		showTeamIDWarn := cs.trustTeamID && !isReCheck
		if showTeamIDWarn {
			bdrS, bdrC = theme.BorderDanger, theme.BorderDangC
			for _, ln := range wrapText("Signing identity changed! Verify vendor transfer first.", iw, ascii) {
				body = append(body, theme.RedBold.Render(ln))
			}
		}
		if len(cs.stepIDs) > 0 {
			meta = pluralStr(len(cs.stepIDs), "step", "steps")
			maxShow := minInt(4, len(cs.stepIDs))
			bullet := "• "
			if ascii {
				bullet = "- "
			}
			for i := 0; i < maxShow; i++ {
				row := "  " + theme.Subtle.Render(bullet) + theme.Bold.Render(ClipRunes(SanitizeText(cs.stepIDs[i], ascii), maxInt(10, iw-4), ascii))
				body = append(body, TruncateStyled(row, iw, ascii))
			}
			if len(cs.stepIDs) > maxShow {
				body = append(body, "  "+theme.Subtle.Render(fmt.Sprintf("+ %d more", len(cs.stepIDs)-maxShow)))
			}
		} else if cs.prompt != "" {
			for _, ln := range wrapText(cs.prompt, iw, ascii) {
				body = append(body, theme.Bold.Render(ln))
			}
		}
		addCmdLine("")
		addAuthLine()
		priLbl := "Run now"
		if showTeamIDWarn {
			priLbl = "Trust & retry"
		}
		btns = append(btns, modalBtnSpec{id: "confirm:yes", key: cs.yesKey(), label: priLbl, accent: true})
		if cs.kind == confirmRetryAll && len(cs.altStepIDs) > 0 {
			btns = append(btns, modalBtnSpec{id: "confirm:alt", key: "a", label: fmt.Sprintf("All %d", len(cs.altStepIDs))})
		}
		btns = append(btns, modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"})

	case confirmUnpin:
		title = IconPrefix(ic.Shield, "Confirm Formula Unpin")
		if len(cs.unpinTargets) > 0 {
			meta = pluralStr(len(cs.unpinTargets), "formula", "formulae")
			maxShow := minInt(4, len(cs.unpinTargets))
			bullet := "• "
			if ascii {
				bullet = "- "
			}
			for i := 0; i < maxShow; i++ {
				row := "  " + theme.Subtle.Render(bullet) + theme.Bold.Render(ClipRunes(SanitizeText(cs.unpinTargets[i], ascii), maxInt(10, iw-4), ascii))
				body = append(body, TruncateStyled(row, iw, ascii))
			}
			if len(cs.unpinTargets) > maxShow {
				body = append(body, "  "+theme.Subtle.Render(fmt.Sprintf("+ %d more", len(cs.unpinTargets)-maxShow)))
			}
		} else if cs.prompt != "" {
			for _, ln := range wrapText(cs.prompt, iw, ascii) {
				body = append(body, theme.Bold.Render(ln))
			}
		}
		fallbackCmd := ""
		if len(cs.unpinTargets) > 0 {
			fallbackCmd = "brew unpin -- " + strings.Join(cs.unpinTargets, " ")
		}
		addCmdLine(fallbackCmd)
		addAuthLine()
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: "Enter/y", label: "Unpin", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	case confirmPin:
		title = IconPrefix(ic.Shield, "Confirm Pin / Ignore")
		kind := fallbackStr(cs.pinKind, "formula")
		meta = kind
		desc := "formula (brew pin)"
		switch kind {
		case "cask":
			desc = "cask (skip cask in future runs)"
		case "app":
			desc = "app (ignore app in audits)"
		}
		body = append(body, theme.Bold.Render(ClipRunes(SanitizeText(cs.pinPkg, ascii), iw, ascii)))
		body = append(body, theme.Dim.Render(ClipRunes(SanitizeText("Target: "+desc, ascii), iw, ascii)))
		addCmdLine("")
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: "Enter/y", label: "Apply", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	case confirmSnooze:
		title = IconPrefix(ic.Clock, "Snooze Attention Item")
		lbl := fallbackStr(cs.snoozeLabel, cs.snoozeKey)
		meta = ClipRunes(SanitizeText(lbl, ascii), 20, ascii)
		sub := "Hide " + SanitizeText(lbl, ascii) + " from active alerts (press [Z] anytime to view)."
		for _, ln := range wrapText(sub, iw, ascii) {
			body = append(body, theme.Dim.Render(ln))
		}
		body = append(body, "")

		opts := []chooserOpt{
			{id: "snooze:7d", key: "1", label: "7d", desc: "Snooze for 7 days (default)"},
		}
		if strings.TrimSpace(cs.snoozeVer) != "" {
			opts = append(opts, chooserOpt{
				id: "snooze:next", key: "2", label: "next",
				desc: "Until next version (ignore " + SanitizeText(cs.snoozeVer, ascii) + ")",
			})
		}
		opts = append(opts,
			chooserOpt{id: "snooze:1d", key: "3", label: "1d", desc: "Snooze for 1 day"},
			chooserOpt{id: "snooze:30d", key: "4", label: "30d", desc: "Snooze for 30 days"},
		)
		var hits []HitBox
		body, hits = chooserRows(opts, 0, body, padLeft, hdrRows, iw, theme)
		rowHits = append(rowHits, hits...)
		btns = append(btns, modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"})

	case confirmPolicy:
		title, meta = "Auto-policy", ClipRunes(SanitizeText(cs.snoozeLabel, ascii), 20, ascii)
		var hits []HitBox
		body, hits = policyChooserRows(cs, body, padLeft, hdrRows, iw, theme)
		rowHits = append(rowHits, hits...)
		btns = append(btns, modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"})

	case confirmUpdateAll:
		title = IconPrefix(ic.StatusRunning, "Update everything")
		meta = "Makes changes"
		for _, ln := range wrapText(SanitizeText(cs.prompt, ascii), iw, ascii) {
			body = append(body, theme.Bold.Render(ln))
		}
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: "y", label: "Update all", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	case confirmRelaunch:
		title = IconPrefix(ic.StatusRunning, "Run macup")
		meta = "Select mode"
		if strings.Contains(cs.prompt, "Run macup now?") {
			meta = "Ready"
		}
		type menuItem struct {
			id    string
			key   string
			label string
			desc  string
		}
		pickLbl := "Pick Steps…"
		if ascii {
			pickLbl = "Pick Steps..."
		}
		items := []menuItem{
			{id: "run:update", key: "u", label: "Full Update", desc: "Update everything (asks first)"},
			{id: "run:check", key: "c", label: "Dry-Run Check", desc: "Read-only check for available updates"},
			{id: "run:picker", key: "i", label: pickLbl, desc: "Choose steps interactively (-i)"},
		}
		cur := cs.runMenuCur
		if cur < 0 || cur >= len(items) {
			cur = 0
		}
		for i, it := range items {
			rowIdx := len(body)
			hintStr := theme.RenderKeyHint(it.key, PadRightRunes(it.label, 14, ascii), i == cur)
			descW := maxInt(10, iw-2-lipgloss.Width(hintStr)-2)
			core := hintStr + "  " + theme.Dim.Render(ClipRunes(it.desc, descW, ascii))
			if i == cur {
				body = append(body, theme.RenderHighlightRow(iw, true, core))
			} else {
				body = append(body, "  "+TruncateStyled(core, maxInt(10, iw-2), ascii))
			}
			rowHits = append(rowHits, HitBox{ID: it.id, X: padLeft, Y: hdrRows + rowIdx, W: iw, H: 1})
		}
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: "Enter", label: "Run selected", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)

	default:
		if cs.prompt != "" {
			body = append(body, theme.Bold.Render(ClipRunes(SanitizeText(cs.prompt, ascii), iw, ascii)))
		}
		btns = append(btns,
			modalBtnSpec{id: "confirm:yes", key: "Enter/y", label: "Confirm", accent: true},
			modalBtnSpec{id: "confirm:no", key: "Esc", label: "Cancel"},
		)
	}

	switch cs.kind {
	case confirmRelaunch, confirmRetry, confirmRetryAll, confirmSnooze, confirmPolicy:
	default:
		// Appended last so the rows above keep their click positions.
		if cs.olderRun != "" {
			for _, ln := range wrapText("From an older run ("+cs.olderRun+"). It may be out of date.", iw, ascii) {
				body = append(body, theme.Yellow.Render(ln))
			}
		}
		if cs.checkNote {
			for _, ln := range wrapText("This session was a check. Confirming changes your Mac now.", iw, ascii) {
				body = append(body, theme.Yellow.Render(ln))
			}
		}
	}

	footerLine, btnRelHits := renderModalButtonBar(btns, iw, theme)
	if len(body) > 0 && body[len(body)-1] != "" {
		body = append(body, "")
	}
	body = append(body, RenderHairline(theme, iw))
	footerRowIdx := len(body)
	body = append(body, footerLine)

	card := RenderTitledCard(title, meta, body, mw, len(body), bdrS, bdrC, theme)

	hits := append([]HitBox(nil), rowHits...)
	footerY := hdrRows + footerRowIdx
	for _, hb := range btnRelHits {
		hits = append(hits, HitBox{
			ID: hb.ID,
			X:  padLeft + hb.X,
			Y:  footerY,
			W:  hb.W,
			H:  1,
		})
	}
	return card, hits
}
