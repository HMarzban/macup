package automate

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestGreetingKeepsTheCountAndTheCommandWhenANoteIsLong(t *testing.T) {
	now := time.Now()
	p := &state.PendingStatus{
		CheckedAt:        now,
		LastRollbackNote: "a-very-long-package-name 1.2.3 failed verification after the upgrade and was restored",
		Entries:          []state.PendingEntry{{Kind: "formula", Name: "jq", OldVer: "1.0", Version: "1.1"}},
		TotalPending:     1,
	}

	line, _ := BuildGreetingLine(p, nil, nil, now, true)

	if len(line) > 90 || !strings.Contains(line, "1 needs your call") || !strings.HasSuffix(line, "run macup") {
		t.Fatalf("%d chars: %q", len(line), line)
	}
	if !strings.Contains(line, "rollback: a-very-long") {
		t.Errorf("the note should be shortened, not dropped: %q", line)
	}

	line, _ = BuildGreetingLine(p, nil, nil, now, true,
		"Agent binary is missing: /opt/homebrew/Cellar/macup/6.4.0/bin/macup (run: macup schedule install)")
	if len(line) > 90 || !strings.Contains(line, "1 needs your call") || !strings.HasSuffix(line, "run macup") {
		t.Fatalf("with a warning, %d chars: %q", len(line), line)
	}
}
