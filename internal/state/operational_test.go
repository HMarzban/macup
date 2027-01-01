package state

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOperationalSnapshotsRejectInvalidObjects(t *testing.T) {
	s := NewStore(t.TempDir(), "", 0, 0)
	for _, data := range []string{"", "null", " \nnull ", "[]", "{", "{} {}"} {
		for _, path := range []string{s.DaemonStatePath(), s.RulesPath(), s.PendingPath()} {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.LoadPending(); err == nil {
			t.Errorf("accepted pending %q", data)
		}
		if _, err := s.LoadRules(); err == nil {
			t.Errorf("accepted rules %q", data)
		}
		if _, err := s.LoadDaemonState(); err == nil {
			t.Errorf("accepted daemon state %q", data)
		}
		if err := s.UpdateDaemonState(func(*DaemonState) { t.Error("called mutator on invalid data") }); err == nil {
			t.Errorf("daemon update accepted %q", data)
		}
		if got, err := os.ReadFile(s.DaemonStatePath()); err != nil || string(got) != data {
			t.Fatalf("damaged state overwritten: %q, %v", got, err)
		}
	}
	for _, path := range []string{s.DaemonStatePath(), s.RulesPath()} {
		if err := os.WriteFile(path, []byte(`{"schema_version":2}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.LoadDaemonState(); err == nil {
		t.Error("accepted unknown daemon schema")
	}
	if _, err := s.LoadRules(); err == nil {
		t.Error("accepted unknown rules schema")
	}
}

func TestConcurrentStateUpdatesSurviveTick(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir, "", 0, 0)
	tick, err := store.LoadDaemonState()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 3, 0, 0, 0, time.UTC)
	tick.LastTickAt = now
	tick.RecordStrike("cask:app", "2", "failed", true, now)
	const n = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		// Separate stores have no shared Go mutex.
		wg.Go(func() {
			s := NewStore(dir, "", 0, 0)
			<-start
			err := s.UpdateDaemonState(func(ds *DaemonState) {
				ds.CustomStepLastRun[fmt.Sprint(i)] = now
				if i == 0 {
					ds.PreferredTerminal = "Terminal"
					ds.LastGreetingHash = "seen"
					ds.LastGreetingAt = now
				}
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	close(start)
	wg.Wait()
	if err := store.SaveTickState(tick); err != nil {
		t.Fatal(err)
	}
	ds, err := store.LoadDaemonState()
	if err != nil || len(ds.CustomStepLastRun) != n || ds.PreferredTerminal != "Terminal" || ds.LastGreetingHash != "seen" || !ds.LastGreetingAt.Equal(now) || !ds.LastTickAt.Equal(now) || !ds.IsQuarantined("cask:app", "2") {
		t.Fatalf("lost concurrent updates: %+v %v", ds, err)
	}
}

func TestCreateSafeAtomicConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, " starter.toml ")
	const n = 12
	start := make(chan struct{})
	wins := make(chan []byte, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			data := bytes.Repeat([]byte{byte('a' + i)}, 4096)
			<-start
			if err := CreateSafeAtomic(path, data); err == nil {
				wins <- data
			} else if !os.IsExist(err) {
				t.Errorf("unexpected publish error: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	if len(wins) != 1 {
		t.Fatalf("%d writers succeeded", len(wins))
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, <-wins) {
		t.Fatalf("wrong winner or torn config: %v", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("unexpected temporary files: %v %v", files, err)
	}
	if err := os.Symlink(path, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := CreateSafeAtomic(filepath.Join(dir, "alias"), []byte("replacement")); err == nil {
		t.Fatal("published through symlink")
	}
	if err := CreateSafeAtomic(strings.TrimSpace(path), []byte("different")); err != nil {
		t.Fatalf("silently trimmed filename: %v", err)
	}
}

func TestRelativeSymlinkCannotStandInForState(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "", 0, 0)
	for _, target := range []string{"missing.json", "valid.json"} {
		if target == "valid.json" {
			if err := os.WriteFile(filepath.Join(dir, target), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, path := range []string{s.RulesPath(), s.DaemonStatePath(), filepath.Join(dir, "daemon-state.lock")} {
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.LoadRules(); err == nil {
			t.Errorf("accepted rules link to %s", target)
		}
		if _, err := s.LoadDaemonState(); err == nil {
			t.Errorf("accepted daemon link to %s", target)
		}
		if err := WithLockFile(dir, "daemon-state.lock", func() error { t.Fatal("locked a symlink"); return nil }); err == nil {
			t.Error("missing lock error")
		}
		if _, err := os.Stat(filepath.Join(dir, "missing.json")); !os.IsNotExist(err) {
			t.Fatal("lock created a symlink target")
		}
		for _, path := range []string{s.RulesPath(), s.DaemonStatePath(), filepath.Join(dir, "daemon-state.lock")} {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestCachedRecordsRejectLinksAndUnknownPlans(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir, "", 0, 0)
	const record = `{"version":"6.2.0","start":"2026-12-06T09:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "other.json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{s.PlanPath(), s.LastJSONPath(), s.SnapshotPath()} {
		if err := os.Symlink("other.json", path); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.LoadPlan(); err == nil {
		t.Error("accepted linked plan")
	}
	if _, err := s.LoadRun(1); err == nil {
		t.Error("accepted linked run")
	}
	if _, err := s.LoadSnapshot(1); err == nil {
		t.Error("accepted linked snapshot")
	}
	if err := os.Remove(s.PlanPath()); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"null", `{"schema_version":-1}`, `{"schema_version":2}`} {
		if err := os.WriteFile(s.PlanPath(), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoadPlan(); err == nil {
			t.Errorf("accepted invalid plan %s", data)
		}
	}
}

func TestIsCurrentRollbackNormalizesFilePathAndMonotonicTime(t *testing.T) {
	s := NewStore(t.TempDir(), "", 0, 0)
	now := time.Now() // includes local timezone + monotonic clock reading
	rec := &RollbackRecord{
		Kind:      "cask",
		Name:      "demo",
		AppName:   "Demo.app",
		OldVer:    "1.0",
		NewVer:    "2.0",
		Status:    "active",
		Timestamp: now,
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	if err := s.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	if !s.IsCurrentRollback(rec) {
		t.Fatalf("IsCurrentRollback rejected freshly saved in-memory record (filePath=%q)", rec.filePath)
	}

	est := time.FixedZone("EST", -5*3600)
	tzCopy := *rec
	tzCopy.Timestamp = rec.Timestamp.In(est)
	tzCopy.ExpiresAt = rec.ExpiresAt.In(est)
	if !s.IsCurrentRollback(&tzCopy) {
		t.Fatal("IsCurrentRollback rejected equivalent instant in another timezone")
	}

	updated := *rec
	updated.Status = "rolled_back"
	if err := s.SaveRollback(&updated); err != nil {
		t.Fatal(err)
	}
	if s.IsCurrentRollback(rec) {
		t.Fatal("IsCurrentRollback accepted stale record after on-disk status change")
	}
}

func TestPromoteFailedOperationsMatchesWholeNames(t *testing.T) {
	rec := &RunRecord{Steps: []StepRecord{{
		Problems: []Problem{{Severity: StatusFail, Message: "google-chrome (1.0 -> 2.0) rolled back: verification failed"}},
		FailedPackages: []FailedPackage{
			{Name: "r", Reason: "upgrade failed"},
			{Name: "go", Reason: "upgrade failed"},
			{Name: "google-chrome", Reason: "rolled back"},
		},
	}}}
	rec.PromoteFailedOperations()
	want := []string{"r: upgrade failed", "go: upgrade failed"}
	if !slices.Equal(rec.Failures, want) {
		t.Fatalf("Failures = %q, want %q", rec.Failures, want)
	}
}
