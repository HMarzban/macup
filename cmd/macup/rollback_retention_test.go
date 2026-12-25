package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func TestRollbackRestorePreviewOutput(t *testing.T) {
	isolatedCLIHome(t)
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	rec := state.RollbackRecord{
		ID: "editor", Kind: "cask", Name: "editor", Status: "active",
		OldVer: "1.0β", NewVer: "2.0\x1b[31m\n\u202e",
	}
	if err := store.SaveRollback(&rec); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, args ...string) string {
		t.Helper()
		fl, err := parseFlags(append([]string{"rollback", "--dry-run"}, args...))
		if err != nil {
			t.Fatal(err)
		}
		code, out := captureStdout(t, func() int {
			return cmdRollback(t.Context(), cfg, store, nil, nil, fl)
		})
		if code != 0 {
			t.Fatalf("preview: %d %q", code, out)
		}
		return out
	}
	t.Run("json", func(t *testing.T) {
		var preview struct {
			DryRun bool                 `json:"dry_run"`
			Target state.RollbackRecord `json:"snapshot"`
		}
		out := run(t, "editor", "--json")
		if err := json.Unmarshal([]byte(out), &preview); err != nil || !preview.DryRun ||
			preview.Target.ID != rec.ID || preview.Target.OldVer != rec.OldVer || preview.Target.NewVer != rec.NewVer {
			t.Fatalf("wrong preview: %q, %v", out, err)
		}
	})
	t.Run("plain", func(t *testing.T) {
		out := run(t, "--last", "--plain")
		assertPure7BitASCII(t, "restore preview", out)
		if !strings.Contains(out, "editor (2.0 -> 1.0)") || strings.Count(out, "\n") != 1 {
			t.Fatalf("unexpected preview: %q", out)
		}
	})
	if got := store.ListRollbacks(); len(got) != 1 || got[0].Status != "active" || got[0].NewVer != rec.NewVer {
		t.Fatalf("preview changed the recovery record: %+v", got)
	}
}

func TestRollbackPrunePreviewPreservesRetryableFailures(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	backup := filepath.Join(store.RollbacksDir(), "cow-editor")
	if err := os.MkdirAll(filepath.Join(backup, "Editor.app"), 0o700); err != nil {
		t.Fatal(err)
	}
	expired := time.Now().Add(-24 * time.Hour)
	for _, rec := range []state.RollbackRecord{
		{ID: "failed", Kind: "formula", Name: "homebrew/core/jq", OldVer: "1", NewVer: "2", KegOnly: true, Status: "failed"},
		{ID: "intact", Kind: "cask", Name: "editor", BackupPath: backup, AppName: "Editor.app", Status: "failed"},
		{ID: "expired", Kind: "formula", Name: "gh", Status: "active"},
	} {
		rec.ExpiresAt = expired
		if err := store.SaveRollback(&rec); err != nil {
			t.Fatal(err)
		}
	}
	brew := &providers.BrewEnv{Prefix: t.TempDir()}
	command := func(fl cliFlags) string {
		t.Helper()
		code, out := captureStdout(t, func() int {
			return cmdRollback(context.Background(), cfg, store, nil, brew, fl)
		})
		if code != 0 {
			t.Fatalf("rollback: exit %d, %s", code, out)
		}
		return out
	}
	if out := command(cliFlags{prune: true, dryRun: true, plain: true}); !strings.Contains(out, "Would prune 1 ") {
		t.Errorf("plain preview counted protected records: %q", out)
	}
	var preview struct {
		DryRun     bool `json:"dry_run"`
		WouldPrune int  `json:"would_prune"`
	}
	out := command(cliFlags{prune: true, dryRun: true, jsonOut: true})
	if json.Unmarshal([]byte(out), &preview) != nil || !preview.DryRun || preview.WouldPrune != 1 || len(store.ListRollbacks()) != 3 {
		t.Errorf("invalid or mutating preview: %q", out)
	}
	var actual struct {
		Pruned int `json:"pruned"`
	}
	out = command(cliFlags{prune: true, jsonOut: true})
	if json.Unmarshal([]byte(out), &actual) != nil || actual.Pruned != 1 || len(store.ListRollbacks()) != 2 {
		t.Fatalf("unexpected prune result: %q", out)
	}
	if !store.ProtectedRollbackFormulae(time.Now())["jq"] {
		t.Error("expired failed formula lost its cleanup protection")
	}
	// Retry against a local keg-only fixture. No external commands are required.
	for _, ver := range []string{"1", "2"} {
		if err := os.MkdirAll(filepath.Join(brew.Prefix, "Cellar", "jq", ver), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	command(cliFlags{subArgs: []string{"jq", "--no-pin"}, plain: true})
	target, err := filepath.EvalSymlinks(filepath.Join(brew.Prefix, "opt", "jq"))
	if err != nil || filepath.Base(target) != "1" || store.ProtectedRollbackFormulae(time.Now())["jq"] {
		t.Fatalf("failed to restore and release keg: %q, %v", target, err)
	}
}

func TestRollbackPruneStopsOnPartialInventory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	if err := store.SaveRollback(&state.RollbackRecord{
		ID: "valid", Kind: "formula", Name: "gh", Status: "active", OldVer: "1", NewVer: "2",
		ExpiresAt: time.Now().Add(-24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.RollbackPath("broken"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{true, false} {
		if code := cmdRollback(context.Background(), cfg, store, nil, nil, cliFlags{prune: true, dryRun: preview}); code != 1 {
			t.Errorf("preview=%v: got %d, want error", preview, code)
		}
	}
	if recs := store.ListRollbacks(); len(recs) != 1 || recs[0].Name != "gh" {
		t.Fatal("lost a readable snapshot alongside a damaged manifest")
	}
}

func TestRollbackLocksBeforeSelectingSnapshot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	lock, err := store.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	// A concurrent upgrade may still be writing its first snapshot.
	for _, flags := range []cliFlags{{last: true}, {subArgs: []string{"jq"}}} {
		code, stderr := captureStderr(t, func() int {
			return cmdRollback(t.Context(), cfg, store, nil, nil, flags)
		})
		if code != 1 || !strings.Contains(stderr, "already running") {
			t.Fatalf("expected lock contention before target selection, got %d %q", code, stderr)
		}
	}
	if err := store.SaveRollback(&state.RollbackRecord{ID: "jq", Kind: "formula", Name: "jq", Status: "active", OldVer: "1", NewVer: "2"}); err != nil {
		t.Fatal(err)
	}
	for _, flags := range []cliFlags{{plain: true}, {last: true, dryRun: true}} {
		code, stdout := captureStdout(t, func() int {
			return cmdRollback(t.Context(), cfg, store, nil, nil, flags)
		})
		if code != 0 || !strings.Contains(stdout, "jq") {
			t.Fatalf("read-only rollback blocked, got %d %q", code, stdout)
		}
	}
}

func TestRollbackRejectsAmbiguousOrStaleSelection(t *testing.T) {
	isolatedCLIHome(t)
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	brew := &providers.BrewEnv{Prefix: t.TempDir()}
	for _, version := range []string{"1", "2"} {
		if err := os.MkdirAll(filepath.Join(brew.Prefix, "Cellar", "jq", version), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	rec := &state.RollbackRecord{ID: "older", Kind: "formula", Name: "jq", OldVer: "1", NewVer: "2", Status: "active", KegOnly: true}
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.RollbackPath("newer"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := cmdRollback(t.Context(), cfg, store, nil, brew, cliFlags{last: true, dryRun: true}); code != 1 {
		t.Error("--last picked an older package from incomplete history")
	}
	if code := cmdRollback(t.Context(), cfg, store, nil, brew, cliFlags{subArgs: []string{"jq"}, dryRun: true}); code != 0 {
		t.Error("an explicitly selected recovery was hidden")
	}
	selected := store.ListRollbacks()[0]
	rec.Status = "rolled_back"
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	rbStarter := startReportTask(execActionBase{cfg: cfg, store: store, brew: brew}, nil, ui.NewTheme(ui.ModeASCII))
	rbOut, _, _ := runTaskToOutcome(t, rbStarter, context.Background(), ui.TaskRequest{Kind: ui.TaskRollback, RollbackRec: selected})
	if rbOut.Rollback == nil || rbOut.Rollback.Err == nil {
		t.Errorf("stale report was not rejected: %+v", rbOut)
	}
	if _, err := os.Stat(filepath.Join(brew.Prefix, "Cellar", "jq", "2")); err != nil {
		t.Error("stale rollback moved a keg")
	}
}

func TestRollbackSelectionSurvivesTimezoneChange(t *testing.T) {
	isolatedCLIHome(t)
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	brew := &providers.BrewEnv{Prefix: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(brew.Prefix, "Cellar", "jq", "1"), 0o700); err != nil {
		t.Fatal(err)
	}
	// JSON decodes fractional time zone offsets into distinct Location values.
	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.FixedZone("NPT", 20700))
	rec := &state.RollbackRecord{ID: "abroad", Kind: "formula", Name: "jq", OldVer: "1", NewVer: "2", KegOnly: true, Status: "active", Timestamp: created, ExpiresAt: created.AddDate(0, 0, 21)}
	if err := store.SaveRollback(rec); err != nil {
		t.Fatal(err)
	}
	chosen := store.ListRollbacks()[0]
	rbStarter := startReportTask(execActionBase{cfg: cfg, store: store, brew: brew}, nil, ui.NewTheme(ui.ModeASCII))
	rbOut, _, outLogs := runTaskToOutcome(t, rbStarter, context.Background(), ui.TaskRequest{Kind: ui.TaskRollback, RollbackRec: chosen})
	if rbOut.Err != nil || rbOut.Rollback == nil || rbOut.Rollback.Err != nil || chosen.Status != "rolled_back" {
		t.Fatalf("valid selection refused: %+v", rbOut)
	}
	if !strings.Contains(outLogs, "could not pin") || strings.Contains(outLogs, "Pinned jq") {
		t.Fatalf("unavailable pin misreported: %q", outLogs)
	}
}
