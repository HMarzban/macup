package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/config"
)

// AppSettings captures every user-configurable appearance, icon/font, safety,
// and performance preference exposed in the interactive Settings Studio.
type AppSettings struct {
	// Appearance & Personalization
	Theme     string
	BrandIcon string
	Icons     string
	UIDensity string
	MaxWidth  int

	// Safety & Behavior
	DeferRunningApps    bool
	PreferTouchID       bool
	CheckSparkleUpdates bool
	AutoRetryTransient  bool
	AutoRemoveOrphans   bool
	Notify              bool

	// Performance & Policies
	MaxParallelSteps int
	FetchJobs        int
	GreedyCasks      string
	NodeChannel      string
	NvmPruneOld      bool

	// Read-only live environment diagnostics
	TerminalSummary string
	FontSummary     string
	BgHex           string
	ConfigPath      string
}

// AppSettingsFromConfig snapshots current config + live terminal telemetry into AppSettings.
func AppSettingsFromConfig(cfg *config.Config) AppSettings {
	if cfg == nil {
		cfg = config.Default()
	}
	det := DetectTerminalIconSupport(nil)
	bg := DetectTerminalBgRGB(nil)
	fontSum := fmt.Sprintf("%d Nerd fonts installed", det.TotalNerdFonts)
	if det.ConfiguredNerd && det.Reason != "" {
		fontSum = det.Reason
	} else if det.BuiltinNerd {
		fontSum = det.Terminal + " built-in Nerd Font symbols"
	}
	return AppSettings{
		Theme:               cfg.Theme,
		BrandIcon:           cfg.BrandIcon,
		Icons:               cfg.Icons,
		UIDensity:           cfg.UIDensity,
		MaxWidth:            cfg.MaxWidth,
		DeferRunningApps:    cfg.DeferRunningApps,
		PreferTouchID:       cfg.PreferTouchID,
		CheckSparkleUpdates: cfg.CheckSparkleUpdates,
		AutoRetryTransient:  cfg.AutoRetryTransient,
		AutoRemoveOrphans:   cfg.AutoRemoveOrphans,
		Notify:              cfg.Notify,
		MaxParallelSteps:    cfg.MaxParallelSteps,
		FetchJobs:           cfg.FetchJobs,
		GreedyCasks:         cfg.GreedyCasks,
		NodeChannel:         cfg.NodeChannel,
		NvmPruneOld:         cfg.NvmPruneOld,
		TerminalSummary:     det.Terminal,
		FontSummary:         fontSum,
		BgHex:               bg.hex(),
		ConfigPath:          cfg.ConfigPath,
	}
}

type settingRow struct {
	id      string
	section string
	label   string
	desc    string
	hint    string
}

func settingsSchema() []settingRow {
	return []settingRow{
		{id: "theme", section: "APPEARANCE & PERSONALIZATION", label: "Color Theme", desc: "Background-adaptive palette with WCAG contrast enforcement against your terminal.", hint: "←/→ cycle 6 themes"},
		{id: "brand_icon", section: "APPEARANCE & PERSONALIZATION", label: "Brand Icon", desc: "Custom emblem shown in the masthead & banners. Hint: click it 5× in macup report!", hint: "←/→ cycle 6 icons"},
		{id: "icons", section: "APPEARANCE & PERSONALIZATION", label: "Icon Tier", desc: "auto detects Nerd Font support per terminal; nerd / unicode / ascii override.", hint: "←/→ cycle icon tier"},
		{id: "ui_density", section: "APPEARANCE & PERSONALIZATION", label: "Layout Density", desc: "Controls card inner horizontal padding across all panels (compact / comfortable / spacious).", hint: "←/→ cycle density"},
		{id: "max_width", section: "APPEARANCE & PERSONALIZATION", label: "Max Layout Width", desc: "0 (auto) uses your full terminal width up to 220 cols; cap at 100–160 for ultrawide monitors.", hint: "←/→ cycle width cap"},
		{id: "font_info", section: "APPEARANCE & PERSONALIZATION", label: "Terminal & Font", desc: "Font family & size are controlled by your terminal (iTerm2: ⌘+/⌘-, Ghostty: font-size in config). Run 'macup icons setup' for Symbols Nerd Font.", hint: "info · live detected"},

		{id: "defer_running", section: "SAFETY & BEHAVIOR", label: "Protect Running Apps", desc: "Pre-fetch outdated GUI casks into cache and defer install when the app is open.", hint: "Space toggle"},
		{id: "touchid", section: "SAFETY & BEHAVIOR", label: "Touch ID for Sudo", desc: "Use macOS Touch ID first with password fallback for privileged cask installs.", hint: "Space toggle"},
		{id: "sparkle", section: "SAFETY & BEHAVIOR", label: "Audit /Applications", desc: "Scan unmanaged /Applications apps and check Sparkle appcasts for updates.", hint: "Space toggle"},
		{id: "retry", section: "SAFETY & BEHAVIOR", label: "Auto-Retry Transient", desc: "Automatically retry flaky network, HTTP 429/5xx, or Brew lock errors once.", hint: "Space toggle"},
		{id: "orphans", section: "SAFETY & BEHAVIOR", label: "Auto-Remove Orphans", desc: "Run 'brew autoremove' during parallel housekeeping to prune unused dependencies.", hint: "Space toggle"},
		{id: "notify", section: "SAFETY & BEHAVIOR", label: "Desktop Notifications", desc: "Send macOS Notification Center summaries after runs complete.", hint: "Space toggle"},

		{id: "max_parallel", section: "PERFORMANCE & POLICIES", label: "Parallel DAG Workers", desc: "Maximum concurrent update steps running in parallel across DAG lanes.", hint: "←/→ adjust 2..12"},
		{id: "fetch_jobs", section: "PERFORMANCE & POLICIES", label: "Concurrent Brew Fetches", desc: "Sliding-window parallel Homebrew download workers (casks fetched first).", hint: "←/→ adjust 2..8"},
		{id: "greedy_casks", section: "PERFORMANCE & POLICIES", label: "Greedy Cask Upgrades", desc: "all = upgrade auto-updating casks via Homebrew too; none = skip auto-updating casks.", hint: "Space toggle"},
		{id: "node_channel", section: "PERFORMANCE & POLICIES", label: "Node.js (nvm) Channel", desc: "Track latest LTS release line (lts) or bleeding-edge current release (current).", hint: "Space toggle"},
		{id: "nvm_prune", section: "PERFORMANCE & POLICIES", label: "Prune Old nvm Patches", desc: "Remove superseded patch versions within kept Node major lines after upgrades.", hint: "Space toggle"},
	}
}

// SettingsModel drives both the standalone `macup settings` TUI and the in-report Settings overlay.
type SettingsModel struct {
	theme      Theme
	initial    AppSettings
	cur        AppSettings
	rows       []settingRow
	cursor     int
	scroll     int
	dirty      bool
	saved      bool
	standalone bool
	width      int
	height     int
	statusMsg  string
	saveFn     func(AppSettings) error
}

// NewSettingsModel constructs an interactive Settings Studio with live preview.
func NewSettingsModel(cur AppSettings, theme Theme, standalone bool, saveFn func(AppSettings) error) SettingsModel {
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
	case "defer_running":
		s.cur.DeferRunningApps = !s.cur.DeferRunningApps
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
		s.cur.GreedyCasks = cycleSlice([]string{"all", "none"}, s.cur.GreedyCasks, dir)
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
	s.cur.DeferRunningApps = def.DeferRunningApps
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
	s.statusMsg = "Reset to defaults — press [s] to save"
	s.applyLivePreview()
}

func (s *SettingsModel) save() error {
	if s.saveFn != nil {
		if err := s.saveFn(s.cur); err != nil {
			s.statusMsg = "Save failed: " + err.Error()
			return err
		}
	}
	s.initial = s.cur
	s.dirty = false
	s.saved = true
	s.statusMsg = "✔ Saved preferences to " + s.cur.ConfigPath
	return nil
}

// Update handles Bubble Tea events when running standalone (`macup settings`).
func (s SettingsModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		s.width = msg.Width
		s.height = msg.Height
		return s, nil
	case tea.MouseMsg:
		if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelUp {
			if s.cursor > 0 {
				s.cursor--
			}
		} else if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonWheelDown {
			if s.cursor < len(s.rows)-1 {
				s.cursor++
			}
		}
		return s, nil
	case tea.KeyMsg:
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
		}
	case "down", "j":
		if s.cursor < len(s.rows)-1 {
			s.cursor++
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
	case "defer_running":
		return boolPill(s.cur.DeferRunningApps)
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

// RenderOverlay renders the Settings Studio inside an existing bodyH (used both in ReportModel & standalone).
func (s SettingsModel) RenderOverlay(w, bodyH int) string {
	ascii := s.theme.IsASCII()
	t := s.theme
	ic := t.Icons

	mw := w
	if w >= 104 {
		mw = minInt(100, w-4)
	}
	iw := CardInnerWidth(mw, t)
	chromeH := CardChromeRows(t)
	viewH := maxInt(6, bodyH-chromeH-4) // reserve 4 lines for footer info box inside card

	type dispRow struct {
		text   string
		rowIdx int
	}
	var all []dispRow
	lastSec := ""
	curLine := 0
	for i, r := range s.rows {
		if r.section != lastSec {
			if lastSec != "" {
				all = append(all, dispRow{text: "", rowIdx: -1})
			}
			lastSec = r.section
			all = append(all, dispRow{text: t.LaneHdr.Render(r.section), rowIdx: -1})
		}
		if i == s.cursor {
			curLine = len(all)
		}
		valStr := s.valueDisplay(r.id)
		lblW := maxInt(18, iw-lipgloss.Width(valStr)-6)
		lbl := PadRightRunes(SanitizeText(r.label, ascii), lblW, ascii)
		if i == s.cursor {
			core := FitLineLeftRight(t.Bold.Render(lbl), valStr, maxInt(16, iw-2))
			all = append(all, dispRow{text: t.RenderHighlightRow(iw, true, core), rowIdx: i})
		} else {
			core := FitLineLeftRight(t.Dim.Render(lbl), valStr, maxInt(16, iw-2))
			all = append(all, dispRow{text: "  " + core, rowIdx: i})
		}
	}

	scroll := keepCursorVisible(curLine, s.scroll, maxInt(1, viewH-1))
	end := minInt(len(all), scroll+viewH)
	var lines []string
	for _, dr := range all[scroll:end] {
		lines = append(lines, dr.text)
	}
	for len(lines) < viewH {
		lines = append(lines, "")
	}

	// Bottom live description + font telemetry panel inside card
	lines = append(lines, RenderHairline(t, iw))
	sel := s.rows[s.cursor]
	desc := sel.desc
	if sel.id == "theme" {
		desc = fmt.Sprintf("%s — %s", s.cur.Theme, ThemeDescription(s.cur.Theme))
	} else if sel.id == "font_info" {
		desc = fmt.Sprintf("%s · %s", s.cur.FontSummary, sel.desc)
	}
	if s.statusMsg != "" {
		lines = append(lines, t.GreenBold.Render(ClipRunes(SanitizeText(s.statusMsg, ascii), iw, ascii)))
	} else {
		lines = append(lines, t.Dim.Render(ClipRunes(SanitizeText(desc, ascii), iw, ascii)))
	}
	metaRight := t.Subtle.Render(SanitizeText(sel.hint, ascii))
	if s.dirty {
		metaRight = t.RenderPill("unsaved · [s] save", t.PillSoftWarn)
	}
	lines = append(lines, FitLineLeftRight(t.Subtle.Render("config: "+leftClipPath(s.cur.ConfigPath, iw/2, ascii)), metaRight, iw))

	meta := fmt.Sprintf("theme:%s · icons:%s", s.cur.Theme, s.cur.Icons)
	if s.dirty && t.Mode == ModeColor {
		meta = t.RenderPill("unsaved changes", t.PillSoftWarn)
	}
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

	top := RenderShellMasthead(t, config.Version, IconPrefix(t.Icons.Brand, "SETTINGS"), t.PillInfo, "", fmt.Sprintf("bg %s · live preview", s.cur.BgHex), w)
	bodyH := maxInt(10, s.height-7)
	body := s.RenderOverlay(w, bodyH)
	right := kh("Esc", "close")
	left := FitKeyHints([]string{kh("↑/↓", "nav"), kh("←/→ Space", "change"), kha("s", "save to config.toml"), kh("r", "defaults")}, maxInt(16, w-lipgloss.Width(right)-3))
	foot := RenderShellFooter(t, left, right, w)
	return ShellMargin(top+"\n"+RenderRule(t, w)+"\n\n"+body+"\n\n"+foot, s.width)
}

// Theme returns the live-previewed theme currently active in the Settings Studio.
func (s SettingsModel) Theme() Theme { return s.theme }

// Current returns the currently selected (possibly unsaved) AppSettings snapshot.
func (s SettingsModel) Current() AppSettings { return s.cur }

// RenderSettingsSummaryCard renders a clean static summary card (for --plain or non-TTY `macup settings`).
func RenderSettingsSummaryCard(cur AppSettings, theme Theme, w int) string {
	ascii := theme.IsASCII()
	mw := "auto (full)"
	if cur.MaxWidth > 0 {
		mw = fmt.Sprintf("%d cols", cur.MaxWidth)
	}
	lines := []string{
		SanitizeText(fmt.Sprintf("%-22s  %s (%s)", "Theme", cur.Theme, ThemeDescription(cur.Theme)), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s (%s)", "Brand Icon", cur.BrandIcon, BrandGlyphFor(cur.BrandIcon, theme.IconMode)), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s", "Icons", cur.Icons), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s  ·  max width: %s", "Layout Density", cur.UIDensity, mw), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s · %s · bg %s", "Terminal & Font", fallbackStr(cur.TerminalSummary, "unknown"), cur.FontSummary, cur.BgHex), ascii),
		SanitizeText(fmt.Sprintf("%-22s  defer_running=%v  touchid=%v  sparkle=%v  retry=%v  orphans=%v  notify=%v",
			"Safety & Behavior", cur.DeferRunningApps, cur.PreferTouchID, cur.CheckSparkleUpdates, cur.AutoRetryTransient, cur.AutoRemoveOrphans, cur.Notify), ascii),
		SanitizeText(fmt.Sprintf("%-22s  parallel=%d  fetch_jobs=%d  greedy=%s  node=%s  nvm_prune=%v",
			"Performance", cur.MaxParallelSteps, cur.FetchJobs, cur.GreedyCasks, cur.NodeChannel, cur.NvmPruneOld), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s", "Config File", cur.ConfigPath), ascii),
	}
	return RenderTitledCard(IconPrefix(theme.Icons.Brand, "macup settings"), "config.toml", lines, w, 0, theme.Border, theme.BorderFg, theme)
}
