package ui

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

type rgbColor struct {
	r, g, b float64 // 0..1 sRGB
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
	if v < 0 {
		return 0
	}
	if v > 1 {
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

// ensureContrast nudges candidate away from bg (toward warm ivory on dark bg, deep espresso on light bg)
// until WCAG contrastRatio(out, bg) >= minRatio.
func ensureContrast(cand, bg rgbColor, minRatio float64, lightBg bool) rgbColor {
	if contrastRatio(cand, bg) >= minRatio {
		return cand
	}
	anchor := mustHexRGB("#FFF4EC") // warm ivory lift on dark backgrounds
	if lightBg {
		anchor = mustHexRGB("#1C1418") // deep warm ink on light backgrounds
	}
	lo, hi := 0.0, 1.0
	for range 12 {
		mid := (lo + hi) / 2
		if contrastRatio(mixRGB(cand, anchor, mid), bg) >= minRatio {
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
	rootAny, ok := parseMiniPlist(data)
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
	r, okR := bgMap["Red Component"].(float64)
	g, okG := bgMap["Green Component"].(float64)
	b, okB := bgMap["Blue Component"].(float64)
	if !okR || !okG || !okB {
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

	textPrimary lipgloss.Color
	textMuted   lipgloss.Color
	textSubtle  lipgloss.Color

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
	isLight := bg.relLuminance() > 0.35
	if isLight {
		// Warm Daylight Dusk palette for light terminals (#F8FAFC, #FFFDF9, Solarized Light)
		return adaptivePalette{
			lightBg: true,

			borderSubtle: lipgloss.Color(ensureContrast(mustHexRGB("#B8A39A"), bg, 2.2, true).hex()),
			hairline:     lipgloss.Color(ensureContrast(mustHexRGB("#D6C6BE"), bg, 1.5, true).hex()),
			borderFocus:  lipgloss.Color(ensureContrast(mustHexRGB("#D4532A"), bg, 4.2, true).hex()),
			borderWarn:   lipgloss.Color(ensureContrast(mustHexRGB("#C26A09"), bg, 3.8, true).hex()),
			borderDanger: lipgloss.Color(ensureContrast(mustHexRGB("#BE123C"), bg, 4.8, true).hex()),
			borderOK:     lipgloss.Color(ensureContrast(mustHexRGB("#047857"), bg, 4.5, true).hex()),
			trackMuted:   lipgloss.Color(ensureContrast(mustHexRGB("#C8B9B2"), bg, 1.8, true).hex()),

			surfaceRow:    lipgloss.Color(mixRGB(bg, mustHexRGB("#F5C6AA"), 0.32).hex()),
			surfaceTab:    lipgloss.Color(mixRGB(bg, mustHexRGB("#F5B895"), 0.36).hex()),
			surfaceKey:    lipgloss.Color(mixRGB(bg, mustHexRGB("#C9B8B0"), 0.30).hex()),
			surfaceKeyAcc: lipgloss.Color(mixRGB(bg, mustHexRGB("#F4A47A"), 0.38).hex()),
			surfaceTag:    lipgloss.Color(mixRGB(bg, mustHexRGB("#D4C5BD"), 0.30).hex()),
			surfaceInfo:   lipgloss.Color(mixRGB(bg, mustHexRGB("#7DD3FC"), 0.25).hex()),
			surfaceAction: lipgloss.Color(mixRGB(bg, mustHexRGB("#F59E6C"), 0.28).hex()),
			surfacePar:    lipgloss.Color(mixRGB(bg, mustHexRGB("#D8B4FE"), 0.30).hex()),
			surfaceOK:     lipgloss.Color(mixRGB(bg, mustHexRGB("#6EE7B7"), 0.28).hex()),
			surfaceWarn:   lipgloss.Color(mixRGB(bg, mustHexRGB("#FCD34D"), 0.32).hex()),
			surfaceDanger: lipgloss.Color(mixRGB(bg, mustHexRGB("#FDA4AF"), 0.30).hex()),

			textPrimary: lipgloss.Color("#1E1618"),
			textMuted:   lipgloss.Color(ensureContrast(mustHexRGB("#5C4F52"), bg, 5.2, true).hex()),
			textSubtle:  lipgloss.Color(ensureContrast(mustHexRGB("#7D6B70"), bg, 3.6, true).hex()),

			brand:    lipgloss.Color(ensureContrast(mustHexRGB("#C84B1E"), bg, 4.8, true).hex()),
			accent:   lipgloss.Color(ensureContrast(mustHexRGB("#0369A1"), bg, 5.0, true).hex()),
			success:  lipgloss.Color(ensureContrast(mustHexRGB("#047857"), bg, 4.8, true).hex()),
			warning:  lipgloss.Color(ensureContrast(mustHexRGB("#B45309"), bg, 4.6, true).hex()),
			danger:   lipgloss.Color(ensureContrast(mustHexRGB("#BE123C"), bg, 5.0, true).hex()),
			parallel: lipgloss.Color(ensureContrast(mustHexRGB("#7E22CE"), bg, 5.0, true).hex()),
			blue:     lipgloss.Color(ensureContrast(mustHexRGB("#1D4ED8"), bg, 5.0, true).hex()),

			pillOKFg:     lipgloss.Color("#FFFFFF"),
			pillOKBg:     lipgloss.Color("#047857"),
			pillWarnFg:   lipgloss.Color("#FFFFFF"),
			pillWarnBg:   lipgloss.Color("#B45309"),
			pillFailFg:   lipgloss.Color("#FFFFFF"),
			pillFailBg:   lipgloss.Color("#BE123C"),
			pillDryFg:    lipgloss.Color("#FFFFFF"),
			pillDryBg:    lipgloss.Color("#C84B1E"),
			pillInfoFg:   lipgloss.Color("#075985"),
			pillActionFg: lipgloss.Color("#9A3412"),
			pillParFg:    lipgloss.Color("#6B21A8"),
			pillDangerFg: lipgloss.Color("#9F1239"),
			keyCapFg:     lipgloss.Color("#291E21"),
			keyCapAccFg:  lipgloss.Color("#9A3412"),
		}
	}

	// Subtle Warm Neon Cyberpunk City (Tokyo Dusk / Sunset Amber-Coral + Warm Dusk Rose-Copper Borders + Electric Teal Data)
	// Every border and surface automatically lifts above the terminal's real RGB background!
	borderBase := mixRGB(bg, mustHexRGB("#9D7484"), 0.56)
	borderSubtle := ensureContrast(borderBase, bg, 2.75, false)

	hairBase := mixRGB(bg, mustHexRGB("#7A5C6E"), 0.42)
	hairline := ensureContrast(hairBase, bg, 1.68, false)

	trackBase := mixRGB(bg, mustHexRGB("#836476"), 0.48)
	trackMuted := ensureContrast(trackBase, bg, 1.95, false)

	// Elevated surfaces guaranteed visibly lifted ABOVE actual bg (works identically on #000000, #0B1120, and #262A33!).
	surfRow := ensureContrast(mixRGB(bg, mustHexRGB("#6B4258"), 0.34), bg, 1.32, false)
	surfTab := ensureContrast(mixRGB(bg, mustHexRGB("#784546"), 0.36), bg, 1.38, false)
	surfKey := ensureContrast(mixRGB(bg, mustHexRGB("#5D4C5E"), 0.38), bg, 1.40, false)
	surfKeyAcc := ensureContrast(mixRGB(bg, mustHexRGB("#944D36"), 0.44), bg, 1.55, false)
	surfTag := ensureContrast(mixRGB(bg, mustHexRGB("#594959"), 0.34), bg, 1.34, false)
	surfInfo := ensureContrast(mixRGB(bg, mustHexRGB("#1E5D78"), 0.46), bg, 1.48, false)
	surfAction := ensureContrast(mixRGB(bg, mustHexRGB("#8E4A32"), 0.46), bg, 1.56, false)
	surfPar := ensureContrast(mixRGB(bg, mustHexRGB("#5B2B78"), 0.52), bg, 1.42, false)
	surfOK := ensureContrast(mixRGB(bg, mustHexRGB("#166549"), 0.48), bg, 1.42, false)
	surfWarn := ensureContrast(mixRGB(bg, mustHexRGB("#7D4A16"), 0.50), bg, 1.48, false)
	surfDanger := ensureContrast(mixRGB(bg, mustHexRGB("#842442"), 0.50), bg, 1.48, false)

	// Warm sunset accents guaranteed high readability against actual bg
	brandCol := ensureContrast(mustHexRGB("#FF9E64"), bg, 6.2, false)    // subtle warm neon sunset peach-amber
	focusBdr := ensureContrast(mustHexRGB("#FF9E64"), bg, 6.2, false)    // warm neon coral-amber focus border
	warnBdr := ensureContrast(mustHexRGB("#F5A542"), bg, 6.4, false)     // warm golden lantern border
	dangerBdr := ensureContrast(mustHexRGB("#FF5D8F"), bg, 4.8, false)   // warm neon rose-magenta border
	okBdr := ensureContrast(mustHexRGB("#3DD9A6"), bg, 6.8, false)       // soft neon mint border
	dataCyan := ensureContrast(mustHexRGB("#5CD4E8"), bg, 6.8, false)    // crisp cool-teal contrast for paths/bars/commands
	successCol := ensureContrast(mustHexRGB("#4EE0A8"), bg, 7.2, false)  // soft neon mint
	warnCol := ensureContrast(mustHexRGB("#FFC069"), bg, 7.5, false)     // warm gold
	dangerCol := ensureContrast(mustHexRGB("#FF6B94"), bg, 5.2, false)   // soft neon rose
	parCol := ensureContrast(mustHexRGB("#D496FF"), bg, 5.8, false)      // soft dusk orchid
	blueCol := ensureContrast(mustHexRGB("#7CB4FF"), bg, 6.0, false)     // soft dusk sky
	mutedTxt := ensureContrast(mustHexRGB("#B8AAB6"), bg, 5.5, false)    // warm legible taupe-slate
	subtleTxt := ensureContrast(mustHexRGB("#948394"), bg, 3.6, false)   // warm readable dusk-gray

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

		textPrimary: lipgloss.Color("#FAF3EC"),
		textMuted:   lipgloss.Color(mutedTxt.hex()),
		textSubtle:  lipgloss.Color(subtleTxt.hex()),

		brand:    lipgloss.Color(brandCol.hex()),
		accent:   lipgloss.Color(dataCyan.hex()),
		success:  lipgloss.Color(successCol.hex()),
		warning:  lipgloss.Color(warnCol.hex()),
		danger:   lipgloss.Color(dangerCol.hex()),
		parallel: lipgloss.Color(parCol.hex()),
		blue:     lipgloss.Color(blueCol.hex()),

		pillOKFg:     lipgloss.Color("#06261B"),
		pillOKBg:     lipgloss.Color("#3DD9A6"),
		pillWarnFg:   lipgloss.Color("#261203"),
		pillWarnBg:   lipgloss.Color("#F5A542"),
		pillFailFg:   lipgloss.Color("#FFFFFF"),
		pillFailBg:   lipgloss.Color("#E1356A"),
		pillDryFg:    lipgloss.Color("#291005"),
		pillDryBg:    lipgloss.Color("#FF9E64"),
		pillInfoFg:   lipgloss.Color("#9CE8F5"),
		pillActionFg: lipgloss.Color("#FFD0AD"),
		pillParFg:    lipgloss.Color("#E7C6FF"),
		pillDangerFg: lipgloss.Color("#FFB3C6"),
		keyCapFg:     lipgloss.Color("#E8DCE3"),
		keyCapAccFg:  lipgloss.Color("#FFD0AD"),
	}
}
