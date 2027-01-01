package state

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSnapshotDiffSeesAnExtensionSwapWithTheSameCount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	store := NewStore(filepath.Join(home, "state"), filepath.Join(home, "logs"), 10, 10)
	extensions := filepath.Join(home, ".vscode", "extensions", "extensions.json")
	if err := os.MkdirAll(filepath.Dir(extensions), 0o755); err != nil {
		t.Fatal(err)
	}
	capture := func(body string) *MachineSnapshot {
		if err := os.WriteFile(extensions, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		snap, err := CaptureSnapshot(context.Background(), store, "", filepath.Join(home, "nvm"), "h", "15.0", nil)
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := loadSnapshotFile(store.SnapshotPath())
		if err != nil || len(loaded.EditorExtList) != len(snap.EditorExtList) {
			t.Fatalf("reload: %v", err)
		}
		return loaded
	}
	older := capture(`[{"identifier":{"id":"golang.go"},"version":"1.0"},{"identifier":{"id":"old.tool"},"version":"2.0"}]`)
	newer := capture(`[{"identifier":{"id":"golang.go"},"version":"1.1"},{"identifier":{"id":"new.tool"},"version":"3.0"}]`)

	diff := ComputeSnapshotDiff(older, newer)

	if len(diff.Sections) != 1 {
		t.Fatalf("sections = %+v", diff.Sections)
	}
	got := diff.Sections[0]
	if !slices.Equal(got.Added, []string{"code:new.tool 3.0"}) || !slices.Equal(got.Removed, []string{"code:old.tool 2.0"}) ||
		!slices.Equal(got.Changed, []string{"code:golang.go 1.0 -> 1.1"}) {
		t.Fatalf("section = %+v", got)
	}

	// A snapshot from an older release only has counts; do not report every id as new.
	older.EditorExtList = nil
	if diff := ComputeSnapshotDiff(older, newer); len(diff.Sections) != 0 {
		t.Fatalf("old snapshot against new: %+v", diff.Sections)
	}
}
