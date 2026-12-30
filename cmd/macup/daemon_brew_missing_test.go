package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// An agent that cannot find Homebrew (custom prefix, removed install) must not
// leave the cached Homebrew results looking current.
func TestDaemonMarksHomebrewAsNotCheckedWhenItCannotFindIt(t *testing.T) {
	home := isolatedCLIHome(t)
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(home, "config.toml")
	cfg.StateDir, cfg.LogDir = filepath.Join(home, "state"), filepath.Join(home, "logs")
	cfg.ReportMacOS, cfg.AuditUnmanagedApps, cfg.Notify = false, false, false
	cfg.Schedule.NotifyPolicy = "off"
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	then := time.Now().Add(-24 * time.Hour)
	if err := store.SavePending(&state.PendingStatus{
		CheckedAt: then, Mode: "prefetch",
		Entries: []state.PendingEntry{{Kind: "formula", Name: "jq", Version: "1.8", Installable: true, Source: state.SourceHomebrew}},
		Sources: map[string]state.SourceStatus{state.SourceHomebrew: {State: state.SourceOK, CheckedAt: then}},
	}); err != nil {
		t.Fatal(err)
	}

	_, out := captureStdout(t, func() int {
		return cmdDaemon(context.Background(), cfg, store, runner.NewExecRunner(os.Environ()), nil, cliFlags{subcmd: "daemon", force: true})
	})

	p, err := store.LoadPending()
	if err != nil {
		t.Fatal(err)
	}
	src := p.Sources[state.SourceHomebrew]
	if src.State != state.SourceFailed || !strings.Contains(src.Reason, "Homebrew was not found") || !src.CheckedAt.Equal(then) {
		t.Fatalf("homebrew source = %+v\n%s", src, out)
	}
	if !p.Incomplete || len(p.Entries) != 1 {
		t.Fatalf("incomplete=%v entries=%+v", p.Incomplete, p.Entries)
	}
}
