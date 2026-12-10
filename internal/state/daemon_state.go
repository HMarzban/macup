package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// StagedCask tracks a pre-fetched, pure-.app non-sudo GUI cask awaiting app quit hysteresis.
type StagedCask struct {
	Token       string    `json:"token"`
	AppName     string    `json:"app_name"`
	BundleIDs   []string  `json:"bundle_ids,omitempty"`
	OldVer      string    `json:"old_ver"`
	NewVer      string    `json:"new_ver"`
	SafeAuto    bool      `json:"safe_auto"`
	StagedAt    time.Time `json:"staged_at"`
	ClosedSince time.Time `json:"closed_since,omitempty"` // zero while app is running; set on first closed tick
}

// QuarantineEntry implements the 3-strike circuit breaker per (package, bad_version).
type QuarantineEntry struct {
	Key         string    `json:"key"` // "formula:<name>" or "cask:<token>"
	BadVersion  string    `json:"bad_version"`
	FailCount   int       `json:"fail_count"`
	LastError   string    `json:"last_error,omitempty"`
	Quarantined bool      `json:"quarantined"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DaemonState is the single consolidated operational state file (~/.local/share/macup/daemon-state.json)
// holding tick timestamps, adaptive backoff, staged app-quit casks, 3-strike quarantine, and dedup hashes.
type DaemonState struct {
	SchemaVersion     int                        `json:"schema_version"`
	LastTickAt        time.Time                  `json:"last_tick_at,omitempty"`
	LastScanAt        time.Time                  `json:"last_scan_at,omitempty"`
	LastApplyAt       time.Time                  `json:"last_apply_at,omitempty"`
	LastHygieneAt     time.Time                  `json:"last_hygiene_at,omitempty"`
	LastGuardReason   string                     `json:"last_guard_reason,omitempty"`
	LastGuardAt       time.Time                  `json:"last_guard_at,omitempty"`
	WasOffline        bool                       `json:"was_offline,omitempty"`
	BackoffLevel      int                        `json:"backoff_level,omitempty"` // 0..4 -> 0m, 5m, 15m, 30m, 60m
	NextEligibleAt    time.Time                  `json:"next_eligible_at,omitempty"`
	StagedCasks       map[string]StagedCask      `json:"staged_casks,omitempty"`
	Quarantine        map[string]QuarantineEntry `json:"quarantine,omitempty"`
	LastNotifyHash    string                     `json:"last_notify_hash,omitempty"`
	LastNotifyAt      time.Time                  `json:"last_notify_at,omitempty"`
	LastGreetingHash  string                     `json:"last_greeting_hash,omitempty"`
	LastGreetingAt    time.Time                  `json:"last_greeting_at,omitempty"`
	PreferredTerminal string                     `json:"preferred_terminal,omitempty"`
	CustomStepLastRun map[string]time.Time       `json:"custom_step_last_run,omitempty"`
}

// NewDaemonState returns an initialized DaemonState.
func NewDaemonState() *DaemonState {
	return &DaemonState{
		SchemaVersion:     1,
		StagedCasks:       make(map[string]StagedCask),
		Quarantine:        make(map[string]QuarantineEntry),
		CustomStepLastRun: make(map[string]time.Time),
	}
}

var backoffSchedule = []time.Duration{
	0,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	60 * time.Minute,
}

// BackoffDuration returns the backoff delay corresponding to level (clamped to 0..4).
func BackoffDuration(level int) time.Duration {
	if level <= 0 {
		return 0
	}
	if level >= len(backoffSchedule) {
		return backoffSchedule[len(backoffSchedule)-1]
	}
	return backoffSchedule[level]
}

// RecordBackoff increments the adaptive backoff level and computes NextEligibleAt.
func (d *DaemonState) RecordBackoff(now time.Time, reason string, offline bool) time.Duration {
	if d == nil {
		return 0
	}
	if d.BackoffLevel < len(backoffSchedule)-1 {
		d.BackoffLevel++
	}
	delay := BackoffDuration(d.BackoffLevel)
	d.LastGuardReason = reason
	d.LastGuardAt = now
	d.WasOffline = offline
	d.NextEligibleAt = now.Add(delay)
	return delay
}

// ResetBackoff clears adaptive backoff state (e.g. when guards clear or network returns).
func (d *DaemonState) ResetBackoff() {
	if d == nil {
		return
	}
	d.BackoffLevel = 0
	d.NextEligibleAt = time.Time{}
	d.LastGuardReason = ""
	d.WasOffline = false
}

// RecordStrike increments the failure counter for (key, badVersion); on the 3rd strike
// (or immediately when immediate == true, e.g. post-apply rollback), marks the entry quarantined.
func (d *DaemonState) RecordStrike(key, badVersion, errMsg string, immediate bool, now time.Time) QuarantineEntry {
	if d == nil {
		return QuarantineEntry{}
	}
	if d.Quarantine == nil {
		d.Quarantine = make(map[string]QuarantineEntry)
	}
	k := strings.ToLower(strings.TrimSpace(key))
	cur := d.Quarantine[k]
	if cur.BadVersion != badVersion {
		cur = QuarantineEntry{Key: k, BadVersion: badVersion}
	}
	cur.FailCount++
	cur.LastError = errMsg
	cur.UpdatedAt = now
	if immediate || cur.FailCount >= 3 {
		cur.Quarantined = true
	}
	d.Quarantine[k] = cur
	return cur
}

// IsQuarantined reports whether (key, targetVersion) is blocked by the circuit breaker.
// If upstream ships a newer version != BadVersion, quarantine lifts automatically.
func (d *DaemonState) IsQuarantined(key, targetVersion string) bool {
	if d == nil || len(d.Quarantine) == 0 {
		return false
	}
	entry, ok := d.Quarantine[strings.ToLower(strings.TrimSpace(key))]
	if !ok || !entry.Quarantined {
		return false
	}
	if targetVersion == "" || strings.TrimSpace(entry.BadVersion) == "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(entry.BadVersion), strings.TrimSpace(targetVersion))
}

// ActiveQuarantined returns all currently quarantined entries sorted by Key.
func (d *DaemonState) ActiveQuarantined(_ time.Time) []QuarantineEntry {
	if d == nil || len(d.Quarantine) == 0 {
		return nil
	}
	var out []QuarantineEntry
	for k, q := range d.Quarantine {
		if !q.Quarantined {
			continue
		}
		if q.Key == "" {
			q.Key = k
		}
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// ClearQuarantine removes a quarantine entry (e.g. user action in Rollback Inspector).
func (d *DaemonState) ClearQuarantine(key string) bool {
	if d == nil || len(d.Quarantine) == 0 {
		return false
	}
	k := strings.ToLower(strings.TrimSpace(key))
	if _, ok := d.Quarantine[k]; !ok {
		return false
	}
	delete(d.Quarantine, k)
	return true
}

// DaemonStatePath returns ~/.local/share/macup/daemon-state.json.
func (s *Store) DaemonStatePath() string {
	return filepath.Join(s.StateDir, "daemon-state.json")
}

// UpdateDaemonState atomically loads, mutates, and persists daemon-state.json under an in-process mutex,
// preventing concurrent step or hook goroutines from clobbering each other's updates.
func (s *Store) UpdateDaemonState(fn func(ds *DaemonState)) error {
	if s == nil || fn == nil {
		return nil
	}
	s.dsMu.Lock()
	defer s.dsMu.Unlock()
	ds, err := s.LoadDaemonState()
	if err != nil || ds == nil {
		ds = NewDaemonState()
	}
	fn(ds)
	return s.SaveDaemonState(ds)
}

// LoadDaemonState loads daemon-state.json, returning a fresh DaemonState if absent.
func (s *Store) LoadDaemonState() (*DaemonState, error) {
	data, err := os.ReadFile(s.DaemonStatePath())
	if err != nil {
		if os.IsNotExist(err) {
			return NewDaemonState(), nil
		}
		return NewDaemonState(), err
	}
	d := NewDaemonState()
	if err := json.Unmarshal(data, d); err != nil {
		return NewDaemonState(), err
	}
	if d.SchemaVersion == 0 {
		d.SchemaVersion = 1
	}
	if d.StagedCasks == nil {
		d.StagedCasks = make(map[string]StagedCask)
	}
	if d.Quarantine == nil {
		d.Quarantine = make(map[string]QuarantineEntry)
	}
	if d.CustomStepLastRun == nil {
		d.CustomStepLastRun = make(map[string]time.Time)
	}
	return d, nil
}

// SaveDaemonState atomically persists daemon-state.json.
func (s *Store) SaveDaemonState(d *DaemonState) error {
	if d == nil {
		return nil
	}
	if d.SchemaVersion == 0 {
		d.SchemaVersion = 1
	}
	data, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteAtomic(s.DaemonStatePath(), data, 0o600)
}

// RollbackRecord is an atomic pre-apply intent & offline rollback manifest persisted in
// ~/.local/share/macup/rollbacks/rollback-<id>.json. Shared across automate, providers, and UI.
type RollbackRecord struct {
	ID             string    `json:"id"`
	Timestamp      time.Time `json:"timestamp"`
	Kind           string    `json:"kind"` // "formula" | "cask"
	Name           string    `json:"name"`
	AppName        string    `json:"app_name,omitempty"`
	AppDir         string    `json:"app_dir,omitempty"` // resolved parent dir (/Applications, ~/Applications, or --appdir)
	OldVer         string    `json:"old_ver"`
	NewVer         string    `json:"new_ver"`
	WasLinked      bool      `json:"was_linked,omitempty"`
	KegOnly        bool      `json:"keg_only,omitempty"`
	BackupPath     string    `json:"backup_path,omitempty"` // APFS CoW cask backup directory
	TeamIDBefore   string    `json:"team_id_before,omitempty"`
	TeamIDAfter    string    `json:"team_id_after,omitempty"`
	BundleIDBefore string    `json:"bundle_id_before,omitempty"`
	BundleIDAfter  string    `json:"bundle_id_after,omitempty"`
	Status         string    `json:"status"` // "intent" | "active" | "rolled_back" | "failed" | "pruned"
	Error          string    `json:"error,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
	filePath       string    // actual on-disk manifest filename (for exact deletion in PruneExpiredRollbacks)
}

// RollbacksDir returns ~/.local/share/macup/rollbacks.
func (s *Store) RollbacksDir() string {
	return filepath.Join(s.StateDir, "rollbacks")
}

// RollbackPath returns the manifest path for a rollback ID.
func (s *Store) RollbackPath(id string) string {
	safe := strings.ReplaceAll(strings.TrimSpace(id), "/", "_")
	if !strings.HasPrefix(safe, "rollback-") {
		safe = "rollback-" + safe
	}
	return filepath.Join(s.RollbacksDir(), safe+".json")
}

// SaveRollback atomically persists a RollbackRecord manifest.
func (s *Store) SaveRollback(rec *RollbackRecord) error {
	if rec == nil {
		return nil
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = time.Now()
	}
	if rec.ID == "" {
		var rnd [4]byte
		_, _ = rand.Read(rnd[:])
		rec.ID = fmt.Sprintf("%s-%s-%s", rec.Timestamp.UTC().Format("20060102-150405.000"), sanitizeFilename(rec.Name), hex.EncodeToString(rnd[:]))
	}
	if err := os.MkdirAll(s.RollbacksDir(), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteAtomic(s.RollbackPath(rec.ID), data, 0o600)
}

// ListRollbacks returns all stored RollbackRecords sorted newest-first.
func (s *Store) ListRollbacks() []*RollbackRecord {
	entries, err := os.ReadDir(s.RollbacksDir())
	if err != nil {
		return nil
	}
	var out []*RollbackRecord
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "rollback-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		fullPath := filepath.Join(s.RollbacksDir(), e.Name())
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		var rec RollbackRecord
		if json.Unmarshal(data, &rec) == nil && rec.Name != "" {
			rec.filePath = fullPath
			out = append(out, &rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Timestamp.Equal(out[j].Timestamp) {
			return out[i].Timestamp.After(out[j].Timestamp)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// ProtectedRollbackFormulae returns the set of formula names (both full and tap-stripped)
// with active, unexpired rollback records so interactive `brew-cleanup` never deletes their
// prior Cellar kegs.
func (s *Store) ProtectedRollbackFormulae(now time.Time) map[string]bool {
	out := make(map[string]bool)
	for _, rec := range s.ListRollbacks() {
		if rec.Kind != "formula" {
			continue
		}
		if rec.Status != "active" && rec.Status != "intent" && rec.Status != "failed" {
			continue
		}
		if !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt) {
			continue
		}
		low := strings.ToLower(strings.TrimSpace(rec.Name))
		if low == "" {
			continue
		}
		out[low] = true
		if idx := strings.LastIndexByte(low, '/'); idx >= 0 && idx+1 < len(low) {
			out[low[idx+1:]] = true
		}
	}
	return out
}

// PruneExpiredRollbacks removes expired or pruned rollback manifests, their CoW backup directories,
// and aged quarantined kegs (>14 days) safely without following symlinks.
// Intact "failed" rollbacks are preserved until manually resolved so recovery backups are never lost.
func (s *Store) PruneExpiredRollbacks(now time.Time) int {
	pruned := 0
	for _, rec := range s.ListRollbacks() {
		expired := !rec.ExpiresAt.IsZero() && now.After(rec.ExpiresAt)
		if !expired && rec.Status != "pruned" {
			continue
		}
		if rec.Status == "failed" {
			if rec.Kind == "formula" {
				continue
			}
			if rec.BackupPath != "" && isPathInsideDir(rec.BackupPath, s.RollbacksDir()) {
				if rec.AppName == "" {
					continue
				}
				if info, err := os.Lstat(filepath.Join(rec.BackupPath, rec.AppName)); err == nil && info.IsDir() {
					continue
				}
			}
		}
		if rec.BackupPath != "" && isPathInsideDir(rec.BackupPath, s.RollbacksDir()) {
			_ = os.RemoveAll(rec.BackupPath)
		}
		manifestPath := rec.filePath
		if manifestPath == "" {
			manifestPath = s.RollbackPath(rec.ID)
		}
		if os.Remove(manifestPath) == nil {
			pruned++
		}
	}
	// Prune aged quarantined kegs (>14 days) inside rollbacks/quarantined-kegs.
	qRoot := filepath.Join(s.RollbacksDir(), "quarantined-kegs")
	if isPathInsideDir(qRoot, s.RollbacksDir()) {
		if pkgs, err := os.ReadDir(qRoot); err == nil {
			cutoff := now.Add(-14 * 24 * time.Hour)
			for _, p := range pkgs {
				if p.Type()&os.ModeSymlink != 0 || !p.IsDir() {
					continue
				}
				pkgDir := filepath.Join(qRoot, p.Name())
				if vers, err := os.ReadDir(pkgDir); err == nil {
					for _, v := range vers {
						if v.Type()&os.ModeSymlink != 0 {
							continue
						}
						if info, ierr := v.Info(); ierr == nil && info.ModTime().Before(cutoff) {
							vp := filepath.Join(pkgDir, v.Name())
							if isPathInsideDir(vp, qRoot) {
								_ = os.RemoveAll(vp)
							}
						}
					}
					if rem, rerr := os.ReadDir(pkgDir); rerr == nil && len(rem) == 0 {
						_ = os.Remove(pkgDir)
					}
				}
			}
		}
	}
	return pruned
}

func isPathInsideDir(target, baseDir string) bool {
	if strings.TrimSpace(target) == "" || strings.TrimSpace(baseDir) == "" {
		return false
	}
	info, err := os.Lstat(target)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	realBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return false
	}
	realBase, err = filepath.Abs(realBase)
	if err != nil {
		return false
	}
	realTarget, err = filepath.Abs(realTarget)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(realBase, realTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "pkg"
	}
	return b.String()
}
