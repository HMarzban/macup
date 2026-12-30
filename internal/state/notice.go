package state

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// HeldNotice is an alert the background agent could not show, kept until it can.
type HeldNotice struct {
	Since      time.Time `json:"since"`
	RolledBack []string  `json:"rolled_back,omitempty"`
	Failures   []string  `json:"failures,omitempty"`
}

func (s *Store) heldNoticePath() string { return filepath.Join(s.StateDir, "held-notice.json") }

// LoadHeldNotice returns nil when nothing is waiting to be shown.
func (s *Store) LoadHeldNotice() (*HeldNotice, error) {
	var n HeldNotice
	if err := readStateObject(s.heldNoticePath(), &n); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return &n, nil
}

// SaveHeldNotice stores the waiting alert; nil removes it.
func (s *Store) SaveHeldNotice(n *HeldNotice) error {
	if n == nil {
		if err := os.Remove(s.heldNoticePath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(s.heldNoticePath(), append(data, '\n'), 0o600)
}
