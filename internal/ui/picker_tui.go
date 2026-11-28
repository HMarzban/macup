package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

// PickerModel is macup's native Bubble Tea lane-grouped step picker (`macup -i`),
// replacing any external `gum` dependency while sharing the exact persistent Masthead
// and Bento card language of Live Run and Interactive Report.
type PickerModel struct {
	theme     Theme
	steps     []*engine.Step
	est       map[string]int
	selected  map[string]bool
	cursor    int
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
	sel := make(map[string]bool, len(cfg.Steps))
	for _, st := range cfg.Steps {
		sel[st.ID] = true
	}
	return PickerModel{
		theme:    cfg.Theme,
		steps:    cfg.Steps,
		est:      cfg.Est,
		selected: sel,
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

func (m PickerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyMsg:
		key := msg.String()
		if moveCursor(&m.cursor, len(m.steps), key) {
			return m, nil
		}
		switch key {
		case "ctrl+c", "q", "esc":
			m.cancelled = true
			return m, tea.Quit
		case " ":
			if m.cursor >= 0 && m.cursor < len(m.steps) {
				id := m.steps[m.cursor].ID
				m.selected[id] = !m.selected[id]
			}
		case "a", "ctrl+a":
			for _, st := range m.steps {
				m.selected[st.ID] = true
			}
		case "n":
			for _, st := range m.steps {
				m.selected[st.ID] = false
			}
		case "1", "2", "3", "4", "5":
			idx := int(msg.String()[0] - '1')
			if idx >= 0 && idx < len(state.LaneOrder) {
				lane := state.LaneOrder[idx]
				allOn := true
				hasAny := false
				for _, st := range m.steps {
					if st.Lane == lane {
						hasAny = true
						if !m.selected[st.ID] {
							allOn = false
						}
					}
				}
				if hasAny {
					for _, st := range m.steps {
						if st.Lane == lane {
							m.selected[st.ID] = !allOn
						}
					}
				}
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

func (m PickerModel) View() string {
	if m.confirmed || m.cancelled {
		return ""
	}
	ascii := m.theme.IsASCII()
	w := ShellWidth(m.width)

	var metaParts []string
	metaParts = append(metaParts, time.Now().Format("Mon 02 Jan 15:04"))
	if m.host != "" && w >= 90 {
		metaParts = append(metaParts, m.host)
	}
	if m.macos != "" {
		metaParts = append(metaParts, "macOS "+m.macos)
	}
	extra := ""
	if m.dryRun {
		extra = m.theme.RenderPill("DRY RUN", m.theme.PillDryTag)
	}

	selN := m.selectedCount()
	var b strings.Builder
	b.WriteString(RenderShellMasthead(m.theme, config.Version, "INTERACTIVE PICKER", m.theme.TabActive, extra, strings.Join(metaParts, " · "), w))
	b.WriteString("\n")

	// Sub-header action rail
	leftSub := m.theme.Dim.Render(fmt.Sprintf("Select steps to run (%d/%d selected)", selN, len(m.steps)))
	runPill := m.theme.RenderPill(fmt.Sprintf("Run %d Steps [Enter]", selN), m.theme.PillOK)
	if selN == 0 {
		runPill = m.theme.RenderPill("Select at least 1 step", m.theme.PillWarn)
	}
	b.WriteString(FitLineLeftRight(leftSub, runPill, w))
	b.WriteString("\n")
	b.WriteString(RenderRule(m.theme, w))
	b.WriteString("\n")

	// Group steps by lane while keeping their global index for cursor highlight.
	type indexedStep struct {
		idx  int
		step *engine.Step
	}
	byLane := make(map[state.Lane][]indexedStep)
	for i, st := range m.steps {
		byLane[st.Lane] = append(byLane[st.Lane], indexedStep{idx: i, step: st})
	}

	renderLaneCard := func(laneIdx int, lane state.Lane, cardW int, minH int) string {
		items := byLane[lane]
		iw := cardW - 4
		onCount := 0
		for _, it := range items {
			if m.selected[it.step.ID] {
				onCount++
			}
		}
		var lines []string
		for _, it := range items {
			isCur := it.idx == m.cursor
			on := m.selected[it.step.ID]
			cm := "  "
			if isCur {
				cm = m.theme.CyanBold.Render("▸ ")
				if ascii {
					cm = "> "
				}
			}
			box := "[ ]"
			boxSty := m.theme.Subtle
			nmSty := m.theme.Dim
			if on {
				box = "[✔]"
				if ascii {
					box = "[x]"
				}
				boxSty = m.theme.GreenBold
				nmSty = m.theme.Bold
			}
			estTxt := FormatEst(m.est[it.step.ID])
			nameMax := iw - 2 - 4 - len(estTxt) - 2
			if nameMax < 12 {
				nameMax = 12
			}
			rowLeft := cm + boxSty.Render(box) + " " + nmSty.Render(ClipRunes(SanitizeText(it.step.Name, ascii), nameMax, ascii))
			rowRight := m.theme.Subtle.Render(estTxt)
			row := FitLineLeftRight(rowLeft, rowRight, iw)
			if isCur && m.theme.Mode == ModeColor {
				row = m.theme.Selected.Render(PadRightStyled(row, iw))
			}
			lines = append(lines, row)
		}
		title := fmt.Sprintf("[%d] %s", laneIdx+1, lane.Title())
		meta := fmt.Sprintf("%d/%d", onCount, len(items))
		return RenderTitledCard(title, meta, lines, cardW, minH, m.theme.Border, m.theme.BorderFg, m.theme)
	}

	var activeLanes []struct {
		idx  int
		lane state.Lane
	}
	for i, l := range state.LaneOrder {
		if len(byLane[l]) > 0 {
			activeLanes = append(activeLanes, struct {
				idx  int
				lane state.Lane
			}{idx: i, lane: l})
		}
	}

	var blocks []string
	switch {
	case w >= 152 && len(activeLanes) >= 3:
		// 3-column ultrawide Bento layout
		colW := (w - BentoGap*2) / 3
		colW3 := w - BentoGap*2 - colW*2
		for i := 0; i < len(activeLanes); i += 3 {
			rem := len(activeLanes) - i
			if rem >= 3 {
				lA, lB, lC := activeLanes[i], activeLanes[i+1], activeLanes[i+2]
				h := maxInt(len(byLane[lA.lane]), maxInt(len(byLane[lB.lane]), len(byLane[lC.lane])))
				blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
					renderLaneCard(lA.idx, lA.lane, colW, h),
					strings.Repeat(" ", BentoGap),
					renderLaneCard(lB.idx, lB.lane, colW, h),
					strings.Repeat(" ", BentoGap),
					renderLaneCard(lC.idx, lC.lane, colW3, h),
				))
			} else if rem == 2 {
				lA, lB := activeLanes[i], activeLanes[i+1]
				lw := (w - BentoGap) / 2
				rw := w - BentoGap - lw
				h := maxInt(len(byLane[lA.lane]), len(byLane[lB.lane]))
				blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
					renderLaneCard(lA.idx, lA.lane, lw, h),
					strings.Repeat(" ", BentoGap),
					renderLaneCard(lB.idx, lB.lane, rw, h),
				))
			} else {
				lA := activeLanes[i]
				blocks = append(blocks, renderLaneCard(lA.idx, lA.lane, w, 0))
			}
		}
	case w >= TwoColBreakpoint:
		leftW := (w - BentoGap) / 2
		rightW := w - BentoGap - leftW
		for i := 0; i < len(activeLanes); i += 2 {
			if i+1 < len(activeLanes) {
				lA, lB := activeLanes[i], activeLanes[i+1]
				h := maxInt(len(byLane[lA.lane]), len(byLane[lB.lane]))
				blocks = append(blocks, lipgloss.JoinHorizontal(lipgloss.Top,
					renderLaneCard(lA.idx, lA.lane, leftW, h),
					strings.Repeat(" ", BentoGap),
					renderLaneCard(lB.idx, lB.lane, rightW, h),
				))
			} else {
				lA := activeLanes[i]
				blocks = append(blocks, renderLaneCard(lA.idx, lA.lane, w, 0))
			}
		}
	default:
		for _, al := range activeLanes {
			blocks = append(blocks, renderLaneCard(al.idx, al.lane, w, 0))
		}
	}

	bodyH := m.height - 6
	if bodyH < 8 {
		bodyH = 8
	}
	allLines := strings.Split(strings.Join(blocks, "\n"), "\n")
	// Keep the highlighted cursor line inside the visible viewport on short/narrow terminals.
	cursorLine := 0
	marker := "▸ "
	if ascii {
		marker = "> "
	}
	for i, ln := range allLines {
		if strings.Contains(ln, marker) {
			cursorLine = i
			break
		}
	}
	scroll := keepCursorVisible(cursorLine, 0, maxInt(1, bodyH-1))
	b.WriteString(sliceViewport(allLines, scroll, bodyH, m.theme))
	b.WriteString("\n")
	hints := "↑/↓ move · Space toggle · 1–5 toggle lane · a all · n none · Enter launch DAG · q cancel"
	right := m.theme.Subtle.Render("[Enter] launch")
	left := m.theme.Subtle.Render(ClipRunes(SanitizeText(hints, ascii), maxInt(20, w-lipgloss.Width(right)-2), ascii))
	b.WriteString(RenderShellFooter(m.theme, left, right, w))
	return ShellMargin(b.String(), m.width)
}
