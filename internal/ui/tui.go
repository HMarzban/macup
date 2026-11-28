package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/harvey/macup/internal/config"
	"github.com/harvey/macup/internal/engine"
	"github.com/harvey/macup/internal/state"
)

type engineEventMsg engine.Event
type tickMsg time.Time

type filterMode int

const (
	filterAll filterMode = iota
	filterActiveChanged
	filterProblems
)

func (f filterMode) label() string {
	switch f {
	case filterActiveChanged:
		return "active/changed"
	case filterProblems:
		return "problems"
	default:
		return "all"
	}
}

type stepRowState struct {
	Index     int
	ID        string
	ShortName string
	Name      string
	Lane      state.Lane
	Status    state.Status
	Activity  string
	Summary   string
	Progress  *engine.Progress
	StartedAt time.Time
	Duration  int
	EstSec    int
	Changes   int
	Problems  []state.Problem
	LogLines  []string
}

type TUIModel struct {
	theme    Theme
	spinner  spinner.Model
	events   <-chan engine.Event
	cancel   context.CancelFunc
	runStart time.Time
	host     string
	macos    string
	logShort string
	dryRun   bool
	parallel bool
	estTotal int

	rows      []*stepRowState
	rowByID   map[string]*stepRowState
	cursor    int
	scrollOff int
	expanded  map[string]bool
	fullLog   bool
	logScroll int
	filter    filterMode
	pinAtEnd  bool

	width  int
	height int

	done       bool
	cancelling bool
	copiedMsg  string
	runRec     *state.RunRecord
	quitting   bool
}

type TUIConfig struct {
	Theme    Theme
	Steps    []*engine.Step
	Selected map[string]bool
	Est      map[string]int
	EstTotal int
	Events   <-chan engine.Event
	Cancel   context.CancelFunc
	RunStart time.Time
	Host     string
	MacOS    string
	LogShort string
	DryRun   bool
	Parallel bool
	StayOpen bool
}

func NewTUIModel(cfg TUIConfig) TUIModel {
	sp := spinner.New()
	sp.Spinner = spinner.MiniDot
	if cfg.Theme.Mode == ModeColor {
		sp.Style = cfg.Theme.CyanBold
	}

	rows := make([]*stepRowState, 0, len(cfg.Steps))
	byID := make(map[string]*stepRowState, len(cfg.Steps))
	for i, st := range cfg.Steps {
		status := state.StatusPending
		summary := ""
		if cfg.Selected != nil && !cfg.Selected[st.ID] {
			status = state.StatusSkip
			summary = "not selected"
		}
		r := &stepRowState{
			Index:     i + 1,
			ID:        st.ID,
			ShortName: st.ShortName,
			Name:      st.Name,
			Lane:      st.Lane,
			Status:    status,
			Summary:   summary,
			EstSec:    cfg.Est[st.ID],
		}
		rows = append(rows, r)
		byID[st.ID] = r
	}

	return TUIModel{
		theme:    cfg.Theme,
		spinner:  sp,
		events:   cfg.Events,
		cancel:   cfg.Cancel,
		runStart: cfg.RunStart,
		host:     cfg.Host,
		macos:    cfg.MacOS,
		logShort: cfg.LogShort,
		dryRun:   cfg.DryRun,
		parallel: cfg.Parallel,
		estTotal: cfg.EstTotal,
		rows:     rows,
		rowByID:  byID,
		expanded: make(map[string]bool),
		pinAtEnd: cfg.StayOpen,
		width:    100,
		height:   36,
	}
}

func waitEvent(ch <-chan engine.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return engineEventMsg(ev)
	}
}

func tickEvery() tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m TUIModel) Init() tea.Cmd {
	return tea.Batch(m.spinner.Tick, waitEvent(m.events), tickEvery())
}

func (m TUIModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case tickMsg:
		if m.done {
			return m, nil
		}
		return m, tickEvery()

	case engineEventMsg:
		ev := engine.Event(msg)
		switch ev.Kind {
		case engine.EventStepStart:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Status = state.StatusRunning
				r.StartedAt = time.Now()
				r.Activity = "starting…"
			}
		case engine.EventStepActivity:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Activity = ev.Activity
			}
		case engine.EventStepProgress:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.Progress = ev.Progress
			}
		case engine.EventStepLog:
			if r := m.rowByID[ev.StepID]; r != nil {
				r.LogLines = append(r.LogLines, ev.LogLine)
				if len(r.LogLines) > 300 {
					r.LogLines = r.LogLines[len(r.LogLines)-300:]
				}
			}
		case engine.EventStepDone:
			if r := m.rowByID[ev.StepID]; r != nil && ev.Record != nil {
				r.Status = ev.Record.Status
				r.Summary = ev.Record.Summary
				r.Duration = ev.Record.DurationSec
				r.Changes = len(ev.Record.Changes)
				r.Problems = ev.Record.Problems
				r.Progress = nil
			}
			// Update native terminal progress bar (OSC 9;4).
			doneN, selN := m.counts()
			if selN > 0 {
				EmitOSCProgress(os.Stdout, 1, doneN*100/selN)
			}
		case engine.EventRunDone:
			m.done = true
			m.cancelling = false
			m.runRec = ev.Run
			EmitOSCProgress(os.Stdout, 0, 0)
			if !m.pinAtEnd || (ev.Run != nil && ev.Run.Result == "interrupted") {
				m.quitting = true
				return m, tea.Quit
			}
			return m, nil
		}
		return m, waitEvent(m.events)

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			if !m.done && m.cancel != nil {
				m.cancelling = true
				m.cancel()
				return m, nil
			}
			m.quitting = true
			EmitOSCProgress(os.Stdout, 0, 0)
			return m, tea.Quit
		case "q":
			if m.fullLog {
				m.fullLog = false
				return m, nil
			}
			if !m.done && m.cancel != nil {
				m.cancelling = true
				m.cancel()
				return m, nil
			}
			m.quitting = true
			EmitOSCProgress(os.Stdout, 0, 0)
			return m, tea.Quit
		case "c":
			if m.done && m.runRec != nil {
				md := RenderReport(m.runRec, ReportOptions{Mode: ModeMD, Full: true})
				cmd := exec.Command("pbcopy")
				cmd.Stdin = strings.NewReader(md)
				if cmd.Run() == nil {
					m.copiedMsg = "Copied Markdown report to clipboard!"
				}
			}
		case "up", "k":
			if m.fullLog {
				if m.logScroll > 0 {
					m.logScroll--
				}
			} else if m.cursor > 0 {
				m.cursor--
			}
		case "down", "j":
			if m.fullLog {
				m.logScroll++
			} else {
				vis := m.visibleRows()
				if m.cursor < len(vis)-1 {
					m.cursor++
				}
			}
		case "enter", " ":
			vis := m.visibleRows()
			if m.cursor >= 0 && m.cursor < len(vis) {
				id := vis[m.cursor].ID
				m.expanded[id] = !m.expanded[id]
			}
		case "l":
			m.fullLog = !m.fullLog
			m.logScroll = 0
		case "f":
			m.filter = (m.filter + 1) % 3
			m.cursor = 0
		case "p":
			m.pinAtEnd = !m.pinAtEnd
		case "o":
			// Open macOS Software Update if updates were reported.
			if m.done && m.runRec != nil {
				for _, st := range m.runRec.Steps {
					if len(st.MacOSUpdates) > 0 {
						_ = exec.Command("open", "x-apple.systempreferences:com.apple.Software-Update-Settings.extension").Start()
						break
					}
				}
			}
		}
	}
	return m, nil
}

func (m TUIModel) visibleRows() []*stepRowState {
	var out []*stepRowState
	for _, r := range m.rows {
		switch m.filter {
		case filterActiveChanged:
			if r.Status != state.StatusRunning && r.Changes == 0 && len(r.Problems) == 0 {
				continue
			}
		case filterProblems:
			if len(r.Problems) == 0 && r.Status != state.StatusWarn && r.Status != state.StatusFail {
				continue
			}
		}
		out = append(out, r)
	}
	return out
}

func (m TUIModel) counts() (doneN, selN int) {
	for _, r := range m.rows {
		if r.Status == state.StatusSkip && r.Summary == "not selected" {
			continue
		}
		selN++
		if r.Status.Done() {
			doneN++
		}
	}
	return doneN, selN
}

func (m TUIModel) runningCount() int {
	n := 0
	for _, r := range m.rows {
		if r.Status == state.StatusRunning {
			n++
		}
	}
	return n
}

func (m TUIModel) View() string {
	if m.quitting {
		return ""
	}
	w := m.width
	if w > 122 {
		w = 122
	}
	if w < 60 {
		w = 60
	}
	innerW := w - 4

	var b strings.Builder

	// ---- Header box ----
	doneN, selN := m.counts()
	runningN := m.runningCount()
	elapsed := int(time.Since(m.runStart).Seconds())
	if m.done && m.runRec != nil {
		elapsed = m.runRec.DurationSec
	}

	titleParts := []string{"✦ macup " + config.Version, m.runStart.Format("Mon 02 Jan 15:04")}
	if m.host != "" {
		titleParts = append(titleParts, m.host)
	}
	if m.macos != "" {
		titleParts = append(titleParts, "macOS "+m.macos)
	}
	titleLine := m.theme.Title.Render(SanitizeText(strings.Join(titleParts, " · "), m.theme.IsASCII()))
	badges := ""
	if m.dryRun {
		badges += "  " + m.theme.BadgeDry.Render("[DRY RUN]")
	}
	if m.cancelling {
		badges += "  " + m.theme.YellowB.Render("⏹ stopping…")
	} else if runningN > 1 {
		badges += "  " + m.theme.BadgePar.Render(fmt.Sprintf("⚡ %d parallel", runningN))
	} else if runningN == 1 {
		badges += "  " + m.theme.Cyan.Render("● 1 running")
	} else if m.done {
		badges += "  " + m.theme.GreenBold.Render("✔ finished")
	}

	bar := RenderProgressBar(doneN, selN, 26, m.theme)
	etaStr := ""
	if !m.done && m.estTotal > 0 {
		rem := m.estTotal - elapsed
		if rem > 5 {
			etaStr = " · " + FormatEst(rem) + " left"
		}
	}
	progLine := fmt.Sprintf("%s  %s  %s",
		bar,
		m.theme.Bold.Render(fmt.Sprintf("%d/%d", doneN, selN)),
		m.theme.Dim.Render(fmt.Sprintf("· %s elapsed%s · log %s", FormatDur(elapsed), etaStr, m.logShort)),
	)

	hdrBox := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.AdaptiveColor{Light: "#0284C7", Dark: "#38BDF8"}).
		Width(innerW).
		Padding(0, 1).
		Render(titleLine + badges + "\n" + progLine)
	b.WriteString(hdrBox)
	b.WriteString("\n")

	// ---- Full-screen log viewer mode ----
	vis := m.visibleRows()
	if m.fullLog && len(vis) > 0 {
		idx := m.cursor
		if idx >= len(vis) {
			idx = len(vis) - 1
		}
		r := vis[idx]
		b.WriteString(m.theme.CyanBold.Render(fmt.Sprintf("  Logs for [%02d] %s (%d lines)", r.Index, r.Name, len(r.LogLines))))
		b.WriteString("\n")
		avail := m.height - 9
		if avail < 6 {
			avail = 6
		}
		lines := r.LogLines
		start := m.logScroll
		if start > len(lines)-avail {
			start = len(lines) - avail
		}
		if start < 0 {
			start = 0
		}
		end := start + avail
		if end > len(lines) {
			end = len(lines)
		}
		for _, ln := range lines[start:end] {
			b.WriteString("  " + m.theme.Dim.Render(ClipRunes(SanitizeText(ln, m.theme.IsASCII()), innerW, m.theme.IsASCII())) + "\n")
		}
		b.WriteString("\n" + m.footerBar(innerW))
		return b.String()
	}

	// ---- Build step + lane lines ----
	type renderedLine struct {
		text      string
		rowCursor int // >=0 if this line corresponds to vis[rowCursor]
	}
	var body []renderedLine
	var lastLane state.Lane

	nameW := 19
	timeW := 11
	detW := innerW - 2 - 2 - 3 - nameW - 2 - timeW
	if detW < 16 {
		detW = 16
	}

	for idx, r := range vis {
		if r.Lane != lastLane {
			lastLane = r.Lane
			body = append(body, renderedLine{
				text:      " " + m.theme.LaneHdr.Render(r.Lane.Title()),
				rowCursor: -1,
			})
		}

		curMark := "  "
		if idx == m.cursor {
			curMark = m.theme.CyanBold.Render("▸ ")
		}

		var glyph string
		var gStyle lipgloss.Style
		if r.Status == state.StatusRunning {
			glyph = m.spinner.View()
			gStyle = lipgloss.NewStyle()
		} else {
			glyph, gStyle = m.theme.StatusGlyph(r.Status)
			glyph = gStyle.Render(glyph)
		}

		nn := m.theme.Dim.Render(fmt.Sprintf("%02d", r.Index))
		nmStyle := m.theme.Bold
		if r.Status == state.StatusPending || r.Status == state.StatusSkip {
			nmStyle = m.theme.Dim
		}
		nm := nmStyle.Render(PadRightRunes(r.ShortName, nameW, m.theme.IsASCII()))

		detRaw := r.Summary
		detStyle := lipgloss.NewStyle()
		switch r.Status {
		case state.StatusRunning:
			detRaw = r.Activity
			if detRaw == "" {
				detRaw = "working…"
			}
			detStyle = m.theme.Dim
		case state.StatusWarn:
			detStyle = m.theme.Yellow
		case state.StatusFail:
			detStyle = m.theme.Red
		case state.StatusSkip, state.StatusPending:
			detStyle = m.theme.Dim
		}
		detClipped := PadRightRunes(SanitizeText(detRaw, m.theme.IsASCII()), detW, m.theme.IsASCII())
		det := ColorizeArrows(detClipped, m.theme, detStyle)

		var ts string
		tsStyle := m.theme.Dim
		switch r.Status {
		case state.StatusRunning:
			el := int(time.Since(r.StartedAt).Seconds())
			ts = FormatDur(el)
			if r.EstSec > 0 {
				ts += "/" + FormatEst(r.EstSec)
				if el > r.EstSec {
					tsStyle = m.theme.Yellow
				}
			}
		case state.StatusOK, state.StatusWarn, state.StatusFail:
			ts = FormatDur(r.Duration)
		case state.StatusPending:
			if r.EstSec > 0 {
				ts = FormatEst(r.EstSec)
			}
		}
		tsCell := tsStyle.Render(fmt.Sprintf("%*s", timeW, ts))

		line := fmt.Sprintf("%s%s %s %s %s %s", curMark, glyph, nn, nm, det, tsCell)
		if idx == m.cursor && m.theme.Mode == ModeColor {
			line = m.theme.Selected.Render(line)
		}
		body = append(body, renderedLine{text: line, rowCursor: idx})

		// Sub-progress bar for active downloads/batches (e.g. Homebrew 6-worker sliding pool!).
		if r.Status == state.StatusRunning && r.Progress != nil && r.Progress.Total > 0 {
			p := r.Progress
			subBar := RenderProgressBar(p.Current, p.Total, 16, m.theme)
			actStr := strings.Join(p.Active, ", ")
			subTxt := fmt.Sprintf("       %s %s %d/%d  %s",
				m.theme.Cyan.Render(p.Label), subBar, p.Current, p.Total,
				m.theme.Dim.Render(ClipRunes(actStr, innerW-38, m.theme.IsASCII())),
			)
			body = append(body, renderedLine{text: subTxt, rowCursor: -1})
		}

		// Inline expandable live log drawer!
		if m.expanded[r.ID] {
			logs := r.LogLines
			if len(logs) == 0 {
				body = append(body, renderedLine{text: "       " + m.theme.Dim.Render("(no output yet)"), rowCursor: -1})
			} else {
				tailN := 6
				start := len(logs) - tailN
				if start < 0 {
					start = 0
				}
				var drawerLines []string
				for _, ln := range logs[start:] {
					drawerLines = append(drawerLines, m.theme.Dim.Render(ClipRunes(SanitizeText(ln, m.theme.IsASCII()), innerW-12, m.theme.IsASCII())))
				}
				renderedDrawer := m.theme.DrawerBox.Render(strings.Join(drawerLines, "\n"))
				for _, dl := range strings.Split(renderedDrawer, "\n") {
					body = append(body, renderedLine{text: "     " + dl, rowCursor: -1})
				}
			}
		}
	}

	// ---- Viewport clipping (keeps cursor always visible on any terminal height) ----
	availH := m.height - 7
	if availH < 5 {
		availH = 5
	}
	cursorLine := 0
	for i, rl := range body {
		if rl.rowCursor == m.cursor {
			cursorLine = i
			break
		}
	}
	start := 0
	if len(body) > availH {
		if cursorLine >= availH-2 {
			start = cursorLine - availH + 3
		}
		if start+availH > len(body) {
			start = len(body) - availH
		}
		if start < 0 {
			start = 0
		}
	}
	end := start + availH
	if end > len(body) {
		end = len(body)
	}
	for _, rl := range body[start:end] {
		b.WriteString(rl.text + "\n")
	}

	b.WriteString("\n" + m.footerBar(innerW))
	return b.String()
}

func (m TUIModel) footerBar(w int) string {
	if m.cancelling {
		return m.theme.Yellow.Render(" Stopping running steps cleanly and saving finished results…")
	}
	pinTxt := "off"
	if m.pinAtEnd {
		pinTxt = "stay"
	}
	keys := fmt.Sprintf(" ↑/↓ select · Enter logs · l full-log · f filter[%s] · p pin[%s] · q quit", m.filter.label(), pinTxt)
	if m.done {
		if m.copiedMsg != "" {
			return m.theme.Green.Render(" ✔ " + m.copiedMsg + "  (q exit & print card)")
		}
		keys = " ✔ Done! ↑/↓ inspect · Enter/l logs · c copy md · o Software Update · q exit & print card"
	}
	return m.theme.Dim.Render(ClipRunes(keys, w, m.theme.IsASCII()))
}

func (m TUIModel) Result() *state.RunRecord { return m.runRec }
