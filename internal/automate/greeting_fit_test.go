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

// Something broken is the whole line: the repair command must survive it.
func TestGreetingKeepsTheRepairCommandWhole(t *testing.T) {
	now := time.Now()
	for _, name := range []string{"zzqlabbig", "visual-studio-code-insiders-nightly-build-channel"} {
		p := &state.PendingStatus{
			CheckedAt: now, PrefetchedCount: 1, OutdatedCasks: []string{"other"},
			Alerts: []state.Alert{{Kind: "cask", Name: name, Critical: true, Fix: "macup rollback " + name}},
		}
		line, _ := BuildGreetingLine(p, nil, nil, now, true, "partial check")
		if !strings.HasSuffix(line, "run macup rollback "+name) {
			t.Errorf("greeting = %q", line)
		}
		if len(name) < 20 && len(line) > 90 {
			t.Errorf("greeting is %d wide: %q", len(line), line)
		}
	}
}

// A held pin, a failed update and a note still fit without cutting names off.
func TestGreetingFitsAPinAndAFailure(t *testing.T) {
	now := time.Now()
	p := &state.PendingStatus{
		CheckedAt: now,
		Entries:   []state.PendingEntry{{Kind: "formula", Name: "lab/toys/toyfail", OldVer: "1.0", Version: "1.1", Failed: true}},
		Alerts:    []state.Alert{{Kind: "formula", Name: "toylib", Fix: "brew unpin toylib"}},
	}
	line, _ := BuildGreetingLine(p, nil, nil, now, true, "partial check")
	if want := "macup: check toylib - failed: toyfail - partial check - run macup status"; line != want {
		t.Fatalf("greeting = %q, want %q", line, want)
	}
}
