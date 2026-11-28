package runner

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"golang.org/x/term"
)

// TouchIDCmd safely appends pam_tid.so without clobbering existing entries (like pam_reattach.so).
const TouchIDCmd = `sudo sh -c 'grep -qs pam_tid.so /etc/pam.d/sudo_local || echo "auth sufficient pam_tid.so" >> /etc/pam.d/sudo_local'`

var pamTidRe = regexp.MustCompile(`(?m)^\s*auth\s+.*pam_tid\.so`)

// TouchIDEnabled checks whether Touch ID for sudo is configured in pam.d.
func TouchIDEnabled(pamDir string) bool {
	if pamDir == "" {
		pamDir = "/etc/pam.d"
	}
	for _, name := range []string{"sudo_local", "sudo"} {
		data, err := os.ReadFile(filepath.Join(pamDir, name))
		if err == nil && pamTidRe.Match(data) {
			return true
		}
	}
	return false
}

// SudoManager manages one-time admin authentication, background ticket keepalive,
// and serialized interactive TTY access across concurrent DAG steps.
type SudoManager struct {
	pamDir        string
	brewSudoReset bool
	isTTY         bool
	ascii         bool

	mu            sync.Mutex
	ttyMu         sync.Mutex
	asked         bool
	promptCount   int
	maybeReasked  []string
	keepaliveStop context.CancelFunc
	pauseTUI      func()
	resumeTUI     func()
}

func NewSudoManager(pamDir string, brewSudoReset, ascii bool) *SudoManager {
	return &SudoManager{
		pamDir:        pamDir,
		brewSudoReset: brewSudoReset,
		isTTY:         term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())),
		ascii:         ascii,
	}
}

func (s *SudoManager) SetTUIHooks(pause, resume func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pauseTUI = pause
	s.resumeTUI = resume
}

func (s *SudoManager) IsTTY() bool         { return s.isTTY }
func (s *SudoManager) BrewSudoReset() bool { return s.brewSudoReset }
func (s *SudoManager) TouchIDOn() bool     { return TouchIDEnabled(s.pamDir) }

func (s *SudoManager) Hint() string {
	if s.TouchIDOn() {
		return "password or Touch ID"
	}
	return "password"
}

func (s *SudoManager) Valid() bool {
	return exec.Command("sudo", "-n", "true").Run() == nil
}

// Prime asks for sudo once before launching the DAG (when needed and on a TTY),
// and starts a context-bound keepalive goroutine.
func (s *SudoManager) Prime(ctx context.Context, out io.Writer) {
	if !s.isTTY {
		return
	}
	if !s.Valid() {
		s.mu.Lock()
		s.asked = true
		s.promptCount++
		s.mu.Unlock()

		prefix := "🔑 "
		if s.ascii {
			prefix = "[sudo] "
		}
		_, _ = fmt.Fprintf(out, "%smacup needs your admin %s once (for cask/App Store updates):\n", prefix, s.Hint())
		cmd := exec.CommandContext(ctx, "sudo", "-v")
		cmd.Stdin = os.Stdin
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			_, _ = fmt.Fprintf(out, "No password given; steps needing sudo may fail.\n")
		}
	}
	s.startKeepalive(ctx)
}

func (s *SudoManager) startKeepalive(parent context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.keepaliveStop != nil || !s.Valid() {
		return
	}
	kctx, cancel := context.WithCancel(parent)
	s.keepaliveStop = cancel
	go func() {
		ticker := time.NewTicker(45 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-kctx.Done():
				return
			case <-ticker.C:
				_ = exec.CommandContext(kctx, "sudo", "-n", "true").Run()
			}
		}
	}()
}

func (s *SudoManager) Stop() {
	s.mu.Lock()
	cancel := s.keepaliveStop
	s.keepaliveStop = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// WithTTY serializes interactive terminal access (e.g. a cask needing a password
// when the sudo ticket expired), pausing the Bubble Tea TUI cleanly if active.
func (s *SudoManager) WithTTY(fn func()) {
	s.ttyMu.Lock()
	defer s.ttyMu.Unlock()
	s.mu.Lock()
	pause := s.pauseTUI
	resume := s.resumeTUI
	s.mu.Unlock()
	if pause != nil {
		pause()
	}
	defer func() {
		if resume != nil {
			resume()
		}
	}()
	fn()
}

// RefreshIfNeeded renews an expired sudo ticket under the TTY mutex.
func (s *SudoManager) RefreshIfNeeded(ctx context.Context, out io.Writer) bool {
	if s.Valid() {
		return true
	}
	if !s.isTTY {
		return false
	}
	ok := false
	s.WithTTY(func() {
		if s.Valid() {
			ok = true
			return
		}
		s.mu.Lock()
		s.asked = true
		s.promptCount++
		s.mu.Unlock()

		prefix := "🔑 "
		if s.ascii {
			prefix = "[sudo] "
		}
		_, _ = fmt.Fprintf(out, "\n%ssudo ticket expired; enter your admin %s:\n", prefix, s.Hint())
		cmd := exec.CommandContext(ctx, "sudo", "-v")
		cmd.Stdin = os.Stdin
		cmd.Stdout = out
		cmd.Stderr = out
		if cmd.Run() == nil {
			ok = true
		}
	})
	if ok {
		s.startKeepalive(ctx)
	}
	return ok
}

func (s *SudoManager) RecordMaybeReasked(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maybeReasked = append(s.maybeReasked, name)
}

func (s *SudoManager) Stats() (asked bool, count int, maybe []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.asked, s.promptCount, append([]string(nil), s.maybeReasked...)
}
