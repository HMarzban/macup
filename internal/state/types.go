package state

import (
	"slices"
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
	Group       string    `json:"group"`
	Name        string    `json:"name,omitempty"`
	Old         string    `json:"old,omitempty"`
	New         string    `json:"new,omitempty"`
	Display     string    `json:"display"` // e.g. "gh 2.105.0 -> 2.106.0"
	URL         string    `json:"url,omitempty"`
	MajorBump   bool      `json:"major_bump,omitempty"`
	RiskTier    RiskTier  `json:"risk_tier,omitempty"`
	RiskTags    []RiskTag `json:"risk_tags,omitempty"`
	AutoApplied bool      `json:"auto_applied,omitempty"`
	SecurityFix bool      `json:"security_fix,omitempty"`
	FixedCVEs   []string  `json:"fixed_cves,omitempty"`
	RolledBack  bool      `json:"rolled_back,omitempty"` // undone later; not counted or diffed
}

// DeferredCask records a Homebrew cask or formula whose download was pre-fetched into cache
// but whose installation was safely deferred (e.g., open GUI app, major bump, sudo, or manual policy).
// The Go type name and JSON field `cask` are preserved for 100% backward compatibility with runs/*.json.
type DeferredCask struct {
	Cask             string       `json:"cask"`
	Kind             string       `json:"kind,omitempty"` // "cask" (default when empty) | "formula"
	AppName          string       `json:"app_name,omitempty"`
	BundleIDs        []string     `json:"bundle_ids,omitempty"`
	Old              string       `json:"old,omitempty"`
	New              string       `json:"new,omitempty"`
	Reason           string       `json:"reason"`
	Cached           bool         `json:"cached"`
	NeedsSudo        bool         `json:"needs_sudo,omitempty"`
	SafeAutoApply    bool         `json:"safe_auto_apply,omitempty"`
	RiskTier         RiskTier     `json:"risk_tier,omitempty"`
	RiskTags         []RiskTag    `json:"risk_tags,omitempty"`
	DependentsCount  int          `json:"dependents_count,omitempty"`
	Replacement      string       `json:"replacement,omitempty"`
	MinMacOS         string       `json:"min_macos,omitempty"`
	SecuritySeverity VulnSeverity `json:"security_severity,omitempty"`
	SecurityCVEs     []string     `json:"security_cves,omitempty"`
	AdvisoryURL      string       `json:"advisory_url,omitempty"`
}

// EffectiveKind returns "formula" when explicitly marked as a formula, else "cask".
func (d DeferredCask) EffectiveKind() string {
	if strings.EqualFold(strings.TrimSpace(d.Kind), "formula") {
		return "formula"
	}
	return "cask"
}

// IsMajorBump returns true when both versions parse as semver-like numeric versions
// with a strictly increasing major number (2.2.1 -> 3.0.0, v24.1 -> v26.0, 0.9.1 -> 1.0.0),
// while never false-flagging calendar versions (2026.11 -> 2027.1) or moves within 0.x.
func IsMajorBump(oldV, newV string) bool {
	return ClassifyVersionBump(oldV, newV) == BumpMajor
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
	Category string `json:"category,omitempty"` // "" | "network" | ProblemNoRetry
}

// ProblemNoRetry marks a warning that running its step again cannot clear, so no
// command is offered with it.
const ProblemNoRetry = "no-retry"

type HealthEntry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type MacOSUpdate struct {
	Name                  string   `json:"name"`
	Label                 string   `json:"label,omitempty"`
	Version               string   `json:"version"`
	SizeKiB               int64    `json:"size_kib"`
	Restart               bool     `json:"restart"`
	IsCLT                 bool     `json:"is_clt,omitempty"`
	IsBSI                 bool     `json:"is_bsi,omitempty"`
	CVECount              int      `json:"cve_count,omitempty"`
	ActivelyExploitedCVEs []string `json:"actively_exploited_cves,omitempty"`
	AdvisoryURL           string   `json:"advisory_url,omitempty"`
	ReleaseDate           string   `json:"release_date,omitempty"`
}

type SparkleUpdate struct {
	AppName         string `json:"app_name"`
	AppPath         string `json:"app_path,omitempty"`
	BundleID        string `json:"bundle_id,omitempty"`
	Current         string `json:"current"`
	Latest          string `json:"latest"`
	FeedURL         string `json:"feed_url,omitempty"`
	DownloadURL     string `json:"download_url,omitempty"`
	ReleaseNotesURL string `json:"release_notes_url,omitempty"`
	HomebrewCask    string `json:"homebrew_cask,omitempty"`
}

type UnmanagedApp struct {
	Name               string `json:"name"`
	Path               string `json:"path"`
	BundleID           string `json:"bundle_id,omitempty"`
	Version            string `json:"version,omitempty"`
	HasSparkle         bool   `json:"has_sparkle"`
	FeedURL            string `json:"feed_url,omitempty"`
	DownloadURL        string `json:"download_url,omitempty"`
	ReleaseNotesURL    string `json:"release_notes_url,omitempty"`
	UpdateSource       string `json:"update_source,omitempty"` // sparkle | electron | brew-catalog | squirrel | setapp | jetbrains | mdm | untracked
	Latest             string `json:"latest,omitempty"`
	Outdated           bool   `json:"outdated"`
	HomebrewCask       string `json:"homebrew_cask,omitempty"`
	MDMManaged         bool   `json:"mdm_managed,omitempty"`
	NeedsAdmin         bool   `json:"needs_admin,omitempty"`  // bundle owned by root
	CheckFailed        bool   `json:"check_failed,omitempty"` // update feed unreachable; Latest is the last known
	RosettaOnly        bool   `json:"rosetta_only,omitempty"`
	ARM64CaskAvailable bool   `json:"arm64_cask_available,omitempty"`
}

type StepRecord struct {
	Incomplete     bool                   `json:"incomplete,omitempty"`
	NotChecked     bool                   `json:"not_checked,omitempty"` // the tool is there but was asked nothing
	BrewImpact     map[string]BrewImpact  `json:"brew_impact,omitempty"`
	Index          int                    `json:"n"`
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	ShortName      string                 `json:"short"`
	Lane           Lane                   `json:"lane"`
	Status         Status                 `json:"status"`
	Summary        string                 `json:"result"`
	StartOffsetSec int                    `json:"start_offset_sec"`
	DurationSec    int                    `json:"secs"`
	EstSec         int                    `json:"est_sec,omitempty"`
	StartedAt      time.Time              `json:"started_at,omitempty"`
	FinishedAt     time.Time              `json:"finished_at,omitempty"`
	PendingUpdates int                    `json:"pending_updates,omitempty"`
	Retries        int                    `json:"retries,omitempty"`
	Changes        []Change               `json:"changes,omitempty"`
	Current        []CurrentItem          `json:"current,omitempty"`
	Problems       []Problem              `json:"problems,omitempty"`
	Notes          []string               `json:"notes,omitempty"`
	Details        []string               `json:"details,omitempty"`
	FixHints       []string               `json:"fix_hints,omitempty"`
	Health         []HealthEntry          `json:"health,omitempty"`
	MacOSUpdates   []MacOSUpdate          `json:"macos_updates,omitempty"`
	SparkleUpdates []SparkleUpdate        `json:"sparkle_updates,omitempty"`
	DeferredCasks  []DeferredCask         `json:"deferred_casks,omitempty"`
	FormulaVulns   []FormulaVuln          `json:"formula_vulns,omitempty"`
	MacOSAdvisory  *MacOSSecurityAdvisory `json:"macos_advisory,omitempty"`
	// Scan and Advisory report this step's primary listing and its security
	// lookup when the step status alone does not say whether they completed.
	Scan           *SourceStatus   `json:"scan,omitempty"`
	Advisory       *SourceStatus   `json:"advisory,omitempty"`
	FailedPackages []FailedPackage `json:"failed_packages,omitempty"`
	LogLines       []string        `json:"-"`
	// Set when the user stopped the run while this step was changing things.
	Unknown    []string `json:"unknown,omitempty"`     // being changed at that moment
	NotStarted []string `json:"not_started,omitempty"` // not attempted
}

// AutonomousSummary tracks silent updates, staged casks, and self-healing rollbacks
// performed during an unattended daemon or Autopilot run ("While You Worked").
type AutonomousSummary struct {
	AutoApplied     []Change `json:"auto_applied,omitempty"`
	StagedCount     int      `json:"staged_count,omitempty"`
	DeferredCount   int      `json:"deferred_count,omitempty"`
	RolledBack      []string `json:"rolled_back,omitempty"`
	Quarantined     []string `json:"quarantined,omitempty"`
	GuardSkipReason string   `json:"guard_skip_reason,omitempty"`
}

type RunRecord struct {
	SecurityChecksEnabled bool `json:"security_checks_enabled,omitempty"`

	Version       string       `json:"version"`
	Trigger       string       `json:"trigger,omitempty"` // "" | "manual" | "daemon" | "autopilot" | "check"
	Start         time.Time    `json:"start"`
	End           time.Time    `json:"end"`
	DurationSec   int          `json:"duration_secs"`
	EstTotalSec   int          `json:"est_total_secs,omitempty"`
	Result        string       `json:"result"` // ok | warnings | failed | interrupted
	DryRun        bool         `json:"dry_run,omitempty"`
	Parallel      bool         `json:"parallel"`
	Host          string       `json:"host"`
	MacOS         string       `json:"macos"`
	LogPath       string       `json:"log"`
	LogShort      string       `json:"log_short"`
	MDPath        string       `json:"md_path,omitempty"`
	SnapshotPath  string       `json:"snapshot_path,omitempty"`
	TotalSteps    int          `json:"total_steps"`
	SelectedSteps int          `json:"selected_steps"`
	SudoNeeded    bool         `json:"sudo_needed"`
	PasswordCount int          `json:"pw_count"`
	PasswordMaybe []string     `json:"pw_maybe,omitempty"`
	InterruptedIn []string     `json:"interrupted_in,omitempty"`
	NotRun        []string     `json:"not_run,omitempty"` // wrap-up work a stopped run skipped
	RebootNotice  string       `json:"reboot_notice,omitempty"`
	DiskBeforeKiB int64        `json:"disk_before_kib,omitempty"`
	DiskAfterKiB  int64        `json:"disk_after_kib,omitempty"`
	Steps         []StepRecord `json:"steps"`
	Warnings      []string     `json:"warnings"`
	// Notices are warnings about the run itself, which no step reports. They are
	// also in Warnings.
	Notices      []string           `json:"notices,omitempty"`
	Failures     []string           `json:"failures"`
	TotalChanges int                `json:"total_changes"`
	Autonomous   *AutonomousSummary `json:"autonomous,omitempty"`
}

// PromoteFailedOperations counts every package or command that failed during a
// live run as a run failure, so exit codes, hooks, alerts and saved records see it.
func (r *RunRecord) PromoteFailedOperations() {
	for _, st := range r.Steps {
		for _, f := range st.FailedPackages {
			reported := slices.ContainsFunc(st.Problems, func(p Problem) bool {
				return p.Severity == StatusFail && MentionsName(p.Message, f.Name)
			})
			if !reported {
				r.Failures = append(r.Failures, f.Name+": "+f.Reason)
			}
		}
	}
}

// MentionsName reports whether msg names a package as a whole word, so that
// "go" is not found inside "google-chrome".
func MentionsName(msg, name string) bool {
	if name == "" {
		return false
	}
	inName := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
			b == '-' || b == '_' || b == '@' || b == '+'
	}
	for from := 0; ; {
		i := strings.Index(msg[from:], name)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(name)
		if (i == 0 || !inName(msg[i-1])) && (end == len(msg) || !inName(msg[end])) {
			return true
		}
		from = i + 1
	}
}

// AddNotice records a warning about the run itself.
func (r *RunRecord) AddNotice(message string) {
	r.Warnings = append(r.Warnings, message)
	r.Notices = append(r.Notices, message)
}
