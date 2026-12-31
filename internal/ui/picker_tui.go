package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// PickerModel is macup's native Bubble Tea lane-grouped step picker (`macup -i`),
// sharing the exact persistent Masthead and Bento card language of Live Run and Report.
type PickerModel struct {
	theme     Theme
	steps     []*engine.Step // ordered by canonical state.LaneOrder so visual order == cursor order
	est       map[string]int
	selected  map[string]bool
	cursor    int
	scroll    int
	searching bool
	query     string
	searchIn  textinput.Model
	host      string
	macos     string
	dryRun    bool
	width     int
	height    int
	confirmed bool
	cancelled bool
}

// PickerConfig configures the native interactive step picker.
type PickerConfig struct {
	Theme  Theme
	Steps  []*engine.Step
	Est    map[string]int
	Host   string
	MacOS  string
	DryRun bool
	Width  int
	Height int
}

func NewPickerModel(cfg PickerConfig) PickerModel {
	w, h := cfg.Width, cfg.Height
	if w <= 0 {
		w = 104
	}
	if h <= 0 {
		h = 34
	}
	// Group steps into canonical LaneOrder so visual Bento cards always match cursor order
	// (prevents custom_steps from causing backwards cursor jumps).
	byLane := make(map[state.Lane][]*engine.Step)
	var extra []*engine.Step
	known := make(map[state.Lane]bool, len(state.LaneOrder))
	for _, l := range state.LaneOrder {
		known[l] = true
	}
	for _, st := range cfg.Steps {
		if known[st.Lane] {
			byLane[st.Lane] = append(byLane[st.Lane], st)
		} else {
			extra = append(extra, st)
		}
	}
	ordered := make([]*engine.Step, 0, len(cfg.Steps))
	for _, l := range state.LaneOrder {
		ordered = append(ordered, byLane[l]...)
	}
	ordered = append(ordered, extra...)

	sel := make(map[string]bool, len(ordered))
	for _, st := range ordered {
		sel[st.ID] = true
	}
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "filter (e.g. brew, python, safe, sudo)"
	ti.CharLimit = 48
	return PickerModel{
		theme:    cfg.Theme,
		steps:    ordered,
		est:      cfg.Est,
		selected: sel,
		searchIn: ti,
		host:     cfg.Host,
		macos:    cfg.MacOS,
		dryRun:   cfg.DryRun,
		width:    w,
		height:   h,
	}
}

func (m PickerModel) Init() tea.Cmd { return nil }

func (m PickerModel) Confirmed() bool           { return m.confirmed }
func (m PickerModel) Cancelled() bool           { return m.cancelled }
func (m PickerModel) Selected() map[string]bool { return m.selected }

func (m PickerModel) selectedCount() int {
	n := 0
	for _, st := range m.steps {
		if m.selected[st.ID] {
			n++
		}
	}
	return n
}

func (m PickerModel) selectedMeta() (estSec int, sudoCount int) {
	laneMax := make(map[state.Lane]int)
	wrapSum := 0
	for _, st := range m.steps {
		if !m.selected[st.ID] {
			continue
		}
		if st.NeedsSudo {
			sudoCount++
		}
		e := m.est[st.ID]
		if e <= 0 {
			continue
		}
		if st.Lane == state.LaneWrapup {
			wrapSum += e
		} else if st.Lane == state.LaneBrew {
			laneMax[st.Lane] += e
		} else if e > laneMax[st.Lane] {
			laneMax[st.Lane] = e
		}
	}
	maxParallel := 0
	for _, v := range laneMax {
		if v > maxParallel {
			maxParallel = v
		}
	}
	return maxParallel + wrapSum, sudoCount
}

func pickerAutonomyFilterWord(a engine.Autonomy) string {
	switch a {
	case engine.AutonomySafe:
		return "safe"
	case engine.AutonomyIdleOnly:
		return "idle idle-only"
	default:
		return "interactive manual"
	}
}

func pickerAutonomyBadge(a engine.Autonomy) string {
	switch a {
	case engine.AutonomySafe:
		return "safe"
	case engine.AutonomyIdleOnly:
		return "idle"
	default:
		return ""
	}
}

func (m PickerModel) filteredSteps() []*engine.Step {
	q := strings.ToLower(strings.TrimSpace(m.query))
	if q == "" {
		return m.steps
	}
	tokens := strings.Fields(q)
	out := make([]*engine.Step, 0, len(m.steps))
	for _, st := range m.steps {
		hay := strings.ToLower(st.ID + " " + st.ShortName + " " + st.Name + " " + string(st.Lane) + " " + st.Lane.Title() + " " + pickerAutonomyFilterWord(st.Autonomy))
		if st.NeedsSudo {
			hay += " sudo"
		}
		match := true
		for _, tok := range tokens {
			if !strings.Contains(hay, tok) {
				match = false
				break
			}
		}
		if match {
			out = append(out, st)
		}
	}
	return out
}

func (m *PickerModel) clampCursor() {
	vis := m.filteredSteps()
	if len(vis) == 0 {
		m.cursor = 0
		m.scroll = 0
		return
	}
	if m.cursor >= len(vis) {
		m.cursor = len(vis) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m PickerModel) activeLanes() []state.Lane {
	vis := m.filteredSteps()
	seen := make(map[state.Lane]bool)
	for _, st := range vis {
		seen[st.Lane] = true
	}
	var out []state.Lane
	for _, l := range state.LaneOrder {
		if seen[l] {
			out = append(out, l)
		}
	}
	return out
}

func (m *PickerModel) jumpLane(delta int) {
	vis := m.filteredSteps()
	lanes := m.activeLanes()
	if len(lanes) == 0 || len(vis) == 0 {
		return
	}
	m.clampCursor()
	curLane := vis[m.cursor].Lane
	curIdx := 0
	for i, l := range lanes {
		if l == curLane {
			curIdx = i
			break
		}
	}
	nextIdx := (curIdx + delta + len(lanes)) % len(lanes)
	targetLane := lanes[nextIdx]
	for i, st := range vis {
		if st.Lane == targetLane {
			m.cursor = i
			return
		}
	}
}

func (m PickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.MouseMsg:
		vis := m.filteredSteps()
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelUp {
			if moveCursor(&m.cursor, len(vis), "up") {
				m.syncScroll()
			}
		} else if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelDown {
			if moveCursor(&m.cursor, len(vis), "down") {
				m.syncScroll()
			}
		} else if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			w := ShellWidth(m.width)
			relX := msg.X - ShellMarginCols(m.width)
			// Row 1 right CTA pill confirms run (or applies filter while searching) on click!
			if msg.Y == 1 && relX >= w-26 && relX < w {
				if m.searching {
					m.searching = false
					m.query = m.searchIn.Value()
					m.searchIn.Blur()
					m.clampCursor()
					m.syncScroll()
					return m, nil
				}
				if m.selectedCount() > 0 {
					m.confirmed = true
					return m, tea.Quit
				}
			}
			bodyH := m.height - 8
			if bodyH < 8 {
				bodyH = 8
			}
			contentY := msg.Y - 4 // 3 top rows + 1 breathing row
			if contentY >= 0 && contentY < bodyH && relX >= 0 && relX < w {
				_, cursorLine, hits, laneHits := m.renderGridLayout(w)
				scroll := keepCursorVisible(cursorLine, m.scroll, maxInt(1, bodyH-1))
				targetLine := scroll + contentY
				handled := false
				for _, lh := range laneHits {
					if targetLine >= lh.y0 && targetLine <= lh.y1 && relX >= lh.x0 && relX < lh.x1 {
						m.toggleLane(lh.lane)
						m.scroll = scroll
						handled = true
						break
					}
				}
				if !handled {
					for _, hb := range hits {
						if hb.lineY == targetLine && relX >= hb.x0 && relX < hb.x1 {
							m.cursor = hb.stepIdx
							if hb.stepIdx >= 0 && hb.stepIdx < len(vis) {
								id := vis[hb.stepIdx].ID
								m.selected[id] = !m.selected[id]
							}
							m.scroll = scroll
							break
						}
					}
				}
			}
		}
		return m, nil

	case tea.KeyMsg:
		key := msg.String()
		if m.searching {
			switch key {
			case "ctrl+c":
				m.cancelled = true
				return m, tea.Quit
			case "esc":
				m.searching = false
				m.query = ""
				m.searchIn.SetValue("")
				m.searchIn.Blur()
				m.clampCursor()
				m.syncScroll()
				return m, nil
			case "enter":
				m.searching = false
				m.query = m.searchIn.Value()
				m.searchIn.Blur()
				m.clampCursor()
				m.syncScroll()
				return m, nil
			default:
				var cmd tea.Cmd
				m.searchIn, cmd = m.searchIn.Update(msg)
				m.query = m.searchIn.Value()
				m.cursor = 0
				m.scroll = 0
				return m, cmd
			}
		}

		vis := m.filteredSteps()
		if moveCursor(&m.cursor, len(vis), key) {
			m.syncScroll()
			return m, nil
		}
		switch key {
		case "/":
			m.searching = true
			m.searchIn.SetValue(m.query)
			m.searchIn.CursorEnd()
			m.searchIn.Focus()
			return m, textinput.Blink
		case "esc":
			if m.query != "" {
				m.query = ""
				m.searchIn.SetValue("")
				m.clampCursor()
				m.syncScroll()
				return m, nil
			}
			m.cancelled = true
			return m, tea.Quit
		case "ctrl+c", "q":
			m.cancelled = true
			return m, tea.Quit
		case "left", "h", "shift+tab":
			m.jumpLane(-1)
			m.syncScroll()
		case "right", "tab":
			m.jumpLane(1)
			m.syncScroll()
		case " ":
			if m.cursor >= 0 && m.cursor < len(vis) {
				id := vis[m.cursor].ID
				m.selected[id] = !m.selected[id]
			}
		case "a", "ctrl+a":
			for _, st := range vis {
				m.selected[st.ID] = true
			}
		case "n":
			for _, st := range vis {
				m.selected[st.ID] = false
			}
		case "f":
			// Fast non-sudo preset: select every step that doesn't require Touch ID / admin password.
			m.query = ""
			m.searchIn.SetValue("")
			for _, st := range m.steps {
				m.selected[st.ID] = !st.NeedsSudo
			}
			m.clampCursor()
		case "b":
			// Homebrew-only quick preset.
			m.query = ""
			m.searchIn.SetValue("")
			for _, st := range m.steps {
				m.selected[st.ID] = st.Lane == state.LaneBrew
			}
			m.clampCursor()
		case "t":
			// Toolchains & Editors quick preset.
			m.query = ""
			m.searchIn.SetValue("")
			for _, st := range m.steps {
				m.selected[st.ID] = st.Lane == state.LaneToolchains
			}
			m.clampCursor()
		case "x":
			for _, st := range vis {
				m.selected[st.ID] = !m.selected[st.ID]
			}
		case "1", "2", "3", "4", "5":
			idx := int(key[0] - '1')
			lanes := m.activeLanes()
			if idx >= 0 && idx < len(lanes) {
				m.toggleLane(lanes[idx])
			}
		case "enter":
			if m.selectedCount() == 0 {
				return m, nil
			}
			m.confirmed = true
			return m, tea.Quit
		}
	}
	return m, nil
}

type pickerHitBox struct {
	stepIdx int
	x0      int
	x1      int
	lineY   int
}

type pickerLaneHitBox struct {
	lane state.Lane
	x0   int
	x1   int
	y0   int
	y1   int
}

func (m *PickerModel) toggleLane(lane state.Lane) {
	vis := m.filteredSteps()
	allOn := true
	for _, st := range vis {
		if st.Lane == lane && !m.selected[st.ID] {
			allOn = false
			break
		}
	}
	for _, st := range vis {
		if st.Lane == lane {
			m.selected[st.ID] = !allOn
		}
	}
}

func (m PickerModel) activePresetName() string {
	selN := m.selectedCount()
	if selN == 0 || selN == len(m.steps) {
		return ""
	}
	matchLane := func(lane state.Lane) bool {
		hasLane := false
		for _, st := range m.steps {
			want := st.Lane == lane
			if want {
				hasLane = true
			}
			if m.selected[st.ID] != want {
				return false
			}
		}
		return hasLane
	}
	if matchLane(state.LaneBrew) {
		return "Brew only"
	}
	if matchLane(state.LaneToolchains) {
		return "Toolchains only"
	}
	noSudo := true
	hasSudo := false
	for _, st := range m.steps {
		if st.NeedsSudo {
			hasSudo = true
		}
		if m.selected[st.ID] != !st.NeedsSudo {
			noSudo = false
			break
		}
	}
	if noSudo && hasSudo {
		return "Fast no-sudo"
	}
	return ""
}

// skippedSudoNote names what the no-sudo preset left out. Homebrew upgrade is
// one step for formulae and apps, so leaving it out also skips formulae.
func (m PickerModel) skippedSudoNote(w int) string {
	if m.activePresetName() != "Fast no-sudo" {
		return ""
	}
	var names []string
	note := ""
	for _, st := range m.steps {
		if st.NeedsSudo {
			names = append(names, st.ShortName)
		}
		if st.ID == "brew-upgrade" && st.NeedsSudo {
			note = "Formulae are not upgraded. "
		}
	}
	note += "Skipped, may need a password: " + strings.Join(names, ", ")
	ascii := m.theme.IsASCII()
	return m.theme.Yellow.Render(ClipRunes(SanitizeText(note, ascii), w, ascii))
}

func (m *PickerModel) syncScroll() {
	bodyH := m.height - 8
	if bodyH < 8 {
		bodyH = 8
	}
	_, cursorLine, _, _ := m.renderGridLayout(ShellWidth(m.width))
	m.scroll = keepCursorVisible(cursorLine, m.scroll, maxInt(1, bodyH-2))
}

func (m PickerModel) renderGridLayout(w int) (allLines []string, cursorLine int, hits []pickerHitBox, laneHits []pickerLaneHitBox) {
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	vis := m.filteredSteps()
	if len(vis) == 0 {
		msg := fmt.Sprintf("No steps match %q. Press Esc to clear filter.", strings.TrimSpace(m.query))
		emptyCard := RenderTitledCard(IconPrefix(ic.Search, "Filtered steps"), "0 matches", []string{
			m.theme.Dim.Render(SanitizeText(msg, ascii)),
		}, w, 0, m.theme.Border, m.theme.BorderFg, m.theme)
		return strings.Split(emptyCard, "\n"), 0, nil, nil
	}

	type indexedStep struct {
		idx  int
		step *engine.Step
	}
	byLane := make(map[state.Lane][]indexedStep)
	for i, st := range vis {
		byLane[st.Lane] = append(byLane[st.Lane], indexedStep{idx: i, step: st})
	}
	lanes := m.activeLanes()

	curLane := state.Lane("")
	if m.cursor >= 0 && m.cursor < len(vis) {
		curLane = vis[m.cursor].Lane
	}

	type cardBuild struct {
		lane     state.Lane
		text     string
		localCur int
		width    int
		hdrRows  int
		rowHits  []struct {
			stepIdx int
			localY  int
		}
	}

	renderLaneCard := func(displayIdx int, lane state.Lane, cardW int, minH int) cardBuild {
		items := byLane[lane]
		iw := CardInnerWidth(cardW, m.theme)
		hdrOff := CardHeaderRows(m.theme)
		onCount := 0
		for _, it := range items {
			if m.selected[it.step.ID] {
				onCount++
			}
		}
		var lines []string
		localCur := -1
		var rHits []struct {
			stepIdx int
			localY  int
		}
		for i, it := range items {
			isCur := it.idx == m.cursor
			localY := i + hdrOff
			if isCur {
				localCur = localY
			}
			rHits = append(rHits, struct {
				stepIdx int
				localY  int
			}{stepIdx: it.idx, localY: localY})
			on := m.selected[it.step.ID]
			box := ic.Unchecked
			boxSty := m.theme.Subtle
			nmSty := m.theme.Dim
			if on {
				box = ic.Checked
				boxSty = m.theme.GreenBold
				nmSty = m.theme.Bold
			}

			var rightBits []string
			if it.step.NeedsSudo {
				if ascii {
					rightBits = append(rightBits, "[sudo]")
				} else {
					rightBits = append(rightBits, m.theme.RenderPill(IconPrefix(ic.Lock, "sudo"), m.theme.PillSoftWarn))
				}
			} else if aut := pickerAutonomyBadge(it.step.Autonomy); aut != "" && (iw >= 48 || (isCur && iw >= 42)) {
				autSty := m.theme.Subtle
				if isCur {
					if it.step.Autonomy == engine.AutonomySafe {
						autSty = m.theme.Green
					} else {
						autSty = m.theme.Cyan
					}
				}
				rightBits = append(rightBits, autSty.Render(aut))
			}
			if estTxt := FormatEst(m.est[it.step.ID]); estTxt != "" {
				rightBits = append(rightBits, m.theme.Subtle.Render(estTxt))
			}
			rowRight := strings.Join(rightBits, " ")

			stepIcon := ic.Step(it.step.ID, it.step.Lane)
			prefixW := lipgloss.Width(box) + 1
			if stepIcon != "" {
				prefixW += lipgloss.Width(stepIcon) + 1
			}
			leadW := 2
			if isCur && m.theme.Mode != ModeColor {
				leadW = lipgloss.Width(ic.Cursor) + 1
			}
			nameMax := iw - leadW - prefixW - lipgloss.Width(rowRight) - 2
			if nameMax < 10 {
				nameMax = 10
			}
			nameClean := ClipRunes(SanitizeText(it.step.Name, ascii), nameMax, ascii)

			var core string
			if stepIcon != "" {
				icSty := m.theme.Subtle
				if isCur {
					icSty = m.theme.Cyan
				}
				core = boxSty.Render(box) + " " + icSty.Render(stepIcon) + " " + nmSty.Render(nameClean)
			} else {
				core = boxSty.Render(box) + " " + nmSty.Render(nameClean)
			}

			if isCur {
				innerCurW := iw - 2 // RenderHighlightRow prepends FocusBar + " " (2 cells)
				row := FitLineLeftRight(core, rowRight, maxInt(12, innerCurW))
				row = m.theme.RenderHighlightRow(iw, true, row)
				lines = append(lines, row)
			} else {
				row := FitLineLeftRight("  "+core, rowRight, iw)
				lines = append(lines, row)
			}
		}

		title := fmt.Sprintf("[%d] %s", displayIdx+1, IconPrefix(ic.Lane(lane), lane.Title()))
		meta := fmt.Sprintf("%d/%d", onCount, len(items))
		bdrSty, bdrCol := m.theme.Border, m.theme.BorderFg
		if lane == curLane {
			bdrSty, bdrCol = m.theme.BorderFocus, m.theme.BorderFocusC
			if m.theme.Mode == ModeColor {
				title = m.theme.CyanBold.Render(fmt.Sprintf("%d", displayIdx+1)) + "  " + m.theme.CardTitle.Render(IconPrefix(ic.Lane(lane), lane.Title()))
				meta = m.theme.CyanBold.Render(meta)
			}
		} else if m.theme.Mode == ModeColor {
			title = m.theme.Subtle.Render(fmt.Sprintf("%d", displayIdx+1)) + "  " + m.theme.CardTitle.Render(IconPrefix(ic.Lane(lane), lane.Title()))
		}
		return cardBuild{
			lane:     lane,
			text:     RenderTitledCard(title, meta, lines, cardW, minH, bdrSty, bdrCol, m.theme),
			localCur: localCur,
			width:    cardW,
			hdrRows:  hdrOff,
			rowHits:  rHits,
		}
	}

	var blocks []string
	lineOffset := 0
	foundCursor := 0

	appendRow := func(cards []cardBuild) {
		block := cards[0].text
		if len(cards) > 1 {
			parts := make([]string, 0, len(cards)*2-1)
			for i, c := range cards {
				if i > 0 {
					parts = append(parts, strings.Repeat(" ", BentoGap))
				}
				parts = append(parts, c.text)
			}
			block = lipgloss.JoinHorizontal(lipgloss.Top, parts...)
		}
		xOff := 0
		for i, c := range cards {
			if i > 0 {
				xOff += BentoGap
			}
			if c.localCur >= 0 {
				foundCursor = lineOffset + c.localCur
			}
			laneHits = append(laneHits, pickerLaneHitBox{
				lane: c.lane,
				x0:   xOff,
				x1:   xOff + c.width,
				y0:   lineOffset,
				y1:   lineOffset + maxInt(0, c.hdrRows-1),
			})
			for _, rh := range c.rowHits {
				hits = append(hits, pickerHitBox{
					stepIdx: rh.stepIdx,
					x0:      xOff,
					x1:      xOff + c.width,
					lineY:   lineOffset + rh.localY,
				})
			}
			xOff += c.width
		}
		blocks = append(blocks, block)
		lineOffset += strings.Count(block, "\n") + 1
	}

	switch {
	case w >= BPWide && len(lanes) >= 3:
		colW := (w - BentoGap*2) / 3
		colW3 := w - BentoGap*2 - colW*2
		for i := 0; i < len(lanes); i += 3 {
			rem := len(lanes) - i
			if rem >= 3 {
				h := maxInt(len(byLane[lanes[i]]), maxInt(len(byLane[lanes[i+1]]), len(byLane[lanes[i+2]])))
				appendRow([]cardBuild{
					renderLaneCard(i, lanes[i], colW, h),
					renderLaneCard(i+1, lanes[i+1], colW, h),
					renderLaneCard(i+2, lanes[i+2], colW3, h),
				})
			} else if rem == 2 {
				lw := (w - BentoGap) / 2
				rw := w - BentoGap - lw
				h := maxInt(len(byLane[lanes[i]]), len(byLane[lanes[i+1]]))
				appendRow([]cardBuild{
					renderLaneCard(i, lanes[i], lw, h),
					renderLaneCard(i+1, lanes[i+1], rw, h),
				})
			} else {
				appendRow([]cardBuild{renderLaneCard(i, lanes[i], w, 0)})
			}
		}
	case w >= BPStandard:
		leftW := (w - BentoGap) / 2
		rightW := w - BentoGap - leftW
		for i := 0; i < len(lanes); i += 2 {
			if i+1 < len(lanes) {
				h := maxInt(len(byLane[lanes[i]]), len(byLane[lanes[i+1]]))
				appendRow([]cardBuild{
					renderLaneCard(i, lanes[i], leftW, h),
					renderLaneCard(i+1, lanes[i+1], rightW, h),
				})
			} else {
				appendRow([]cardBuild{renderLaneCard(i, lanes[i], w, 0)})
			}
		}
	default:
		for i, l := range lanes {
			appendRow([]cardBuild{renderLaneCard(i, l, w, 0)})
		}
	}

	return strings.Split(strings.Join(blocks, "\n"), "\n"), foundCursor, hits, laneHits
}

func (m PickerModel) View() string {
	if m.confirmed || m.cancelled {
		return ""
	}
	ascii := m.theme.IsASCII()
	ic := m.theme.Icons
	w := ShellWidth(m.width)

	var metaParts []string
	metaParts = append(metaParts, time.Now().Format("Mon 02 Jan 15:04"))
	if m.host != "" && w >= BPStandard {
		metaParts = append(metaParts, m.host)
	}
	if m.macos != "" {
		metaParts = append(metaParts, IconPrefix(ic.Apple, "macOS "+m.macos))
	}
	extra := ""
	if m.dryRun {
		extra = m.theme.RenderPill("DRY RUN", m.theme.PillDryTag)
	}

	selN := m.selectedCount()
	estSec, sudoN := m.selectedMeta()

	var b strings.Builder
	b.WriteString(RenderShellMasthead(m.theme, config.Version, IconPrefix(ic.TabSteps, "INTERACTIVE PICKER"), m.theme.PillInfo, extra, strings.Join(metaParts, " · "), w))
	b.WriteString("\n")

	// Sub-header selection & CTA rail + continuous hairline rail + 1 breathing row!
	verb := "Run"
	if m.dryRun {
		verb = "Check"
	}
	var runPill string
	switch {
	case m.searching:
		runPill = m.theme.RenderPill("Enter  Apply Filter", m.theme.PillInfo)
	case selN == 0:
		runPill = m.theme.RenderPill("Select at least 1 step", m.theme.PillWarn)
	default:
		runPill = m.theme.RenderPill(fmt.Sprintf("Enter  %s %d %s", verb, selN, pluralWord(selN, "Step", "Steps")), m.theme.PillOK)
	}
	// The run button must stay whole, so the text beside it gives way.
	room := w - lipgloss.Width(runPill) - 1
	visN := len(m.filteredSteps())
	var leftSub string
	sep := m.theme.Subtle.Render(SanitizeText("  ·  ", ascii))
	if m.searching {
		matchTxt := fmt.Sprintf("(%d/%d shown)", visN, len(m.steps))
		leftSub = m.theme.CyanBold.Render(m.searchIn.View())
		if withCount := leftSub + "  " + m.theme.Dim.Render(matchTxt); lipgloss.Width(withCount) <= room {
			leftSub = withCount
		}
	} else {
		subBits := []string{m.theme.Bold.Render(fmt.Sprintf("%d/%d selected", selN, len(m.steps)))}
		estIdx := -1
		if m.query != "" {
			filtTxt := fmt.Sprintf("/ %s (%d/%d)", ClipRunes(SanitizeText(strings.TrimSpace(m.query), ascii), 18, ascii), visN, len(m.steps))
			if m.theme.Mode == ModeColor {
				subBits = append(subBits, m.theme.RenderPill(filtTxt, m.theme.PillInfo))
			} else {
				subBits = append(subBits, m.theme.Cyan.Render(filtTxt))
			}
		} else {
			if estTxt := FormatEst(estSec); estTxt != "" {
				estIdx = len(subBits)
				subBits = append(subBits, m.theme.Dim.Render(IconPrefix(ic.Clock, estTxt+" est")))
			}
			if sudoN > 0 {
				subBits = append(subBits, m.theme.Green.Render(IconPrefix(ic.TouchID, "Touch ID/sudo")))
			} else if selN > 0 && m.activePresetName() != "Fast no-sudo" {
				subBits = append(subBits, m.theme.Green.Render("no sudo"))
			}
			if preset := m.activePresetName(); preset != "" {
				if m.theme.Mode == ModeColor {
					subBits = append(subBits, m.theme.RenderPill(preset, m.theme.PillTag))
				} else {
					subBits = append(subBits, m.theme.Cyan.Render(preset))
				}
			}
		}
		leftSub = strings.Join(subBits, sep)
		if estIdx > 0 && lipgloss.Width(leftSub) > room {
			leftSub = strings.Join(slices.Delete(subBits, estIdx, estIdx+1), sep)
		}
	}
	if lipgloss.Width(leftSub) > room {
		leftSub = TruncateStyled(leftSub, room, ascii)
	}
	b.WriteString(FitLineLeftRight(leftSub, runPill, w))
	b.WriteString("\n" + RenderRule(m.theme, w) + "\n" + m.skippedSudoNote(w) + "\n")

	bodyH := m.height - 8
	if bodyH < 8 {
		bodyH = 8
	}
	allLines, cursorLine, _, _ := m.renderGridLayout(w)
	scroll := keepCursorVisible(cursorLine, m.scroll, maxInt(1, bodyH-1))
	b.WriteString(sliceNeutralViewport(allLines, scroll, bodyH, m.theme))

	kh := func(k, l string) string { return m.theme.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return m.theme.RenderKeyHint(k, l, true) }
	laneMax := len(m.activeLanes())
	var hints []string
	right := kha("Enter", strings.ToLower(verb))
	if m.searching {
		right = kha("Enter", "apply")
		hints = []string{kh("type", "filter steps (id, lane, safe, idle, sudo)"), kh("Esc", "clear")}
	} else {
		if m.query != "" {
			hints = append(hints, kh("Esc", "clear"))
		}
		hints = append(hints,
			kh("↑/↓ ←/→", "move"), kh("Space", "toggle"),
			kh("/", "filter"),
			kh(fmt.Sprintf("1–%d", max1(laneMax)), "lane"),
			kh("f", "no-sudo"), kh("b/t", "brew/tools"), kh("a/n", "all/none"), kh("x", "invert"),
		)
	}
	quit := ""
	if !m.searching {
		quit = kh("q", "cancel")
	}
	footer := m.footer(hints, quit, right, w)
	if strings.Count(footer, "\n") == 1 {
		b.WriteString("\n") // the breathing row above a one-row footer
	}
	b.WriteString("\n" + footer)
	return ShellMargin(b.String(), m.width)
}

// footer takes a second row, in place of the blank one above it, for keys that
// do not fit on one.
func (m PickerModel) footer(hints []string, quit, right string, w int) string {
	one := renderHintFooter(m.theme, hints, quit, []string{right}, w)
	if len(hints) == 0 || strings.Contains(one, hints[len(hints)-1]) {
		return one
	}
	first := FitKeyHints(hints, w, m.theme.IsASCII())
	n := 0
	for n < len(hints) && strings.Contains(first, hints[n]) {
		n++
	}
	_, last, _ := strings.Cut(renderHintFooter(m.theme, hints[n:], quit, []string{right}, w), "\n")
	return RenderRule(m.theme, w) + "\n" + first + "\n" + last
}

func sliceNeutralViewport(lines []string, scroll, height int, theme Theme) string {
	if len(lines) <= height {
		return padToHeight(strings.Join(lines, "\n"), height)
	}
	maxOff := len(lines) - height
	scroll = clampScroll(scroll, len(lines), height)
	vis := append([]string(nil), lines[scroll:scroll+height]...)
	if scroll < maxOff && len(vis) > 0 {
		msg := "  ↓ " + pluralStr(maxOff-scroll, "more line", "more lines") + " (scroll with ↑/↓)"
		vis[len(vis)-1] = theme.Subtle.Render(SanitizeText(msg, theme.IsASCII()))
	}
	return strings.Join(vis, "\n")
}
