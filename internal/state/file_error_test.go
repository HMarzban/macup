package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnreadableStateFilesAreNamedWithTheCause(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, filepath.Join(dir, "logs"), 5, 5)
	if _, err := s.LoadPending(); !os.IsNotExist(err) {
		t.Fatalf("a missing file must stay a not-exist error: %v", err)
	}
	if bad := s.CheckStateFiles(); len(bad) != 0 {
		t.Fatalf("fresh state reports problems: %v", bad)
	}
	for _, tc := range []struct {
		path, body, cause string
		load              func() error
	}{
		{s.RulesPath(), "{oops", "invalid character", func() error { _, err := s.LoadRules(); return err }},
		{s.PendingPath(), "[]", "expected a JSON object", func() error { _, err := s.LoadPending(); return err }},
		{s.DaemonStatePath(), `{"schema_version": 9}`, "unsupported daemon state version 9", func() error { _, err := s.LoadDaemonState(); return err }},
		{s.PlanPath(), `{"schema_version": 9}`, "unsupported plan version 9", func() error { _, err := s.LoadPlan(); return err }},
	} {
		if err := os.WriteFile(tc.path, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		err := tc.load()
		if err == nil || !strings.Contains(err.Error(), filepath.Base(tc.path)) || !strings.Contains(err.Error(), tc.cause) ||
			!strings.Contains(err.Error(), filepath.Base(dir)) {
			t.Errorf("%s: error must name the path and the cause %q, got %v", filepath.Base(tc.path), tc.cause, err)
		}
	}
	if bad := s.CheckStateFiles(); len(bad) != 4 {
		t.Fatalf("CheckStateFiles = %d problems, want 4: %v", len(bad), bad)
	}
}
