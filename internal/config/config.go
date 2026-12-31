package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

var (
	Version   = "6.5.0"
	Commit    = "dev"
	BuildDate = ""
)

// readBuildInfo is replaced in tests.
var readBuildInfo = debug.ReadBuildInfo

// BuildVersionString formats version with optional ldflags commit & date provenance.
func BuildVersionString() string {
	if Commit != "" && Commit != "dev" && BuildDate != "" {
		return fmt.Sprintf("%s (%s, %s)", Version, Commit, BuildDate)
	}
	if Commit != "" && Commit != "dev" {
		return fmt.Sprintf("%s (%s)", Version, Commit)
	}
	// Without ldflags (go install, go build), Version only names the last
	// release; the module pseudo-version says which commit was really built.
	if info, ok := readBuildInfo(); ok {
		if m := pseudoVersion.FindStringSubmatch(info.Main.Version); m != nil {
			return fmt.Sprintf("%s+unreleased (%s, %s-%s-%s)", Version, m[4], m[1], m[2], m[3])
		}
	}
	return Version
}

// pseudoVersion matches the yyyymmddhhmmss-hash tail Go gives an untagged commit.
var pseudoVersion = regexp.MustCompile(`[-.](\d{4})(\d{2})(\d{2})\d{6}-([0-9a-f]{12})(\+[\w.]+)?$`)

// ScheduleConfig governs the autonomous macOS launchd background agent and notifications.
type ScheduleConfig struct {
	Mode                  string `toml:"mode"`                    // "off" | "prefetch" (default) | "smart-apply" (alias: "safe-apply")
	IntervalHours         int    `toml:"interval_hours"`          // scan cadence when Hour < 0 (default 6)
	Hour                  int    `toml:"hour"`                    // calendar hour 0..23 when >= 0 (default -1 -> interval)
	Minute                int    `toml:"minute"`                  // calendar minute 0..59
	MinBatteryPct         int    `toml:"min_battery_pct"`         // skip background work on battery below this % (default 40)
	AllowLowPower         bool   `toml:"allow_low_power"`         // default false: skip during Low Power Mode even on AC
	MinFreeDiskGB         int    `toml:"min_free_disk_gb"`        // skip background mutations below this free APFS space (default 5)
	SkipOnMetered         bool   `toml:"skip_on_metered"`         // skip on iPhone Personal Hotspot / metered / Low Data networks
	SkipDuringCalls       bool   `toml:"skip_during_calls"`       // skip while calls, screen-shares, or presentations are active
	AutoApplyMajor        bool   `toml:"auto_apply_major"`        // false = defer major semver bumps during unattended smart-apply
	AppQuitGraceMin       int    `toml:"app_quit_grace_min"`      // minutes a staged pure-.app cask must stay closed before apply (default 5)
	RollbackRetentionDays int    `toml:"rollback_retention_days"` // days to retain offline rollback kegs & CoW cask backups (default 7)
	NotifyOnUpdates       bool   `toml:"notify_on_updates"`       // legacy bool toggle; synced with NotifyPolicy
	NotifyPolicy          string `toml:"notify_policy"`           // "actionable" (default) | "critical" (alias: "security-only") | "weekly" | "off"
	QuietStart            string `toml:"quiet_start"`             // 24h HH:MM quiet-hours start (default "22:00")
	QuietEnd              string `toml:"quiet_end"`               // 24h HH:MM quiet-hours end (default "08:00")
}

// HooksConfig defines optional shell lifecycle hooks and webhook alerts.
type HooksConfig struct {
	PreRun        string `toml:"pre_run"`
	PostRun       string `toml:"post_run"`
	OnFailure     string `toml:"on_failure"`
	WebhookURL    string `toml:"webhook_url"`
	WebhookFormat string `toml:"webhook_format"` // "auto" | "json" | "slack" | "discord" | "ntfy" | "pushover"
}

// CustomStep allows users to declaratively register any future tool or repo
// in ~/.config/macup/config.toml without modifying code or recompiling.
type CustomStep struct {
	ID         string   `toml:"id"`
	Name       string   `toml:"name"`
	ShortName  string   `toml:"short_name"`
	Lane       string   `toml:"lane"` // brew | toolchains | system | services
	DependsOn  []string `toml:"depends_on"`
	Requires   []string `toml:"requires"`    // zero-fork LookPath binary prerequisites (optional)
	Interval   string   `toml:"interval"`    // minimum cadence between runs, e.g. "24h", "7d" (optional)
	Dir        string   `toml:"dir"`         // optional working directory (default: neutral home dir)
	CheckCmd   string   `toml:"check_cmd"`   // step activates only if exit 0 (optional)
	VersionCmd string   `toml:"version_cmd"` // captures before/after version (optional)
	UpdateCmd  string   `toml:"update_cmd"`  // required command to run update
	FixHint    string   `toml:"fix_hint"`
	TimeoutSec int      `toml:"timeout_sec"`
}

// Config holds all macup settings, loaded from TOML with env-var overrides.
type Config struct {
	// Policies
	NodeChannel             string `toml:"node_channel"`  // lts | current
	NvmPruneOld             bool   `toml:"nvm_prune_old"` // prune superseded patch versions within kept majors
	GreedyCasks             string `toml:"greedy_casks"`  // auto-updates | all | none
	UpdateRust              bool   `toml:"update_rust"`
	UpdateUVTools           bool   `toml:"update_uv_tools"`
	UpdatePipx              bool   `toml:"update_pipx"`
	UpdateBun               bool   `toml:"update_bun"`
	UpdateGoTools           bool   `toml:"update_go_tools"`
	UpdateOMZ               bool   `toml:"update_omz"`
	UpdateEditorExtensions  bool   `toml:"update_editor_extensions"`
	UpdateMAS               bool   `toml:"update_mas"`
	UpdateMASXcode          bool   `toml:"update_mas_xcode"`
	UpdateMacPorts          bool   `toml:"update_macports"` // opt-in: MacPorts (/opt/local/bin/port, interactive sudo only)
	ReportMacOS             bool   `toml:"report_macos"`
	InstallMacOSCLT         bool   `toml:"install_macos_clt"` // opt-in rebootless Xcode CLT install (interactive only)
	AuditUnmanagedApps      bool   `toml:"audit_unmanaged_apps"`
	CheckSparkleUpdates     bool   `toml:"check_sparkle_updates"`
	CheckSecurityAdvisories bool   `toml:"check_security_advisories"`
	AutoDiscoverEcosystems  bool   `toml:"auto_discover_ecosystems"`
	SkipDocker              bool   `toml:"skip_docker"`
	ContainerFilter         string `toml:"container_filter"` // optional Docker container name filter to verify running
	SupabaseFilter          string `toml:"supabase_filter"`  // legacy alias for container_filter
	ExpectedContainers      int    `toml:"expected_containers"`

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
	DeferMajorCasks    bool           `toml:"defer_major_casks"`    // opt-in: defer major-version GUI casks for manual review
	AutoRetryTransient bool           `toml:"auto_retry_transient"` // auto-retry transient network/HTTP/lock errors with jittered backoff & offline route-recovery wait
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
	Team               TeamPolicy     `toml:"team"`
	Schedule           ScheduleConfig `toml:"schedule"`
	Hooks              HooksConfig    `toml:"hooks"`

	// Paths (derived unless overridden)
	ConfigPath string `toml:"-"`
	// Warnings lists settings in the file that will have no effect.
	Warnings  []Warning `toml:"-"`
	StateDir  string    `toml:"-"`
	LogDir    string    `toml:"-"`
	BackupDir string    `toml:"-"`
	PAMDir    string    `toml:"-"`
	BrewBin   string    `toml:"brew_bin"`
	NVMDir    string    `toml:"nvm_dir"`
	ZSHDir    string    `toml:"zsh_dir"`

	// Filtering & extensibility
	DisableSteps  []string     `toml:"disable_steps"`
	IgnoreCasks   []string     `toml:"ignore_casks"`
	IgnoreGoTools []string     `toml:"ignore_go_tools"`
	IgnoreApps    []string     `toml:"ignore_apps"`
	IgnoreMAS     []string     `toml:"ignore_mas"`
	CustomSteps   []CustomStep `toml:"custom_steps"`
}

func Default() *Config {
	home, _ := os.UserHomeDir()
	return &Config{
		NodeChannel:             "lts",
		NvmPruneOld:             false,
		GreedyCasks:             "auto-updates",
		UpdateRust:              true,
		UpdateUVTools:           true,
		UpdatePipx:              true,
		UpdateBun:               true,
		UpdateGoTools:           true,
		UpdateOMZ:               true,
		UpdateEditorExtensions:  true,
		UpdateMAS:               true,
		UpdateMASXcode:          false,
		UpdateMacPorts:          false,
		ReportMacOS:             true,
		AuditUnmanagedApps:      true,
		CheckSparkleUpdates:     true,
		CheckSecurityAdvisories: true,
		AutoDiscoverEcosystems:  true,
		SkipDocker:              false,
		ContainerFilter:         "",
		SupabaseFilter:          "",
		ExpectedContainers:      0,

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
		DeferMajorCasks:    false,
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
		Team:               TeamPolicy{MaxCheckAgeHours: 24},
		Schedule: ScheduleConfig{
			Mode:                  "prefetch",
			IntervalHours:         6,
			Hour:                  -1,
			Minute:                0,
			MinBatteryPct:         40,
			AllowLowPower:         false,
			MinFreeDiskGB:         5,
			SkipOnMetered:         true,
			SkipDuringCalls:       true,
			AutoApplyMajor:        false,
			AppQuitGraceMin:       5,
			RollbackRetentionDays: 7,
			NotifyOnUpdates:       true,
			NotifyPolicy:          "actionable",
			QuietStart:            "22:00",
			QuietEnd:              "08:00",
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

// DefaultWithPath resolves MACUP_CONFIG without parsing the selected file.
// This keeps config path and edit usable when that file needs repair.
func DefaultWithPath() *Config {
	cfg := Default()
	if p := os.Getenv("MACUP_CONFIG"); p != "" {
		cfg.ConfigPath = expandHome(p)
	}
	return cfg
}

// Load reads defaults, overlays the selected file, and applies env overrides.
func Load() (*Config, error) {
	cfg := DefaultWithPath()
	if info, err := os.Stat(cfg.ConfigPath); err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("expected a regular config file")
		}
		md, err := toml.DecodeFile(cfg.ConfigPath, cfg)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", cfg.ConfigPath, err)
		}
		for _, key := range md.Undecoded() {
			if len(key) > 0 && strings.EqualFold(key[0], "team") {
				return nil, fmt.Errorf("unknown [team] setting %q", key.String())
			}
		}
		if err := checkSpelling(md); err != nil {
			return nil, err
		}
		cfg.Warnings = append(unknownKeyWarnings(md), invalidValueWarnings(md, *cfg)...)
		// Backwards compatibility: honor legacy `notify_on_updates = false` when
		// `notify_policy` was not explicitly configured in [schedule].
		if md.IsDefined("schedule", "notify_on_updates") && !md.IsDefined("schedule", "notify_policy") && !cfg.Schedule.NotifyOnUpdates {
			cfg.Schedule.NotifyPolicy = "off"
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("cannot read config: %w", err)
	}
	cfg.applyEnv()
	if cfg.Team.MaxCheckAgeHours < 1 || cfg.Team.MaxCheckAgeHours > 8760 || cfg.Team.MaxSecurityFindings < 0 {
		return nil, fmt.Errorf("invalid [team] policy: max_check_age_hours must be 1-8760 and max_security_findings must be nonnegative")
	}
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
		switch v := os.Getenv(k); strings.TrimSpace(strings.ToLower(v)) {
		case "":
		case "1", "true", "yes", "y", "on":
			*dst = true
		case "0", "false", "no", "n", "off":
			*dst = false
		default:
			c.Warnings = append(c.Warnings, Warning{
				Setting: fmt.Sprintf("%s=%+q", k, v),
				Problem: fmt.Sprintf("not a yes or no value, keeping %t. Use on or off.", *dst),
				Env:     true,
			})
		}
	}
	warnEnv := func(k, problem string) {
		c.Warnings = append(c.Warnings, Warning{Setting: fmt.Sprintf("%s=%+q", k, os.Getenv(k)), Problem: problem, Env: true})
	}
	envInt := func(k string, dst *int, minVal int) {
		v := strings.TrimSpace(os.Getenv(k))
		if v == "" {
			return
		}
		// Base 10 explicitly: avoids octal bug on leading zeros like "08".
		if n, err := strconv.ParseInt(v, 10, 32); err == nil && int(n) >= minVal {
			*dst = int(n)
		} else {
			warnEnv(k, fmt.Sprintf("not a whole number of %d or more, keeping %d", minVal, *dst))
		}
	}
	envChoice := func(k string, dst *string, valid func(string) bool) {
		switch v := strings.TrimSpace(strings.ToLower(os.Getenv(k))); {
		case v == "":
		case valid(v):
			*dst = v
		default:
			warnEnv(k, fmt.Sprintf("not a valid value, keeping %+q", *dst))
		}
	}
	// normalize replaces an unknown value of these, so name what it will use.
	for _, e := range []struct{ name, path, fallback string }{
		{"NODE_CHANNEL", "node_channel", "lts"},
		{"GREEDY_CASKS", "greedy_casks", "auto-updates"},
	} {
		if v := strings.TrimSpace(strings.ToLower(os.Getenv(e.name))); v != "" && !slices.Contains(settingChoices[e.path], v) {
			warnEnv(e.name, fmt.Sprintf("not a valid value, using %+q", e.fallback))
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
	envBool("UPDATE_MACPORTS", &c.UpdateMacPorts)
	envBool("MACUP_UPDATE_MACPORTS", &c.UpdateMacPorts)
	envBool("REPORT_MACOS", &c.ReportMacOS)
	envBool("MACUP_CHECK_SECURITY", &c.CheckSecurityAdvisories)
	envBool("MACUP_INSTALL_CLT", &c.InstallMacOSCLT)
	envBool("MACUP_DEFER_MAJOR_CASKS", &c.DeferMajorCasks)
	envBool("MACUP_SKIP_DOCKER", &c.SkipDocker)
	envStr("CONTAINER_FILTER", &c.ContainerFilter)
	envStr("SUPABASE_FILTER", &c.SupabaseFilter)
	envInt("EXPECTED_CONTAINERS", &c.ExpectedContainers, 0)

	envInt("MACUP_FETCH_JOBS", &c.FetchJobs, 1)
	envInt("MACUP_FETCH_TIMEOUT", &c.FetchTimeoutSec, 10)
	envInt("MACUP_JOBS", &c.MaxParallelSteps, 1)
	envInt("MACUP_STALL_SECS", &c.StallSec, 0)
	envInt("MACUP_UV_PRUNE_SECS", &c.UVPruneTimeoutSec, 5)
	envInt("MACUP_MAS_SECS", &c.MASTimeoutSec, 30)

	envChoice("MACUP_ICONS", &c.Icons, isValidIconMode)
	envChoice("MACUP_THEME", &c.Theme, isValidTheme)
	envChoice("MACUP_DENSITY", &c.UIDensity, isValidDensity)
	envChoice("MACUP_BRAND_ICON", &c.BrandIcon, isValidBrandIcon)
	if v := strings.TrimSpace(strings.ToLower(os.Getenv("MACUP_SCHEDULE_MODE"))); IsValidScheduleMode(v) {
		c.Schedule.Mode = NormalizeScheduleMode(v)
	} else if v != "" {
		warnEnv("MACUP_SCHEDULE_MODE", fmt.Sprintf("not a valid value, keeping %+q", NormalizeScheduleMode(c.Schedule.Mode)))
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
	if c.StallSec < 0 {
		c.StallSec = 120
	} else if c.StallSec > 0 && c.StallSec < 10 {
		c.StallSec = 10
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
	c.NodeChannel = strings.TrimSpace(strings.ToLower(c.NodeChannel))
	if c.NodeChannel != "current" {
		c.NodeChannel = "lts"
	}
	c.GreedyCasks = NormalizeGreedyCasks(c.GreedyCasks)
	c.Hooks.WebhookFormat = NormalizeWebhookFormat(c.Hooks.WebhookFormat)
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

	c.Schedule.Mode = c.Team.EffectiveMode(c.Schedule.Mode)
	if c.Schedule.IntervalHours < 1 {
		c.Schedule.IntervalHours = 6
	}
	if c.Schedule.Hour < -1 || c.Schedule.Hour > 23 {
		c.Schedule.Hour = -1
	}
	if c.Schedule.Minute < 0 || c.Schedule.Minute > 59 {
		c.Schedule.Minute = 0
	}
	if c.Schedule.MinBatteryPct < 0 || c.Schedule.MinBatteryPct > 100 {
		c.Schedule.MinBatteryPct = 40
	}
	if c.Schedule.MinFreeDiskGB < 1 {
		c.Schedule.MinFreeDiskGB = 5
	}
	if c.Schedule.AppQuitGraceMin < 0 {
		c.Schedule.AppQuitGraceMin = 5
	}
	if c.Schedule.RollbackRetentionDays < 1 {
		c.Schedule.RollbackRetentionDays = 7
	}
	c.Schedule.NotifyPolicy = NormalizeNotifyPolicy(c.Schedule.NotifyPolicy)
	c.Schedule.NotifyOnUpdates = c.Schedule.NotifyPolicy != "off"
	if !IsValidClockHHMM(c.Schedule.QuietStart) {
		c.Schedule.QuietStart = "22:00"
	}
	if !IsValidClockHHMM(c.Schedule.QuietEnd) {
		c.Schedule.QuietEnd = "08:00"
	}
}

// NormalizeGreedyCasks canonicalizes greedy_casks values: "auto-updates" (default), "all", or "none".
func NormalizeGreedyCasks(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "none":
		return "none"
	case "all":
		return "all"
	default:
		return "auto-updates"
	}
}

// NormalizeWebhookFormat canonicalizes hooks.webhook_format values.
func NormalizeWebhookFormat(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "json", "slack", "discord", "ntfy", "pushover":
		return strings.TrimSpace(strings.ToLower(raw))
	default:
		return "auto"
	}
}

// NormalizeScheduleMode canonicalizes schedule mode values, mapping legacy "safe-apply" -> "smart-apply".
// An unset mode is the default; an unrecognized one turns Autopilot off, because
// the person who wrote it may have meant to stop it.
func NormalizeScheduleMode(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "", "prefetch":
		return "prefetch"
	case "smart-apply", "safe-apply":
		return "smart-apply"
	default:
		return "off"
	}
}

// IsValidScheduleMode reports whether raw is an accepted Autopilot / schedule mode (including legacy alias).
func IsValidScheduleMode(raw string) bool {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "off", "prefetch", "smart-apply", "safe-apply":
		return true
	default:
		return false
	}
}

// NormalizeNotifyPolicy canonicalizes notification policies, mapping legacy "security-only" -> "critical".
func NormalizeNotifyPolicy(raw string) string {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "critical", "security-only":
		return "critical"
	case "weekly":
		return "weekly"
	case "off":
		return "off"
	default:
		return "actionable"
	}
}

// IsValidNotifyPolicy reports whether raw is an accepted notification policy tier.
func IsValidNotifyPolicy(raw string) bool {
	switch strings.TrimSpace(strings.ToLower(raw)) {
	case "actionable", "critical", "security-only", "weekly", "off":
		return true
	default:
		return false
	}
}

// IsValidClockHHMM checks whether s is a valid 24-hour clock string "HH:MM" (00:00..23:59).
func IsValidClockHHMM(s string) bool {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 || len(parts[0]) < 1 || len(parts[0]) > 2 || len(parts[1]) != 2 {
		return false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	return err1 == nil && err2 == nil && h >= 0 && h <= 23 && m >= 0 && m <= 59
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

// SwitchedStepIDs lists the steps a config switch can turn off.
var SwitchedStepIDs = []string{
	"rust", "uv", "pipx", "bun", "go-tools", "shell-plugins", "editor-extensions",
	"macos-updates", "mas", "apps-audit", "docker", "containers", "macports",
}

// StepOff reports that the config turns this step off, through disable_steps or
// the step's own switch. The step registry and the cached status both ask it.
func (c *Config) StepOff(id string) bool {
	if c.IsStepDisabled(id) {
		return true
	}
	switch id {
	case "rust":
		return !c.UpdateRust
	case "uv":
		return !c.UpdateUVTools
	case "pipx":
		return !c.UpdatePipx
	case "bun":
		return !c.UpdateBun
	case "go-tools":
		return !c.UpdateGoTools
	case "shell-plugins":
		return !c.UpdateOMZ
	case "editor-extensions":
		return !c.UpdateEditorExtensions
	case "macos-updates":
		return !c.ReportMacOS
	case "mas":
		return !c.UpdateMAS
	case "apps-audit":
		return !c.AuditUnmanagedApps
	case "docker":
		return c.SkipDocker || c.IsStepDisabled("orbstack")
	case "containers":
		return c.SkipDocker || c.IsStepDisabled("supabase-containers")
	case "macports":
		return !c.UpdateMacPorts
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
