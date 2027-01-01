package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func rollbackFixture(t *testing.T) (string, *config.Config, *state.Store) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+filepath.Join(tmp, "apps"))
	cfg := config.Default()
	cfg.StateDir = filepath.Join(tmp, "state")
	store := state.NewStore(cfg.StateDir, filepath.Join(tmp, "logs"), 5, 5)
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return tmp, cfg, store
}

func saveRecord(t *testing.T, store *state.Store, rec state.RollbackRecord) {
	t.Helper()
	rec.Timestamp, rec.ExpiresAt = time.Now(), time.Now().Add(time.Hour)
	if err := store.SaveRollback(&rec); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorReportsUncheckedUpgradesAndLeftovers(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	apps := filepath.Join(tmp, "apps")
	backup := filepath.Join(store.RollbacksDir(), "safe")
	writeFiles(t, map[string]string{
		filepath.Join(backup, "Safe.app", "blob"):                        strings.Repeat("x", 3<<20),
		filepath.Join(apps, ".Demo.app.macup-broken-123", "blob"):        "x",
		filepath.Join(tmp, "brew", "Cellar", "jq", "1.0", "bin", "jq"):   "x",
		filepath.Join(tmp, "brew", "Cellar", "jq", ".1.0.macup-move-9"):  "x",
		filepath.Join(tmp, "brew", "Cellar", "wget", "1.0", "bin", "wg"): "x",
	})
	saveRecord(t, store, state.RollbackRecord{ID: "a", Kind: "cask", Name: "demo", AppDir: apps, AppName: "Demo.app", OldVer: "1", NewVer: "2", Status: "intent"})
	saveRecord(t, store, state.RollbackRecord{ID: "b", Kind: "formula", Name: "wget", OldVer: "1.0", NewVer: "2.0", Status: "failed"})
	saveRecord(t, store, state.RollbackRecord{ID: "c", Kind: "cask", Name: "safe", AppDir: apps, AppName: "Safe.app", BackupPath: backup, OldVer: "1", NewVer: "2", Status: "active"})

	got := stateDoctorCheck(cfg, store, filepath.Join(tmp, "brew"))
	if got.Status != state.StatusWarn {
		t.Fatalf("check = %+v, want a warning", got)
	}
	for _, want := range []string{"never checked: demo", "needs attention: wget", ".Demo.app.macup-broken-123", ".1.0.macup-move-9", "backups 3 MB"} {
		if !strings.Contains(got.Detail, want) {
			t.Errorf("detail lacks %q: %s", want, got.Detail)
		}
	}
	if got.Fix != "macup rollback wget" {
		t.Errorf("fix = %q", got.Fix)
	}
}

func TestDoctorCountsOneRollbackSnapshot(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	saveRecord(t, store, state.RollbackRecord{ID: "a", Kind: "formula", Name: "jq", OldVer: "1.0", NewVer: "2.0", Status: "active"})
	writeFiles(t, map[string]string{filepath.Join(tmp, "brew", "Cellar", "jq", "1.0", "bin", "jq"): "x"})
	if got := stateDoctorCheck(cfg, store, filepath.Join(tmp, "brew")); !strings.Contains(got.Detail, "1 rollback snapshot (") {
		t.Fatalf("detail = %s", got.Detail)
	}
}

// An app and cask that are both gone are not reported: the record only keeps
// the saved copy.
func TestDoctorIgnoresTheRecordOfARemovedApp(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	writeFiles(t, map[string]string{filepath.Join(tmp, "brew", "Caskroom", "other", "1.0", "x"): "x"})
	for id, status := range map[string]string{"a": "intent", "b": "failed"} {
		saveRecord(t, store, state.RollbackRecord{ID: id, Kind: "cask", Name: "demo", AppDir: filepath.Join(tmp, "apps"), AppName: "Demo.app", OldVer: "1", NewVer: "2", Status: status})
	}
	got := stateDoctorCheck(cfg, store, filepath.Join(tmp, "brew"))
	if strings.Contains(got.Detail, "demo") || strings.Contains(got.Fix, "demo") {
		t.Fatalf("a removed app is still reported: %+v", got)
	}
}

// A run in progress has records it has not checked yet and files it is moving.
func TestDoctorDoesNotReportAnUpgradeThatIsStillRunning(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	writeFiles(t, map[string]string{filepath.Join(tmp, "apps", ".Demo.app.macup-restore-1", "blob"): "x"})
	saveRecord(t, store, state.RollbackRecord{ID: "a", Kind: "formula", Name: "wget", OldVer: "1.0", NewVer: "2.0", Status: "intent"})
	lock, err := store.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	got := stateDoctorCheck(cfg, store, filepath.Join(tmp, "brew"))
	if strings.Contains(got.Detail, "never checked") || strings.Contains(got.Detail, "macup-restore") {
		t.Fatalf("reported work in progress: %s", got.Detail)
	}
}

func TestDoctorSaysWhenABrewFromAnEarlierRunHoldsTheLock(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	gone := exec.Command("/usr/bin/true")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(store.LockPath(), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(strconv.Itoa(gone.Process.Pid) + "\n"); err != nil {
		t.Fatal(err)
	}

	got := stateDoctorCheck(cfg, store, filepath.Join(tmp, "brew"))
	if !strings.Contains(got.Detail, "brew command left by an earlier run") || strings.Contains(got.Detail, "running") {
		t.Fatalf("detail = %s", got.Detail)
	}
}

func TestRollbackListMarksSnapshotsThatCannotBeRestored(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	prefix := filepath.Join(tmp, "brew")
	writeFiles(t, map[string]string{
		filepath.Join(prefix, "Cellar", "wget", "2.0", "bin", "wget"): "x",
		filepath.Join(prefix, "Cellar", "jq", "1.0", "bin", "jq"):     "x",
	})
	saveRecord(t, store, state.RollbackRecord{ID: "gone", Kind: "formula", Name: "wget", OldVer: "1.0", NewVer: "2.0", Status: "active"})
	saveRecord(t, store, state.RollbackRecord{ID: "kept", Kind: "formula", Name: "jq", OldVer: "1.0", NewVer: "2.0", Status: "active"})
	saveRecord(t, store, state.RollbackRecord{ID: "nobackup", Kind: "cask", Name: "demo", AppName: "Demo.app", BackupPath: filepath.Join(store.RollbacksDir(), "nobackup"), OldVer: "1", NewVer: "2", Status: "active"})
	brew := &providers.BrewEnv{Bin: "/usr/bin/false", Prefix: prefix}

	code, out := captureStdout(t, func() int {
		return cmdRollback(t.Context(), cfg, store, nil, brew, cliFlags{subcmd: "rollback", list: true, jsonOut: true})
	})
	var got struct {
		Unavailable map[string]string `json:"unavailable"`
	}
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil {
		t.Fatalf("code %d, %v: %s", code, err, out)
	}
	if len(got.Unavailable) != 2 || !strings.Contains(got.Unavailable["gone"], "1.0") || got.Unavailable["nobackup"] == "" {
		t.Fatalf("unavailable = %v", got.Unavailable)
	}

	code, out = captureStdout(t, func() int {
		return cmdRollback(t.Context(), cfg, store, nil, brew, cliFlags{subcmd: "rollback", list: true, plain: true})
	})
	if code != 0 || strings.Count(out, "unavailable") != 2 {
		t.Fatalf("code %d, card:\n%s", code, out)
	}
}

func TestDoctorReportsPackagesFromUntrustedTaps(t *testing.T) {
	tmp := t.TempDir()
	brew := &providers.BrewEnv{Bin: untrustedTapBrew(t, tmp), Prefix: tmp}
	got := doctorBrewCheck(context.Background(), config.Default(), brew, runner.NewExecRunner(nil))
	if got.Status != state.StatusWarn || !strings.Contains(got.Detail, "owner/tap/tool") {
		t.Fatalf("check = %+v", got)
	}
	if got.Fix != "brew trust --formula owner/tap/tool" {
		t.Fatalf("fix = %q", got.Fix)
	}
}

func writeFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for path, body := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// untrustedTapBrew is a brew that ignores one installed tap formula.
func untrustedTapBrew(t *testing.T, dir string) string {
	t.Helper()
	bin := filepath.Join(dir, "bin", "brew")
	writeFiles(t, map[string]string{bin: `#!/bin/sh
case "$*" in
--version) echo "Homebrew 6.0.0" ;;
"list --formula --full-name") printf 'jq\nowner/tap/tool\n' ;;
"list --formula --versions") printf 'jq 1.0\ntool 1.0\n' ;;
"info --json=v2 --formula -- owner/tap/tool")
	echo "Error: Refusing to load formula owner/tap/tool from untrusted tap owner/tap." >&2
	exit 1 ;;
"bundle dump"*) for a; do case "$a" in --file=*) echo 'brew "jq"' >"${a#--file=}" ;; esac; done ;;
esac
`})
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}
