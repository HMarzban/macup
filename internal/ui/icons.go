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

// BrandGlyphFor maps a named brand emblem ("sparkle", "bolt", "rocket", "fire", "apple", "terminal")
// to a verified 1-cell glyph for the active IconMode (100% v2+v3 Nerd Font compatible).
func BrandGlyphFor(name string, mode IconMode) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bolt":
		switch mode {
		case IconNerd:
			return "\uF0E7" // nf-fa-bolt
		case IconASCII:
			return "!"
		default:
			return "↯"
		}
	case "rocket":
		switch mode {
		case IconNerd:
			return "\uF427" // nf-oct-rocket
		case IconASCII:
			return "^"
		default:
			return "↗"
		}
	case "fire":
		switch mode {
		case IconNerd:
			return "\uF06D" // nf-fa-fire
		case IconASCII:
			return "#"
		default:
			return "◈"
		}
	case "apple":
		switch mode {
		case IconNerd:
			return "\uF179" // nf-fa-apple
		case IconASCII:
			return "@"
		default:
			return "⌘"
		}
	case "terminal":
		switch mode {
		case IconNerd:
			return "\uE795" // nf-dev-terminal
		case IconASCII:
			return ">"
		default:
			return "❯"
		}
	default: // "sparkle"
		switch mode {
		case IconNerd:
			return "\uF51B" // nf-oct-sparkle_fill
		case IconASCII:
			return "*"
		default:
			return "✦"
		}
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

		steps: map[string]string{
			"brew-update":       "\uF0FC", // nf-fa-beer (v2+v3 universal)
			"brew-upgrade":      "\uF487", // nf-oct-package
			"brew-cleanup":      "\uEA81", // nf-cod-trash (v2+v3 universal)
			"brew-npm":          "\uE71E", // nf-dev-npm
			"claude-code":       "\uF0D0", // nf-fa-magic (v2+v3 universal)
			"supabase-cli":      "\uF1C0", // nf-fa-database (v2+v3 universal)
			"nvm":               "\uE718", // nf-dev-nodejs_small
			"rust":              "\uE7A8", // nf-dev-rust
			"uv":                "\uE73C", // nf-dev-python
			"pipx":              "\uE606", // nf-seti-python
			"bun":               "\uE76F", // nf-dev-bun
			"go-tools":          "\uE724", // nf-dev-go
			"shell-plugins":     "\uE795", // nf-dev-terminal
			"tmux-plugins":      "\uE795", // nf-dev-terminal
			"editor-extensions": "\uF121", // nf-fa-code (v2+v3 universal)
			"nvim-lazy":         "\uE62B", // nf-custom-neovim (v2+v3 universal)
			"pnpm-global":       "\uE71E", // nf-dev-npm (v2+v3 universal)
			"yarn-global":       "\uE71E", // nf-dev-npm (v2+v3 universal)
			"gh-extensions":     "\uE709", // nf-dev-github_badge
			"composer-global":   "\uE783", // nf-dev-composer
			"mise":              "\uF1DE", // nf-fa-sliders
			"asdf":              "\uF1DE", // nf-fa-sliders
			"deno-self":         "\uE7C0", // nf-dev-denojs
			"flutter":           "\uF10B", // nf-fa-mobile (v2+v3 universal)
			"agy-cli":           "\uF427", // nf-oct-rocket
			"gcloud":            "\uF0C2", // nf-fa-cloud (v2+v3 universal)
			"macos-updates":     "\uF179", // nf-fa-apple
			"mas":               "\uF290", // nf-fa-shopping_bag (v2+v3 universal)
			"apps-audit":        "\uEAE6", // nf-cod-extensions
			"docker":            "\uF308", // nf-linux-docker
			"podman":            "\uF308", // nf-linux-docker
			"containers":        "\uF1B3", // nf-fa-cubes (v2+v3 universal)
			"raycast":           "\uF0E7", // nf-fa-flash
			"housekeeping":      "\uF48E", // nf-oct-trash
			"final-check":       "\uF510", // nf-oct-shield_check
		},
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

		steps: map[string]string{
			"brew-update":       "◆",
			"brew-upgrade":      "↑",
			"brew-cleanup":      "◇",
			"brew-npm":          "▣",
			"claude-code":       "✦",
			"supabase-cli":      "▲",
			"nvm":               "◈",
			"rust":              "◈",
			"uv":                "◈",
			"pipx":              "◈",
			"bun":               "◈",
			"go-tools":          "◈",
			"shell-plugins":     "❯",
			"tmux-plugins":      "❯",
			"editor-extensions": "⊞",
			"nvim-lazy":         "▸",
			"pnpm-global":       "▣",
			"yarn-global":       "▣",
			"gh-extensions":     "◉",
			"composer-global":   "◈",
			"mise":              "≡",
			"asdf":              "≡",
			"deno-self":         "◈",
			"flutter":           "◇",
			"agy-cli":           "↗",
			"gcloud":            "◎",
			"macos-updates":     "⌘",
			"mas":               "⊞",
			"apps-audit":        "◫",
			"docker":            "◫",
			"podman":            "◫",
			"containers":        "▣",
			"raycast":           "✦",
			"housekeeping":      "◇",
			"final-check":       "✓",
		},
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

// Step returns the canonical provider icon for a step ID, falling back to its lane icon.
func (ic IconSet) Step(id string, lane state.Lane) string {
	if ic.Mode == IconASCII {
		return ""
	}
	if g, ok := ic.steps[strings.ToLower(strings.TrimSpace(id))]; ok && g != "" {
		return g
	}
	return ic.Lane(lane)
}

// Group returns an ecosystem icon for a What Changed group heading (e.g. "Formulae", "Casks", "Rust").
func (ic IconSet) Group(group string) string {
	if ic.Mode == IconASCII {
		return ""
	}
	low := strings.ToLower(strings.TrimSpace(group))
	switch {
	case strings.Contains(low, "formula"):
		return ic.Step("brew-upgrade", state.LaneBrew)
	case strings.Contains(low, "cask"):
		return ic.Step("brew-update", state.LaneBrew)
	case strings.Contains(low, "npm"):
		return ic.Step("brew-npm", state.LaneBrew)
	case strings.Contains(low, "claude"):
		return ic.Step("claude-code", state.LaneBrew)
	case strings.Contains(low, "supabase"):
		return ic.Step("supabase-cli", state.LaneBrew)
	case strings.Contains(low, "node") || strings.Contains(low, "nvm"):
		return ic.Step("nvm", state.LaneToolchains)
	case strings.Contains(low, "rust"):
		return ic.Step("rust", state.LaneToolchains)
	case strings.Contains(low, "uv"):
		return ic.Step("uv", state.LaneToolchains)
	case strings.Contains(low, "pipx"):
		return ic.Step("pipx", state.LaneToolchains)
	case strings.Contains(low, "bun"):
		return ic.Step("bun", state.LaneToolchains)
	case strings.Contains(low, "go"):
		return ic.Step("go-tools", state.LaneToolchains)
	case strings.Contains(low, "shell") || strings.Contains(low, "oh-my-zsh") || strings.Contains(low, "zsh") || strings.Contains(low, "tmux"):
		return ic.Step("shell-plugins", state.LaneToolchains)
	case strings.Contains(low, "vs code") || strings.Contains(low, "cursor") || strings.Contains(low, "windsurf") || strings.Contains(low, "editor") || strings.Contains(low, "antigravity"):
		return ic.Step("editor-extensions", state.LaneToolchains)
	case strings.Contains(low, "nvim") || strings.Contains(low, "neovim"):
		return ic.Step("nvim-lazy", state.LaneToolchains)
	case strings.Contains(low, "pnpm") || strings.Contains(low, "yarn"):
		return ic.Step("pnpm-global", state.LaneToolchains)
	case strings.Contains(low, "gh") || strings.Contains(low, "github"):
		return ic.Step("gh-extensions", state.LaneToolchains)
	case strings.Contains(low, "composer"):
		return ic.Step("composer-global", state.LaneToolchains)
	case strings.Contains(low, "mise") || strings.Contains(low, "asdf"):
		return ic.Step("mise", state.LaneToolchains)
	case strings.Contains(low, "deno"):
		return ic.Step("deno-self", state.LaneToolchains)
	case strings.Contains(low, "flutter"):
		return ic.Step("flutter", state.LaneToolchains)
	case strings.Contains(low, "agy"):
		return ic.Step("agy-cli", state.LaneToolchains)
	case strings.Contains(low, "gcloud"):
		return ic.Step("gcloud", state.LaneToolchains)
	case strings.Contains(low, "app store") || strings.Contains(low, "mas"):
		return ic.Step("mas", state.LaneSystem)
	case strings.Contains(low, "macos"):
		return ic.Step("macos-updates", state.LaneSystem)
	case strings.Contains(low, "docker") || strings.Contains(low, "orbstack") || strings.Contains(low, "podman"):
		return ic.Step("docker", state.LaneServices)
	default:
		return ic.LaneFallback
	}
}

// HealthIcon returns the aligned leading icon for a Health card row label.
func (ic IconSet) HealthIcon(label string) string {
	if ic.Mode == IconASCII {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "disk":
		return ic.Disk
	case "freed":
		return ic.Broom
	case "homebrew":
		return ic.LaneBrew
	case "docker":
		return ic.Docker
	case "auth":
		return ic.TouchID
	case "versions":
		return ic.LaneToolchains
	default:
		return ic.Shield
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

// AllNerdGlyphs returns all Nerd Font glyphs with labels for diagnostics and invariant tests.
func AllNerdGlyphs() []struct {
	Name  string
	Glyph string
} {
	n := NerdIcons()
	out := []struct {
		Name  string
		Glyph string
	}{
		{"Brand", n.Brand},
		{"TabOverview", n.TabOverview},
		{"TabChanges", n.TabChanges},
		{"TabAttention", n.TabAttention},
		{"TabSteps", n.TabSteps},
		{"TabLogs", n.TabLogs},
		{"TabApps", n.TabApps},
		{"TabHistory", n.TabHistory},
		{"LaneBrew", n.LaneBrew},
		{"LaneToolchains", n.LaneToolchains},
		{"LaneSystem", n.LaneSystem},
		{"LaneServices", n.LaneServices},
		{"LaneWrapup", n.LaneWrapup},
		{"LaneFallback", n.LaneFallback},
		{"KPIUpdates", n.KPIUpdates},
		{"KPIDuration", n.KPIDuration},
		{"KPISpace", n.KPISpace},
		{"KPIHealth", n.KPIHealth},
		{"StatusOK", n.StatusOK},
		{"StatusChanged", n.StatusChanged},
		{"StatusWarn", n.StatusWarn},
		{"StatusFail", n.StatusFail},
		{"StatusRunning", n.StatusRunning},
		{"StatusPending", n.StatusPending},
		{"StatusSkip", n.StatusSkip},
		{"StatusDeferred", n.StatusDeferred},
		{"StatusParallel", n.StatusParallel},
		{"Cursor", n.Cursor},
		{"Expanded", n.Expanded},
		{"Collapsed", n.Collapsed},
		{"Checked", n.Checked},
		{"Unchecked", n.Unchecked},
		{"Arrow", n.Arrow},
		{"Filter", n.Filter},
		{"Search", n.Search},
		{"Palette", n.Palette},
		{"Lock", n.Lock},
		{"TouchID", n.TouchID},
		{"Disk", n.Disk},
		{"Docker", n.Docker},
		{"Clock", n.Clock},
		{"Shield", n.Shield},
		{"Broom", n.Broom},
		{"Apple", n.Apple},
		{"Package", n.Package},
		{"Terminal", n.Terminal},
		{"Autopilot", n.Autopilot},
		{"Play", n.Play},
		{"Snooze", n.Snooze},
		{"Pin", n.Pin},
		{"Rollback", n.Rollback},
		{"Migrate", n.Migrate},
		{"Cached", n.Cached},
		{"Blocked", n.Blocked},
		{"Battery", n.Battery},
		{"Wifi", n.Wifi},
		{"Call", n.Call},
		{"Therm", n.Therm},
		{"CPU", n.CPU},
	}
	for id, g := range n.steps {
		out = append(out, struct {
			Name  string
			Glyph string
		}{"Step:" + id, g})
	}
	return out
}
