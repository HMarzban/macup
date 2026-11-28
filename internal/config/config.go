package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

var (
	Version   = "5.1.0"
	Commit    = "dev"
	BuildDate = ""
)

// BuildVersionString formats version with optional ldflags commit & date provenance.
func BuildVersionString() string {
	if Commit != "" && Commit != "dev" && BuildDate != "" {
		return fmt.Sprintf("%s (%s, %s)", Version, Commit, BuildDate)
	}
	if Commit != "" && Commit != "dev" {
		return fmt.Sprintf("%s (%s)", Version, Commit)
	}
	return Version
}

// ScheduleConfig governs the autonomous macOS launchd background agent.
type ScheduleConfig struct {
	Mode            string `toml:"mode"`             // "prefetch" (default, zero-disruption) | "safe-apply"
	IntervalHours   int    `toml:"interval_hours"`   // periodic cadence when Hour < 0 (default 6)
	Hour            int    `toml:"hour"`             // calendar hour 0..23 when >= 0 (default -1 -> interval)
	Minute          int    `toml:"minute"`           // calendar minute 0..59
	MinBatteryPct   int    `toml:"min_battery_pct"`  // skip background work on battery below this % (default 40)
	SkipOnMetered   bool   `toml:"skip_on_metered"`  // skip on iPhone Personal Hotspot / tethered networks
	SkipDuringCalls bool   `toml:"skip_during_calls"` // skip while Zoom/Meet/Teams/FaceTime calls are active
	AutoApplyMajor  bool   `toml:"auto_apply_major"` // false = defer major bumps in unattended safe-apply
	NotifyOnUpdates bool   `toml:"notify_on_updates"` // macOS notification when actionable updates are cached
}

// HooksConfig defines optional shell lifecycle hooks and webhook alerts.
type HooksConfig struct {
	PreRun     string `toml:"pre_run"`
	PostRun    string `toml:"post_run"`
	OnFailure  string `toml:"on_failure"`
	WebhookURL string `toml:"webhook_url"`
}

// CustomStep allows users to declaratively register any future tool or repo
// in ~/.config/macup/config.toml without modifying code or recompiling.
type CustomStep struct {
	ID         string   `toml:"id"`
	Name       string   `toml:"name"`
	ShortName  string   `toml:"short_name"`
	Lane       string   `toml:"lane"`        // brew | toolchains | system | services
	DependsOn  []string `toml:"depends_on"`
	CheckCmd   string   `toml:"check_cmd"`   // step activates only if exit 0 (optional)
	VersionCmd string   `toml:"version_cmd"` // captures before/after version (optional)
	UpdateCmd  string   `toml:"update_cmd"`  // required command to run update
	FixHint    string   `toml:"fix_hint"`
	TimeoutSec int      `toml:"timeout_sec"`
}

// Config holds all macup settings, loaded from TOML with env-var overrides.
type Config struct {
	// Policies
	NodeChannel            string `toml:"node_channel"`             // lts | current
	NvmPruneOld            bool   `toml:"nvm_prune_old"`            // prune superseded patch versions within kept majors
	GreedyCasks            string `toml:"greedy_casks"`             // all | none
	UpdateRust             bool   `toml:"update_rust"`
	UpdateUVTools          bool   `toml:"update_uv_tools"`
	UpdatePipx             bool   `toml:"update_pipx"`
	UpdateBun              bool   `toml:"update_bun"`
	UpdateGoTools          bool   `toml:"update_go_tools"`
	UpdateOMZ              bool   `toml:"update_omz"`
	UpdateEditorExtensions bool   `toml:"update_editor_extensions"`
	UpdateMAS              bool   `toml:"update_mas"`
	UpdateMASXcode         bool   `toml:"update_mas_xcode"`
	ReportMacOS            bool   `toml:"report_macos"`
	AuditUnmanagedApps     bool   `toml:"audit_unmanaged_apps"`
	CheckSparkleUpdates    bool   `toml:"check_sparkle_updates"`
	AutoDiscoverEcosystems bool   `toml:"auto_discover_ecosystems"`
	SkipDocker             bool   `toml:"skip_docker"`
	ContainerFilter        string `toml:"container_filter"` // optional Docker container name filter to verify running
	SupabaseFilter         string `toml:"supabase_filter"`  // legacy alias for container_filter
	ExpectedContainers     int    `toml:"expected_containers"`

	// Performance & Concurrency
	FetchJobs         int  `toml:"fetch_jobs"`          // concurrent brew fetch workers (sliding window)
	FetchTimeoutSec   int  `toml:"fetch_timeout_sec"`   // per-package download timeout
	MaxParallelSteps  int  `toml:"max_parallel_steps"`  // max concurrent DAG steps
	BatchBrewFormulae bool `toml:"batch_brew_formulae"` // single brew upgrade --formula call w/ per-pkg fallback
	StallSec          int  `toml:"stall_sec"`
	UVPruneTimeoutSec int  `toml:"uv_prune_timeout_sec"`
	MASTimeoutSec     int  `toml:"mas_timeout_sec"`

	// Safety, Behaviour & UX
	Icons              string         `toml:"icons"`                // "auto" | "nerd" | "unicode" | "ascii"
	Theme              string         `toml:"theme"`                // "cyberwarm" | "midnight" | "tokyo" | "gruvbox" | "catppuccin" | "mono"
	UIDensity          string         `toml:"ui_density"`           // "compact" | "comfortable" | "spacious"
	MaxWidth           int            `toml:"max_width"`            // 0 = full responsive terminal width, or 80..220
	BrandIcon          string         `toml:"brand_icon"`           // "sparkle" | "bolt" | "rocket" | "fire" | "apple" | "terminal"
	PreferTouchID      bool           `toml:"prefer_touchid"`       // default true: Touch ID first, password fallback
	DeferRunningApps   bool           `toml:"defer_running_apps"`   // pre-fetch & defer open GUI casks instead of killing active apps
	AutoRetryTransient bool           `toml:"auto_retry_transient"` // auto-retry transient network/HTTP/lock errors once with backoff
	AutoRemoveOrphans  bool           `toml:"auto_remove_orphans"`  // opt-in brew autoremove in housekeeping
	AutoExit           bool           `toml:"auto_exit"`            // default false: transition into Interactive Report on finish
	Notify             bool           `toml:"notify"`
	BrewSudoReset      bool           `toml:"brew_sudo_reset"`
	AutoSnapshot       bool           `toml:"auto_snapshot"`
	LogsKeep           int            `toml:"logs_keep"`
	RunsKeep           int            `toml:"runs_keep"`
	SnapshotsKeep      int            `toml:"snapshots_keep"`
	BackupsKeep        int            `toml:"backups_keep"`
	SparkleTimeoutS    int            `toml:"sparkle_timeout_sec"`
	Schedule           ScheduleConfig `toml:"schedule"`
	Hooks              HooksConfig    `toml:"hooks"`

	// Paths (derived unless overridden)
	ConfigPath string `toml:"-"`
	StateDir   string `toml:"-"`
	LogDir     string `toml:"-"`
	BackupDir  string `toml:"-"`
	PAMDir     string `toml:"-"`
	BrewBin    string `toml:"brew_bin"`
	NVMDir     string `toml:"nvm_dir"`
	ZSHDir     string `toml:"zsh_dir"`

	// Filtering & extensibility
	DisableSteps  []string     `toml:"disable_steps"`
	IgnoreCasks   []string     `toml:"ignore_casks"`
	IgnoreGoTools []string     `toml:"ignore_go_tools"`
	IgnoreApps    []string     `toml:"ignore_apps"`
	CustomSteps   []CustomStep `toml:"custom_steps"`
}

func Default() *Config {
	home, _ := os.UserHomeDir()
	return &Config{
		NodeChannel:            "lts",
		NvmPruneOld:            false,
		GreedyCasks:            "all",
		UpdateRust:             true,
		UpdateUVTools:          true,
		UpdatePipx:             true,
		UpdateBun:              true,
		UpdateGoTools:          true,
		UpdateOMZ:              true,
		UpdateEditorExtensions: true,
		UpdateMAS:              true,
		UpdateMASXcode:         false,
		ReportMacOS:            true,
		AuditUnmanagedApps:     true,
		CheckSparkleUpdates:    true,
		AutoDiscoverEcosystems: true,
		SkipDocker:             false,
		ContainerFilter:        "",
		SupabaseFilter:         "",
		ExpectedContainers:     0,

		FetchJobs:         6,
		FetchTimeoutSec:   300,
		MaxParallelSteps:  8,
		BatchBrewFormulae: true,
		StallSec:          120,
		UVPruneTimeoutSec: 90,
		MASTimeoutSec:     600,

		Icons:              "auto",
		Theme:              "cyberwarm",
		UIDensity:          "comfortable",
		MaxWidth:           0,
		BrandIcon:          "sparkle",
		PreferTouchID:      true,
		DeferRunningApps:   true,
		AutoRetryTransient: true,
		AutoRemoveOrphans:  false,
		Notify:             true,
		BrewSudoReset:      false,
		AutoSnapshot:       true,
		LogsKeep:           15,
		RunsKeep:           20,
		SnapshotsKeep:      15,
		BackupsKeep:        5,
		SparkleTimeoutS:    6,
		Schedule: ScheduleConfig{
			Mode:            "prefetch",
			IntervalHours:   6,
			Hour:            -1,
			Minute:          0,
			MinBatteryPct:   40,
			SkipOnMetered:   true,
			SkipDuringCalls: true,
			AutoApplyMajor:  false,
			NotifyOnUpdates: true,
		},

		ConfigPath: filepath.Join(home, ".config", "macup", "config.toml"),
		StateDir:   filepath.Join(home, ".local", "share", "macup"),
		LogDir:     filepath.Join(home, "Library", "Logs", "macup"),
		BackupDir:  filepath.Join(home, ".local", "share", "macup"),
		PAMDir:     "/etc/pam.d",
		NVMDir:     filepath.Join(home, ".nvm"),
		ZSHDir:     filepath.Join(home, ".oh-my-zsh"),
	}
}

// Load reads defaults, overlays ~/.config/macup/config.toml (if present),
// and applies backwards-compatible environment variable overrides.
func Load() (*Config, error) {
	cfg := Default()
	if p := os.Getenv("MACUP_CONFIG"); p != "" {
		cfg.ConfigPath = expandHome(p)
	}
	if _, err := os.Stat(cfg.ConfigPath); err == nil {
		if _, err := toml.DecodeFile(cfg.ConfigPath, cfg); err != nil {
			return nil, fmt.Errorf("parse %s: %w", cfg.ConfigPath, err)
		}
	}
	cfg.applyEnv()
	cfg.normalize()
	return cfg, nil
}

func (c *Config) applyEnv() {
	envStr := func(k string, dst *string) {
		if v := os.Getenv(k); v != "" {
			*dst = v
		}
	}
	envBool := func(k string, dst *bool) {
		v := strings.TrimSpace(strings.ToLower(os.Getenv(k)))
		if v == "" {
			return
		}
		*dst = v == "1" || v == "true" || v == "yes"
	}
	envInt := func(k string, dst *int, minVal int) {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			return
		}
		// Base 10 explicitly: avoids octal bug on leading zeros like "08".
		if n, err := strconv.ParseInt(v, 10, 32); err == nil && int(n) >= minVal {
			*dst = int(n)
		}
	}

	envStr("NODE_CHANNEL", &c.NodeChannel)
	envStr("GREEDY_CASKS", &c.GreedyCasks)
	envBool("UPDATE_RUST", &c.UpdateRust)
	envBool("UPDATE_UV_TOOLS", &c.UpdateUVTools)
	envBool("UPDATE_PIPX", &c.UpdatePipx)
	envBool("UPDATE_BUN", &c.UpdateBun)
	envBool("UPDATE_GO_TOOLS", &c.UpdateGoTools)
	envBool("UPDATE_OMZ", &c.UpdateOMZ)
	envBool("UPDATE_EDITOR_EXTENSIONS", &c.UpdateEditorExtensions)
	envBool("UPDATE_MAS", &c.UpdateMAS)
	envBool("MACUP_MAS_XCODE", &c.UpdateMASXcode)
	envBool("REPORT_MACOS", &c.ReportMacOS)
	envBool("MACUP_SKIP_DOCKER", &c.SkipDocker)
	envStr("CONTAINER_FILTER", &c.ContainerFilter)
	envStr("SUPABASE_FILTER", &c.SupabaseFilter)
	envInt("EXPECTED_CONTAINERS", &c.ExpectedContainers, 0)

	envInt("MACUP_FETCH_JOBS", &c.FetchJobs, 1)
	envInt("MACUP_FETCH_TIMEOUT", &c.FetchTimeoutSec, 10)
	envInt("MACUP_JOBS", &c.MaxParallelSteps, 1)
	envInt("MACUP_STALL_SECS", &c.StallSec, 10)
	envInt("MACUP_UV_PRUNE_SECS", &c.UVPruneTimeoutSec, 5)
	envInt("MACUP_MAS_SECS", &c.MASTimeoutSec, 30)

	if v := strings.TrimSpace(strings.ToLower(os.Getenv("MACUP_ICONS"))); isValidIconMode(v) {
		c.Icons = v
	}
	if v := strings.TrimSpace(strings.ToLower(os.Getenv("MACUP_THEME"))); isValidTheme(v) {
		c.Theme = v
	}
	if v := strings.TrimSpace(strings.ToLower(os.Getenv("MACUP_DENSITY"))); isValidDensity(v) {
		c.UIDensity = v
	}
	if v := strings.TrimSpace(strings.ToLower(os.Getenv("MACUP_BRAND_ICON"))); isValidBrandIcon(v) {
		c.BrandIcon = v
	}
	envInt("MACUP_MAX_WIDTH", &c.MaxWidth, 0)
	envBool("MACUP_NOTIFY", &c.Notify)
	envBool("MACUP_NO_STAY", &c.AutoExit)
	envBool("MACUP_BREW_SUDO_RESET", &c.BrewSudoReset)
	envStr("MACUP_BREW", &c.BrewBin)
	envStr("MACUP_STATE_DIR", &c.StateDir)
	envStr("MACUP_LOG_DIR", &c.LogDir)
	envStr("MACUP_PAM_DIR", &c.PAMDir)
	envStr("NVM_DIR", &c.NVMDir)
	envStr("ZSH", &c.ZSHDir)
}

func (c *Config) normalize() {
	c.StateDir = expandHome(c.StateDir)
	c.LogDir = expandHome(c.LogDir)
	c.BackupDir = expandHome(c.BackupDir)
	c.NVMDir = expandHome(c.NVMDir)
	c.ZSHDir = expandHome(c.ZSHDir)

	if c.FetchJobs < 1 {
		c.FetchJobs = 6
	}
	if c.FetchJobs > 16 {
		c.FetchJobs = 16
	}
	if c.FetchTimeoutSec < 10 {
		c.FetchTimeoutSec = 300
	}
	if c.MaxParallelSteps < 1 {
		c.MaxParallelSteps = 8
	}
	if c.StallSec < 10 {
		c.StallSec = 120
	}
	if c.UVPruneTimeoutSec < 5 {
		c.UVPruneTimeoutSec = 90
	}
	if c.MASTimeoutSec < 30 {
		c.MASTimeoutSec = 600
	}
	if c.SparkleTimeoutS < 2 {
		c.SparkleTimeoutS = 6
	}
	c.Icons = strings.TrimSpace(strings.ToLower(c.Icons))
	if !isValidIconMode(c.Icons) {
		c.Icons = "auto"
	}
	c.Theme = strings.TrimSpace(strings.ToLower(c.Theme))
	if !isValidTheme(c.Theme) {
		c.Theme = "cyberwarm"
	}
	c.UIDensity = strings.TrimSpace(strings.ToLower(c.UIDensity))
	if !isValidDensity(c.UIDensity) {
		c.UIDensity = "comfortable"
	}
	c.BrandIcon = strings.TrimSpace(strings.ToLower(c.BrandIcon))
	if !isValidBrandIcon(c.BrandIcon) {
		c.BrandIcon = "sparkle"
	}
	if c.MaxWidth < 0 {
		c.MaxWidth = 0
	} else if c.MaxWidth > 0 && c.MaxWidth < 80 {
		c.MaxWidth = 80
	} else if c.MaxWidth > 220 {
		c.MaxWidth = 220
	}
	if c.NodeChannel != "current" {
		c.NodeChannel = "lts"
	}
	if c.GreedyCasks != "none" {
		c.GreedyCasks = "all"
	}
	if c.LogsKeep < 1 {
		c.LogsKeep = 15
	}
	if c.RunsKeep < 1 {
		c.RunsKeep = 20
	}
	if c.BackupsKeep < 1 {
		c.BackupsKeep = 5
	}
	if c.SnapshotsKeep < 2 {
		c.SnapshotsKeep = 15
	}
	if c.Schedule.Mode != "safe-apply" {
		c.Schedule.Mode = "prefetch"
	}
	if c.Schedule.IntervalHours < 1 {
		c.Schedule.IntervalHours = 6
	}
	if c.Schedule.MinBatteryPct < 0 || c.Schedule.MinBatteryPct > 100 {
		c.Schedule.MinBatteryPct = 40
	}
}

// ToggleIgnoreCask adds or removes a cask token in ~/.config/macup/config.toml's ignore_casks list.
func ToggleIgnoreCask(cfgPath, cask string, add bool) error {
	cask = strings.TrimSpace(cask)
	if cask == "" {
		return fmt.Errorf("empty cask name")
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		data = []byte(DefaultTOML())
	}
	// Parse current ignore_casks via TOML decoder for accurate list manipulation.
	var cur Config
	_, _ = toml.Decode(string(data), &cur)
	var next []string
	found := false
	for _, c := range cur.IgnoreCasks {
		if strings.EqualFold(strings.TrimSpace(c), cask) {
			found = true
			if add {
				next = append(next, c)
			}
			continue
		}
		next = append(next, c)
	}
	if add && !found {
		next = append(next, cask)
	}
	quoted := make([]string, len(next))
	for i, c := range next {
		quoted[i] = strconv.Quote(c)
	}
	newLine := "ignore_casks = [" + strings.Join(quoted, ", ") + "]"

	lines := strings.Split(string(data), "\n")
	// Scan ONLY the root TOML table (before the first [section] header) so we never
	// accidentally match or append ignore_casks inside [schedule] or [hooks].
	firstSection := len(lines)
	replaceStart, replaceEnd := -1, -1
	for i, ln := range lines {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "[") {
			firstSection = i
			break
		}
		if k, rhs, ok := strings.Cut(trim, "="); ok && strings.TrimSpace(k) == "ignore_casks" {
			replaceStart = i
			replaceEnd = i
			// Consume multi-line array definitions through their closing ']'.
			if strings.Contains(rhs, "[") && !strings.Contains(rhs, "]") {
				for j := i + 1; j < len(lines); j++ {
					replaceEnd = j
					if strings.Contains(lines[j], "]") {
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
		// Insert at the end of the root table (immediately before the first [section] header).
		outLines = append(outLines, lines[:firstSection]...)
		outLines = append(outLines, newLine)
		if firstSection < len(lines) {
			outLines = append(outLines, "")
			outLines = append(outLines, lines[firstSection:]...)
		}
	}

	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".config.toml.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	if _, err := tmpFile.WriteString(strings.Join(outLines, "\n")); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, cfgPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func isValidIconMode(v string) bool {
	switch v {
	case "auto", "nerd", "unicode", "ascii":
		return true
	default:
		return false
	}
}

func isValidTheme(v string) bool {
	switch v {
	case "cyberwarm", "midnight", "tokyo", "gruvbox", "catppuccin", "mono":
		return true
	default:
		return false
	}
}

func isValidDensity(v string) bool {
	switch v {
	case "compact", "comfortable", "spacious":
		return true
	default:
		return false
	}
}

func isValidBrandIcon(v string) bool {
	switch v {
	case "sparkle", "bolt", "rocket", "fire", "apple", "terminal":
		return true
	default:
		return false
	}
}

// SetTOMLString atomically sets or inserts a root-table string key = "value"
// in cfgPath without disturbing [schedule], [hooks], or [[custom_steps]].
func SetTOMLString(cfgPath, key, val string) error {
	return setRootTOMLRaw(cfgPath, key, strconv.Quote(val))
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

func setRootTOMLRaw(cfgPath, key, rawVal string) error {
	if !isValidTOMLKey(key) {
		return fmt.Errorf("invalid config key %q", key)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		data = []byte(DefaultTOML())
	}
	newLine := key + " = " + rawVal
	lines := strings.Split(string(data), "\n")
	firstSection := len(lines)
	replaceIdx := -1
	for i, ln := range lines {
		trim := strings.TrimSpace(ln)
		if strings.HasPrefix(trim, "[") {
			firstSection = i
			break
		}
		if strings.HasPrefix(trim, "#") {
			continue
		}
		if k, _, ok := strings.Cut(trim, "="); ok && strings.TrimSpace(k) == key {
			replaceIdx = i
			break
		}
	}

	var outLines []string
	if replaceIdx >= 0 {
		outLines = append(outLines, lines[:replaceIdx]...)
		outLines = append(outLines, newLine)
		outLines = append(outLines, lines[replaceIdx+1:]...)
	} else {
		outLines = append(outLines, lines[:firstSection]...)
		outLines = append(outLines, newLine)
		if firstSection < len(lines) {
			outLines = append(outLines, "")
			outLines = append(outLines, lines[firstSection:]...)
		}
	}

	out := strings.Join(outLines, "\n")
	var verify Config
	if _, err := toml.Decode(out, &verify); err != nil {
		return fmt.Errorf("validate updated config: %w", err)
	}

	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".config.toml.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	if _, err := tmpFile.WriteString(out); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, cfgPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// EffectiveContainerFilter returns container_filter or the legacy supabase_filter alias.
func (c *Config) EffectiveContainerFilter() string {
	if s := strings.TrimSpace(c.ContainerFilter); s != "" {
		return s
	}
	return strings.TrimSpace(c.SupabaseFilter)
}

func (c *Config) IsStepDisabled(id string) bool {
	for _, d := range c.DisableSteps {
		if strings.EqualFold(strings.TrimSpace(d), id) {
			return true
		}
	}
	return false
}

func (c *Config) IsIgnored(list []string, name string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), name) {
			return true
		}
	}
	return false
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// DefaultTOML returns a documented starter configuration file.
func DefaultTOML() string {
	return `# macup v5 configuration (~/.config/macup/config.toml)
# Everything auto-discovers new apps, Homebrew formulae/casks, App Store apps,
# Go binaries in $GOBIN, Node/Python/Rust/editor/shell ecosystems automatically.
# Edit below to customize policies or add bespoke custom steps.

# ---- Policies ----
node_channel = "lts"               # "lts" | "current"
nvm_prune_old = false              # true = prune superseded patch Node installs (keeps newest per major)
greedy_casks = "all"               # "all" | "none"
update_rust = true
update_uv_tools = true
update_pipx = true
update_bun = true
update_go_tools = true
update_omz = true
update_editor_extensions = true    # auto-detects code, cursor, windsurf, antigravity, codium
update_mas = true
update_mas_xcode = false           # set true to also upgrade Xcode via App Store
report_macos = true                # report-only, never installs OS updates
audit_unmanaged_apps = true        # scan /Applications for apps outside Brew/MAS
check_sparkle_updates = true       # query Sparkle SUFeedURL appcasts for unmanaged apps
auto_discover_ecosystems = true    # auto-activates pnpm, yarn, composer, gh ext, mise, deno, flutter, gcloud, lazy.nvim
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
auto_retry_transient = true        # auto-retry transient network/HTTP/lock errors once with backoff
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

# ---- Autonomous Background Schedule (macup schedule install) ----
[schedule]
mode = "prefetch"                  # "prefetch" (zero-disruption pre-warm) | "safe-apply" (auto-apply non-sudo CLIs)
interval_hours = 6                 # run every N hours (or set hour = 8, minute = 30 for daily schedule)
hour = -1
minute = 0
min_battery_pct = 40               # skip background run on battery below 40% (or in Low Power Mode)
skip_on_metered = true             # skip on iPhone Personal Hotspot / metered networks
skip_during_calls = true           # skip during active Zoom/Meet/Teams/FaceTime calls
auto_apply_major = false           # defer major semver bumps (e.g. 2.x -> 3.x) during safe-apply
notify_on_updates = true           # notify once when cached updates are ready

# ---- Lifecycle Hooks (optional) ----
[hooks]
pre_run = ""                       # shell command executed before DAG run
post_run = ""                      # shell command executed after run (receives MACUP_RESULT, MACUP_CHANGES, etc.)
on_failure = ""                    # shell command executed when any step fails
webhook_url = ""                   # optional HTTP POST JSON summary URL

# ---- Custom Steps (add any future bespoke CLI or git repo here) ----
# [[custom_steps]]
# id = "my-cli"
# name = "My Custom CLI"
# lane = "toolchains"              # brew | toolchains | system | services
# check_cmd = "command -v my-cli"
# version_cmd = "my-cli --version"
# update_cmd = "my-cli self-update"
# fix_hint = "my-cli self-update"
# timeout_sec = 120
`
}
