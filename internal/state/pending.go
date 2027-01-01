package state

import (
	"encoding/json"
	"time"
)

// PendingEntry captures a structured pending or security-advisory item inside
// pending.json so `macup status`, `--prompt`, `--greeting`, and notifications
// evaluate exact per-item snoozes, versions, and canonical rule keys in <1ms.
type PendingEntry struct {
	Kind            string    `json:"kind"` // formula | cask | app | macos | clt | mas | deprecated | other
	Name            string    `json:"name,omitempty"`
	AltCask         string    `json:"alt_cask,omitempty"`
	OldVer          string    `json:"old_ver,omitempty"`
	Version         string    `json:"version,omitempty"`
	Reason          string    `json:"reason,omitempty"`
	Critical        bool      `json:"critical,omitempty"`
	AdvisoryOnly    bool      `json:"advisory_only,omitempty"`
	Pinned          bool      `json:"pinned,omitempty"`
	Cached          bool      `json:"cached,omitempty"`
	Major           bool      `json:"major,omitempty"`
	Running         bool      `json:"running,omitempty"`
	Installable     bool      `json:"installable,omitempty"`
	RiskTier        RiskTier  `json:"risk_tier,omitempty"`
	RiskTags        []RiskTag `json:"risk_tags,omitempty"`
	DependentsCount int       `json:"dependents_count,omitempty"`
	Restart         bool      `json:"restart,omitempty"`
	NeedsSudo       bool      `json:"needs_sudo,omitempty"`
	HighCVE         bool      `json:"high_cve,omitempty"`
	HasKEV          bool      `json:"has_kev,omitempty"`
	KEVCount        int       `json:"kev_count,omitempty"`
	KEVDigest       string    `json:"kev_digest,omitempty"` // Full set identity, independent of the capped display sample.
	CVECount        int       `json:"cve_count,omitempty"`

	Source     string    `json:"source,omitempty"` // which scan found it
	SeenAt     time.Time `json:"seen_at,omitzero"` // when that scan last reported it
	Failed     bool      `json:"failed,omitempty"` // the last upgrade attempt failed
	FailReason string    `json:"fail_reason,omitempty"`
}

// PendingStatus is the ultra-fast local cache written by background `macup daemon`
// (and cleared/refreshed by interactive `macup` runs) so `macup status` / `--prompt`
// / `--greeting` return in <1ms with zero network or subprocess overhead.
type PendingStatus struct {
	SecurityChecksEnabled bool `json:"security_checks_enabled,omitempty"`

	Incomplete        bool             `json:"incomplete,omitempty"`
	CheckedAt         time.Time        `json:"checked_at"`
	Mode              string           `json:"mode"` // off | prefetch | smart-apply | manual | check
	SkippedReason     string           `json:"skipped_reason,omitempty"`
	LastGuardAt       time.Time        `json:"last_guard_at,omitempty"`
	OutdatedFormulae  []string         `json:"outdated_formulae,omitempty"`
	OutdatedCasks     []string         `json:"outdated_casks,omitempty"`
	PrefetchedCount   int              `json:"prefetched_count"`
	MacOSUpdates      int              `json:"macos_updates"`
	CLTUpdates        int              `json:"clt_updates,omitempty"`
	MASUpdates        int              `json:"mas_updates,omitempty"`
	SparkleUpdates    int              `json:"sparkle_updates"`
	MajorBumps        []string         `json:"major_bumps,omitempty"`
	DeferredRunning   []string         `json:"deferred_running,omitempty"`
	DeprecatedCount   int              `json:"deprecated_count,omitempty"`
	SnoozedCount      int              `json:"snoozed_count,omitempty"`
	TotalPending      int              `json:"total_pending"`
	EstApplySec       int              `json:"est_apply_sec"`
	LastAutonomousAt  time.Time        `json:"last_autonomous_at,omitempty"`
	AutoAppliedRecent []Change         `json:"auto_applied_recent,omitempty"`
	StagedReady       []string         `json:"staged_ready,omitempty"`
	LastRollbackNote  string           `json:"last_rollback_note,omitempty"`
	Security          *PendingSecurity `json:"security,omitempty"`
	Entries           []PendingEntry   `json:"entries,omitempty"`
	// Sources says, per update source, whether its entries come from a
	// completed scan and how old that scan is.
	Sources map[string]SourceStatus `json:"sources,omitempty"`
	// Alerts is filled by readers from the current state of the machine and is
	// never stored.
	Alerts []Alert `json:"-"`
}

// RecordGuardSkip updates guard telemetry without clobbering CheckedAt (preserving true scan staleness).
func (p *PendingStatus) RecordGuardSkip(mode, reason string, at time.Time) {
	if p == nil {
		return
	}
	if mode != "" {
		p.Mode = mode
	}
	p.SkippedReason = reason
	p.LastGuardAt = at
}

// HasAutonomousActivity reports whether there is a recent "While You Worked" digest to display.
func (p *PendingStatus) HasAutonomousActivity() bool {
	if p == nil {
		return false
	}
	return len(p.AutoAppliedRecent) > 0 || len(p.StagedReady) > 0 || p.LastRollbackNote != ""
}

func (s *Store) SavePending(p *PendingStatus) error {
	if p == nil {
		return nil
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteAtomic(s.PendingPath(), data, 0o600)
}

// UpdatePending rewrites pending.json while holding its lock, so two writers
// build on each other instead of overwriting. prev is nil when no readable
// cache exists. fn returns nil to leave the file alone.
func (s *Store) UpdatePending(fn func(prev *PendingStatus) *PendingStatus) error {
	return WithLockFile(s.StateDir, "pending.lock", func() error {
		prev, err := s.LoadPending()
		if err != nil {
			prev = nil
		}
		return s.SavePending(fn(prev))
	})
}

func (s *Store) LoadPending() (*PendingStatus, error) {
	var p PendingStatus
	if err := readStateObject(s.PendingPath(), &p); err != nil {
		return nil, err
	}
	return &p, nil
}
