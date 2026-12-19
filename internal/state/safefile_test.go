package state

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestSafeFileRootContainmentSymlinksAndPermissions(t *testing.T) {
	t.Parallel()

	// 1. Empty baseDir MUST fail closed without writing to CWD.
	if err := WriteSafeAtomic("", "escape.json", []byte("x"), 0o600); err == nil {
		t.Fatal("WriteSafeAtomic must reject empty baseDir")
	}
	if _, err := ReadSafeFile("", "escape.json", 1024); err == nil {
		t.Fatal("ReadSafeFile must reject empty baseDir")
	}
	if err := WithLockFile("", "escape.lock", func() error { return nil }); err == nil {
		t.Fatal("WithLockFile must reject empty baseDir")
	}

	// 2. Normal WriteSafeAtomic + ReadSafeFile sets exact 0600 permissions.
	base := t.TempDir()
	if err := WriteSafeAtomic(base, "cache/item.json", []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatalf("WriteSafeAtomic failed: %v", err)
	}
	fi, err := os.Stat(filepath.Join(base, "cache", "item.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 file perms, err=%v mode=%v", err, fi.Mode().Perm())
	}
	got, err := ReadSafeFile(base, "cache/item.json", 1024)
	if err != nil || string(got) != `{"ok":true}` {
		t.Fatalf("ReadSafeFile = (%q, %v)", string(got), err)
	}
	if _, err := ReadSafeFile(base, "cache/item.json", 4); err == nil {
		t.Fatal("ReadSafeFile must reject file exceeding maxBytes")
	}

	// 3. Path traversal and symlinked parent/baseDir/target MUST be rejected.
	outside := t.TempDir()
	if err := WriteSafeAtomic(base, "../outside.json", []byte("x"), 0o600); err == nil {
		t.Fatal("WriteSafeAtomic must reject .. traversal")
	}
	symParent := filepath.Join(base, "symdir")
	if err := os.Symlink(outside, symParent); err != nil {
		t.Fatal(err)
	}
	if err := WriteSafeAtomic(base, "symdir/evil.json", []byte("x"), 0o600); err == nil {
		t.Fatal("WriteSafeAtomic must reject symlinked parent segment")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.json")); !os.IsNotExist(err) {
		t.Fatal("symlinked parent must never receive written file")
	}

	symBase := filepath.Join(t.TempDir(), "symbase")
	if err := os.Symlink(outside, symBase); err != nil {
		t.Fatal(err)
	}
	if err := WriteSafeAtomic(symBase, "a.json", []byte("x"), 0o600); err == nil {
		t.Fatal("WriteSafeAtomic must reject symlinked baseDir")
	}

	target := filepath.Join(outside, "secret.json")
	_ = os.WriteFile(target, []byte("secret"), 0o600)
	_ = os.Symlink(target, filepath.Join(base, "cache", "link.json"))
	if _, err := ReadSafeFile(base, "cache/link.json", 1024); err == nil {
		t.Fatal("ReadSafeFile must reject symlink target (O_NOFOLLOW)")
	}
	if err := WriteSafeAtomic(base, "cache/link.json", []byte("overwrite"), 0o600); err == nil {
		t.Fatal("WriteSafeAtomic must reject existing symlink destination")
	}
}

func TestSafeFileFIFONonBlockingAndLockFileFailClosed(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. FIFO must fail immediately without blocking on ReadSafeFile and WithLockFile.
	fifoPath := filepath.Join(cacheDir, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ReadSafeFile(base, "cache/pipe.fifo", 1024)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ReadSafeFile must reject FIFO non-regular file")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadSafeFile hung opening FIFO (missing O_NONBLOCK)")
	}

	lockCalled := false
	if err := WithLockFile(base, "cache/pipe.fifo", func() error {
		lockCalled = true
		return nil
	}); err == nil || lockCalled {
		t.Fatalf("WithLockFile must fail closed on FIFO without calling fn: err=%v called=%v", err, lockCalled)
	}

	// 2. Symlinked lockfile MUST fail closed (ELOOP) without calling fn.
	outside := filepath.Join(t.TempDir(), "outside.lock")
	_ = os.WriteFile(outside, nil, 0o600)
	_ = os.Symlink(outside, filepath.Join(cacheDir, "notes.lock"))
	if err := WithLockFile(base, "cache/notes.lock", func() error {
		lockCalled = true
		return nil
	}); err == nil || lockCalled {
		t.Fatalf("WithLockFile must fail closed on symlinked lockfile: err=%v called=%v", err, lockCalled)
	}

	// 3. Valid lockfile succeeds and runs fn with 0600 permissions.
	if err := WithLockFile(base, "cache/good.lock", func() error {
		lockCalled = true
		return nil
	}); err != nil || !lockCalled {
		t.Fatalf("WithLockFile valid lock failed: err=%v called=%v", err, lockCalled)
	}
	if fi, err := os.Stat(filepath.Join(cacheDir, "good.lock")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 lockfile, err=%v mode=%v", err, fi.Mode().Perm())
	}

	// 4. Plan and Rules files persist with strict 0600 permissions.
	store := NewStore(t.TempDir(), t.TempDir(), 5, 5)
	if err := store.SavePlan(&PrefetchPlan{SchemaVersion: 1}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(store.PlanPath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 plan.json, err=%v mode=%v", err, fi.Mode().Perm())
	}
	if err := store.SaveRules(NewRuleSet()); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(store.RulesPath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 rules.json, err=%v mode=%v", err, fi.Mode().Perm())
	}
}

func TestRunLockAndLogRejectLinkedDirectories(t *testing.T) {
	actual := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(actual, alias); err != nil {
		t.Fatal(err)
	}
	s := NewStore(alias, alias, 0, 0)
	if lock, err := s.AcquireLock(); err == nil {
		lock.Release()
		t.Error("created run lock under linked directory")
	}
	if f, _, err := s.CreateLogFile(time.Now()); err == nil {
		f.Close()
		t.Error("created log under linked directory")
	}
	if files, err := os.ReadDir(actual); err != nil || len(files) != 0 {
		t.Fatalf("unexpected files behind link: %v, %v", files, err)
	}
}
