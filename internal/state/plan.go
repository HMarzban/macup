package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// PlanFingerprint captures local directory mtimes and config hash so interactive runs
// only reuse a PrefetchPlan section when local machine state has not drifted.
type PlanFingerprint struct {
	BrewPrefix        string `json:"brew_prefix"`
	GreedyCasks       string `json:"greedy_casks"`
	ConfigHash        string `json:"config_hash"`
	CellarMtimeUnix   int64  `json:"cellar_mtime"`
	CaskroomMtimeUnix int64  `json:"caskroom_mtime"`
	PinnedMtimeUnix   int64  `json:"pinned_mtime"`
	APICatalogMtime   int64  `json:"api_catalog_mtime"`
	AppsMtimeUnix     int64  `json:"apps_mtime"`
	UserAppsMtimeUnix int64  `json:"user_apps_mtime"`
}

// PrefetchPlan persists fingerprinted Brew, UnmanagedApps, and macOS scan results in
// ~/.local/share/macup/plan.json so interactive `macup` skips redundant network work safely.
type PrefetchPlan struct {
	SchemaVersion  int             `json:"schema_version"`
	GeneratedAt    time.Time       `json:"generated_at"`
	Fingerprint    PlanFingerprint `json:"fingerprint"`
	BrewOutdated   json.RawMessage `json:"brew_outdated,omitempty"`
	Fetched        map[string]bool `json:"fetched,omitempty"` // "formula:<name>" or "cask:<token>"
	UnmanagedApps  []UnmanagedApp  `json:"unmanaged_apps,omitempty"`
	MacOSChecked   bool            `json:"macos_checked,omitempty"`
	MacOSUpdates   []MacOSUpdate   `json:"macos_updates,omitempty"`
	NetworkAborted bool            `json:"-"` // in-memory only: true if prefetch aborted on mid-run outage/captive portal
	CaptivePortal  bool            `json:"-"` // in-memory only: true if a captive portal tripped during prefetch
}

// IsBrewFresh reports whether the Homebrew portion of plan is within maxAge and matches current mtimes & config.
func (p *PrefetchPlan) IsBrewFresh(now time.Time, cur PlanFingerprint, maxAge time.Duration) bool {
	if p == nil || len(p.BrewOutdated) == 0 || p.GeneratedAt.IsZero() {
		return false
	}
	if age := now.Sub(p.GeneratedAt); age < 0 || age > maxAge {
		return false
	}
	fp := p.Fingerprint
	return fp.BrewPrefix == cur.BrewPrefix &&
		fp.GreedyCasks == cur.GreedyCasks &&
		fp.ConfigHash == cur.ConfigHash &&
		fp.CellarMtimeUnix == cur.CellarMtimeUnix &&
		fp.CaskroomMtimeUnix == cur.CaskroomMtimeUnix &&
		fp.PinnedMtimeUnix == cur.PinnedMtimeUnix &&
		fp.APICatalogMtime == cur.APICatalogMtime
}

// IsAppsFresh reports whether the UnmanagedApps section is within maxAge and /Applications mtimes still match.
func (p *PrefetchPlan) IsAppsFresh(now time.Time, cur PlanFingerprint, maxAge time.Duration) bool {
	if p == nil || p.UnmanagedApps == nil || p.GeneratedAt.IsZero() {
		return false
	}
	if age := now.Sub(p.GeneratedAt); age < 0 || age > maxAge {
		return false
	}
	return p.Fingerprint.AppsMtimeUnix == cur.AppsMtimeUnix &&
		p.Fingerprint.UserAppsMtimeUnix == cur.UserAppsMtimeUnix
}

// IsMacOSFresh reports whether the macOS softwareupdate section is within maxAge.
func (p *PrefetchPlan) IsMacOSFresh(now time.Time, maxAge time.Duration) bool {
	if p == nil || !p.MacOSChecked || p.GeneratedAt.IsZero() {
		return false
	}
	age := now.Sub(p.GeneratedAt)
	return age >= 0 && age <= maxAge
}

// PlanPath returns ~/.local/share/macup/plan.json.
func (s *Store) PlanPath() string {
	return filepath.Join(s.StateDir, "plan.json")
}

// SavePlan atomically persists PrefetchPlan.
func (s *Store) SavePlan(p *PrefetchPlan) error {
	if p == nil {
		return nil
	}
	if p.SchemaVersion == 0 {
		p.SchemaVersion = 1
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteAtomic(s.PlanPath(), data, 0o600)
}

// LoadPlan loads plan.json if present and valid.
func (s *Store) LoadPlan() (*PrefetchPlan, error) {
	var p PrefetchPlan
	if err := readStateObject(s.PlanPath(), &p); err != nil {
		return nil, err
	}
	if p.SchemaVersion < 0 || p.SchemaVersion > 1 {
		return nil, &FileError{s.PlanPath(), fmt.Errorf("unsupported plan version %d", p.SchemaVersion)}
	}
	return &p, nil
}

// InvalidatePlan removes plan.json after any mutating package operation.
func (s *Store) InvalidatePlan() error {
	err := os.Remove(s.PlanPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
