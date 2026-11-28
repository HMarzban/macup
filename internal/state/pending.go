package state

import (
	"encoding/json"
	"os"
	"time"
)

// PendingStatus is the ultra-fast local cache written by background `macup daemon`
// (and cleared/refreshed by interactive `macup` runs) so `macup status --prompt`
// returns in <1ms with zero network or subprocess overhead.
type PendingStatus struct {
	CheckedAt        time.Time `json:"checked_at"`
	Mode             string    `json:"mode"` // prefetch | safe-apply | manual
	SkippedReason    string    `json:"skipped_reason,omitempty"`
	OutdatedFormulae []string  `json:"outdated_formulae,omitempty"`
	OutdatedCasks    []string  `json:"outdated_casks,omitempty"`
	PrefetchedCount  int       `json:"prefetched_count"`
	MacOSUpdates     int       `json:"macos_updates"`
	SparkleUpdates   int       `json:"sparkle_updates"`
	MajorBumps       []string  `json:"major_bumps,omitempty"`
	DeferredRunning  []string  `json:"deferred_running,omitempty"`
	TotalPending     int       `json:"total_pending"`
	EstApplySec      int       `json:"est_apply_sec"`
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
	return WriteAtomic(s.PendingPath(), data, 0o644)
}

func (s *Store) LoadPending() (*PendingStatus, error) {
	data, err := os.ReadFile(s.PendingPath())
	if err != nil {
		return nil, err
	}
	var p PendingStatus
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	return &p, nil
}
