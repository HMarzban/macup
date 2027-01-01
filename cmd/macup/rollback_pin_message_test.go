package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// A manual rollback pins, so it has to say that and how to undo it.
func TestManualFormulaRollbackSaysItPinned(t *testing.T) {
	for _, surface := range []string{"cli", "report"} {
		t.Run(surface, func(t *testing.T) {
			isolatedCLIHome(t)
			prefix := t.TempDir()
			for _, v := range []string{"1.0", "2.0"} {
				if err := os.MkdirAll(filepath.Join(prefix, "Cellar", "jq", v), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			tmp := t.TempDir()
			store := state.NewStore(tmp, tmp, 5, 5)
			rec := &state.RollbackRecord{ID: "rb-jq", Timestamp: time.Now(), Kind: "formula", Name: "jq", OldVer: "1.0", NewVer: "2.0",
				KegOnly: true, Status: "active", ExpiresAt: time.Now().Add(time.Hour)}
			if err := store.SaveRollback(rec); err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.StateDir = tmp
			brewBin, _ := writeFakeBrew(t, "exit 0")
			brew := &providers.BrewEnv{Bin: brewBin, Prefix: prefix}
			r := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})

			var said string
			if surface == "cli" {
				var rc int
				rc, said = captureStdout(t, func() int {
					return cmdRollback(context.Background(), cfg, store, r, brew, cliFlags{subcmd: "rollback", plain: true, subArgs: []string{"jq"}})
				})
				if rc != 0 {
					t.Fatalf("rc = %d", rc)
				}
			} else {
				starter := startReportTask(execActionBase{cfg: cfg, store: store, execRunner: r, brew: brew}, nil, ui.NewTheme(ui.ModeASCII))
				_, _, said = runTaskToOutcome(t, starter, context.Background(), ui.TaskRequest{Kind: ui.TaskRollback, RollbackRec: rec})
			}
			if !strings.Contains(said, "Pinned jq at 1.0") || !strings.Contains(said, "brew unpin jq") {
				t.Fatalf("output does not report the pin:\n%s", said)
			}
		})
	}
}

// A formula snapshot is Homebrew's own old keg, which Homebrew may delete.
func TestRollbackListDisclosesThatFormulaSnapshotsCanDisappear(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.StateDir, cfg.LogDir = tmp, tmp
	store := state.NewStore(tmp, tmp, 10, 10)
	code, out := captureStdout(t, func() int {
		return cmdRollback(t.Context(), cfg, store, nil, nil, cliFlags{subcmd: "rollback", list: true, plain: true})
	})
	if code != 0 || !strings.Contains(out, "brew cleanup") {
		t.Fatalf("limit not disclosed (code=%d):\n%s", code, out)
	}
}

// The note a Report rollback leaves must clear once the package installs again.
func TestReportRollbackNoteNamesThePackageFirst(t *testing.T) {
	isolatedCLIHome(t)
	prefix := t.TempDir()
	for _, v := range []string{"1.0", "2.0"} {
		if err := os.MkdirAll(filepath.Join(prefix, "Cellar", "jq", v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	rec := &state.RollbackRecord{ID: "rb-jq", Timestamp: time.Now(), Kind: "formula", Name: "jq", OldVer: "1.0", NewVer: "2.0",
		KegOnly: true, Status: "active", ExpiresAt: time.Now().Add(time.Hour)}
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	if err := store.SavePending(&state.PendingStatus{CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.StateDir = tmp
	brewBin, _ := writeFakeBrew(t, "exit 0")
	base := execActionBase{cfg: cfg, store: store, execRunner: runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}),
		brew: &providers.BrewEnv{Bin: brewBin, Prefix: prefix}}
	runTaskToOutcome(t, startReportTask(base, nil, ui.NewTheme(ui.ModeASCII)), context.Background(),
		ui.TaskRequest{Kind: ui.TaskRollback, RollbackRec: rec})

	p, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	if p.LastRollbackNote != "jq restored to 1.0" {
		t.Fatalf("note = %q", p.LastRollbackNote)
	}
}
