package ui

import (
	"fmt"

	"github.com/HMarzban/macup/internal/config"
)

// AppSettings captures every user-configurable appearance, icon/font, safety,
// autopilot/notification, and performance preference exposed in the interactive Settings Studio.
type AppSettings struct {
	// Appearance & Personalization
	Theme     string
	BrandIcon string
	Icons     string
	UIDensity string
	MaxWidth  int

	// Safety & Behavior
	DeferRunningApps    bool
	DeferMajorCasks     bool
	PreferTouchID       bool
	CheckSparkleUpdates bool
	AutoRetryTransient  bool
	AutoRemoveOrphans   bool
	Notify              bool

	// Autopilot & Notifications ([schedule] section)
	ScheduleMode          string // "off" | "prefetch" | "smart-apply"
	ScheduleIntervalHours int    // 2 | 4 | 6 | 12 | 24
	NotifyPolicy          string // "actionable" | "critical" | "weekly" | "off"
	QuietStart            string // e.g. "22:00"
	QuietEnd              string // e.g. "08:00"
	DailyAt               string // "HH:MM" when the schedule is a daily time
	DailyReplaced         bool   // an interval was chosen instead of DailyAt
	MinBatteryPct         int    // 0 (off) | 20 | 30 | 40 | 50 | 60

	// Performance & Policies
	MaxParallelSteps int
	FetchJobs        int
	GreedyCasks      string // "auto-updates" | "all" | "none"
	NodeChannel      string
	NvmPruneOld      bool

	// Read-only live environment diagnostics
	TerminalSummary string
	FontSummary     string
	BgHex           string
	ConfigPath      string
}

var quietHourPresets = [][2]string{
	{"22:00", "08:00"},
	{"23:00", "07:00"},
	{"21:00", "09:00"},
	{"00:00", "00:00"}, // off
}

// AppSettingsFromConfig snapshots current config + live terminal telemetry into AppSettings.
func AppSettingsFromConfig(cfg *config.Config) AppSettings {
	if cfg == nil {
		cfg = config.Default()
	}
	det := DetectTerminalIconSupport(nil)
	bg := DetectTerminalBgRGB(nil)
	fontSum := pluralStr(det.TotalNerdFonts, "Nerd font installed", "Nerd fonts installed")
	if det.ConfiguredNerd && det.Reason != "" {
		fontSum = det.Reason
	} else if det.BuiltinNerd {
		fontSum = det.Terminal + " built-in Nerd Font symbols"
	}
	daily := ""
	if h, m := cfg.Schedule.Hour, cfg.Schedule.Minute; h >= 0 && h <= 23 {
		daily = fmt.Sprintf("%02d:%02d", h, max(0, min(m, 59)))
	}
	return AppSettings{
		Theme:                 cfg.Theme,
		BrandIcon:             cfg.BrandIcon,
		Icons:                 cfg.Icons,
		UIDensity:             cfg.UIDensity,
		MaxWidth:              cfg.MaxWidth,
		DeferRunningApps:      cfg.DeferRunningApps,
		DeferMajorCasks:       cfg.DeferMajorCasks,
		PreferTouchID:         cfg.PreferTouchID,
		CheckSparkleUpdates:   cfg.CheckSparkleUpdates,
		AutoRetryTransient:    cfg.AutoRetryTransient,
		AutoRemoveOrphans:     cfg.AutoRemoveOrphans,
		Notify:                cfg.Notify,
		ScheduleMode:          config.NormalizeScheduleMode(cfg.Schedule.Mode),
		ScheduleIntervalHours: cfg.Schedule.IntervalHours,
		DailyAt:               daily,
		NotifyPolicy:          config.NormalizeNotifyPolicy(cfg.Schedule.NotifyPolicy),
		QuietStart:            fallbackStr(cfg.Schedule.QuietStart, "22:00"),
		QuietEnd:              fallbackStr(cfg.Schedule.QuietEnd, "08:00"),
		MinBatteryPct:         cfg.Schedule.MinBatteryPct,
		MaxParallelSteps:      cfg.MaxParallelSteps,
		FetchJobs:             cfg.FetchJobs,
		GreedyCasks:           cfg.GreedyCasks,
		NodeChannel:           cfg.NodeChannel,
		NvmPruneOld:           cfg.NvmPruneOld,
		TerminalSummary:       det.Terminal,
		FontSummary:           fontSum,
		BgHex:                 bg.hex(),
		ConfigPath:            cfg.ConfigPath,
	}
}

// cadence is how often the background check runs. A daily time wins over the
// interval until an interval is chosen.
func (a AppSettings) cadence() string {
	if a.DailyAt != "" && !a.DailyReplaced {
		return "daily at " + a.DailyAt
	}
	return fmt.Sprintf("every %dh", a.ScheduleIntervalHours)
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

		{id: "sched_mode", section: "AUTOPILOT & NOTIFICATIONS", label: "Autopilot Mode", desc: "off: manual only. prefetch: download ahead, install nothing. smart-apply: install safe updates. Saving a new mode adds or removes the background agent.", hint: "←/→ cycle mode"},
		{id: "sched_cadence", section: "AUTOPILOT & NOTIFICATIONS", label: "Autopilot Cadence", desc: "Interval between background Autopilot checks when on a periodic schedule.", hint: "←/→ adjust 2h..24h"},
		{id: "notify_policy", section: "AUTOPILOT & NOTIFICATIONS", label: "Notification Policy", desc: "actionable = unsnoozed updates; critical = macOS/failures/rollbacks only; weekly = digest; off = silent.", hint: "←/→ cycle policy"},
		{id: "quiet_hours", section: "AUTOPILOT & NOTIFICATIONS", label: "Quiet Hours", desc: "Suppress background Notification Center alerts during overnight quiet window.", hint: "←/→ cycle window"},
		{id: "min_battery", section: "AUTOPILOT & NOTIFICATIONS", label: "Min Battery Guard", desc: "Pause background Autopilot on battery below this charge threshold (Low Power Mode always pauses).", hint: "←/→ adjust 20%..60%"},

		{id: "defer_running", section: "SAFETY & BEHAVIOR", label: "Protect Running Apps", desc: "Pre-fetch outdated GUI casks into cache and defer install when the app is open.", hint: "Space toggle"},
		{id: "defer_major_casks", section: "SAFETY & BEHAVIOR", label: "Defer Major Casks", desc: "Defer major-version GUI cask upgrades (may include breaking changes or paid upgrades) for manual review.", hint: "Space toggle"},
		{id: "touchid", section: "SAFETY & BEHAVIOR", label: "Touch ID for Sudo", desc: "Use macOS Touch ID first with password fallback for privileged cask installs.", hint: "Space toggle"},
		{id: "sparkle", section: "SAFETY & BEHAVIOR", label: "App update feeds", desc: "Check Sparkle, Electron and Homebrew feeds for apps outside Homebrew. The app scan has its own key: audit_unmanaged_apps.", hint: "Space toggle"},
		{id: "retry", section: "SAFETY & BEHAVIOR", label: "Auto-Retry Transient", desc: "Auto-retry transient network, HTTP 429/5xx, or Brew lock errors with jittered backoff & offline route-recovery wait.", hint: "Space toggle"},
		{id: "orphans", section: "SAFETY & BEHAVIOR", label: "Auto-Remove Orphans", desc: "Run 'brew autoremove' during parallel housekeeping to prune unused dependencies.", hint: "Space toggle"},
		{id: "notify", section: "SAFETY & BEHAVIOR", label: "Desktop Notifications", desc: "Send macOS Notification Center summaries after interactive runs complete.", hint: "Space toggle"},

		{id: "max_parallel", section: "PERFORMANCE & POLICIES", label: "Parallel DAG Workers", desc: "Maximum concurrent update steps running in parallel across DAG lanes.", hint: "←/→ adjust 2..12"},
		{id: "fetch_jobs", section: "PERFORMANCE & POLICIES", label: "Concurrent Brew Fetches", desc: "Sliding-window parallel Homebrew download workers (casks fetched first).", hint: "←/→ adjust 2..8"},
		{id: "greedy_casks", section: "PERFORMANCE & POLICIES", label: "Greedy Cask Upgrades", desc: "auto-updates = skip :latest font loops; all = include :latest casks; none = skip auto-updating casks.", hint: "←/→ cycle mode"},
		{id: "node_channel", section: "PERFORMANCE & POLICIES", label: "Node.js (nvm) Channel", desc: "Track latest LTS release line (lts) or bleeding-edge current release (current).", hint: "Space toggle"},
		{id: "nvm_prune", section: "PERFORMANCE & POLICIES", label: "Prune Old nvm Patches", desc: "Remove superseded patch versions within kept Node major lines after upgrades.", hint: "Space toggle"},
	}
}

// RenderSettingsSummaryCard renders a clean static summary card (for --plain or non-TTY `macup settings`).
func RenderSettingsSummaryCard(cur AppSettings, theme Theme, w int) string {
	ascii := theme.IsASCII()
	mw := "auto (full)"
	if cur.MaxWidth > 0 {
		mw = fmt.Sprintf("%d cols", cur.MaxWidth)
	}
	quiet := cur.QuietStart + "-" + cur.QuietEnd
	if cur.QuietStart == cur.QuietEnd {
		quiet = "off"
	}
	lines := []string{
		SanitizeText(fmt.Sprintf("%-22s  %s (%s)", "Theme", cur.Theme, ThemeDescription(cur.Theme)), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s (%s)", "Brand Icon", cur.BrandIcon, BrandGlyphFor(cur.BrandIcon, theme.IconMode)), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s", "Icons", cur.Icons), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s  ·  max width: %s", "Layout Density", cur.UIDensity, mw), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s · %s · bg %s", "Terminal & Font", fallbackStr(cur.TerminalSummary, "unknown"), cur.FontSummary, cur.BgHex), ascii),
		SanitizeText(fmt.Sprintf("%-22s  mode=%s  cadence=%s  notify=%s  quiet=%s  min_batt=%d%%",
			"Autopilot", fallbackStr(cur.ScheduleMode, "prefetch"), cur.cadence(), fallbackStr(cur.NotifyPolicy, "actionable"), quiet, cur.MinBatteryPct), ascii),
		SanitizeText(fmt.Sprintf("%-22s  defer_running=%v  defer_major_casks=%v  touchid=%v  sparkle=%v  retry=%v  orphans=%v  notify=%v",
			"Safety & Behavior", cur.DeferRunningApps, cur.DeferMajorCasks, cur.PreferTouchID, cur.CheckSparkleUpdates, cur.AutoRetryTransient, cur.AutoRemoveOrphans, cur.Notify), ascii),
		SanitizeText(fmt.Sprintf("%-22s  parallel=%d  fetch_jobs=%d  greedy=%s  node=%s  nvm_prune=%v",
			"Performance", cur.MaxParallelSteps, cur.FetchJobs, cur.GreedyCasks, cur.NodeChannel, cur.NvmPruneOld), ascii),
		SanitizeText(fmt.Sprintf("%-22s  %s", "Config File", cur.ConfigPath), ascii),
	}
	return RenderTitledCard(IconPrefix(theme.Icons.Brand, "macup settings"), "config.toml", lines, w, 0, theme.Border, theme.BorderFg, theme)
}
