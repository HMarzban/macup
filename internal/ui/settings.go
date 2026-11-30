package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/config"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// SettingsModel drives both the standalone `macup settings` TUI and the in-report Settings overlay.
type SettingsModel struct {
	theme        Theme
	initial      AppSettings
	cur          AppSettings
	rows         []settingRow
	cursor       int
	scroll       int
	dirty        bool
	saved        bool
	standalone   bool
	width        int
	height       int
	statusMsg    string
	statusWarn   bool
	saveFn       func(AppSettings) error
	saveNoticeFn func(AppSettings) (string, error)
	showArcade   bool
	arcade       ArcadeGame
	brandTap     brandTapTracker
}

// NewSettingsModel constructs an interactive Settings Studio with live preview.
func NewSettingsModel(cur AppSettings, theme Theme, standalone bool, saveFn func(AppSettings) error) SettingsModel {
	if cur.ScheduleMode == "" {
		cur.ScheduleMode = "prefetch"
	}
	if cur.ScheduleIntervalHours <= 0 {
		cur.ScheduleIntervalHours = 6
	}
	if cur.NotifyPolicy == "" {
		cur.NotifyPolicy = "actionable"
	}
	if cur.QuietStart == "" {
		cur.QuietStart = "22:00"
	}
	if cur.QuietEnd == "" {
		cur.QuietEnd = "08:00"
	}
	if cur.MinBatteryPct <= 0 {
		cur.MinBatteryPct = 40
	}
	cur.GreedyCasks = config.NormalizeGreedyCasks(cur.GreedyCasks)
	return SettingsModel{
		theme:      theme,
		initial:    cur,
		cur:        cur,
		rows:       settingsSchema(),
		standalone: standalone,
		width:      118,
		height:     36,
		saveFn:     saveFn,
	}
}

func (s SettingsModel) Init() tea.Cmd { return nil }

func (s SettingsModel) isAppearanceRow(idx int) bool {
	if idx < 0 || idx >= len(s.rows) {
		return false
	}
	return s.rows[idx].section == "APPEARANCE & PERSONALIZATION"
}

func (s SettingsModel) footerLinesForCursor() int {
	// Hairline + description + config/hint = 3; +1 Live Style Preview bar when Appearance row focused!
	if s.isAppearanceRow(s.cursor) {
		return 5
	}
	return 4
}

func (s SettingsModel) overlayBodyH() int {
	if s.standalone {
		return maxInt(10, s.height-7)
	}
	h := s.height - 8
	if h < 8 {
		h = 8
	}
	return h
}

func (s SettingsModel) listViewH(bodyH int) int {
	return maxInt(5, bodyH-CardChromeRows(s.theme)-s.footerLinesForCursor())
}

type settingsDispRow struct {
	text   string
	rowIdx int
}

func (s SettingsModel) buildDisplayRows(iw int) ([]settingsDispRow, int) {
	ascii := s.theme.IsASCII()
	t := s.theme
	var all []settingsDispRow
	lastSec := ""
	curLine := 0
	for i, r := range s.rows {
		if r.section != lastSec {
			if lastSec != "" {
				all = append(all, settingsDispRow{text: "", rowIdx: -1})
			}
			lastSec = r.section
			all = append(all, settingsDispRow{text: t.LaneHdr.Render(r.section), rowIdx: -1})
		}
		if i == s.cursor {
			curLine = len(all)
		}
		valStr := s.valueDisplay(r.id)
		lblW := maxInt(18, iw-lipgloss.Width(valStr)-6)
		lbl := PadRightRunes(SanitizeText(r.label, ascii), lblW, ascii)
		if i == s.cursor {
			core := FitLineLeftRight(t.Bold.Render(lbl), valStr, maxInt(16, iw-2))
			all = append(all, settingsDispRow{text: t.RenderHighlightRow(iw, true, core), rowIdx: i})
		} else {
			core := FitLineLeftRight(t.Dim.Render(lbl), valStr, maxInt(16, iw-2))
			all = append(all, settingsDispRow{text: "  " + core, rowIdx: i})
		}
	}
	return all, curLine
}

func (s SettingsModel) scrollForCursor(all []settingsDispRow, curLine, viewH int) int {
	scroll := keepCursorVisible(curLine, s.scroll, maxInt(1, viewH-1))
	// When moving up to the first item of a section (including cursor 0), keep its section header visible!
	if curLine > 0 && scroll == curLine && all[curLine-1].rowIdx < 0 {
		scroll = curLine - 1
	}
	maxOff := maxInt(0, len(all)-viewH)
	if scroll > maxOff {
		scroll = maxOff
	}
	if scroll < 0 {
		scroll = 0
	}
	return scroll
}

func (s *SettingsModel) syncScroll() {
	w := ShellWidth(s.width)
	mw := autopilotModalWidth(w)
	all, curLine := s.buildDisplayRows(CardInnerWidth(mw, s.theme))
	viewH := s.listViewH(s.overlayBodyH())
	s.scroll = s.scrollForCursor(all, curLine, viewH)
}

func (s *SettingsModel) applyLivePreview() Theme {
	SetUIPrefs(UIPrefs{
		Theme:     s.cur.Theme,
		Density:   s.cur.UIDensity,
		MaxWidth:  s.cur.MaxWidth,
		BrandIcon: s.cur.BrandIcon,
	})
	im := s.theme.IconMode
	if parsed, ok := ParseIconMode(s.cur.Icons); ok {
		if parsed == IconAuto {
			im = DetectTerminalIconSupport(nil).AutoMode
		} else {
			im = parsed
		}
	}
	mode := s.theme.Mode
	if im == IconASCII {
		mode = ModeASCII
	} else if mode == ModeASCII {
		mode = ModeColor
	}
	s.theme = NewThemeWithIcons(mode, im)
	return s.theme
}

func (s *SettingsModel) revertPreview() Theme {
	s.cur = s.initial
	s.dirty = false
	return s.applyLivePreview()
}

func cycleSlice(list []string, cur string, dir int) string {
	idx := 0
	for i, v := range list {
		if strings.EqualFold(v, cur) {
			idx = i
			break
		}
	}
	return list[(idx+dir+len(list))%len(list)]
}

func cycleInts(list []int, cur int, dir int) int {
	idx := 0
	for i, v := range list {
		if v == cur {
			idx = i
			break
		}
	}
	return list[(idx+dir+len(list))%len(list)]
}

func (s *SettingsModel) cycleQuietHours(dir int) {
	idx := 0
	for i, p := range quietHourPresets {
		if p[0] == s.cur.QuietStart && p[1] == s.cur.QuietEnd {
			idx = i
			break
		}
	}
	next := quietHourPresets[(idx+dir+len(quietHourPresets))%len(quietHourPresets)]
	s.cur.QuietStart = next[0]
	s.cur.QuietEnd = next[1]
}

func (s *SettingsModel) mutateCurrent(dir int) bool {
	if s.cursor < 0 || s.cursor >= len(s.rows) {
		return false
	}
	id := s.rows[s.cursor].id
	switch id {
	case "theme":
		s.cur.Theme = cycleSlice(ThemeNames, s.cur.Theme, dir)
	case "brand_icon":
		s.cur.BrandIcon = cycleSlice(BrandIconNames, s.cur.BrandIcon, dir)
	case "icons":
		s.cur.Icons = cycleSlice([]string{"auto", "nerd", "unicode", "ascii"}, s.cur.Icons, dir)
	case "ui_density":
		s.cur.UIDensity = cycleSlice(DensityNames, s.cur.UIDensity, dir)
	case "max_width":
		s.cur.MaxWidth = cycleInts([]int{0, 100, 120, 140, 160}, s.cur.MaxWidth, dir)
	case "font_info":
		s.statusMsg = "Resize terminal font via ⌘+/⌘- (iTerm2/Ghostty/VS Code) · Nerd Fonts: macup icons setup"
		return false
	case "sched_mode":
		s.cur.ScheduleMode = cycleSlice(autopilotModes, s.cur.ScheduleMode, dir)
	case "sched_cadence":
		s.cur.ScheduleIntervalHours = cycleInts([]int{2, 4, 6, 12, 24}, s.cur.ScheduleIntervalHours, dir)
	case "notify_policy":
		s.cur.NotifyPolicy = cycleSlice([]string{"actionable", "critical", "weekly", "off"}, s.cur.NotifyPolicy, dir)
	case "quiet_hours":
		s.cycleQuietHours(dir)
	case "min_battery":
		s.cur.MinBatteryPct = cycleInts([]int{20, 30, 40, 50, 60}, s.cur.MinBatteryPct, dir)
	case "defer_running":
		s.cur.DeferRunningApps = !s.cur.DeferRunningApps
	case "defer_major_casks":
		s.cur.DeferMajorCasks = !s.cur.DeferMajorCasks
	case "touchid":
		s.cur.PreferTouchID = !s.cur.PreferTouchID
	case "sparkle":
		s.cur.CheckSparkleUpdates = !s.cur.CheckSparkleUpdates
	case "retry":
		s.cur.AutoRetryTransient = !s.cur.AutoRetryTransient
	case "orphans":
		s.cur.AutoRemoveOrphans = !s.cur.AutoRemoveOrphans
	case "notify":
		s.cur.Notify = !s.cur.Notify
	case "max_parallel":
		s.cur.MaxParallelSteps = cycleInts([]int{2, 4, 6, 8, 12}, s.cur.MaxParallelSteps, dir)
	case "fetch_jobs":
		s.cur.FetchJobs = cycleInts([]int{2, 4, 6, 8}, s.cur.FetchJobs, dir)
	case "greedy_casks":
		s.cur.GreedyCasks = cycleSlice([]string{"auto-updates", "all", "none"}, s.cur.GreedyCasks, dir)
	case "node_channel":
		s.cur.NodeChannel = cycleSlice([]string{"lts", "current"}, s.cur.NodeChannel, dir)
	case "nvm_prune":
		s.cur.NvmPruneOld = !s.cur.NvmPruneOld
	default:
		return false
	}
	s.dirty = s.cur != s.initial
	s.statusMsg = ""
	s.applyLivePreview()
	return true
}

func (s *SettingsModel) resetDefaults() {
	def := config.Default()
	s.cur.Theme = def.Theme
	s.cur.BrandIcon = def.BrandIcon
	s.cur.Icons = def.Icons
	s.cur.UIDensity = def.UIDensity
	s.cur.MaxWidth = def.MaxWidth
	s.cur.ScheduleMode = def.Schedule.Mode
	s.cur.ScheduleIntervalHours = def.Schedule.IntervalHours
	s.cur.NotifyPolicy = def.Schedule.NotifyPolicy
	s.cur.QuietStart = def.Schedule.QuietStart
	s.cur.QuietEnd = def.Schedule.QuietEnd
	s.cur.MinBatteryPct = def.Schedule.MinBatteryPct
	s.cur.DeferRunningApps = def.DeferRunningApps
	s.cur.DeferMajorCasks = def.DeferMajorCasks
	s.cur.PreferTouchID = def.PreferTouchID
	s.cur.CheckSparkleUpdates = def.CheckSparkleUpdates
	s.cur.AutoRetryTransient = def.AutoRetryTransient
	s.cur.AutoRemoveOrphans = def.AutoRemoveOrphans
	s.cur.Notify = def.Notify
	s.cur.MaxParallelSteps = def.MaxParallelSteps
	s.cur.FetchJobs = def.FetchJobs
	s.cur.GreedyCasks = def.GreedyCasks
	s.cur.NodeChannel = def.NodeChannel
	s.cur.NvmPruneOld = def.NvmPruneOld
	s.dirty = s.cur != s.initial
	s.statusWarn = false
	s.statusMsg = "Reset to defaults — press [s] to save"
	s.applyLivePreview()
}

// SetSaveWithNotice wires an optional save callback that returns a live status banner message
// (e.g., confirming LaunchAgent reconciliation alongside config.toml persistence).
func (s *SettingsModel) SetSaveWithNotice(fn func(AppSettings) (string, error)) {
	s.saveNoticeFn = fn
}

func (s *SettingsModel) save() error {
	if s.saveNoticeFn != nil {
		msg, err := s.saveNoticeFn(s.cur)
		if err != nil {
			s.statusWarn = true
			s.statusMsg = "Save failed: " + err.Error()
			return err
		}
		s.initial = s.cur
		s.dirty = false
		s.saved = true
		s.statusWarn = false
		if msg != "" {
			s.statusMsg = msg
		} else {
			s.statusMsg = "✔ Saved preferences to " + s.cur.ConfigPath
		}
		return nil
	}
	if s.saveFn != nil {
		if err := s.saveFn(s.cur); err != nil {
			s.statusWarn = true
			s.statusMsg = "Save failed: " + err.Error()
			return err
		}
	}
	s.initial = s.cur
	s.dirty = false
	s.saved = true
	s.statusWarn = false
	s.statusMsg = "✔ Saved preferences to " + s.cur.ConfigPath
	return nil
}

// HandleMouse handles left-click focus and click-to-toggle/cycle on Settings Studio rows
// for BOTH standalone `macup settings` and the in-report Settings overlay.
func (s *SettingsModel) HandleMouse(x, y, bodyTopY, w, bodyH int) bool {
	mw := autopilotModalWidth(w)
	padLeft := 0
	if mw < w {
		padLeft = (w - mw) / 2
	}
	relX := x - ShellMarginCols(s.width) - padLeft
	if relX < 0 || relX >= mw {
		return false
	}
	hdrRows := 3
	if s.theme.IsASCII() {
		hdrRows = 1
	}
	rowY := y - bodyTopY - hdrRows
	viewH := s.listViewH(bodyH)
	if rowY < 0 || rowY >= viewH {
		return false
	}
	all, curLine := s.buildDisplayRows(CardInnerWidth(mw, s.theme))
	scroll := s.scrollForCursor(all, curLine, viewH)
	lineIdx := scroll + rowY
	if lineIdx < 0 || lineIdx >= len(all) || all[lineIdx].rowIdx < 0 {
		return false
	}
	target := all[lineIdx].rowIdx
	wasCur := s.cursor == target
	s.cursor = target
	s.scroll = scroll
	s.syncScroll()
	// Clicking an already-focused row OR clicking in the right value column immediately toggles/cycles it!
	if wasCur || relX >= mw*55/100 {
		return s.mutateCurrent(1)
	}
	return true
}

// Update handles Bubble Tea events when running standalone (`macup settings`).
func (s SettingsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width = msg.Width
		s.height = msg.Height
		s.syncScroll()
		if s.showArcade {
			s.arcade.Resize(ShellWidth(s.width), maxInt(10, s.height-7))
		}
		return s, nil
	case arcadeTickMsg:
		if s.showArcade && msg.seq == s.arcade.seq {
			s.arcade.Step()
			return s, s.arcade.tickCmd()
		}
		return s, nil
	case tea.MouseMsg:
		if s.showArcade {
			s.arcade.HandleMouse(msg, ShellWidth(s.width), maxInt(10, s.height-7), ShellMarginCols(s.width))
			return s, nil
		}
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelUp {
			if s.cursor > 0 {
				s.cursor--
				s.syncScroll()
			}
		} else if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelDown {
			if s.cursor < len(s.rows)-1 {
				s.cursor++
				s.syncScroll()
			}
		} else if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
			relX := msg.X - ShellMarginCols(s.width)
			if msg.Y == 0 && relX >= 0 && relX < 15 {
				unlock, hint := s.brandTap.tap(s.theme.Icons.Brand)
				if unlock {
					s.arcade = NewArcadeGame()
					s.arcade.Resize(ShellWidth(s.width), maxInt(10, s.height-7))
					s.arcade.seq++
					s.showArcade = true
					s.statusMsg = ""
					return s, s.arcade.tickCmd()
				}
				s.statusMsg = hint
				return s, nil
			}
			// Standalone header: 1 masthead + 1 rule + 1 blank = bodyTopY 3
			s.HandleMouse(msg.X, msg.Y, 3, ShellWidth(s.width), maxInt(10, s.height-7))
		}
		return s, nil
	case tea.KeyMsg:
		if s.showArcade {
			closed, quitApp := s.arcade.HandleKey(msg)
			if quitApp {
				return s, tea.Quit
			}
			if closed {
				s.showArcade = false
			}
			return s, nil
		}
		closed, _ := s.HandleKey(msg)
		if closed {
			return s, tea.Quit
		}
	}
	return s, nil
}

// HandleKey processes a key event; returns (closed, savedNow).
func (s *SettingsModel) HandleKey(msg tea.KeyMsg) (closed bool, savedNow bool) {
	switch msg.String() {
	case "esc", "q", "ctrl+c":
		if s.dirty {
			s.revertPreview()
		}
		return true, false
	case "up", "k":
		if s.cursor > 0 {
			s.cursor--
			s.syncScroll()
		}
	case "down", "j":
		if s.cursor < len(s.rows)-1 {
			s.cursor++
			s.syncScroll()
		}
	case "pgup", "ctrl+u":
		s.cursor = maxInt(0, s.cursor-6)
		s.syncScroll()
	case "pgdown", "ctrl+d":
		if len(s.rows) > 0 {
			s.cursor = minInt(len(s.rows)-1, s.cursor+6)
			s.syncScroll()
		}
	case "g", "home":
		s.cursor = 0
		s.syncScroll()
	case "G", "end":
		if len(s.rows) > 0 {
			s.cursor = len(s.rows) - 1
			s.syncScroll()
		}
	case "left", "h":
		s.mutateCurrent(-1)
	case "right", "l", " ", "enter":
		s.mutateCurrent(1)
	case "r":
		s.resetDefaults()
	case "s":
		if err := s.save(); err == nil {
			return false, true
		}
	}
	return false, false
}

func (s SettingsModel) valueDisplay(id string) string {
	t := s.theme
	boolPill := func(v bool) string {
		if v {
			return t.RenderPill("ON", t.PillSoftOK)
		}
		return t.RenderPill("OFF", t.PillTag)
	}
	switch id {
	case "theme":
		sw := ThemeSwatches(s.cur.Theme, DetectTerminalBgRGB(nil))
		dots := ""
		if t.Mode == ModeColor {
			dots = "  " +
				lipgloss.NewStyle().Foreground(sw[0]).Render("●") + " " +
				lipgloss.NewStyle().Foreground(sw[1]).Render("●") + " " +
				lipgloss.NewStyle().Foreground(sw[2]).Render("●") + " " +
				lipgloss.NewStyle().Foreground(sw[3]).Render("●")
		}
		return t.CyanBold.Render(s.cur.Theme) + dots
	case "brand_icon":
		g := BrandGlyphFor(s.cur.BrandIcon, t.IconMode)
		return t.Title.Render(g) + "  " + t.Bold.Render(s.cur.BrandIcon)
	case "icons":
		return t.Cyan.Render(s.cur.Icons)
	case "ui_density":
		return t.Bold.Render(s.cur.UIDensity)
	case "max_width":
		if s.cur.MaxWidth == 0 {
			return t.Bold.Render("auto (full)")
		}
		return t.Bold.Render(fmt.Sprintf("%d cols", s.cur.MaxWidth))
	case "font_info":
		return t.Dim.Render(fmt.Sprintf("%s · bg %s", fallbackStr(s.cur.TerminalSummary, "terminal"), s.cur.BgHex))
	case "sched_mode":
		if s.cur.ScheduleMode == "smart-apply" {
			return t.RenderPill("smart-apply", t.PillSoftOK)
		}
		if s.cur.ScheduleMode == "off" {
			return t.RenderPill("off", t.PillTag)
		}
		return t.RenderPill("prefetch", t.PillInfo)
	case "sched_cadence":
		return t.Bold.Render(fmt.Sprintf("every %dh", s.cur.ScheduleIntervalHours))
	case "notify_policy":
		return t.Cyan.Render(s.cur.NotifyPolicy)
	case "quiet_hours":
		if s.cur.QuietStart == s.cur.QuietEnd {
			return t.Dim.Render("off")
		}
		return t.Bold.Render(s.cur.QuietStart + "–" + s.cur.QuietEnd)
	case "min_battery":
		return t.Bold.Render(fmt.Sprintf("%d%%", s.cur.MinBatteryPct))
	case "defer_running":
		return boolPill(s.cur.DeferRunningApps)
	case "defer_major_casks":
		return boolPill(s.cur.DeferMajorCasks)
	case "touchid":
		return boolPill(s.cur.PreferTouchID)
	case "sparkle":
		return boolPill(s.cur.CheckSparkleUpdates)
	case "retry":
		return boolPill(s.cur.AutoRetryTransient)
	case "orphans":
		return boolPill(s.cur.AutoRemoveOrphans)
	case "notify":
		return boolPill(s.cur.Notify)
	case "max_parallel":
		return t.Bold.Render(fmt.Sprintf("%d steps", s.cur.MaxParallelSteps))
	case "fetch_jobs":
		return t.Bold.Render(fmt.Sprintf("%d workers", s.cur.FetchJobs))
	case "greedy_casks":
		return t.Bold.Render(s.cur.GreedyCasks)
	case "node_channel":
		return t.Bold.Render(s.cur.NodeChannel)
	case "nvm_prune":
		return boolPill(s.cur.NvmPruneOld)
	default:
		return ""
	}
}

func (s SettingsModel) renderStylePreviewBar(iw int) string {
	t := s.theme
	ascii := t.IsASCII()
	ic := t.Icons
	ver := ColorizeArrows("gh 2.1 -> 2.2", t, t.Bold)
	bar := t.Subtle.Render("preview  ") +
		t.Title.Render(IconPrefix(ic.Brand, "macup")) + "  " +
		t.RenderPill(IconPrefix(ic.StatusOK, "ALL GOOD"), t.PillOK) + "  " +
		ver + "  " +
		t.RenderKeyHint("a", "adopt", true)
	return TruncateStyled(bar, iw, ascii)
}

// RenderOverlay renders the Settings Studio inside an existing bodyH (used both in ReportModel & standalone).
func (s SettingsModel) RenderOverlay(w, bodyH int) string {
	ascii := s.theme.IsASCII()
	t := s.theme
	ic := t.Icons

	mw := autopilotModalWidth(w)
	iw := CardInnerWidth(mw, t)
	viewH := s.listViewH(bodyH)

	all, curLine := s.buildDisplayRows(iw)
	scroll := s.scrollForCursor(all, curLine, viewH)
	end := minInt(len(all), scroll+viewH)
	var lines []string
	for _, dr := range all[scroll:end] {
		lines = append(lines, dr.text)
	}
	for len(lines) < viewH {
		lines = append(lines, "")
	}

	// Bottom live description + optional 1-line Live Style Preview bar inside card
	lines = append(lines, RenderHairline(t, iw))
	if len(s.rows) == 0 {
		return RenderTitledCard("Preferences", "", lines, mw, 0, t.BorderFocus, t.BorderFocusC, t)
	}
	if s.cursor < 0 {
		s.cursor = 0
	} else if s.cursor >= len(s.rows) {
		s.cursor = len(s.rows) - 1
	}
	if s.isAppearanceRow(s.cursor) {
		lines = append(lines, s.renderStylePreviewBar(iw))
	}
	sel := s.rows[s.cursor]
	desc := sel.desc
	if sel.id == "theme" {
		desc = fmt.Sprintf("%s — %s", s.cur.Theme, ThemeDescription(s.cur.Theme))
	} else if sel.id == "font_info" {
		desc = fmt.Sprintf("%s · %s", s.cur.FontSummary, sel.desc)
	}
	if s.statusMsg != "" {
		stSty := t.GreenBold
		if s.statusWarn {
			stSty = t.RedBold
		}
		lines = append(lines, stSty.Render(ClipRunes(SanitizeText(s.statusMsg, ascii), iw, ascii)))
	} else {
		lines = append(lines, t.Dim.Render(ClipRunes(SanitizeText(desc, ascii), iw, ascii)))
	}
	metaRight := t.Subtle.Render(SanitizeText(sel.hint, ascii))
	lines = append(lines, FitLineLeftRight(t.Subtle.Render("config: "+leftClipPath(s.cur.ConfigPath, iw/2, ascii)), metaRight, iw))

	meta := fmt.Sprintf("theme:%s · icons:%s", s.cur.Theme, s.cur.Icons)
	if s.dirty && t.Mode == ModeColor {
		meta = t.RenderPill("unsaved changes", t.PillSoftWarn)
	}
	meta = prependScrollRange(meta, scroll, viewH, len(all), t)
	card := RenderTitledCard(IconPrefix(ic.Brand, "Preferences & Theme Studio"), meta, lines, mw, 0, t.BorderFocus, t.BorderFocusC, t)

	cardLines := strings.Split(card, "\n")
	padLeft := ""
	if mw < w {
		padLeft = strings.Repeat(" ", (w-mw)/2)
	}
	var out []string
	for _, cl := range cardLines {
		if len(out) >= bodyH {
			break
		}
		out = append(out, padLeft+cl)
	}
	return padToHeight(strings.Join(out, "\n"), bodyH)
}

// View renders the standalone `macup settings` full-screen Bubble Tea app.
func (s SettingsModel) View() string {
	w := ShellWidth(s.width)
	t := s.theme
	kh := func(k, l string) string { return t.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return t.RenderKeyHint(k, l, true) }

	bodyH := maxInt(10, s.height-7)
	if s.showArcade {
		top := RenderShellMasthead(t, config.Version, IconPrefix(t.Icons.Brand, "SECRET ARCADE"), t.PillPar, "", s.arcade.rankTitle(), w)
		body := s.arcade.Render(w, bodyH, t)
		foot := s.arcade.RenderFooter(t, "back to settings", w)
		return ShellMargin(top+"\n"+RenderRule(t, w)+"\n\n"+body+"\n\n"+foot, s.width)
	}
	top := RenderShellMasthead(t, config.Version, IconPrefix(t.Icons.Brand, "SETTINGS"), t.PillInfo, "", fmt.Sprintf("bg %s · live preview", s.cur.BgHex), w)
	body := s.RenderOverlay(w, bodyH)
	right := kh("Esc", "close")
	hints := []string{kh("↑/↓", "nav")}
	if s.cursor >= 0 && s.cursor < len(s.rows) && s.rows[s.cursor].id != "font_info" {
		hints = append(hints, kh("←/→ Space", "change"))
	}
	if s.dirty {
		hints = append(hints, kha("s", "save config.toml"))
	} else {
		hints = append(hints, kh("s", "save"))
	}
	hints = append(hints, kh("r", "defaults"))
	left := FitKeyHints(hints, maxInt(16, w-lipgloss.Width(right)-3))
	foot := RenderShellFooter(t, left, right, w)
	return ShellMargin(top+"\n"+RenderRule(t, w)+"\n\n"+body+"\n\n"+foot, s.width)
}

// Theme returns the live-previewed theme currently active in the Settings Studio.
func (s SettingsModel) Theme() Theme { return s.theme }

// Current returns the currently selected (possibly unsaved) AppSettings snapshot.
func (s SettingsModel) Current() AppSettings { return s.cur }

// StatusMsg returns the current bottom status banner message.
func (s SettingsModel) StatusMsg() string { return s.statusMsg }
