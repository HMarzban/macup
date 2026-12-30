package state

import (
	"encoding/json"
	"path"
	"strings"
)

// rolledBackMark is appended to Change.Display so every report of the run shows
// that the update did not stay.
const rolledBackMark = " (rolled back)"

// MarkRolledBack records, in the newest saved run that made the update, that
// rb undid it. A rollback of an update no saved run made is not an error.
func (s *Store) MarkRolledBack(rb *RollbackRecord) error {
	if rb == nil {
		return nil
	}
	for _, file := range s.ListRunFiles() {
		rec, err := loadRunJSON(file)
		if err != nil || rec.DryRun || !markChange(rec, rb) {
			continue
		}
		data, err := json.MarshalIndent(rec, "", "  ")
		if err != nil {
			return err
		}
		data = append(data, '\n')
		if err := WriteAtomic(file, data, 0o600); err != nil {
			return err
		}
		if last, err := loadRunJSON(s.LastJSONPath()); err == nil && last.Start.Equal(rec.Start) {
			return WriteAtomic(s.LastJSONPath(), data, 0o600)
		}
		return nil
	}
	return nil
}

func markChange(rec *RunRecord, rb *RollbackRecord) bool {
	// Homebrew names may be tap-qualified, and a run keeps a cask version
	// without its build suffix.
	short := func(name string) string { return strings.ToLower(path.Base(name)) }
	base := func(ver string) string { v, _, _ := strings.Cut(ver, ","); return v }
	for _, st := range rec.Steps {
		for i := range st.Changes {
			ch := &st.Changes[i]
			if ch.RolledBack || short(ch.Name) != short(rb.Name) || base(ch.New) != base(rb.NewVer) {
				continue
			}
			ch.RolledBack = true
			ch.Display += rolledBackMark
			if rec.TotalChanges > 0 {
				rec.TotalChanges--
			}
			return true
		}
	}
	return false
}
