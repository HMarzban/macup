package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// "Continue without sudo" is an answer for the whole run, not for one cask.
func TestDeclinedPasswordIsNotAskedAgain(t *testing.T) {
	sudo := filepath.Join(t.TempDir(), "sudo")
	if err := os.WriteFile(sudo, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	sm := NewSudoManager(t.TempDir(), false, false, true)
	sm.SetExecPathForTesting(sudo)
	asked := 0
	sm.SetInTUIAuth(make(chan struct{}), func(context.Context, string) bool { asked++; return false })

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	sm.RefreshIfNeeded(cancelled, io.Discard)
	if sm.Declined() {
		t.Fatal("a stopped run is not a declined password")
	}
	asked = 0
	for range 3 {
		if sm.RefreshIfNeeded(context.Background(), io.Discard) {
			t.Fatal("no ticket was granted")
		}
	}
	if asked != 1 || !sm.Declined() {
		t.Fatalf("asked %d times, declined=%v", asked, sm.Declined())
	}
	sm.Stop() // the next run may ask again
	sm.RefreshIfNeeded(context.Background(), io.Discard)
	if asked != 2 {
		t.Errorf("a later run should ask again, asked %d", asked)
	}
}
