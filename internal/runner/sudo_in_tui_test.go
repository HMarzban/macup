package runner

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func installFakeSudo(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-sudo")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatalf("write fake sudo: %v", err)
	}
	prev := sudoExecPath
	sudoExecPath = path
	t.Cleanup(func() { sudoExecPath = prev })
	return path
}

func readLinesCount(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			n++
		}
	}
	return n
}

func TestStartInTUIAuthTouchIDSuccess(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "spawns")
	installFakeSudo(t, fmt.Sprintf(`
echo 1 >> %q
if [ "$1" = "-S" ] && [ "$2" = "-p" ] && [ "$4" = "-v" ]; then
  exit 0
fi
exit 1
`, countFile))

	sm := NewSudoManager(t.TempDir(), false, true, true)
	defer sm.Stop()

	sess, err := sm.StartInTUIAuth(context.Background())
	if err != nil {
		t.Fatalf("StartInTUIAuth failed: %v", err)
	}
	defer sess.Close()

	select {
	case err := <-sess.Done:
		if err != nil {
			t.Fatalf("expected nil Done error on Touch ID success, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Done")
	}

	// Prompts channel must close cleanly with zero prompts emitted.
	select {
	case p, ok := <-sess.Prompts:
		if ok {
			t.Fatalf("expected zero prompts on Touch ID success, got %d", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Prompts close")
	}

	if got := readLinesCount(t, countFile); got != 1 {
		t.Fatalf("expected exactly 1 sudo spawn, got %d", got)
	}
}

func TestStartInTUIAuthSentinelMorphRetryAndClearPW(t *testing.T) {
	countFile := filepath.Join(t.TempDir(), "spawns")
	installFakeSudo(t, fmt.Sprintf(`
echo 1 >> %q
attempt=0
while [ $attempt -lt 3 ]; do
  attempt=$((attempt + 1))
  printf '%s\n' >&2
  if ! IFS= read -r pw; then
    exit 1
  fi
  if [ "$pw" = "correct-secret" ]; then
    exit 0
  fi
  printf 'Sorry, try again.\n' >&2
done
exit 1
`, countFile, SudoAuthSentinel))

	sm := NewSudoManager(t.TempDir(), false, true, true)
	defer sm.Stop()

	sess, err := sm.StartInTUIAuth(context.Background())
	if err != nil {
		t.Fatalf("StartInTUIAuth failed: %v", err)
	}
	defer sess.Close()

	select {
	case n := <-sess.Prompts:
		if n != 1 {
			t.Fatalf("expected first prompt attempt 1, got %d", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for prompt 1")
	}

	pw1 := []byte("wrong-secret")
	if err := sess.Submit(pw1); err != nil {
		t.Fatalf("Submit 1 failed: %v", err)
	}
	for i, b := range pw1 {
		if b != 0 {
			t.Fatalf("pw1[%d] = %d, expected 0 after Submit", i, b)
		}
	}

	select {
	case n := <-sess.Prompts:
		if n != 2 {
			t.Fatalf("expected second prompt attempt 2, got %d", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for prompt 2")
	}

	pw2 := []byte("correct-secret")
	if err := sess.Submit(pw2); err != nil {
		t.Fatalf("Submit 2 failed: %v", err)
	}
	for i, b := range pw2 {
		if b != 0 {
			t.Fatalf("pw2[%d] = %d, expected 0 after Submit", i, b)
		}
	}

	select {
	case err := <-sess.Done:
		if err != nil {
			t.Fatalf("expected nil Done error after retry success, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Done")
	}

	if got := readLinesCount(t, countFile); got != 1 {
		t.Fatalf("expected single sudo process across retry (zero Double Touch ID), got %d spawns", got)
	}
}

func TestStartInTUIAuthCloseDeliversCleanEOF(t *testing.T) {
	markerFile := filepath.Join(t.TempDir(), "marker")
	installFakeSudo(t, fmt.Sprintf(`
trap 'echo GOT_SIGTERM >> %q; exit 143' TERM
printf '%s\n' >&2
if ! IFS= read -r pw; then
  echo CLEAN_EOF >> %q
  exit 1
fi
exit 0
`, markerFile, SudoAuthSentinel, markerFile))

	sm := NewSudoManager(t.TempDir(), false, true, true)
	defer sm.Stop()

	sess, err := sm.StartInTUIAuth(context.Background())
	if err != nil {
		t.Fatalf("StartInTUIAuth failed: %v", err)
	}

	select {
	case n := <-sess.Prompts:
		if n != 1 {
			t.Fatalf("expected prompt 1, got %d", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for sentinel")
	}

	sess.Close()
	sess.Close() // idempotent

	// Late Submit after Close must fail and still zero the slice.
	late := []byte("late-secret")
	if err := sess.Submit(late); err == nil {
		t.Fatal("expected error from Submit after Close")
	}
	for i, b := range late {
		if b != 0 {
			t.Fatalf("late[%d] = %d, expected 0 after failed Submit", i, b)
		}
	}

	select {
	case err := <-sess.Done:
		if err == nil {
			t.Fatal("expected non-nil error after EOF close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Done after Close")
	}

	marker, err := os.ReadFile(markerFile)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	got := string(marker)
	if !strings.Contains(got, "CLEAN_EOF") || strings.Contains(got, "GOT_SIGTERM") {
		t.Fatalf("expected CLEAN_EOF without SIGTERM, got %q", got)
	}
}

func TestIsLocalTouchIDReadyTmuxAndPamReattach(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	t.Setenv("TMUX", "")
	t.Setenv("STY", "")

	pamDir := t.TempDir()
	sm := NewSudoManager(pamDir, false, true, true)
	if sm.IsLocalTouchIDReady() {
		t.Fatal("expected false when pam_tid.so is absent")
	}

	// Enable pam_tid.so without pam_reattach.so.
	sudoLocal := filepath.Join(pamDir, "sudo_local")
	if err := os.WriteFile(sudoLocal, []byte("auth sufficient pam_tid.so\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !sm.IsLocalTouchIDReady() {
		t.Fatal("expected true on local terminal with pam_tid.so")
	}

	// tmux without pam_reattach.so -> false.
	t.Setenv("TMUX", "/tmp/tmux-501/default,1234,0")
	if sm.IsLocalTouchIDReady() {
		t.Fatal("expected false inside tmux without pam_reattach.so")
	}

	// Commented pam_reattach.so still -> false.
	if err := os.WriteFile(sudoLocal, []byte("# auth optional pam_reattach.so\nauth sufficient pam_tid.so\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if sm.IsLocalTouchIDReady() {
		t.Fatal("expected false when pam_reattach.so is commented out")
	}

	// Active pam_reattach.so in sudo_local -> true under tmux and GNU screen.
	if err := os.WriteFile(sudoLocal, []byte("auth optional pam_reattach.so\nauth sufficient pam_tid.so\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !sm.IsLocalTouchIDReady() {
		t.Fatal("expected true inside tmux with pam_reattach.so")
	}
	t.Setenv("TMUX", "")
	t.Setenv("STY", "1234.pts-0.host")
	if !sm.IsLocalTouchIDReady() {
		t.Fatal("expected true inside screen with pam_reattach.so")
	}
	t.Setenv("STY", "")

	// SSH_CONNECTION or SSH_TTY must always disable Touch ID.
	t.Setenv("SSH_CONNECTION", "10.0.0.1 54321 10.0.0.2 22")
	if sm.IsLocalTouchIDReady() {
		t.Fatal("expected false over SSH_CONNECTION")
	}
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "/dev/ttys001")
	if sm.IsLocalTouchIDReady() {
		t.Fatal("expected false over SSH_TTY")
	}
}

func TestValidCtxRespectsTimeoutAndCancellation(t *testing.T) {
	installFakeSudo(t, `
if [ "$1" = "-n" ] && [ "$2" = "true" ]; then
  sleep 5
  exit 0
fi
exit 1
`)
	sm := NewSudoManager(t.TempDir(), false, false, true)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	start := time.Now()
	if sm.ValidCtx(ctx) {
		t.Fatal("expected ValidCtx false when cancelled before sudo exits")
	}
	if time.Since(start) > 1500*time.Millisecond {
		t.Fatalf("ValidCtx did not respect ctx cancellation promptly (%v)", time.Since(start))
	}

	installFakeSudo(t, `
if [ "$1" = "-n" ] && [ "$2" = "true" ]; then
  exit 0
fi
exit 1
`)
	if !sm.ValidCtx(context.Background()) {
		t.Fatal("expected ValidCtx true when fake sudo -n true exits 0")
	}
}

func TestSetInTUIAuthCancelSafeParallelAndKeepaliveReset(t *testing.T) {
	ticketFile := filepath.Join(t.TempDir(), "ticket")
	installFakeSudo(t, fmt.Sprintf(`
if [ "$1" = "-n" ] && [ "$2" = "true" ]; then
  [ -f %q ] && exit 0
  exit 1
fi
exit 1
`, ticketFile))

	sm := NewSudoManager(t.TempDir(), false, false, true)
	defer sm.Stop()

	if sm.InTUIMode() {
		t.Fatal("expected InTUIMode false before SetInTUIAuth")
	}

	tuiClosed := make(chan struct{})
	entered := make(chan struct{}, 4)
	var calls atomic.Int32
	sm.SetInTUIAuth(tuiClosed, func(ctx context.Context, reason string) bool {
		calls.Add(1)
		entered <- struct{}{}
		<-ctx.Done()
		return false
	})
	if !sm.InTUIMode() {
		t.Fatal("expected InTUIMode true after SetInTUIAuth")
	}

	var wg sync.WaitGroup

	// Goroutine 1 holds the serialized auth lock inside fn.
	res1 := make(chan bool, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		res1 <- sm.RefreshIfNeeded(context.Background(), io.Discard)
	}()

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("goroutine 1 never entered in-TUI auth callback")
	}

	// Goroutine 2 waits for the lock with a cancellable ctx and must abort immediately on ctx cancel.
	ctx2, cancel2 := context.WithCancel(context.Background())
	res2 := make(chan bool, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		res2 <- sm.RefreshIfNeeded(ctx2, io.Discard)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel2()

	select {
	case ok := <-res2:
		if ok {
			t.Fatal("expected goroutine 2 RefreshIfNeeded to return false on ctx cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("goroutine 2 deadlocked waiting on tty lock after ctx cancel")
	}

	// Goroutine 3 waits for the lock while tuiClosed fires; both goroutine 1 and 3 must unblock cleanly.
	res3 := make(chan bool, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		res3 <- sm.RefreshIfNeeded(context.Background(), io.Discard)
	}()
	time.Sleep(30 * time.Millisecond)
	close(tuiClosed)

	for name, ch := range map[string]chan bool{"g1": res1, "g3": res3} {
		select {
		case ok := <-ch:
			if ok {
				t.Fatalf("expected %s false after tuiClosed", name)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s deadlocked after tuiClosed", name)
		}
	}
	wg.Wait()

	if calls.Load() != 1 {
		t.Fatalf("expected serialized in-TUI callback count 1, got %d", calls.Load())
	}

	// Keepalive reset: when parent ctx cancels, defer clears keepaliveStop so a subsequent launch restarts cleanly.
	if err := os.WriteFile(ticketFile, []byte("warm"), 0o600); err != nil {
		t.Fatal(err)
	}
	kctx1, kcancel1 := context.WithCancel(context.Background())
	sm.startKeepalive(kctx1)
	sm.mu.Lock()
	active1 := sm.keepaliveStop != nil
	sm.mu.Unlock()
	if !active1 {
		t.Fatal("expected keepaliveStop non-nil after first startKeepalive")
	}

	// Cancel parent context without calling Stop(); defer must clear keepaliveStop.
	kcancel1()
	deadline := time.Now().Add(2 * time.Second)
	for {
		sm.mu.Lock()
		cleared := sm.keepaliveStop == nil
		sm.mu.Unlock()
		if cleared {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("keepaliveStop was not cleared in defer after parent ctx cancellation")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Relaunch keepalive after defer reset, then Stop() and relaunch again.
	kctx2, kcancel2 := context.WithCancel(context.Background())
	defer kcancel2()
	sm.startKeepalive(kctx2)
	sm.mu.Lock()
	active2 := sm.keepaliveStop != nil
	sm.mu.Unlock()
	if !active2 {
		t.Fatal("expected keepaliveStop non-nil on restart after parent ctx cancel")
	}

	sm.Stop()
	sm.mu.Lock()
	stopped := sm.keepaliveStop == nil
	sm.mu.Unlock()
	if !stopped {
		t.Fatal("expected keepaliveStop nil after Stop()")
	}

	kctx3, kcancel3 := context.WithCancel(context.Background())
	defer kcancel3()
	sm.startKeepalive(kctx3)
	sm.mu.Lock()
	active3 := sm.keepaliveStop != nil
	sm.mu.Unlock()
	if !active3 {
		t.Fatal("expected keepaliveStop non-nil on restart after Stop()")
	}
}
