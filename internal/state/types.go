package state

import (
	"strconv"
	"strings"
	"time"
)

type Status string

const (
	StatusPending Status = "pending"
	StatusRunning Status = "run"
	StatusOK      Status = "ok"
	StatusWarn    Status = "warn"
	StatusFail    Status = "fail"
	StatusSkip    Status = "skip"
)

func (s Status) Rank() int {
	switch s {
	case StatusSkip, StatusPending:
		return 0
	case StatusOK:
		return 1
	case StatusWarn:
		return 2
	case StatusFail:
		return 3
	default:
		return 0
	}
}

func (s Status) Done() bool {
	return s == StatusOK || s == StatusWarn || s == StatusFail || s == StatusSkip
}

type Lane string

const (
	LaneBrew       Lane = "brew"
	LaneToolchains Lane = "toolchains"
	LaneSystem     Lane = "system"
	LaneServices   Lane = "services"
	LaneWrapup     Lane = "wrapup"
)

var LaneOrder = []Lane{
	LaneBrew,
	LaneToolchains,
	LaneSystem,
	LaneServices,
	LaneWrapup,
}

func (l Lane) Title() string {
	switch l {
	case LaneBrew:
		return "HOMEBREW"
	case LaneToolchains:
		return "TOOLCHAINS & EDITORS"
	case LaneSystem:
		return "SYSTEM & APPS"
	case LaneServices:
		return "SERVICES"
	case LaneWrapup:
		return "WRAP-UP"
	default:
		return "OTHER"
	}
}

type Change struct {
	Group     string `json:"group"`
	Name      string `json:"name,omitempty"`
	Old       string `json:"old,omitempty"`
	New       string `json:"new,omitempty"`
	Display   string `json:"display"` // e.g. "gh 2.105.0 -> 2.106.0"
	URL       string `json:"url,omitempty"`
	MajorBump bool   `json:"major_bump,omitempty"`
}

// DeferredCask records a Homebrew cask whose download was pre-fetched into cache
// but whose installation was safely deferred (e.g., the GUI app is currently running
// or a major bump was paused during unattended safe-apply).
type DeferredCask struct {
	Cask    string `json:"cask"`
	AppName string `json:"app_name,omitempty"`
	Old     string `json:"old,omitempty"`
	New     string `json:"new,omitempty"`
	Reason  string `json:"reason"`
	Cached  bool   `json:"cached"`
}

// IsMajorBump returns true when both versions parse as semver-like numeric versions
// with strictly increasing major numbers (e.g., 2.2.1 -> 3.0.0, v24.1 -> v26.0, 8.0 -> 14.1),
// ignoring calendar-versioned years (e.g., 2026.8 -> 2027.1 is still major, while 0.x -> 0.y is minor).
func IsMajorBump(oldV, newV string) bool {
	om, ok1 := parseMajorInt(oldV)
	nm, ok2 := parseMajorInt(newV)
	if !ok1 || !ok2 {
		return false
	}
	return om > 0 && nm > om
}

func parseMajorInt(v string) (int, bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if v == "" {
		return 0, false
	}
	// Require at least one dot so bare git SHAs or single build integers aren't misread.
	dot := strings.IndexByte(v, '.')
	if dot <= 0 {
		return 0, false
	}
	n, err := strconv.Atoi(v[:dot])
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

type CurrentItem struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type Problem struct {
	Severity Status `json:"severity"` // warn | fail
	StepID   string `json:"step_id"`
	StepName string `json:"step_name"`
	Message  string `json:"message"`
}

type HealthEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type MacOSUpdate struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	SizeKiB int64  `json:"size_kib"`
	Restart bool   `json:"restart"`
}

type SparkleUpdate struct {
	AppName      string `json:"app_name"`
	BundleID     string `json:"bundle_id,omitempty"`
	Current      string `json:"current"`
	Latest       string `json:"latest"`
	FeedURL      string `json:"feed_url,omitempty"`
	DownloadURL  string `json:"download_url,omitempty"`
	HomebrewCask string `json:"homebrew_cask,omitempty"`
}

type UnmanagedApp struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	BundleID     string `json:"bundle_id,omitempty"`
	Version      string `json:"version,omitempty"`
	HasSparkle   bool   `json:"has_sparkle"`
	FeedURL      string `json:"feed_url,omitempty"`
	Latest       string `json:"latest,omitempty"`
	Outdated     bool   `json:"outdated"`
	HomebrewCask string `json:"homebrew_cask,omitempty"`
}

type StepRecord struct {
	Index          int             `json:"n"`
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	ShortName      string          `json:"short"`
	Lane           Lane            `json:"lane"`
	Status         Status          `json:"status"`
	Summary        string          `json:"result"`
	StartOffsetSec int             `json:"start_offset_sec"`
	DurationSec    int             `json:"secs"`
	EstSec         int             `json:"est_sec,omitempty"`
	StartedAt      time.Time       `json:"started_at,omitempty"`
	FinishedAt     time.Time       `json:"finished_at,omitempty"`
	Changes        []Change        `json:"changes,omitempty"`
	Current        []CurrentItem   `json:"current,omitempty"`
	Problems       []Problem       `json:"problems,omitempty"`
	Notes          []string        `json:"notes,omitempty"`
	Details        []string        `json:"details,omitempty"`
	FixHints       []string        `json:"fix_hints,omitempty"`
	Health         []HealthEntry   `json:"health,omitempty"`
	MacOSUpdates   []MacOSUpdate   `json:"macos_updates,omitempty"`
	SparkleUpdates []SparkleUpdate `json:"sparkle_updates,omitempty"`
	DeferredCasks  []DeferredCask  `json:"deferred_casks,omitempty"`
	LogLines       []string        `json:"-"`
}

type RunRecord struct {
	Version        string       `json:"version"`
	Start          time.Time    `json:"start"`
	End            time.Time    `json:"end"`
	DurationSec    int          `json:"duration_secs"`
	EstTotalSec    int          `json:"est_total_secs,omitempty"`
	Result         string       `json:"result"` // ok | warnings | failed | interrupted
	DryRun         bool         `json:"dry_run,omitempty"`
	Parallel       bool         `json:"parallel"`
	Host           string       `json:"host"`
	MacOS          string       `json:"macos"`
	LogPath        string       `json:"log"`
	LogShort       string       `json:"log_short"`
	MDPath         string       `json:"md_path,omitempty"`
	SnapshotPath   string       `json:"snapshot_path,omitempty"`
	TotalSteps     int          `json:"total_steps"`
	SelectedSteps  int          `json:"selected_steps"`
	SudoNeeded     bool         `json:"sudo_needed"`
	PasswordCount  int          `json:"pw_count"`
	PasswordMaybe  []string     `json:"pw_maybe,omitempty"`
	InterruptedIn  []string     `json:"interrupted_in,omitempty"`
	RebootNotice   string       `json:"reboot_notice,omitempty"`
	DiskBeforeKiB  int64        `json:"disk_before_kib,omitempty"`
	DiskAfterKiB   int64        `json:"disk_after_kib,omitempty"`
	Steps          []StepRecord `json:"steps"`
	Warnings       []string     `json:"warnings"`
	Failures       []string     `json:"failures"`
	TotalChanges   int          `json:"total_changes"`
}
