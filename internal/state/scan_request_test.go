package state

import (
	"testing"
	"time"
)

// A pass that was already running must not drop a request made meanwhile.
func TestSaveTickStateKeepsScanRequest(t *testing.T) {
	s := NewStore(t.TempDir(), t.TempDir(), 5, 5)
	tick, err := s.LoadDaemonState()
	if err != nil {
		t.Fatal(err)
	}
	asked := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := s.UpdateDaemonState(func(ds *DaemonState) { ds.ScanRequestedAt = asked }); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveTickState(tick); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadDaemonState()
	if err != nil || !got.ScanRequestedAt.Equal(asked) {
		t.Fatalf("requested = %v, err %v", got.ScanRequestedAt, err)
	}
}
