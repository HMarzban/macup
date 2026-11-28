package state

import (
	"testing"
	"time"
)

func TestIsMajorBump(t *testing.T) {
	cases := []struct {
		oldV, newV string
		want       bool
	}{
		{"2.1.0", "3.0.0", true},
		{"v24.13.0", "v26.0.0", true},
		{"8.0", "14.1", true},
		{"2.1.0", "2.9.0", false},
		{"0.40.18", "0.40.19", false},
		{"0.9.1", "1.0.0", false}, // pre-1.0 graduation not flagged as breaking major
		{"44a5dec", "99b1abc", false},
		{"3.0.0", "2.9.9", false},
		{"", "2.0.0", false},
	}
	for _, tc := range cases {
		if got := IsMajorBump(tc.oldV, tc.newV); got != tc.want {
			t.Errorf("IsMajorBump(%q, %q) = %v, want %v", tc.oldV, tc.newV, got, tc.want)
		}
	}
}

func TestPendingStatusRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir, dir, 10, 10)
	want := &PendingStatus{
		CheckedAt:        time.Now().Truncate(time.Second),
		Mode:             "prefetch",
		OutdatedFormulae: []string{"gh", "jq"},
		OutdatedCasks:    []string{"cursor"},
		PrefetchedCount:  3,
		SparkleUpdates:   1,
		MajorBumps:       []string{"gh"},
		DeferredRunning:  []string{"cursor"},
		TotalPending:     4,
		EstApplySec:      11,
	}
	if err := st.SavePending(want); err != nil {
		t.Fatalf("SavePending failed: %v", err)
	}
	got, err := st.LoadPending()
	if err != nil {
		t.Fatalf("LoadPending failed: %v", err)
	}
	if got.TotalPending != want.TotalPending || got.PrefetchedCount != want.PrefetchedCount || len(got.MajorBumps) != 1 {
		t.Fatalf("mismatch: got %+v, want %+v", got, want)
	}
}

func TestComputeSnapshotDiff(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	older := &MachineSnapshot{
		GeneratedAt:  t0,
		BrewFormulae: []string{"gh 2.104.0", "jq 1.7.1", "oldtool 1.0.0"},
		BrewCasks:    []string{"cursor 2.1.0"},
		GoBinaries:   []string{"gopls"},
		UnmanagedApps: []UnmanagedApp{
			{Name: "Muse", Version: "8.0"},
		},
	}
	newer := &MachineSnapshot{
		GeneratedAt:  t1,
		BrewFormulae: []string{"gh 2.106.0", "jq 1.7.1", "ripgrep 14.1.0"},
		BrewCasks:    []string{"cursor 2.2.0", "iterm2 3.7.9"},
		GoBinaries:   []string{"gopls", "staticcheck"},
		UnmanagedApps: []UnmanagedApp{
			{Name: "Muse", Version: "14.1"},
		},
	}
	diff := ComputeSnapshotDiff(older, newer)
	if diff.TotalAdded != 3 {
		t.Errorf("TotalAdded = %d, want 3 (ripgrep, iterm2, staticcheck)", diff.TotalAdded)
	}
	if diff.TotalRemoved != 1 {
		t.Errorf("TotalRemoved = %d, want 1 (oldtool)", diff.TotalRemoved)
	}
	if diff.TotalChanged != 3 {
		t.Errorf("TotalChanged = %d, want 3 (gh, cursor, Muse)", diff.TotalChanged)
	}
	if len(diff.Sections) != 4 {
		t.Errorf("Sections = %d, want 4", len(diff.Sections))
	}
}
