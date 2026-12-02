package ui

import (
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// IconMode selects the terminal iconography tier.
// Zero value (IconAuto) safely resolves to auto-detection / Unicode fallback.
type IconMode int

const (
	IconAuto    IconMode = iota // auto-detected per terminal (never raw at render time)
	IconNerd                    // BMP PUA Nerd Font Mono glyphs (\uE000-\uF8FF), 1-cell
	IconUnicode                 // macOS SF Mono / Menlo standard Unicode (zero PUA, zero tofu)
	IconASCII                   // pure 7-bit printable ASCII (0x20-0x7E)
)

func (m IconMode) String() string {
	switch m {
	case IconNerd:
		return "nerd"
	case IconUnicode:
		return "unicode"
	case IconASCII:
		return "ascii"
	default:
		return "auto"
	}
}

// ParseIconMode parses one of the 4 canonical icon mode names.
func ParseIconMode(s string) (IconMode, bool) {
	switch strings.TrimSpace(strings.ToLower(s)) {
	case "auto":
		return IconAuto, true
	case "nerd":
		return IconNerd, true
	case "unicode":
		return IconUnicode, true
	case "ascii":
		return IconASCII, true
	default:
		return IconAuto, false
	}
}

// IconSet holds every semantic glyph rendered across macup's TUI and CLI.
// All Nerd glyphs are strictly single-rune BMP PUA (\uE000-\uF8FF) with lipgloss.Width == 1.
// All Unicode glyphs are strictly single-rune non-PUA standard symbols with lipgloss.Width == 1.
// All ASCII glyphs are strictly 7-bit printable ASCII (0x20-0x7E).
type IconSet struct {
	Mode IconMode

	// Brand
	Brand string

	// 7 Interactive Report Tabs
	TabOverview  string
	TabChanges   string
	TabAttention string
	TabSteps     string
	TabLogs      string
	TabApps      string
	TabHistory   string

	// 5 DAG Lanes + fallback
	LaneBrew       string
	LaneToolchains string
	LaneSystem     string
	LaneServices   string
	LaneWrapup     string
	LaneFallback   string

	// 4 KPI Strip Headers
	KPIUpdates  string
	KPIDuration string
	KPISpace    string
	KPIHealth   string

	// 9 Step / Check Statuses
	StatusOK       string
	StatusChanged  string
	StatusWarn     string
	StatusFail     string
	StatusRunning  string
	StatusPending  string
	StatusSkip     string
	StatusDeferred string
	StatusParallel string

	// UI Controls & Domain Symbols
	Cursor    string
	Expanded  string
	Collapsed string
	Checked   string
	Unchecked string
	Arrow     string
	Filter    string
	Search    string
	Palette   string
	Lock      string
	TouchID   string
	Disk      string
	Docker    string
	Clock     string
	Shield    string
	Broom     string
	Apple     string
	Package   string
	Terminal  string
	FocusBar  string

	// Autopilot, Smart Rules & Guard Symbols (all verified v2+v3 universal, 1-cell)
	Autopilot string
	Play      string
	Snooze    string
	Pin       string
	Rollback  string
	Migrate   string
	Cached    string
	Blocked   string
	Battery   string
	Wifi      string
	Call      string
	Therm     string
	CPU       string

	// Per-step ID glyph map (falls back to Lane icon)
	steps map[string]string
}

// IconsFor returns the canonical IconSet for a resolved IconMode, applying any custom BrandIcon choice.
func IconsFor(mode IconMode) IconSet {
	var ic IconSet
	switch mode {
	case IconNerd:
		ic = NerdIcons()
	case IconASCII:
		ic = ASCIIIcons()
	default:
		ic = UnicodeIcons()
	}
	ic.Brand = BrandGlyphFor(ActiveUIPrefs().BrandIcon, mode)
	return ic
}

var brandGlyphs = map[string][3]string{
	// name: {IconNerd, IconUnicode, IconASCII}
	"sparkle":  {"\uF51B", "✦", "*"}, // nf-oct-sparkle_fill
	"bolt":     {"\uF0E7", "↯", "!"}, // nf-fa-bolt
	"rocket":   {"\uF427", "↗", "^"}, // nf-oct-rocket
	"fire":     {"\uF06D", "◈", "#"}, // nf-fa-fire
	"apple":    {"\uF179", "⌘", "@"}, // nf-fa-apple
	"terminal": {"\uE795", "❯", ">"}, // nf-dev-terminal
}

// BrandGlyphFor maps a named brand emblem ("sparkle", "bolt", "rocket", "fire", "apple", "terminal")
// to a verified 1-cell glyph for the active IconMode (100% v2+v3 Nerd Font compatible).
func BrandGlyphFor(name string, mode IconMode) string {
	tri, ok := brandGlyphs[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		tri = brandGlyphs["sparkle"]
	}
	switch mode {
	case IconNerd:
		return tri[0]
	case IconASCII:
		return tri[2]
	default:
		return tri[1]
	}
}

// NerdIcons returns the verified 1-cell BMP PUA Nerd Font v3 Mono icon set.
func NerdIcons() IconSet {
	return IconSet{
		Mode: IconNerd,

		Brand: "\uF51B", // nf-oct-sparkle_fill

		TabOverview:  "\uEACD", // nf-cod-dashboard
		TabChanges:   "\uEAE1", // nf-cod-diff
		TabAttention: "\uEA6C", // nf-cod-warning
		TabSteps:     "\uEB86", // nf-cod-list_tree
		TabLogs:      "\uEB9D", // nf-cod-output
		TabApps:      "\uF40E", // nf-oct-apps
		TabHistory:   "\uEA82", // nf-cod-history

		LaneBrew:       "\uF0FC", // nf-fa-beer_mug_empty
		LaneToolchains: "\uF425", // nf-oct-tools
		LaneSystem:     "\uF179", // nf-fa-apple
		LaneServices:   "\uF473", // nf-oct-server
		LaneWrapup:     "\uF45E", // nf-oct-checklist
		LaneFallback:   "\uF487", // nf-oct-package

		KPIUpdates:  "\uF431", // nf-oct-arrow_up
		KPIDuration: "\uF43A", // nf-oct-clock
		KPISpace:    "\uF0A0", // nf-fa-hdd_o
		KPIHealth:   "\uF510", // nf-oct-shield_check

		StatusOK:       "\uF42E", // nf-oct-check
		StatusChanged:  "\uF062", // nf-fa-arrow_up
		StatusWarn:     "\uF421", // nf-oct-alert
		StatusFail:     "\uF467", // nf-oct-x
		StatusRunning:  "\uEA77", // nf-cod-sync
		StatusPending:  "\uF10C", // nf-fa-circle_o (lightweight hollow ring, v2+v3 universal)
		StatusSkip:     "\uF517", // nf-oct-skip
		StatusDeferred: "\uF28C", // nf-fa-pause_circle_o
		StatusParallel: "\uEB56", // nf-cod-split_horizontal

		Cursor:    "\uF460", // nf-oct-chevron_right
		Expanded:  "\uF47C", // nf-oct-chevron_down
		Collapsed: "\uF460", // nf-oct-chevron_right
		Checked:   "\uF14A", // nf-fa-square_check
		Unchecked: "\uF096", // nf-fa-square_o
		Arrow:     "\uF432", // nf-oct-arrow_right
		Filter:    "\uF0B0", // nf-fa-filter
		Search:    "\uF002", // nf-fa-search
		Palette:   "\uEA85", // nf-cod-terminal (v2+v3 universal)
		Lock:      "\uF023", // nf-fa-lock
		TouchID:   "\uE23F", // nf-fae-fingerprint
		Disk:      "\uF0A0", // nf-fa-hdd_o
		Docker:    "\uF308", // nf-linux-docker
		Clock:     "\uF017", // nf-fa-clock_o
		Shield:    "\uF132", // nf-fa-shield
		Broom:     "\uEA81", // nf-cod-trash (v2+v3 universal)
		Apple:     "\uF179", // nf-fa-apple
		Package:   "\uF487", // nf-oct-package
		Terminal:  "\uE795", // nf-dev-terminal
		FocusBar:  "▎",

		Autopilot: "\uF0E7", // nf-fa-bolt (v2+v3 universal)
		Play:      "\uF04B", // nf-fa-play (v2+v3 universal)
		Snooze:    "\uF186", // nf-fa-moon_o (v2+v3 universal)
		Pin:       "\uF08D", // nf-fa-thumb_tack (v2+v3 universal)
		Rollback:  "\uF0E2", // nf-fa-undo (v2+v3 universal)
		Migrate:   "\uF0EC", // nf-fa-exchange (v2+v3 universal)
		Cached:    "\uF019", // nf-fa-download (v2+v3 universal)
		Blocked:   "\uF05E", // nf-fa-ban (v2+v3 universal)
		Battery:   "\uF240", // nf-fa-battery_full (v2+v3 universal)
		Wifi:      "\uF1EB", // nf-fa-wifi (v2+v3 universal)
		Call:      "\uF130", // nf-fa-microphone (v2+v3 universal)
		Therm:     "\uF06D", // nf-fa-fire (v2+v3 universal)
		CPU:       "\uF2DB", // nf-fa-microchip (v2+v3 universal)

		steps: defaultNerdStepIcons,
	}
}

// UnicodeIcons returns the zero-PUA, macOS SF Mono / Menlo safe geometric Unicode icon set.
func UnicodeIcons() IconSet {
	return IconSet{
		Mode: IconUnicode,

		Brand: "✦",

		TabOverview:  "◈",
		TabChanges:   "Δ",
		TabAttention: "△",
		TabSteps:     "≡",
		TabLogs:      "≣",
		TabApps:      "⊞",
		TabHistory:   "↻",

		LaneBrew:       "◆",
		LaneToolchains: "◈",
		LaneSystem:     "⌘",
		LaneServices:   "◎",
		LaneWrapup:     "✓",
		LaneFallback:   "◇",

		KPIUpdates:  "↑",
		KPIDuration: "◷",
		KPISpace:    "■",
		KPIHealth:   "✚",

		StatusOK:       "✔",
		StatusChanged:  "▲",
		StatusWarn:     "△",
		StatusFail:     "✘",
		StatusRunning:  "●",
		StatusPending:  "·",
		StatusSkip:     "⊘",
		StatusDeferred: "◷",
		StatusParallel: "∥",

		Cursor:    "▸",
		Expanded:  "▾",
		Collapsed: "▸",
		Checked:   "◉",
		Unchecked: "○",
		Arrow:     "→",
		Filter:    "≡",
		Search:    "/",
		Palette:   "❯",
		Lock:      "⌘",
		TouchID:   "◎",
		Disk:      "■",
		Docker:    "◫",
		Clock:     "◷",
		Shield:    "✚",
		Broom:     "◇",
		Apple:     "⌘",
		Package:   "◆",
		Terminal:  "❯",
		FocusBar:  "▎",

		Autopilot: "↯",
		Play:      "▸",
		Snooze:    "☾",
		Pin:       "◈",
		Rollback:  "↺",
		Migrate:   "⇄",
		Cached:    "↓",
		Blocked:   "⊗",
		Battery:   "■",
		Wifi:      "◎",
		Call:      "◉",
		Therm:     "▲",
		CPU:       "◈",

		steps: defaultUnicodeStepIcons,
	}
}

// ASCIIIcons returns the strict 7-bit printable ASCII (0x20-0x7E) icon set used for --plain / pipes.
func ASCIIIcons() IconSet {
	return IconSet{
		Mode: IconASCII,

		Brand: "*",

		TabOverview:  "",
		TabChanges:   "",
		TabAttention: "",
		TabSteps:     "",
		TabLogs:      "",
		TabApps:      "",
		TabHistory:   "",

		LaneBrew:       "",
		LaneToolchains: "",
		LaneSystem:     "",
		LaneServices:   "",
		LaneWrapup:     "",
		LaneFallback:   "",

		KPIUpdates:  "",
		KPIDuration: "",
		KPISpace:    "",
		KPIHealth:   "",

		StatusOK:       "OK",
		StatusChanged:  "UP",
		StatusWarn:     "!!",
		StatusFail:     "XX",
		StatusRunning:  ">>",
		StatusPending:  "..",
		StatusSkip:     "--",
		StatusDeferred: "~~",
		StatusParallel: "||",

		Cursor:    ">",
		Expanded:  "v",
		Collapsed: ">",
		Checked:   "[x]",
		Unchecked: "[ ]",
		Arrow:     "->",
		Filter:    "f:",
		Search:    "/",
		Palette:   ":",
		Lock:      "#",
		TouchID:   "ID",
		Disk:      "",
		Docker:    "",
		Clock:     "",
		Shield:    "",
		Broom:     "",
		Apple:     "",
		Package:   "",
		Terminal:  "",
		FocusBar:  "|",

		Autopilot: "*",
		Play:      ">",
		Snooze:    "z",
		Pin:       "#",
		Rollback:  "<-",
		Migrate:   "->",
		Cached:    "v",
		Blocked:   "X",
		Battery:   "B",
		Wifi:      "N",
		Call:      "C",
		Therm:     "T",
		CPU:       "L",

		steps: map[string]string{},
	}
}

// Lane returns the icon for a DAG lane.
func (ic IconSet) Lane(lane state.Lane) string {
	switch lane {
	case state.LaneBrew:
		return ic.LaneBrew
	case state.LaneToolchains:
		return ic.LaneToolchains
	case state.LaneSystem:
		return ic.LaneSystem
	case state.LaneServices:
		return ic.LaneServices
	case state.LaneWrapup:
		return ic.LaneWrapup
	default:
		return ic.LaneFallback
	}
}

// IconPrefix joins an icon and label with a single space, omitting the space when icon is empty.
// Enforcing one trailing space guarantees 1-cell Mono and proportional Nerd Fonts never drift borders.
func IconPrefix(icon, label string) string {
	if icon == "" {
		return label
	}
	if label == "" {
		return icon
	}
	return icon + " " + label
}
