package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// ToggleIgnoreCask adds or removes a cask token in ~/.config/macup/config.toml's ignore_casks list.
func ToggleIgnoreCask(cfgPath, cask string, add bool) error {
	return toggleRootStringList(cfgPath, "ignore_casks", cask, add)
}

// ToggleIgnoreApp adds or removes an app bundle name in ~/.config/macup/config.toml's ignore_apps list,
// matching both "Name" and "Name.app" forms cleanly on add/remove.
func ToggleIgnoreApp(cfgPath, app string, add bool) error {
	return toggleRootStringList(cfgPath, "ignore_apps", app, add)
}

// ToggleIgnoreGoTool adds or removes a Go tool name in ~/.config/macup/config.toml's ignore_go_tools list.
func ToggleIgnoreGoTool(cfgPath, tool string, add bool) error {
	return toggleRootStringList(cfgPath, "ignore_go_tools", tool, add)
}

// ToggleIgnoreMAS adds or removes an App Store app name or ID in ~/.config/macup/config.toml's ignore_mas list.
func ToggleIgnoreMAS(cfgPath, app string, add bool) error {
	return toggleRootStringList(cfgPath, "ignore_mas", app, add)
}

func toggleRootStringList(cfgPath, key, item string, add bool) error {
	item = strings.TrimSpace(item)
	if item == "" {
		return fmt.Errorf("empty %s item", key)
	}
	if !isValidTOMLKey(key) {
		return fmt.Errorf("invalid config key %q", key)
	}
	data, err := readOrSeedTOML(cfgPath)
	if err != nil {
		return err
	}

	var cur Config
	if _, err := toml.Decode(string(data), &cur); err != nil {
		return fmt.Errorf("parse existing config: %w", err)
	}
	var existing []string
	switch key {
	case "ignore_casks":
		existing = cur.IgnoreCasks
	case "ignore_apps":
		existing = cur.IgnoreApps
	case "ignore_go_tools":
		existing = cur.IgnoreGoTools
	case "ignore_mas":
		existing = cur.IgnoreMAS
	case "disable_steps":
		existing = cur.DisableSteps
	}

	var next []string
	found := false
	itemNorm := strings.TrimSuffix(strings.ToLower(item), ".app")
	for _, entry := range existing {
		eTrim := strings.TrimSpace(entry)
		matched := strings.EqualFold(eTrim, item)
		if !matched && key == "ignore_apps" {
			matched = strings.TrimSuffix(strings.ToLower(eTrim), ".app") == itemNorm
		}
		if matched {
			found = true
			if add {
				next = append(next, entry)
			}
			continue
		}
		next = append(next, entry)
	}
	if add && !found {
		next = append(next, item)
	}

	quoted := make([]string, len(next))
	for i, entry := range next {
		quoted[i] = tomlQuote(entry)
	}
	newLine := key + " = [" + strings.Join(quoted, ", ") + "]"
	return validateAndWriteTOML(cfgPath, replaceOrInsertRootKey(data, key, newLine))
}

// SetTOMLString atomically sets or inserts a root-table string key = "value"
// in cfgPath without disturbing [schedule], [hooks], or [[custom_steps]].
func SetTOMLString(cfgPath, key, val string) error {
	return setRootTOMLRaw(cfgPath, key, tomlQuote(val))
}

// SetTOMLBool atomically sets or inserts a root-table boolean key = true|false
// in cfgPath without disturbing [schedule], [hooks], or [[custom_steps]].
func SetTOMLBool(cfgPath, key string, val bool) error {
	return setRootTOMLRaw(cfgPath, key, strconv.FormatBool(val))
}

// SetTOMLInt atomically sets or inserts a root-table integer key = N
// in cfgPath without disturbing [schedule], [hooks], or [[custom_steps]].
func SetTOMLInt(cfgPath, key string, val int) error {
	return setRootTOMLRaw(cfgPath, key, strconv.Itoa(val))
}

// SetTOMLSectionString atomically sets or inserts key = "val" inside [section]
// (creating [section] if absent) without disturbing comments, root keys, or other tables.
func SetTOMLSectionString(cfgPath, section, key, val string) error {
	return setSectionTOMLRaw(cfgPath, section, key, tomlQuote(val))
}

// SetTOMLSectionBool atomically sets or inserts key = true|false inside [section].
func SetTOMLSectionBool(cfgPath, section, key string, val bool) error {
	return setSectionTOMLRaw(cfgPath, section, key, strconv.FormatBool(val))
}

// SetTOMLSectionInt atomically sets or inserts key = N inside [section].
func SetTOMLSectionInt(cfgPath, section, key string, val int) error {
	return setSectionTOMLRaw(cfgPath, section, key, strconv.Itoa(val))
}

func isValidTOMLKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		if i == 0 && !(r >= 'a' && r <= 'z') {
			return false
		}
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_') {
			return false
		}
	}
	return true
}

func readOrSeedTOML(cfgPath string) ([]byte, error) {
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		return []byte(DefaultTOML()), nil
	}
	return data, nil
}

func replaceOrInsertRootKey(data []byte, key, newLine string) string {
	lines := strings.Split(string(data), "\n")
	// Scan ONLY the root TOML table (before the first [section] header) so we never
	// accidentally match or append root keys inside [schedule] or [hooks].
	firstSection := len(lines)
	replaceStart, replaceEnd := -1, -1
	for i, ln := range lines {
		trim := stripTOMLComment(strings.TrimSpace(ln))
		if strings.HasPrefix(trim, "[") {
			firstSection = i
			break
		}
		if trim == "" {
			continue
		}
		if k, rhs, ok := strings.Cut(trim, "="); ok && strings.EqualFold(strings.TrimSpace(k), key) {
			replaceStart = i
			replaceEnd = i
			if hasUnquotedChar(rhs, '[') && !hasUnquotedChar(rhs, ']') {
				for j := i + 1; j < len(lines); j++ {
					replaceEnd = j
					if hasUnquotedChar(stripTOMLComment(lines[j]), ']') {
						break
					}
				}
			}
			break
		}
	}

	var outLines []string
	if replaceStart >= 0 {
		outLines = append(outLines, lines[:replaceStart]...)
		outLines = append(outLines, newLine)
		outLines = append(outLines, lines[replaceEnd+1:]...)
	} else {
		outLines = append(outLines, lines[:firstSection]...)
		outLines = append(outLines, newLine)
		if firstSection < len(lines) {
			outLines = append(outLines, "")
			outLines = append(outLines, lines[firstSection:]...)
		}
	}
	return strings.Join(outLines, "\n")
}

func setRootTOMLRaw(cfgPath, key, rawVal string) error {
	if !isValidTOMLKey(key) {
		return fmt.Errorf("invalid config key %q", key)
	}
	data, err := readOrSeedTOML(cfgPath)
	if err != nil {
		return err
	}
	return validateAndWriteTOML(cfgPath, replaceOrInsertRootKey(data, key, key+" = "+rawVal))
}

func setSectionTOMLRaw(cfgPath, section, key, rawVal string) error {
	if !isValidTOMLKey(section) {
		return fmt.Errorf("invalid config section %q", section)
	}
	if !isValidTOMLKey(key) {
		return fmt.Errorf("invalid config key %q", key)
	}
	data, err := readOrSeedTOML(cfgPath)
	if err != nil {
		return err
	}
	newLine := key + " = " + rawVal
	lines := strings.Split(string(data), "\n")

	wantHeader := "[" + section + "]"
	secStart := -1
	secEnd := len(lines)
	for i, ln := range lines {
		trim := stripTOMLComment(strings.TrimSpace(ln))
		if secStart < 0 {
			if strings.EqualFold(trim, wantHeader) {
				secStart = i
			}
			continue
		}
		if strings.HasPrefix(trim, "[") {
			secEnd = i
			break
		}
	}

	var outLines []string
	if secStart < 0 {
		// Append a clean new [section] at EOF.
		trimmed := strings.TrimRight(string(data), "\n")
		out := trimmed + "\n\n" + wantHeader + "\n" + newLine + "\n"
		return validateAndWriteTOML(cfgPath, out)
	}

	replaceIdx := -1
	for i := secStart + 1; i < secEnd; i++ {
		trim := strings.TrimSpace(lines[i])
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if k, _, ok := strings.Cut(trim, "="); ok && strings.EqualFold(strings.TrimSpace(k), key) {
			replaceIdx = i
			break
		}
	}

	if replaceIdx >= 0 {
		outLines = append(outLines, lines[:replaceIdx]...)
		outLines = append(outLines, newLine)
		outLines = append(outLines, lines[replaceIdx+1:]...)
	} else {
		// Insert right before trailing blank lines at the end of the section.
		insertAt := secEnd
		for insertAt > secStart+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		outLines = append(outLines, lines[:insertAt]...)
		outLines = append(outLines, newLine)
		outLines = append(outLines, lines[insertAt:]...)
	}
	return validateAndWriteTOML(cfgPath, strings.Join(outLines, "\n"))
}

func tomlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func indexUnquotedByte(s string, target byte) int {
	inDouble, inSingle, esc := false, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if esc {
			esc = false
			continue
		}
		if inDouble {
			if c == '\\' {
				esc = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case target:
			return i
		}
	}
	return -1
}

func stripTOMLComment(s string) string {
	if idx := indexUnquotedByte(s, '#'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return strings.TrimSpace(s)
}

func hasUnquotedChar(s string, target byte) bool {
	return indexUnquotedByte(s, target) >= 0
}

func validateAndWriteTOML(cfgPath, out string) error {
	var verify Config
	if _, err := toml.Decode(out, &verify); err != nil {
		return fmt.Errorf("validate updated config: %w", err)
	}
	cfgPath, err := followLinks(cfgPath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".config.toml.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	closed, committed := false, false
	defer func() {
		if !closed {
			_ = tmpFile.Close()
		}
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmpFile.WriteString(out); err != nil {
		return err
	}
	if err := tmpFile.Chmod(0o600); err != nil {
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		return err
	}
	closed = true
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, cfgPath); err != nil {
		return err
	}
	committed = true
	return nil
}

// followLinks returns the file a symlinked config points at, so saving a
// setting updates that file instead of replacing the link with a copy.
func followLinks(path string) (string, error) {
	for range 40 {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return path, nil
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			dir, err := filepath.EvalSymlinks(filepath.Dir(path))
			if err != nil {
				return "", err
			}
			target = filepath.Join(dir, target)
		}
		path = target
	}
	return "", fmt.Errorf("too many levels of symbolic links: %s", path)
}

// DefaultTOML returns a documented starter configuration file.
func DefaultTOML() string {
	return `# macup configuration (~/.config/macup/config.toml)
# Auto-discovers apps, Homebrew/Workbrew/MacPorts/Nix, App Store apps,
# Go binaries in $GOBIN, and 65 core + auto-detected JS/TS, Python, JVM,
# Rust, Ruby, .NET, systems, cloud/K8s, editor, and shell ecosystems.
# Edit below to customize policies or add bespoke custom steps.

# ---- Policies ----
node_channel = "lts"               # "lts" | "current"
nvm_prune_old = false              # true = prune superseded patch Node installs (keeps newest per major)
greedy_casks = "auto-updates"      # "auto-updates" (skips :latest font loops) | "all" | "none"
update_rust = true
update_uv_tools = true             # core uv tools ('uv tool upgrade --all'); uv self/managed Pythons is under auto_discover_ecosystems
update_pipx = true
update_bun = true
update_go_tools = true
update_omz = true                  # shell-plugins step: oh-my-zsh, prezto, antidote, sheldon, fisher, oh-my-fish
update_editor_extensions = true    # auto-detects VS Code/Insiders, Cursor, Windsurf, Antigravity, VSCodium, Kiro, Positron
update_mas = true
update_mas_xcode = false           # set true to also upgrade Xcode via App Store
update_macports = false            # opt-in (default false): MacPorts (/opt/local/bin/port, root-owned check, interactive sudo only)
report_macos = true                # report-only, never installs OS updates
install_macos_clt = false          # opt-in: install rebootless Xcode Command Line Tools interactively
audit_unmanaged_apps = true        # scan /Applications for apps outside Brew/MAS
check_sparkle_updates = true       # query Sparkle/Electron feeds for unmanaged apps
check_security_advisories = true   # check Homebrew formulae (brew vulns) & macOS (Apple SOFA v2) for security advisories
auto_discover_ecosystems = true    # zero-fork auto-detection (dormant unless user-installed; skips SIP & Brew/wrapper binaries):
#   JS/TS: fnm, volta (global packages only), npm/pnpm/yarn globals, deno
#   Python: uv-python (uv self-update & managed Pythons), poetry, pdm, pixi, conda/mamba (base manager only), pyenv
#   JVM/Systems/Polyglot: sdkman, coursier, jbang, rbenv, rubygems, dotnet, mix, composer, flutter, ghcup, juliaup, opam, elan, zvm, mise, asdf, proto
#   Cloud/K8s/Pkg/Editors: nix profile, macports (opt-in: update_macports = true), gh ext, gcloud, az ext, krew, helm, cocoapods, agy, tldr, chezmoi, lazy.nvim, vim-plug, tmux
skip_docker = false
container_filter = ""              # optional Docker container name filter to ensure running (e.g. "myproj_")
expected_containers = 0            # 0 = require every existing matching container to be running

# ---- Performance & Concurrency ----
fetch_jobs = 6                     # sliding-window concurrent Homebrew downloads (casks first)
fetch_timeout_sec = 300
max_parallel_steps = 8             # max concurrent DAG steps
batch_brew_formulae = true         # single 'brew upgrade --formula' batch (falls back one-by-one on error)
stall_sec = 120
uv_prune_timeout_sec = 90
mas_timeout_sec = 600

# ---- Behaviour & Smart Safety ----
icons = "auto"                     # "auto" | "nerd" | "unicode" | "ascii" (run 'macup icons setup' for Nerd Fonts)
theme = "cyberwarm"                # "cyberwarm" | "midnight" | "tokyo" | "gruvbox" | "catppuccin" | "mono"
ui_density = "comfortable"         # "compact" | "comfortable" | "spacious"
max_width = 0                      # 0 = full responsive terminal width, or cap (e.g. 120, 140, 160)
brand_icon = "sparkle"             # "sparkle" | "bolt" | "rocket" | "fire" | "apple" | "terminal"
prefer_touchid = true              # Touch ID first, password fallback (offers 1-key setup if not yet enabled)
defer_running_apps = true          # pre-fetch & defer open GUI casks instead of killing active apps mid-run
defer_major_casks = false          # true = defer major-version GUI casks (possible breaking/paid upgrades) for manual review
auto_retry_transient = true        # auto-retry transient network/HTTP/lock errors with jittered backoff & offline route-recovery wait
auto_remove_orphans = false        # true = run 'brew autoremove' during housekeeping
auto_exit = false                  # true = exit immediately after live run instead of opening interactive report
notify = true                      # macOS Notification Center alerts
auto_snapshot = true               # archive timestamped snapshots + Brewfile after each run
logs_keep = 15
runs_keep = 20
snapshots_keep = 15

# ---- Exclusions ----
disable_steps = []                 # e.g. ["raycast", "apps-audit"]
ignore_casks = []                  # e.g. ["some-pinned-app"]
ignore_go_tools = []               # e.g. ["local-dev-bin"]
ignore_apps = []                   # e.g. ["SomeLegacyApp.app"]
ignore_mas = []                    # e.g. ["497799835"] (App Store numeric IDs)

# ---- Autonomous Autopilot & Schedule (macup autopilot / macup schedule) ----
[schedule]
mode = "prefetch"                  # "off" | "prefetch" (pre-warm) | "smart-apply" (safe unattended updates)
interval_hours = 6                 # scan cadence in hours (or set hour = 8, minute = 30 for daily schedule)
hour = -1
minute = 0
min_battery_pct = 40               # skip background work on battery below 40%
allow_low_power = false            # false = skip during Low Power Mode even when on AC
min_free_disk_gb = 5               # skip background mutations when free APFS space is below 5 GB
skip_on_metered = true             # skip on Personal Hotspot / metered / Low Data networks
skip_during_calls = true           # skip during active calls, screen-shares, or presentations
auto_apply_major = false           # defer major semver bumps (e.g. 2.x -> 3.x) during smart-apply
app_quit_grace_min = 5             # minutes a staged pure-.app cask must stay closed before auto-apply
rollback_retention_days = 7        # days to keep offline Cellar kegs & APFS CoW cask backups
notify_policy = "actionable"       # "actionable" | "critical" | "weekly" | "off"
quiet_start = "22:00"              # quiet hours start (24h HH:MM)
quiet_end = "08:00"                # quiet hours end (24h HH:MM)
notify_on_updates = true           # kept in sync with notify_policy

# ---- Team policy (macup fleet) ----
[team]
prefetch_only = false             # restrict background runs to off or prefetch
max_check_age_hours = 24          # report older scans for review
max_security_findings = 0         # high-risk formula fixes plus exploited macOS issues, including snoozes

# ---- Lifecycle Hooks (optional) ----
[hooks]
pre_run = ""                       # runs before anything is changed; if it fails or takes over 30s, nothing is updated
post_run = ""                      # shell command executed after run (receives MACUP_RESULT, MACUP_CHANGES, etc.)
on_failure = ""                    # shell command executed when any step fails
webhook_url = ""                   # optional HTTPS POST summary URL (https:// only); see SECURITY.md for what it sends
webhook_format = "auto"            # "auto" | "json" | "slack" | "discord" | "ntfy" | "pushover"

# ---- Custom Steps (interactive-only; never run in background Autopilot) ----
# [[custom_steps]]
# id = "my-cli"
# name = "My Custom CLI"
# lane = "toolchains"              # brew | toolchains | system | services
# requires = ["my-cli"]            # optional zero-fork PATH binary prerequisites (all must exist)
# interval = "7d"                  # optional minimum cadence between runs (e.g. "30m", "24h", "7d", "2w")
# dir = "~"                        # optional working directory (supports ~/; omit to preserve caller CWD)
# check_cmd = "command -v my-cli"  # optional shell probe (activates step only if exit 0)
# version_cmd = "my-cli --version" # optional before/after version probe
# update_cmd = "my-cli self-update"
# fix_hint = "my-cli self-update"
# timeout_sec = 120
`
}
