package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AutoPolicy overrides Autopilot's default risk decision for a specific package or app.
type AutoPolicy string

const (
	PolicyDefault    AutoPolicy = "default"
	PolicyAlwaysAuto AutoPolicy = "always-auto"
	PolicyManualOnly AutoPolicy = "manual-only"
)

// SnoozeRule temporarily suppresses an actionable item from Attention, status, prompt, greeting, and notifications.
type SnoozeRule struct {
	Key           string    `json:"key"`                      // canonical "kind:name" (e.g. "cask:slack", "formula:node")
	Until         time.Time `json:"until,omitempty"`          // non-zero for time-based snooze (e.g. 7 days)
	IgnoreVersion string    `json:"ignore_version,omitempty"` // non-empty for "until next version"
	CreatedAt     time.Time `json:"created_at"`
}

// RuleSet persists user 1-keystroke Smart Rules in ~/.local/share/macup/rules.json.
type RuleSet struct {
	SchemaVersion int                   `json:"schema_version"`
	Snoozes       map[string]SnoozeRule `json:"snoozes,omitempty"`
	Policies      map[string]AutoPolicy `json:"policies,omitempty"`
	UpdatedAt     time.Time             `json:"updated_at,omitempty"`
}

// NewRuleSet returns an initialized empty RuleSet.
func NewRuleSet() *RuleSet {
	return &RuleSet{
		SchemaVersion: 1,
		Snoozes:       make(map[string]SnoozeRule),
		Policies:      make(map[string]AutoPolicy),
	}
}

// RuleKey builds a canonical case-normalized key "kind:name" (e.g. "cask:slack", "formula:node", "app:discord").
func RuleKey(kind, name string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		k = "pkg"
	}
	n := strings.ToLower(strings.TrimSpace(name))
	return k + ":" + n
}

// ruleKeys is key, plus its short form for a tap package: a rule saved under the
// short name covers "user/tap/name" as well.
func ruleKeys(key string) []string {
	key = strings.ToLower(strings.TrimSpace(key))
	kind, name, _ := strings.Cut(key, ":")
	if i := strings.LastIndexByte(name, '/'); (kind == "formula" || kind == "cask") && i >= 0 && i+1 < len(name) {
		return []string{key, kind + ":" + name[i+1:]}
	}
	return []string{key}
}

// ActiveSnooze returns the SnoozeRule holding key at time now for targetVersion.
// A time-based snooze expires once now >= Until; a version-based snooze expires once
// targetVersion is non-empty and differs from IgnoreVersion.
func (r *RuleSet) ActiveSnooze(key, targetVersion string, now time.Time) (SnoozeRule, bool) {
	if r == nil || len(r.Snoozes) == 0 {
		return SnoozeRule{}, false
	}
	for _, k := range ruleKeys(key) {
		rule, ok := r.Snoozes[k]
		if !ok {
			continue
		}
		if rule.IgnoreVersion != "" {
			tv := strings.TrimSpace(targetVersion)
			if tv == "" || strings.EqualFold(tv, strings.TrimSpace(rule.IgnoreVersion)) {
				return rule, true
			}
		} else if !rule.Until.IsZero() && now.Before(rule.Until) {
			return rule, true
		}
	}
	return SnoozeRule{}, false
}

// IsSnoozed reports whether key is actively snoozed at time now for targetVersion.
func (r *RuleSet) IsSnoozed(key, targetVersion string, now time.Time) bool {
	_, ok := r.ActiveSnooze(key, targetVersion, now)
	return ok
}

// PolicyFor returns the configured AutoPolicy for key, defaulting to PolicyDefault.
func (r *RuleSet) PolicyFor(key string) AutoPolicy {
	if r == nil || len(r.Policies) == 0 {
		return PolicyDefault
	}
	for _, k := range ruleKeys(key) {
		if p := r.Policies[k]; p == PolicyAlwaysAuto || p == PolicyManualOnly {
			return p
		}
	}
	return PolicyDefault
}

// SetSnooze adds or replaces a SnoozeRule.
func (r *RuleSet) SetSnooze(rule SnoozeRule) {
	if r == nil {
		return
	}
	if r.Snoozes == nil {
		r.Snoozes = make(map[string]SnoozeRule)
	}
	k := strings.ToLower(strings.TrimSpace(rule.Key))
	if k == "" {
		return
	}
	rule.Key = k
	if rule.CreatedAt.IsZero() {
		rule.CreatedAt = time.Now()
	}
	r.Snoozes[k] = rule
	r.UpdatedAt = time.Now()
}

// ClearSnooze removes any snooze for key.
func (r *RuleSet) ClearSnooze(key string) bool {
	if r == nil || len(r.Snoozes) == 0 {
		return false
	}
	k := strings.ToLower(strings.TrimSpace(key))
	if _, ok := r.Snoozes[k]; !ok {
		return false
	}
	delete(r.Snoozes, k)
	r.UpdatedAt = time.Now()
	return true
}

// SetPolicy sets or clears (when PolicyDefault) the AutoPolicy for key.
func (r *RuleSet) SetPolicy(key string, p AutoPolicy) {
	if r == nil {
		return
	}
	k := strings.ToLower(strings.TrimSpace(key))
	if k == "" {
		return
	}
	if p == PolicyDefault || (p != PolicyAlwaysAuto && p != PolicyManualOnly) {
		delete(r.Policies, k)
	} else {
		if r.Policies == nil {
			r.Policies = make(map[string]AutoPolicy)
		}
		r.Policies[k] = p
	}
	r.UpdatedAt = time.Now()
}

// PruneExpired removes time-based snoozes that have already elapsed at now.
func (r *RuleSet) PruneExpired(now time.Time) int {
	if r == nil || len(r.Snoozes) == 0 {
		return 0
	}
	removed := 0
	for k, rule := range r.Snoozes {
		if rule.IgnoreVersion == "" && !rule.Until.IsZero() && !now.Before(rule.Until) {
			delete(r.Snoozes, k)
			removed++
		}
	}
	if removed > 0 {
		r.UpdatedAt = now
	}
	return removed
}

// ActiveCounts returns (activeSnoozes, alwaysAutoCount, manualOnlyCount) for UI summaries.
func (r *RuleSet) ActiveCounts(now time.Time) (snoozed, alwaysAuto, manualOnly int) {
	if r == nil {
		return 0, 0, 0
	}
	for _, rule := range r.Snoozes {
		if rule.IgnoreVersion != "" || (!rule.Until.IsZero() && now.Before(rule.Until)) {
			snoozed++
		}
	}
	for _, p := range r.Policies {
		switch p {
		case PolicyAlwaysAuto:
			alwaysAuto++
		case PolicyManualOnly:
			manualOnly++
		}
	}
	return snoozed, alwaysAuto, manualOnly
}

// RulesPath returns ~/.local/share/macup/rules.json inside Store.StateDir.
func (s *Store) RulesPath() string {
	return filepath.Join(s.StateDir, "rules.json")
}

// LoadRules loads rules.json, returning an empty initialized RuleSet if absent.
func (s *Store) LoadRules() (*RuleSet, error) {
	r := NewRuleSet()
	if err := readStateObject(s.RulesPath(), r); err != nil {
		if os.IsNotExist(err) {
			return NewRuleSet(), nil
		}
		return NewRuleSet(), err
	}
	if r.SchemaVersion < 0 || r.SchemaVersion > 1 {
		return NewRuleSet(), &FileError{s.RulesPath(), fmt.Errorf("unsupported rules version %d", r.SchemaVersion)}
	}
	if r.SchemaVersion == 0 {
		r.SchemaVersion = 1
	}
	if r.Snoozes == nil {
		r.Snoozes = make(map[string]SnoozeRule)
	}
	if r.Policies == nil {
		r.Policies = make(map[string]AutoPolicy)
	}
	return r, nil
}

// SaveRules atomically writes rules.json.
func (s *Store) SaveRules(r *RuleSet) error {
	if r == nil {
		return nil
	}
	if r.SchemaVersion == 0 {
		r.SchemaVersion = 1
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return WriteAtomic(s.RulesPath(), data, 0o600)
}
