package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/HMarzban/macup/internal/plist"
)

// IconSource explains why ResolveIconMode chose the effective IconMode.
type IconSource string

const (
	IconSourcePlainFlag  IconSource = "plain-flag"
	IconSourceNonTTY     IconSource = "non-tty"
	IconSourceDumbTerm   IconSource = "dumb-term"
	IconSourceCLIFlag    IconSource = "cli-flag"
	IconSourceEnv        IconSource = "env"
	IconSourceConfig     IconSource = "config"
	IconSourceAutoDetect IconSource = "auto-detect"
)

// TerminalProbe injects environment and filesystem access for deterministic testing.
// When nil, real os.Getenv / os.UserHomeDir / os.ReadFile / os.ReadDir are used.
type TerminalProbe struct {
	Getenv   func(string) string
	HomeDir  func() (string, error)
	ReadFile func(string) ([]byte, error)
	ReadDir  func(string) ([]os.DirEntry, error)
	FontDirs []string // optional override for font search paths
}

func (p *TerminalProbe) getenv(k string) string {
	if p != nil && p.Getenv != nil {
		return p.Getenv(k)
	}
	return os.Getenv(k)
}

func (p *TerminalProbe) homeDir() string {
	if p != nil && p.HomeDir != nil {
		h, _ := p.HomeDir()
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func (p *TerminalProbe) readFileCapped(path string, maxBytes int64) ([]byte, error) {
	if p != nil && p.ReadFile != nil {
		b, err := p.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if int64(len(b)) > maxBytes {
			return b[:maxBytes], nil
		}
		return b, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	if st.Size() > maxBytes && strings.HasSuffix(strings.ToLower(path), ".plist") {
		return nil, io.ErrShortBuffer
	}
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

func (p *TerminalProbe) readDir(path string) ([]os.DirEntry, error) {
	if p != nil && p.ReadDir != nil {
		return p.ReadDir(path)
	}
	return os.ReadDir(path)
}

// TerminalIconReport captures read-only terminal and font diagnostics (zero subprocesses).
type TerminalIconReport struct {
	Terminal             string   `json:"terminal"`
	TermProgram          string   `json:"term_program"`
	BuiltinNerd          bool     `json:"builtin_nerd"`
	ConfiguredNerd       bool     `json:"configured_nerd"`
	ConfiguredFontSource string   `json:"configured_font_source,omitempty"`
	IsSSH                bool     `json:"is_ssh"`
	IsMultiplexer        bool     `json:"is_multiplexer"`
	IsCI                 bool     `json:"is_ci"`
	EastAsianAmbiguous   bool     `json:"east_asian_ambiguous"`
	SymbolsFontInstalled bool     `json:"symbols_font_installed"`
	SymbolsMonoInstalled bool     `json:"symbols_mono_installed"`
	TotalNerdFonts       int      `json:"total_nerd_fonts"`
	NerdFontSamples      []string `json:"nerd_font_samples,omitempty"`
	AutoMode             IconMode `json:"-"`
	AutoModeName         string   `json:"auto_mode"`
	Reason               string   `json:"reason"`
}

// IconResolveInput collects every signal feeding icon mode resolution.
type IconResolveInput struct {
	RenderMode RenderMode
	PlainFlag  bool
	CLIFlag    string // from --icons
	EnvVar     string // from MACUP_ICONS
	ConfigVal  string // from config.toml `icons`
	StdoutTTY  bool
	PromptMode bool           // true ONLY for `macup status --prompt` (runs in $() pipe)
	Probe      *TerminalProbe // nil => live OS/env
}

// IconResolution is the full, auditable result of ResolveIconMode.
type IconResolution struct {
	Requested IconMode
	Effective IconMode // NEVER IconAuto: always IconNerd, IconUnicode, or IconASCII
	Source    IconSource
	Detail    string
	Detection TerminalIconReport
}

// ResolveIconMode implements macup's strict, zero-false-positive precedence chain:
//  1. --plain flag -> ALWAYS IconASCII
//  2. TERM=dumb or (!PromptMode && (ModeASCII || !StdoutTTY)) -> IconASCII
//  3. --icons CLI flag (valid nerd|unicode|ascii wins; explicit "auto" jumps to step 6)
//  4. MACUP_ICONS env var (valid wins; "auto" jumps to step 6; invalid ignored)
//  5. config.toml `icons` (valid wins; "auto"/empty/invalid falls through)
//  6. Smart read-only terminal auto-detection
func ResolveIconMode(in IconResolveInput) IconResolution {
	det := DetectTerminalIconSupport(in.Probe)
	res := IconResolution{
		Requested: IconAuto,
		Detection: det,
	}

	if in.PlainFlag {
		res.Requested = IconASCII
		res.Effective = IconASCII
		res.Source = IconSourcePlainFlag
		res.Detail = "--plain flag forces pure 7-bit ASCII"
		return res
	}

	term := strings.TrimSpace(strings.ToLower(in.Probe.getenv("TERM")))
	if term == "dumb" {
		res.Requested = IconASCII
		res.Effective = IconASCII
		res.Source = IconSourceDumbTerm
		res.Detail = "TERM=dumb forces pure 7-bit ASCII"
		return res
	}

	if !in.PromptMode && (in.RenderMode == ModeASCII || !in.StdoutTTY) {
		res.Requested = IconASCII
		res.Effective = IconASCII
		res.Source = IconSourceNonTTY
		res.Detail = "non-TTY or ASCII output forces pure 7-bit ASCII"
		return res
	}

	if raw := strings.TrimSpace(in.CLIFlag); raw != "" {
		if m, ok := ParseIconMode(raw); ok {
			res.Requested = m
			if m != IconAuto {
				res.Effective = m
				res.Source = IconSourceCLIFlag
				res.Detail = fmt.Sprintf("--icons=%s", m.String())
				return res
			}
			// Explicit --icons=auto short-circuits env and config.toml
			res.Effective = det.AutoMode
			res.Source = IconSourceAutoDetect
			res.Detail = det.Reason
			return res
		}
	}

	if raw := strings.TrimSpace(in.EnvVar); raw != "" {
		if m, ok := ParseIconMode(raw); ok {
			res.Requested = m
			if m != IconAuto {
				res.Effective = m
				res.Source = IconSourceEnv
				res.Detail = fmt.Sprintf("MACUP_ICONS=%s", m.String())
				return res
			}
			res.Effective = det.AutoMode
			res.Source = IconSourceAutoDetect
			res.Detail = det.Reason
			return res
		}
	}

	if raw := strings.TrimSpace(in.ConfigVal); raw != "" {
		if m, ok := ParseIconMode(raw); ok && m != IconAuto {
			res.Requested = m
			res.Effective = m
			res.Source = IconSourceConfig
			res.Detail = fmt.Sprintf("config.toml icons = %q", m.String())
			return res
		}
	}

	res.Effective = det.AutoMode
	res.Source = IconSourceAutoDetect
	res.Detail = det.Reason
	return res
}

// DetectTerminalIconSupport inspects environment variables, local terminal configs (read-only),
// and local macOS Fonts folders to decide whether Nerd Font icons are safe with zero false positives.
func DetectTerminalIconSupport(probe *TerminalProbe) TerminalIconReport {
	tp := strings.TrimSpace(probe.getenv("TERM_PROGRAM"))
	term := strings.TrimSpace(probe.getenv("TERM"))
	lowTP := strings.ToLower(tp)
	lowTerm := strings.ToLower(term)

	rep := TerminalIconReport{
		TermProgram: tp,
		AutoMode:    IconUnicode,
	}

	// Detect East Asian ambiguous width override (flips BMP PUA width 1 -> 2 in x/ansi).
	if ea := strings.TrimSpace(probe.getenv("RUNEWIDTH_EASTASIAN")); ea != "" {
		if b, err := strconv.ParseBool(ea); err == nil && b {
			rep.EastAsianAmbiguous = true
		}
	}

	// CI environments always auto-resolve to pure ASCII.
	if probe.getenv("CI") != "" || probe.getenv("GITHUB_ACTIONS") != "" ||
		probe.getenv("BUILDKITE") != "" || probe.getenv("GITLAB_CI") != "" ||
		probe.getenv("JENKINS_URL") != "" {
		rep.IsCI = true
		rep.Terminal = firstNonEmpty(tp, "CI")
		rep.AutoMode = IconASCII
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "CI environment detected — using pure ASCII"
		return rep
	}

	// SSH sessions: fonts render on the remote client, never inspect local ~/Library/Fonts.
	if probe.getenv("SSH_CONNECTION") != "" || probe.getenv("SSH_TTY") != "" || probe.getenv("SSH_CLIENT") != "" {
		rep.IsSSH = true
		rep.Terminal = firstNonEmpty(tp, term, "SSH")
		if lowTerm == "xterm-ghostty" && !rep.EastAsianAmbiguous {
			rep.BuiltinNerd = true
			rep.AutoMode = IconNerd
			rep.AutoModeName = rep.AutoMode.String()
			rep.Reason = "SSH from Ghostty (built-in Nerd Font symbols)"
			return rep
		}
		rep.AutoMode = IconUnicode
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "SSH session — local fonts ignored; set icons = \"nerd\" if your client uses a Nerd Font"
		return rep
	}

	// Scan locally installed Nerd Fonts (pure Go ReadDir, <1ms, zero subprocesses).
	scanInstalledNerdFonts(probe, &rep)

	// Multiplexers (tmux / screen): outer TERM_PROGRAM can be stale after re-attach.
	if probe.getenv("TMUX") != "" || probe.getenv("STY") != "" ||
		strings.HasPrefix(lowTerm, "tmux") || strings.HasPrefix(lowTerm, "screen") ||
		lowTP == "tmux" {
		rep.IsMultiplexer = true
		rep.Terminal = "tmux/screen"
		rep.AutoMode = IconUnicode
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "inside tmux/screen — using Unicode; run 'macup icons setup' if your terminal uses a Nerd Font"
		return rep
	}

	// 1. Terminals shipping built-in Nerd Font symbols fallback.
	if lowTP == "ghostty" || lowTerm == "xterm-ghostty" || probe.getenv("GHOSTTY_RESOURCES_DIR") != "" {
		rep.Terminal = "Ghostty"
		rep.BuiltinNerd = true
		if rep.EastAsianAmbiguous {
			rep.AutoMode = IconUnicode
			rep.AutoModeName = rep.AutoMode.String()
			rep.Reason = "Ghostty detected, but RUNEWIDTH_EASTASIAN=1 forces Unicode to keep borders aligned"
			return rep
		}
		rep.AutoMode = IconNerd
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "Ghostty (built-in Nerd Font symbols)"
		return rep
	}
	if lowTP == "wezterm" || probe.getenv("WEZTERM_EXECUTABLE") != "" || probe.getenv("WEZTERM_PANE") != "" {
		rep.Terminal = "WezTerm"
		rep.BuiltinNerd = true
		if rep.EastAsianAmbiguous {
			rep.AutoMode = IconUnicode
			rep.AutoModeName = rep.AutoMode.String()
			rep.Reason = "WezTerm detected, but RUNEWIDTH_EASTASIAN=1 forces Unicode to keep borders aligned"
			return rep
		}
		rep.AutoMode = IconNerd
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "WezTerm (built-in Nerd Font symbols)"
		return rep
	}

	// 2. Read-only config + local font double-verification terminals.
	if lowTP == "kitty" || probe.getenv("KITTY_WINDOW_ID") != "" || lowTerm == "xterm-kitty" {
		rep.Terminal = "Kitty"
		if src, ok := checkKittyNerdFont(probe); ok {
			rep.ConfiguredNerd = true
			rep.ConfiguredFontSource = src
			if rep.TotalNerdFonts > 0 && !rep.EastAsianAmbiguous {
				rep.AutoMode = IconNerd
				rep.AutoModeName = rep.AutoMode.String()
				rep.Reason = "Kitty configured with Nerd Font (" + filepath.Base(src) + ")"
				return rep
			}
		}
		rep.AutoMode = IconUnicode
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "Kitty without verified Nerd Font — using Unicode (run 'macup icons setup' for Nerd icons)"
		return rep
	}

	if lowTP == "alacritty" || probe.getenv("ALACRITTY_SOCKET") != "" ||
		probe.getenv("ALACRITTY_WINDOW_ID") != "" || probe.getenv("ALACRITTY_LOG") != "" {
		rep.Terminal = "Alacritty"
		if src, ok := checkAlacrittyNerdFont(probe); ok {
			rep.ConfiguredNerd = true
			rep.ConfiguredFontSource = src
			if rep.TotalNerdFonts > 0 && !rep.EastAsianAmbiguous {
				rep.AutoMode = IconNerd
				rep.AutoModeName = rep.AutoMode.String()
				rep.Reason = "Alacritty configured with Nerd Font (" + filepath.Base(src) + ")"
				return rep
			}
		}
		rep.AutoMode = IconUnicode
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "Alacritty without verified Nerd Font — using Unicode (run 'macup icons setup')"
		return rep
	}

	if lowTP == "vscode" {
		editorName, settingsPath := DetectVSCodeSettingsPath(probe)
		rep.Terminal = editorName
		if settingsPath != "" && checkVSCodeNerdFont(probe, settingsPath) {
			rep.ConfiguredNerd = true
			rep.ConfiguredFontSource = settingsPath
			if rep.TotalNerdFonts > 0 && !rep.EastAsianAmbiguous {
				rep.AutoMode = IconNerd
				rep.AutoModeName = rep.AutoMode.String()
				rep.Reason = editorName + " terminal configured with Nerd Font"
				return rep
			}
		}
		rep.AutoMode = IconUnicode
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = editorName + " integrated terminal — using Unicode (run 'macup icons setup' to enable Nerd icons)"
		return rep
	}

	if lowTP == "iterm.app" || probe.getenv("ITERM_SESSION_ID") != "" || strings.EqualFold(probe.getenv("LC_TERMINAL"), "iTerm2") {
		rep.Terminal = "iTerm2"
		if src, fontName, ok := checkITerm2NerdFont(probe); ok {
			rep.ConfiguredNerd = true
			rep.ConfiguredFontSource = src
			if rep.TotalNerdFonts > 0 && !rep.EastAsianAmbiguous {
				rep.AutoMode = IconNerd
				rep.AutoModeName = rep.AutoMode.String()
				rep.Reason = "iTerm2 configured with Nerd Font (" + fontName + ")"
				return rep
			}
		}
		rep.AutoMode = IconUnicode
		rep.AutoModeName = rep.AutoMode.String()
		rep.Reason = "iTerm2 — using safe Unicode (run 'macup icons setup' for Nerd Font icons)"
		return rep
	}

	// 3. Never-assume terminals (zero tofu guarantee).
	switch {
	case lowTP == "warpterminal" || strings.Contains(strings.ToLower(probe.getenv("__CFBundleIdentifier")), "warp"):
		rep.Terminal = "Warp"
	case lowTP == "apple_terminal":
		rep.Terminal = "Terminal.app"
	default:
		rep.Terminal = firstNonEmpty(tp, term, "Unknown terminal")
	}

	rep.AutoMode = IconUnicode
	rep.AutoModeName = rep.AutoMode.String()
	rep.Reason = rep.Terminal + " — using safe Unicode (run 'macup icons setup' for Nerd Font icons)"
	return rep
}

// DetectVSCodeSettingsPath disambiguates VS Code, Cursor, Windsurf, VSCodium, and Antigravity.
func DetectVSCodeSettingsPath(probe *TerminalProbe) (editorName, settingsPath string) {
	home := probe.homeDir()
	bundle := strings.ToLower(probe.getenv("__CFBundleIdentifier"))
	askpass := strings.ToLower(probe.getenv("VSCODE_GIT_ASKPASS_NODE"))
	cursorHint := probe.getenv("CURSOR_TRACE_ID") != "" || probe.getenv("CURSOR_CLI") != ""

	appDir := "Code"
	editorName = "VS Code"
	switch {
	case cursorHint || strings.Contains(bundle, "cursor") || strings.Contains(askpass, "/cursor.app/"):
		appDir = "Cursor"
		editorName = "Cursor"
	case strings.Contains(bundle, "windsurf") || strings.Contains(askpass, "/windsurf.app/"):
		appDir = "Windsurf"
		editorName = "Windsurf"
	case strings.Contains(bundle, "antigravity") || strings.Contains(askpass, "/antigravity.app/"):
		appDir = "Antigravity"
		editorName = "Antigravity"
	case strings.Contains(bundle, "vscodium") || strings.Contains(askpass, "/vscodium.app/"):
		appDir = "VSCodium"
		editorName = "VSCodium"
	case strings.Contains(bundle, "insiders") || strings.Contains(askpass, "insiders.app"):
		appDir = "Code - Insiders"
		editorName = "VS Code Insiders"
	}
	if home == "" {
		return editorName, ""
	}
	return editorName, filepath.Join(home, "Library", "Application Support", appDir, "User", "settings.json")
}

// ProtectedFontPath reports that path leads into a folder macOS guards with a
// privacy prompt. The CLI supplies it; without it, links are not followed.
var ProtectedFontPath func(path, home string) bool

func mayReadFontDir(path, home string) bool {
	if ProtectedFontPath != nil {
		return !ProtectedFontPath(path, home)
	}
	info, err := os.Lstat(path)
	return err != nil || info.Mode()&os.ModeSymlink == 0
}

func scanInstalledNerdFonts(probe *TerminalProbe, rep *TerminalIconReport) {
	var dirs []string
	if probe != nil && len(probe.FontDirs) > 0 {
		dirs = probe.FontDirs
	} else {
		if home := probe.homeDir(); home != "" {
			dirs = append(dirs, filepath.Join(home, "Library", "Fonts"))
		}
		dirs = append(dirs, "/Library/Fonts")
	}

	home := probe.homeDir()
	const maxEntries = 2000
	seen := 0
	var matches []string
	seenNames := make(map[string]bool)

	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > 2 || seen >= maxEntries {
			return
		}
		if !mayReadFontDir(dir, home) {
			return
		}
		entries, err := probe.readDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if seen >= maxEntries {
				return
			}
			seen++
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			full := filepath.Join(dir, name)
			if e.IsDir() {
				walk(full, depth+1)
				continue
			}
			// The guard runs first: os.Stat would follow the link.
			if depth == 0 && e.Type()&os.ModeSymlink != 0 && mayReadFontDir(full, home) {
				if info, serr := os.Stat(full); serr == nil && info.IsDir() {
					walk(full, depth+1)
					continue
				}
			}
			ext := strings.ToLower(filepath.Ext(name))
			if ext != ".ttf" && ext != ".otf" && ext != ".ttc" {
				continue
			}
			stem := strings.TrimSuffix(name, filepath.Ext(name))
			if !ContainsNerdFontName(stem) {
				continue
			}
			low := strings.ToLower(stem)
			if strings.Contains(low, "symbols") && strings.Contains(low, "nerd") {
				rep.SymbolsFontInstalled = true
				if strings.Contains(low, "mono") {
					rep.SymbolsMonoInstalled = true
				}
			}
			if !seenNames[stem] {
				seenNames[stem] = true
				matches = append(matches, stem)
			}
		}
	}

	for _, d := range dirs {
		walk(d, 0)
	}
	sort.Strings(matches)
	rep.TotalNerdFonts = len(matches)
	if len(matches) > 5 {
		rep.NerdFontSamples = matches[:5]
	} else {
		rep.NerdFontSamples = matches
	}
}

var postScriptNerdFont = regexp.MustCompile(`[A-Za-z0-9](NF|NFM|NFP)($|[-_ ])`)

// ContainsNerdFontName reports whether a font family or file stem clearly identifies a Nerd Font.
func ContainsNerdFontName(s string) bool {
	// Terminals store PostScript names, such as "MesloLGSNFM-Regular".
	if postScriptNerdFont.MatchString(s) {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "" {
		return false
	}
	if strings.Contains(low, "nerd") || strings.Contains(low, "symbols nerd font") {
		return true
	}
	// Word-bounded NF / NFM / NFP suffixes (e.g. "JetBrainsMono NF", "MesloLGS NFM").
	fields := strings.FieldsFunc(low, func(r rune) bool {
		return r == ' ' || r == ',' || r == '-' || r == '_' || r == '\'' || r == '"' || r == '.'
	})
	for _, f := range fields {
		if f == "nf" || f == "nfm" || f == "nfp" || f == "nerd" || f == "nerdfont" || f == "nerdfontmono" {
			return true
		}
	}
	return false
}

func checkKittyNerdFont(probe *TerminalProbe) (string, bool) {
	baseDir := strings.TrimSpace(probe.getenv("KITTY_CONFIG_DIRECTORY"))
	if baseDir == "" {
		home := probe.homeDir()
		if home == "" {
			return "", false
		}
		baseDir = filepath.Join(home, ".config", "kitty")
	}
	mainPath := filepath.Join(baseDir, "kitty.conf")
	data, err := probe.readFileCapped(mainPath, 256*1024)
	if err != nil {
		return "", false
	}
	if kittyLinesHaveNerdFont(string(data)) {
		return mainPath, true
	}
	// Follow up to 8 1-level includes.
	includes := 0
	for _, ln := range strings.Split(string(data), "\n") {
		trim := strings.TrimSpace(ln)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		fields := strings.Fields(trim)
		if len(fields) >= 2 && fields[0] == "include" && includes < 8 {
			inc := fields[1]
			if !filepath.IsAbs(inc) {
				inc = filepath.Join(baseDir, inc)
			}
			includes++
			if b, err := probe.readFileCapped(inc, 256*1024); err == nil && kittyLinesHaveNerdFont(string(b)) {
				return inc, true
			}
		}
	}
	return "", false
}

func kittyLinesHaveNerdFont(src string) bool {
	for _, ln := range strings.Split(src, "\n") {
		if idx := strings.Index(ln, "#"); idx >= 0 {
			ln = ln[:idx]
		}
		trim := strings.TrimSpace(ln)
		if trim == "" {
			continue
		}
		fields := strings.Fields(trim)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "font_family", "bold_font", "italic_font", "symbol_map":
			if ContainsNerdFontName(strings.Join(fields[1:], " ")) {
				return true
			}
		}
	}
	return false
}

func checkAlacrittyNerdFont(probe *TerminalProbe) (string, bool) {
	home := probe.homeDir()
	xdg := strings.TrimSpace(probe.getenv("XDG_CONFIG_HOME"))
	var candidates []string
	if xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "alacritty", "alacritty.toml"))
	}
	if home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".config", "alacritty", "alacritty.toml"),
			filepath.Join(home, ".alacritty.toml"),
			filepath.Join(home, ".config", "alacritty", "alacritty.yml"),
			filepath.Join(home, ".alacritty.yml"),
		)
	}
	for _, p := range candidates {
		data, err := probe.readFileCapped(p, 256*1024)
		if err != nil {
			continue
		}
		if strings.HasSuffix(p, ".toml") {
			if alacrittyTOMLHasNerdFont(probe, p, data, 0) {
				return p, true
			}
			return "", false
		}
		if alacrittyYAMLHasNerdFont(string(data)) {
			return p, true
		}
		return "", false
	}
	return "", false
}

func alacrittyTOMLHasNerdFont(probe *TerminalProbe, path string, data []byte, depth int) bool {
	var parsed struct {
		Font struct {
			Normal struct {
				Family string `toml:"family"`
			} `toml:"normal"`
		} `toml:"font"`
		General struct {
			Import []string `toml:"import"`
		} `toml:"general"`
		Import []string `toml:"import"`
	}
	if _, err := toml.Decode(string(data), &parsed); err != nil {
		return false
	}
	if ContainsNerdFontName(parsed.Font.Normal.Family) {
		return true
	}
	if depth >= 1 {
		return false
	}
	imports := append([]string(nil), parsed.General.Import...)
	imports = append(imports, parsed.Import...)
	baseDir := filepath.Dir(path)
	home := probe.homeDir()
	for i, imp := range imports {
		if i >= 8 {
			break
		}
		if strings.HasPrefix(imp, "~/") && home != "" {
			imp = filepath.Join(home, imp[2:])
		} else if !filepath.IsAbs(imp) {
			imp = filepath.Join(baseDir, imp)
		}
		if b, err := probe.readFileCapped(imp, 256*1024); err == nil {
			if alacrittyTOMLHasNerdFont(probe, imp, b, depth+1) {
				return true
			}
		}
	}
	return false
}

func alacrittyYAMLHasNerdFont(src string) bool {
	inFont := false
	for _, ln := range strings.Split(src, "\n") {
		if idx := strings.Index(ln, "#"); idx >= 0 {
			ln = ln[:idx]
		}
		if strings.TrimSpace(ln) == "" {
			continue
		}
		// Top-level key (no leading whitespace)
		if !strings.HasPrefix(ln, " ") && !strings.HasPrefix(ln, "\t") {
			inFont = strings.HasPrefix(strings.TrimSpace(ln), "font:")
			continue
		}
		if inFont {
			trim := strings.TrimSpace(ln)
			if k, v, ok := strings.Cut(trim, ":"); ok && strings.TrimSpace(k) == "family" {
				if ContainsNerdFontName(strings.Trim(strings.TrimSpace(v), `"'`)) {
					return true
				}
			}
		}
	}
	return false
}

func checkVSCodeNerdFont(probe *TerminalProbe, settingsPath string) bool {
	data, err := probe.readFileCapped(settingsPath, 1024*1024)
	if err != nil {
		return false
	}
	clean := StripJSONC(string(data))
	var m map[string]any
	if err := json.Unmarshal([]byte(clean), &m); err != nil {
		return false
	}
	if v, ok := m["terminal.integrated.fontFamily"].(string); ok && strings.TrimSpace(v) != "" {
		return ContainsNerdFontName(v)
	}
	if v, ok := m["editor.fontFamily"].(string); ok && strings.TrimSpace(v) != "" {
		return ContainsNerdFontName(v)
	}
	return false
}

// StripJSONC strips // line comments, /* */ block comments (outside strings),
// and trailing commas before } or ] for read-only inspection of VS Code / Cursor settings.json.
func StripJSONC(src string) string {
	var out strings.Builder
	out.Grow(len(src))
	inStr := false
	esc := false
	n := len(src)
	for i := 0; i < n; i++ {
		c := src[i]
		if inStr {
			out.WriteByte(c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			if i < n {
				out.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		out.WriteByte(c)
	}
	// Strip trailing commas before '}' or ']' outside strings.
	s := out.String()
	var final strings.Builder
	final.Grow(len(s))
	inStr = false
	esc = false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			final.WriteByte(c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			final.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		final.WriteByte(c)
	}
	return final.String()
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// checkITerm2NerdFont reads ~/Library/Preferences/com.googlecode.iterm2.plist (read-only, pure Go)
// and verifies that the active iTerm2 profile (ITERM_PROFILE or Default Bookmark Guid) uses a Nerd Font
// for non-ASCII / PUA codepoints (honoring "Use Non-ASCII Font" so zero false positives occur).
func checkITerm2NerdFont(probe *TerminalProbe) (src, fontName string, ok bool) {
	home := probe.homeDir()
	if home == "" {
		return "", "", false
	}
	plistPath := filepath.Join(home, "Library", "Preferences", "com.googlecode.iterm2.plist")
	data, err := probe.readFileCapped(plistPath, 4*1024*1024)
	if err != nil || len(data) == 0 {
		return "", "", false
	}
	rootAny, parsed := plist.ParseFiltered(data, iTerm2PlistKeyFilter)
	if !parsed {
		return "", "", false
	}
	root, isMap := rootAny.(map[string]any)
	if !isMap {
		return "", "", false
	}
	rawBookmarks, isArr := root["New Bookmarks"].([]any)
	if !isArr || len(rawBookmarks) == 0 {
		return "", "", false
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
		return "", "", false
	}

	useNonASCII, _ := chosen["Use Non-ASCII Font"].(bool)
	var effectiveFont string
	if useNonASCII {
		effectiveFont, _ = chosen["Non Ascii Font"].(string)
	} else {
		effectiveFont, _ = chosen["Normal Font"].(string)
	}
	effectiveFont = strings.TrimSpace(effectiveFont)
	if !ContainsNerdFontName(effectiveFont) {
		return "", "", false
	}
	return plistPath, effectiveFont, true
}
