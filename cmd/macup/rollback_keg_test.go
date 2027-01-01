package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// M9: a formula snapshot is Homebrew's old keg; once brew removes it there is
// nothing to restore, so it must not be offered.
func TestSnapshotWithoutItsKegIsNotOffered(t *testing.T) {
	prefix := t.TempDir()
	if err := os.MkdirAll(filepath.Join(prefix, "Cellar", "jq", "1.0"), 0o700); err != nil {
		t.Fatal(err)
	}
	recs := []*state.RollbackRecord{
		{Kind: "formula", Name: "jq", OldVer: "1.0", Status: "active"},
		{Kind: "formula", Name: "gh", OldVer: "2.0", Status: "active"},
		{Kind: "cask", Name: "slack", OldVer: "1.0", Status: "active"},
	}
	recs, _ = markUnavailableSnapshots(prefix, recs)
	if !recs[0].CanRestore() || recs[1].CanRestore() || !recs[2].CanRestore() || recs[1].Status != "unavailable" {
		t.Fatalf("jq=%q gh=%q slack=%q", recs[0].Status, recs[1].Status, recs[2].Status)
	}
}

// UX 9: at a terminal, rollback --last asks before restoring; --yes skips.
func TestRollbackLastAsksAtATerminal(t *testing.T) {
	rec := &state.RollbackRecord{Kind: "formula", Name: "gh", OldVer: "2.62.0", NewVer: "2.63.2"}
	for answer, want := range map[string]bool{"y\n": true, "yes\n": true, "\n": false, "n\n": false, "": false} {
		var out strings.Builder
		if got := confirmRollbackLast(rec, true, strings.NewReader(answer), &out); got != want {
			t.Errorf("answer %q = %v", answer, got)
		}
		for _, w := range []string{"gh", "2.63.2", "2.62.0", "pinned", "[y/N]"} {
			if !strings.Contains(out.String(), w) {
				t.Errorf("prompt lacks %q: %s", w, out.String())
			}
		}
	}
	if fl, err := parseFlags([]string{"rollback", "--last", "--yes"}); err != nil || !fl.yes {
		t.Errorf("--yes not parsed: %+v %v", fl.yes, err)
	}
}
