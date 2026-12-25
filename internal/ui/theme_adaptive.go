package ui

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/HMarzban/macup/internal/plist"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

type rgbColor struct {
	r, g, b float64 // 0..1 sRGB
}

// UIPrefs holds runtime appearance preferences loaded from config.toml and live-editable in Settings.
type UIPrefs struct {
	Theme     string // "cyberwarm" | "midnight" | "tokyo" | "gruvbox" | "catppuccin" | "mono"
	Density   string // "compact" | "comfortable" | "spacious"
	MaxWidth  int    // 0 = full terminal, or 80..220
	BrandIcon string // "sparkle" | "bolt" | "rocket" | "fire" | "apple" | "terminal"
}

var (
	ThemeNames     = []string{"cyberwarm", "midnight", "tokyo", "gruvbox", "catppuccin", "mono"}
	DensityNames   = []string{"compact", "comfortable", "spacious"}
	BrandIconNames = []string{"sparkle", "bolt", "rocket", "fire", "apple", "terminal"}

	prefsMu     sync.RWMutex
	activePrefs = UIPrefs{
		Theme:     "cyberwarm",
		Density:   "comfortable",
		MaxWidth:  0,
		BrandIcon: "sparkle",
	}
)

// SetUIPrefs updates the active theme, layout density, max width, and custom brand icon.
func SetUIPrefs(p UIPrefs) {
	prefsMu.Lock()
	defer prefsMu.Unlock()
	if strings.TrimSpace(p.Theme) != "" {
		activePrefs.Theme = strings.ToLower(strings.TrimSpace(p.Theme))
	}
	if strings.TrimSpace(p.Density) != "" {
		activePrefs.Density = strings.ToLower(strings.TrimSpace(p.Density))
	}
	if p.MaxWidth >= 0 {
		activePrefs.MaxWidth = p.MaxWidth
	}
	if strings.TrimSpace(p.BrandIcon) != "" {
		activePrefs.BrandIcon = strings.ToLower(strings.TrimSpace(p.BrandIcon))
	}
}

// ActiveUIPrefs returns a snapshot of the currently active UI preferences.
func ActiveUIPrefs() UIPrefs {
	prefsMu.RLock()
	defer prefsMu.RUnlock()
	return activePrefs
}

// ThemeDescription returns a short human-readable description for a theme preset.
func ThemeDescription(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "midnight":
		return "Electric Slate & Sky Cyan"
	case "tokyo":
		return "Tokyo Night Dusk Indigo & Lavender"
	case "gruvbox":
		return "Warm Retro Amber & Sage"
	case "catppuccin":
		return "Catppuccin Soft Peach & Mauve"
	case "mono":
		return "Minimal High-Contrast Monochrome"
	default:
		return "Warm Neon Cyberpunk Dusk (default)"
	}
}

type themeSeed struct {
	borderDark, hairDark, trackDark          string
	surfRowDark, surfTabDark, surfKeyAccDark string
	brandDark, accentDark, okDark, warnDark  string
	dangerDark, parDark, blueDark            string
	mutedDark, subtleDark, textDark          string
	pillActionFgDark, pillOKBgDark           string
	pillWarnBgDark, pillFailBgDark           string

	borderLight, hairLight, trackLight string
	brandLight, accentLight, okLight   string
	warnLight, dangerLight, parLight   string
	surfTintLight                      string
}

func seedForTheme(name string) themeSeed {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "midnight":
		return themeSeed{
			borderDark: "#5A7396", hairDark: "#445A78", trackDark: "#4B6282",
			surfRowDark: "#244770", surfTabDark: "#1D4976", surfKeyAccDark: "#185686",
			brandDark: "#38BDF8", accentDark: "#7DD3FC", okDark: "#34D399", warnDark: "#FBBF24",
			dangerDark: "#FB7185", parDark: "#A78BFA", blueDark: "#60A5FA",
			mutedDark: "#9FB2CA", subtleDark: "#7B8FA8", textDark: "#F8FAFC",
			pillActionFgDark: "#BAE6FD", pillOKBgDark: "#10B981", pillWarnBgDark: "#F59E0B", pillFailBgDark: "#E11D48",
			borderLight: "#94A3B8", hairLight: "#CBD5E1", trackLight: "#CBD5E1",
			brandLight: "#0284C7", accentLight: "#0369A1", okLight: "#047857",
			warnLight: "#B45309", dangerLight: "#BE123C", parLight: "#7C3AED", surfTintLight: "#93C5FD",
		}
	case "tokyo":
		return themeSeed{
			borderDark: "#6D6898", hairDark: "#514D78", trackDark: "#5B5685",
			surfRowDark: "#40386E", surfTabDark: "#483A7A", surfKeyAccDark: "#5E4594",
			brandDark: "#BB9AF7", accentDark: "#7DCFFF", okDark: "#73DACA", warnDark: "#E0AF68",
			dangerDark: "#F7768E", parDark: "#C099FF", blueDark: "#7AA2F7",
			mutedDark: "#A9B1D6", subtleDark: "#828BB8", textDark: "#F4F5FF",
			pillActionFgDark: "#E2D4FF", pillOKBgDark: "#41A6B5", pillWarnBgDark: "#E0AF68", pillFailBgDark: "#C43356",
			borderLight: "#9692B8", hairLight: "#C8C5DF", trackLight: "#BEBBD8",
			brandLight: "#6B42C2", accentLight: "#0F6E9C", okLight: "#1A7F74",
			warnLight: "#9A6712", dangerLight: "#BE2B50", parLight: "#7C3AED", surfTintLight: "#C4B5FD",
		}
	case "gruvbox":
		return themeSeed{
			borderDark: "#8C7864", hairDark: "#6B5B4D", trackDark: "#756454",
			surfRowDark: "#614A38", surfTabDark: "#70482C", surfKeyAccDark: "#8E4B1E",
			brandDark: "#FE8019", accentDark: "#8EC07C", okDark: "#B8BB26", warnDark: "#FABD2F",
			dangerDark: "#FB4934", parDark: "#D3869B", blueDark: "#83A598",
			mutedDark: "#BDAE93", subtleDark: "#928374", textDark: "#FBF1C7",
			pillActionFgDark: "#FDE2B8", pillOKBgDark: "#98971A", pillWarnBgDark: "#D79921", pillFailBgDark: "#CC241D",
			borderLight: "#A89984", hairLight: "#D5C4A1", trackLight: "#C8B899",
			brandLight: "#AF3A03", accentLight: "#427B58", okLight: "#79740E",
			warnLight: "#B57614", dangerLight: "#9D0006", parLight: "#8F3F71", surfTintLight: "#F3C79B",
		}
	case "catppuccin":
		return themeSeed{
			borderDark: "#7F7896", hairDark: "#5F5973", trackDark: "#696280",
			surfRowDark: "#4E415F", surfTabDark: "#5B4457", surfKeyAccDark: "#7B4F4A",
			brandDark: "#FAB387", accentDark: "#89DCEB", okDark: "#A6E3A1", warnDark: "#F9E2AF",
			dangerDark: "#F38BA8", parDark: "#CBA6F7", blueDark: "#89B4FA",
			mutedDark: "#BAC2DE", subtleDark: "#9399B2", textDark: "#FAF4F0",
			pillActionFgDark: "#FFE0C8", pillOKBgDark: "#40A02B", pillWarnBgDark: "#DF8E1D", pillFailBgDark: "#D20F39",
			borderLight: "#A59EB8", hairLight: "#D3CEE0", trackLight: "#C7C1D6",
			brandLight: "#CC5B1B", accentLight: "#047E96", okLight: "#2E8A2E",
			warnLight: "#B56E0C", dangerLight: "#C91C47", parLight: "#7C3AED", surfTintLight: "#F5C2A8",
		}
	case "mono":
		return themeSeed{
			borderDark: "#767A82", hairDark: "#565A62", trackDark: "#62666E",
			surfRowDark: "#484C54", surfTabDark: "#52565E", surfKeyAccDark: "#62666F",
			brandDark: "#F2F4F8", accentDark: "#CBD2DC", okDark: "#A7F3D0", warnDark: "#FDE68A",
			dangerDark: "#FECDD3", parDark: "#D8DEE9", blueDark: "#D1D5DB",
			mutedDark: "#B0B6C0", subtleDark: "#878D98", textDark: "#FFFFFF",
			pillActionFgDark: "#FFFFFF", pillOKBgDark: "#4B5563", pillWarnBgDark: "#92400E", pillFailBgDark: "#9F1239",
			borderLight: "#9CA3AF", hairLight: "#D1D5DB", trackLight: "#CBD5E1",
			brandLight: "#111827", accentLight: "#374151", okLight: "#065F46",
			warnLight: "#92400E", dangerLight: "#9F1239", parLight: "#4B5563", surfTintLight: "#CBD5E1",
		}
	default: // "cyberwarm" — Subtle Warm Neon Cyberpunk Dusk
		return themeSeed{
			borderDark: "#9D7484", hairDark: "#7A5C6E", trackDark: "#836476",
			surfRowDark: "#6B4258", surfTabDark: "#784546", surfKeyAccDark: "#944D36",
			brandDark: "#FF9E64", accentDark: "#5CD4E8", okDark: "#4EE0A8", warnDark: "#FFC069",
			dangerDark: "#FF6B94", parDark: "#D496FF", blueDark: "#7CB4FF",
			mutedDark: "#B8AAB6", subtleDark: "#948394", textDark: "#FAF3EC",
			pillActionFgDark: "#FFD0AD", pillOKBgDark: "#3DD9A6", pillWarnBgDark: "#F5A542", pillFailBgDark: "#C82258",
			borderLight: "#B8A39A", hairLight: "#D6C6BE", trackLight: "#C8B9B2",
			brandLight: "#C84B1E", accentLight: "#0369A1", okLight: "#047857",
			warnLight: "#B45309", dangerLight: "#BE123C", parLight: "#7E22CE", surfTintLight: "#F5B895",
		}
	}
}

// ThemeSwatches returns 4 representative hex swatch colors for a theme preset (for live Settings preview).
func ThemeSwatches(themeName string, bg rgbColor) [4]lipgloss.Color {
	p := buildAdaptivePaletteNamed(bg, themeName)
	return [4]lipgloss.Color{p.borderSubtle, p.brand, p.accent, p.success}
}

var (
	bgMu          sync.RWMutex
	bgOverrideSet bool
	bgOverrideVal rgbColor
	bgDetectOnce  sync.Once
	bgDetected    rgbColor
	bgDetectedOK  bool
)

// SetTerminalBgOverride pins the detected terminal background hex (e.g. "#262a33" or "#f8fafc")
// for deterministic previews and tests. Pass "" to restore automatic detection.
func SetTerminalBgOverride(hex string) {
	bgMu.Lock()
	defer bgMu.Unlock()
	if strings.TrimSpace(hex) == "" {
		bgOverrideSet = false
		return
	}
	if c, ok := parseHexRGB(hex); ok {
		bgOverrideVal = c
		bgOverrideSet = true
	}
}

func parseHexRGB(hex string) (rgbColor, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return rgbColor{}, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return rgbColor{}, false
	}
	return rgbColor{
		r: float64((v>>16)&0xFF) / 255.0,
		g: float64((v>>8)&0xFF) / 255.0,
		b: float64(v&0xFF) / 255.0,
	}, true
}

func mustHexRGB(hex string) rgbColor {
	c, _ := parseHexRGB(hex)
	return c
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, -1) || v < 0 {
		return 0
	}
	if math.IsInf(v, 1) || v > 1 {
		return 1
	}
	return v
}

func (c rgbColor) hex() string {
	return fmt.Sprintf("#%02X%02X%02X",
		int(math.Round(clamp01(c.r)*255)),
		int(math.Round(clamp01(c.g)*255)),
		int(math.Round(clamp01(c.b)*255)),
	)
}

func srgbToLinear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// relLuminance computes WCAG 2.1 relative luminance in [0, 1].
func (c rgbColor) relLuminance() float64 {
	return 0.2126*srgbToLinear(c.r) + 0.7152*srgbToLinear(c.g) + 0.0722*srgbToLinear(c.b)
}

// contrastRatio computes the WCAG contrast ratio in [1, 21].
func contrastRatio(a, b rgbColor) float64 {
	la, lb := a.relLuminance(), b.relLuminance()
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func mixRGB(a, b rgbColor, t float64) rgbColor {
	t = clamp01(t)
	return rgbColor{
		r: a.r + (b.r-a.r)*t,
		g: a.g + (b.g-a.g)*t,
		b: a.b + (b.b-a.b)*t,
	}
}

func quantize8(c rgbColor) rgbColor {
	return rgbColor{
		r: math.Round(clamp01(c.r)*255) / 255.0,
		g: math.Round(clamp01(c.g)*255) / 255.0,
		b: math.Round(clamp01(c.b)*255) / 255.0,
	}
}

// ensureContrast nudges candidate away from bg (toward warm ivory on dark bg, deep espresso on light bg)
// until WCAG contrastRatio(out, bg) >= minRatio even after 8-bit hex quantization.
func ensureContrast(cand, bg rgbColor, minRatio float64, lightBg bool) rgbColor {
	bgRef := bg
	if bg.r >= 0 && bg.r <= 1 && bg.g >= 0 && bg.g <= 1 && bg.b >= 0 && bg.b <= 1 {
		bgRef = quantize8(bg)
	}
	if contrastRatio(quantize8(cand), bgRef) >= minRatio {
		return cand
	}
	anchor := mustHexRGB("#FFF4EC") // warm ivory lift on dark backgrounds
	if lightBg {
		anchor = mustHexRGB("#1C1418") // deep warm ink on light backgrounds
	}
	lo, hi := 0.0, 1.0
	for range 14 {
		mid := (lo + hi) / 2
		if contrastRatio(quantize8(mixRGB(cand, anchor, mid)), bgRef) >= minRatio {
			hi = mid
		} else {
			lo = mid
		}
	}
	return mixRGB(cand, anchor, hi)
}

// DetectTerminalBgRGB returns the terminal's actual background RGB color using:
//  1. Explicit test/preview override (SetTerminalBgOverride)
//  2. iTerm2 active profile Background Color from com.googlecode.iterm2.plist (works even inside Zellij/tmux!)
//  3. termenv OSC 11 background query (works in Ghostty, Kitty, WezTerm, Alacritty, Terminal.app, VS Code)
//  4. lipgloss.HasDarkBackground() fallback (#161B26 dark / #F8FAFC light)
func DetectTerminalBgRGB(probe *TerminalProbe) rgbColor {
	bgMu.RLock()
	if bgOverrideSet {
		c := bgOverrideVal
		bgMu.RUnlock()
		return c
	}
	bgMu.RUnlock()

	if probe != nil {
		if c, ok := detectITerm2BgRGB(probe); ok {
			return c
		}
	}

	bgDetectOnce.Do(func() {
		// 1. Check iTerm2 plist first if running inside iTerm2 (including Zellij/tmux where OSC 11 can be swallowed).
		if c, ok := detectITerm2BgRGB(nil); ok {
			bgDetected = c
			bgDetectedOK = true
			return
		}
		// 2. Ask termenv for the terminal's real OSC 11 background RGB.
		if bg := termenv.BackgroundColor(); bg != nil {
			hexStr := termenv.ConvertToRGB(bg).Hex()
			if c, ok := parseHexRGB(hexStr); ok {
				bgDetected = c
				bgDetectedOK = true
				return
			}
		}
	})
	if bgDetectedOK {
		return bgDetected
	}
	if !lipgloss.HasDarkBackground() {
		return mustHexRGB("#F8FAFC")
	}
	return mustHexRGB("#161B26")
}

func iTerm2PlistKeyFilter(depth int, key string) bool {
	switch depth {
	case 0:
		return key == "Default Bookmark Guid" || key == "New Bookmarks"
	case 2:
		return key == "Name" || key == "Guid" || key == "Normal Font" ||
			key == "Non Ascii Font" || key == "Use Non-ASCII Font" || key == "Background Color"
	case 3:
		return key == "Red Component" || key == "Green Component" || key == "Blue Component"
	default:
		return true
	}
}

func detectITerm2BgRGB(probe *TerminalProbe) (rgbColor, bool) {
	lowTP := strings.ToLower(strings.TrimSpace(probe.getenv("TERM_PROGRAM")))
	if lowTP != "iterm.app" && probe.getenv("ITERM_SESSION_ID") == "" && !strings.EqualFold(probe.getenv("LC_TERMINAL"), "iTerm2") {
		return rgbColor{}, false
	}
	home := probe.homeDir()
	if home == "" {
		return rgbColor{}, false
	}
	plistPath := filepath.Join(home, "Library", "Preferences", "com.googlecode.iterm2.plist")
	data, err := probe.readFileCapped(plistPath, 4*1024*1024)
	if err != nil || len(data) == 0 {
		return rgbColor{}, false
	}
	rootAny, ok := plist.ParseFiltered(data, iTerm2PlistKeyFilter)
	if !ok {
		return rgbColor{}, false
	}
	root, ok := rootAny.(map[string]any)
	if !ok {
		return rgbColor{}, false
	}
	rawBookmarks, ok := root["New Bookmarks"].([]any)
	if !ok || len(rawBookmarks) == 0 {
		return rgbColor{}, false
	}
	defGuid, _ := root["Default Bookmark Guid"].(string)
	activeProfile := strings.TrimSpace(probe.getenv("ITERM_PROFILE"))

	var chosen map[string]any
	if activeProfile != "" {
		for _, item := range rawBookmarks {
			if bm, ok := item.(map[string]any); ok {
				if nm, _ := bm["Name"].(string); nm == activeProfile {
					chosen = bm
					break
				}
			}
		}
	}
	if chosen == nil && defGuid != "" {
		for _, item := range rawBookmarks {
			if bm, ok := item.(map[string]any); ok {
				if g, _ := bm["Guid"].(string); g == defGuid {
					chosen = bm
					break
				}
			}
		}
	}
	if chosen == nil && len(rawBookmarks) == 1 {
		chosen, _ = rawBookmarks[0].(map[string]any)
	}
	if chosen == nil {
		return rgbColor{}, false
	}
	bgMap, ok := chosen["Background Color"].(map[string]any)
	if !ok {
		return rgbColor{}, false
	}
	r, okR := plist.Float64(bgMap, "Red Component")
	g, okG := plist.Float64(bgMap, "Green Component")
	b, okB := plist.Float64(bgMap, "Blue Component")
	if !okR || !okG || !okB || math.IsNaN(r) || math.IsNaN(g) || math.IsNaN(b) || math.IsInf(r, 0) || math.IsInf(g, 0) || math.IsInf(b, 0) {
		return rgbColor{}, false
	}
	return rgbColor{r: clamp01(r), g: clamp01(g), b: clamp01(b)}, true
}

// adaptivePalette holds background-calibrated Warm Neon Cyberpunk colors guaranteed
// to remain crisp and legible on ANY terminal background (pure black, One Dark #262A33,
// Nord #2E3440, charcoal #1E1E1E, or light #F8FAFC).
type adaptivePalette struct {
	lightBg bool

	borderSubtle lipgloss.Color
	hairline     lipgloss.Color
	borderFocus  lipgloss.Color
	borderWarn   lipgloss.Color
	borderDanger lipgloss.Color
	borderOK     lipgloss.Color
	trackMuted   lipgloss.Color

	surfaceRow    lipgloss.Color
	surfaceTab    lipgloss.Color
	surfaceKey    lipgloss.Color
	surfaceKeyAcc lipgloss.Color
	surfaceTag    lipgloss.Color
	surfaceInfo   lipgloss.Color
	surfaceAction lipgloss.Color
	surfacePar    lipgloss.Color
	surfaceOK     lipgloss.Color
	surfaceWarn   lipgloss.Color
	surfaceDanger lipgloss.Color

	textPrimary  lipgloss.Color
	textMuted    lipgloss.Color
	textSubtle   lipgloss.Color
	backdropDim  lipgloss.Color
	backdropDeep lipgloss.Color

	brand    lipgloss.Color
	accent   lipgloss.Color
	success  lipgloss.Color
	warning  lipgloss.Color
	danger   lipgloss.Color
	parallel lipgloss.Color
	blue     lipgloss.Color

	pillOKFg, pillOKBg     lipgloss.Color
	pillWarnFg, pillWarnBg lipgloss.Color
	pillFailFg, pillFailBg lipgloss.Color
	pillDryFg, pillDryBg   lipgloss.Color
	pillInfoFg             lipgloss.Color
	pillActionFg           lipgloss.Color
	pillParFg              lipgloss.Color
	pillDangerFg           lipgloss.Color
	keyCapFg               lipgloss.Color
	keyCapAccFg            lipgloss.Color
}

func buildAdaptivePalette(bg rgbColor) adaptivePalette {
	return buildAdaptivePaletteNamed(bg, ActiveUIPrefs().Theme)
}

func buildAdaptivePaletteNamed(bg rgbColor, themeName string) adaptivePalette {
	seed := seedForTheme(themeName)
	isLight := bg.relLuminance() > 0.35
	if isLight {
		white := mustHexRGB("#FFFFFF")
		subtleLight := ensureContrast(mustHexRGB("#7D6B70"), bg, 3.6, true)

		surfRow := mixRGB(bg, mustHexRGB(seed.surfTintLight), 0.30)
		surfTab := mixRGB(bg, mustHexRGB(seed.surfTintLight), 0.36)
		surfKey := mixRGB(bg, mustHexRGB(seed.borderLight), 0.28)
		surfKeyAcc := mixRGB(bg, mustHexRGB(seed.surfTintLight), 0.40)
		surfTag := mixRGB(bg, mustHexRGB(seed.borderLight), 0.26)
		surfInfo := mixRGB(bg, mustHexRGB("#7DD3FC"), 0.25)
		surfAction := mixRGB(bg, mustHexRGB(seed.surfTintLight), 0.32)
		surfPar := mixRGB(bg, mustHexRGB("#D8B4FE"), 0.30)
		surfOK := mixRGB(bg, mustHexRGB("#6EE7B7"), 0.28)
		surfWarn := mixRGB(bg, mustHexRGB("#FCD34D"), 0.32)
		surfDanger := mixRGB(bg, mustHexRGB("#FDA4AF"), 0.30)

		brandCol := ensureContrast(ensureContrast(mustHexRGB(seed.brandLight), bg, 5.0, true), surfTab, 5.0, true)
		keyCapAccFg := ensureContrast(ensureContrast(mustHexRGB(seed.brandLight), bg, 5.0, true), surfKeyAcc, 5.0, true)
		pillActionFg := ensureContrast(ensureContrast(mustHexRGB(seed.brandLight), bg, 5.0, true), surfAction, 5.0, true)
		successCol := ensureContrast(ensureContrast(mustHexRGB(seed.okLight), bg, 4.8, true), surfOK, 4.6, true)
		warnCol := ensureContrast(ensureContrast(mustHexRGB(seed.warnLight), bg, 4.6, true), surfWarn, 4.6, true)
		dangerCol := ensureContrast(ensureContrast(mustHexRGB(seed.dangerLight), bg, 5.0, true), surfDanger, 4.6, true)
		parCol := ensureContrast(ensureContrast(mustHexRGB(seed.parLight), bg, 5.0, true), surfPar, 4.6, true)
		mutedLight := ensureContrast(ensureContrast(mustHexRGB("#5C4F52"), bg, 5.2, true), surfTag, 4.6, true)
		pillInfoFg := ensureContrast(mustHexRGB("#075985"), surfInfo, 4.6, true)
		keyCapFg := ensureContrast(mustHexRGB("#291E21"), surfKey, 4.6, true)

		pillOKBg := ensureContrast(mustHexRGB(seed.okLight), white, 4.6, true)
		pillWarnBg := ensureContrast(mustHexRGB(seed.warnLight), white, 4.6, true)
		pillFailBg := ensureContrast(mustHexRGB(seed.dangerLight), white, 4.6, true)
		pillDryBg := ensureContrast(mustHexRGB(seed.brandLight), white, 4.6, true)

		return adaptivePalette{
			lightBg: true,

			borderSubtle: lipgloss.Color(ensureContrast(mustHexRGB(seed.borderLight), bg, 2.2, true).hex()),
			hairline:     lipgloss.Color(ensureContrast(mustHexRGB(seed.hairLight), bg, 1.5, true).hex()),
			borderFocus:  lipgloss.Color(ensureContrast(mustHexRGB(seed.brandLight), bg, 4.2, true).hex()),
			borderWarn:   lipgloss.Color(ensureContrast(mustHexRGB(seed.warnLight), bg, 3.8, true).hex()),
			borderDanger: lipgloss.Color(ensureContrast(mustHexRGB(seed.dangerLight), bg, 4.8, true).hex()),
			borderOK:     lipgloss.Color(ensureContrast(mustHexRGB(seed.okLight), bg, 4.5, true).hex()),
			trackMuted:   lipgloss.Color(ensureContrast(mustHexRGB(seed.trackLight), bg, 1.8, true).hex()),

			surfaceRow:    lipgloss.Color(surfRow.hex()),
			surfaceTab:    lipgloss.Color(surfTab.hex()),
			surfaceKey:    lipgloss.Color(surfKey.hex()),
			surfaceKeyAcc: lipgloss.Color(surfKeyAcc.hex()),
			surfaceTag:    lipgloss.Color(surfTag.hex()),
			surfaceInfo:   lipgloss.Color(surfInfo.hex()),
			surfaceAction: lipgloss.Color(surfAction.hex()),
			surfacePar:    lipgloss.Color(surfPar.hex()),
			surfaceOK:     lipgloss.Color(surfOK.hex()),
			surfaceWarn:   lipgloss.Color(surfWarn.hex()),
			surfaceDanger: lipgloss.Color(surfDanger.hex()),

			textPrimary:  lipgloss.Color("#1E1618"),
			textMuted:    lipgloss.Color(mutedLight.hex()),
			textSubtle:   lipgloss.Color(subtleLight.hex()),
			backdropDim:  lipgloss.Color(mixRGB(bg, subtleLight, 0.38).hex()),
			backdropDeep: lipgloss.Color(mixRGB(bg, subtleLight, 0.18).hex()),

			brand:    lipgloss.Color(brandCol.hex()),
			accent:   lipgloss.Color(ensureContrast(mustHexRGB(seed.accentLight), bg, 5.0, true).hex()),
			success:  lipgloss.Color(successCol.hex()),
			warning:  lipgloss.Color(warnCol.hex()),
			danger:   lipgloss.Color(dangerCol.hex()),
			parallel: lipgloss.Color(parCol.hex()),
			blue:     lipgloss.Color(ensureContrast(mustHexRGB("#1D4ED8"), bg, 5.0, true).hex()),

			pillOKFg:     lipgloss.Color("#FFFFFF"),
			pillOKBg:     lipgloss.Color(pillOKBg.hex()),
			pillWarnFg:   lipgloss.Color("#FFFFFF"),
			pillWarnBg:   lipgloss.Color(pillWarnBg.hex()),
			pillFailFg:   lipgloss.Color("#FFFFFF"),
			pillFailBg:   lipgloss.Color(pillFailBg.hex()),
			pillDryFg:    lipgloss.Color("#FFFFFF"),
			pillDryBg:    lipgloss.Color(pillDryBg.hex()),
			pillInfoFg:   lipgloss.Color(pillInfoFg.hex()),
			pillActionFg: lipgloss.Color(pillActionFg.hex()),
			pillParFg:    lipgloss.Color(parCol.hex()),
			pillDangerFg: lipgloss.Color(dangerCol.hex()),
			keyCapFg:     lipgloss.Color(keyCapFg.hex()),
			keyCapAccFg:  lipgloss.Color(keyCapAccFg.hex()),
		}
	}

	// Dark background: dynamically compute every border & lifted surface relative to actual terminal bg RGB!
	borderSubtle := ensureContrast(mixRGB(bg, mustHexRGB(seed.borderDark), 0.56), bg, 2.75, false)
	hairline := ensureContrast(mixRGB(bg, mustHexRGB(seed.hairDark), 0.42), bg, 1.68, false)
	trackMuted := ensureContrast(mixRGB(bg, mustHexRGB(seed.trackDark), 0.48), bg, 1.95, false)

	surfRow := ensureContrast(mixRGB(bg, mustHexRGB(seed.surfRowDark), 0.34), bg, 1.32, false)
	surfTab := ensureContrast(mixRGB(bg, mustHexRGB(seed.surfTabDark), 0.36), bg, 1.38, false)
	surfKey := ensureContrast(mixRGB(bg, mustHexRGB(seed.hairDark), 0.38), bg, 1.40, false)
	surfKeyAcc := ensureContrast(mixRGB(bg, mustHexRGB(seed.surfKeyAccDark), 0.44), bg, 1.55, false)
	surfTag := ensureContrast(mixRGB(bg, mustHexRGB(seed.hairDark), 0.34), bg, 1.34, false)
	surfInfo := ensureContrast(mixRGB(bg, mustHexRGB("#1E5D78"), 0.46), bg, 1.48, false)
	surfAction := ensureContrast(mixRGB(bg, mustHexRGB(seed.surfKeyAccDark), 0.46), bg, 1.56, false)
	surfPar := ensureContrast(mixRGB(bg, mustHexRGB("#5B2B78"), 0.52), bg, 1.42, false)
	surfOK := ensureContrast(mixRGB(bg, mustHexRGB("#166549"), 0.48), bg, 1.42, false)
	surfWarn := ensureContrast(mixRGB(bg, mustHexRGB("#7D4A16"), 0.50), bg, 1.48, false)
	surfDanger := ensureContrast(mixRGB(bg, mustHexRGB("#842442"), 0.50), bg, 1.48, false)

	white := mustHexRGB("#FFFFFF")
	brandCol := ensureContrast(ensureContrast(mustHexRGB(seed.brandDark), bg, 6.2, false), surfTab, 4.6, false)
	focusBdr := ensureContrast(mustHexRGB(seed.brandDark), bg, 6.2, false)
	warnBdr := ensureContrast(mustHexRGB(seed.warnDark), bg, 6.4, false)
	dangerBdr := ensureContrast(mustHexRGB(seed.dangerDark), bg, 4.8, false)
	okBdr := ensureContrast(mustHexRGB(seed.okDark), bg, 6.8, false)
	dataCyan := ensureContrast(mustHexRGB(seed.accentDark), bg, 6.8, false)
	successCol := ensureContrast(ensureContrast(mustHexRGB(seed.okDark), bg, 7.2, false), surfOK, 4.6, false)
	warnCol := ensureContrast(ensureContrast(mustHexRGB(seed.warnDark), bg, 7.5, false), surfWarn, 4.6, false)
	dangerCol := ensureContrast(mustHexRGB(seed.dangerDark), bg, 5.2, false)
	parCol := ensureContrast(mustHexRGB(seed.parDark), bg, 5.8, false)
	blueCol := ensureContrast(mustHexRGB(seed.blueDark), bg, 6.0, false)
	mutedTxt := ensureContrast(ensureContrast(mustHexRGB(seed.mutedDark), bg, 5.5, false), surfTag, 4.6, false)
	subtleTxt := ensureContrast(mustHexRGB(seed.subtleDark), bg, 3.6, false)

	pillOKFg := lipgloss.Color("#06261B")
	pillWarnFg := lipgloss.Color("#261203")
	if strings.EqualFold(themeName, "mono") {
		pillOKFg = lipgloss.Color("#FFFFFF")
		pillWarnFg = lipgloss.Color("#FFFFFF")
	}
	pillFailBg := ensureContrast(mustHexRGB(seed.pillFailBgDark), white, 4.6, true)
	pillInfoFg := ensureContrast(mustHexRGB("#9CE8F5"), surfInfo, 4.6, false)
	pillActionFg := ensureContrast(mustHexRGB(seed.pillActionFgDark), surfAction, 4.6, false)
	pillParFg := ensureContrast(mustHexRGB("#E7C6FF"), surfPar, 4.6, false)
	pillDangerFg := ensureContrast(mustHexRGB("#FFB3C6"), surfDanger, 4.6, false)
	keyCapFg := ensureContrast(mustHexRGB("#E8DCE3"), surfKey, 4.6, false)
	keyCapAccFg := ensureContrast(mustHexRGB(seed.pillActionFgDark), surfKeyAcc, 4.6, false)

	return adaptivePalette{
		lightBg: false,

		borderSubtle: lipgloss.Color(borderSubtle.hex()),
		hairline:     lipgloss.Color(hairline.hex()),
		borderFocus:  lipgloss.Color(focusBdr.hex()),
		borderWarn:   lipgloss.Color(warnBdr.hex()),
		borderDanger: lipgloss.Color(dangerBdr.hex()),
		borderOK:     lipgloss.Color(okBdr.hex()),
		trackMuted:   lipgloss.Color(trackMuted.hex()),

		surfaceRow:    lipgloss.Color(surfRow.hex()),
		surfaceTab:    lipgloss.Color(surfTab.hex()),
		surfaceKey:    lipgloss.Color(surfKey.hex()),
		surfaceKeyAcc: lipgloss.Color(surfKeyAcc.hex()),
		surfaceTag:    lipgloss.Color(surfTag.hex()),
		surfaceInfo:   lipgloss.Color(surfInfo.hex()),
		surfaceAction: lipgloss.Color(surfAction.hex()),
		surfacePar:    lipgloss.Color(surfPar.hex()),
		surfaceOK:     lipgloss.Color(surfOK.hex()),
		surfaceWarn:   lipgloss.Color(surfWarn.hex()),
		surfaceDanger: lipgloss.Color(surfDanger.hex()),

		textPrimary:  lipgloss.Color(seed.textDark),
		textMuted:    lipgloss.Color(mutedTxt.hex()),
		textSubtle:   lipgloss.Color(subtleTxt.hex()),
		backdropDim:  lipgloss.Color(mixRGB(bg, subtleTxt, 0.38).hex()),
		backdropDeep: lipgloss.Color(mixRGB(bg, subtleTxt, 0.24).hex()),

		brand:    lipgloss.Color(brandCol.hex()),
		accent:   lipgloss.Color(dataCyan.hex()),
		success:  lipgloss.Color(successCol.hex()),
		warning:  lipgloss.Color(warnCol.hex()),
		danger:   lipgloss.Color(dangerCol.hex()),
		parallel: lipgloss.Color(parCol.hex()),
		blue:     lipgloss.Color(blueCol.hex()),

		pillOKFg:     pillOKFg,
		pillOKBg:     lipgloss.Color(seed.pillOKBgDark),
		pillWarnFg:   pillWarnFg,
		pillWarnBg:   lipgloss.Color(seed.pillWarnBgDark),
		pillFailFg:   lipgloss.Color("#FFFFFF"),
		pillFailBg:   lipgloss.Color(pillFailBg.hex()),
		pillDryFg:    lipgloss.Color("#140D0A"),
		pillDryBg:    lipgloss.Color(seed.brandDark),
		pillInfoFg:   lipgloss.Color(pillInfoFg.hex()),
		pillActionFg: lipgloss.Color(pillActionFg.hex()),
		pillParFg:    lipgloss.Color(pillParFg.hex()),
		pillDangerFg: lipgloss.Color(pillDangerFg.hex()),
		keyCapFg:     lipgloss.Color(keyCapFg.hex()),
		keyCapAccFg:  lipgloss.Color(keyCapAccFg.hex()),
	}
}
