package runner

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// TouchIDCmd safely enables pam_tid.so in /etc/pam.d/sudo_local atomically with 0444 root:wheel
// permissions (using Apple's template when creating the file, or appending without clobbering
// existing entries like pam_reattach.so).
const TouchIDCmd = `/usr/bin/sudo /bin/sh -c 'set -e; dst=/etc/pam.d/sudo_local; [ ! -L "$dst" ]; tmp=$(/usr/bin/mktemp /etc/pam.d/.sudo_local.tmp.XXXXXX); trap "/bin/rm -f \"$tmp\"" EXIT; if [ ! -f "$dst" ] && [ -f /etc/pam.d/sudo_local.template ]; then /usr/bin/sed "s/^#auth/auth/" /etc/pam.d/sudo_local.template > "$tmp"; else if [ -f "$dst" ]; then /bin/cat "$dst" > "$tmp"; fi; if ! /usr/bin/grep -Eq "^[[:space:]]*auth[[:space:]]+.*pam_tid\.so" "$tmp"; then printf "\nauth       sufficient     pam_tid.so\n" >> "$tmp"; fi; fi; /bin/chmod 0444 "$tmp"; /usr/sbin/chown root:wheel "$tmp"; /bin/mv -f "$tmp" "$dst"; trap - EXIT'`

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
	preferTouchID bool
	isTTY         bool
	ascii         bool

	mu               sync.Mutex
	ttyMu            sync.Mutex
	asked            bool
	promptCount      int
	maybeReasked     []string
	keepaliveStop    context.CancelFunc
	pauseTUI         func()
	resumeTUI        func()
	onDeclineTouchID func()
}

// SetOnDeclineTouchID registers a callback fired if the user explicitly declines
// enabling Touch ID during sudo priming (so config can persist prefer_touchid = false).
func (s *SudoManager) SetOnDeclineTouchID(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onDeclineTouchID = fn
}

func NewSudoManager(pamDir string, brewSudoReset, preferTouchID, ascii bool) *SudoManager {
	return &SudoManager{
		pamDir:        pamDir,
		brewSudoReset: brewSudoReset,
		preferTouchID: preferTouchID,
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
		return "Touch ID (or password fallback)"
	}
	return "password"
}

func (s *SudoManager) isLocalSession() bool {
	return os.Getenv("SSH_CONNECTION") == "" && os.Getenv("SSH_TTY") == ""
}

// MacOSMajorVersion parses the leading major version integer from `sw_vers -productVersion` (e.g. "14.6.1" -> 14).
func MacOSMajorVersion(ver string) int {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		return 0
	}
	head, _, _ := strings.Cut(ver, ".")
	n, err := strconv.Atoi(head)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// SupportsSudoLocal returns true on macOS 14 Sonoma and newer where /etc/pam.d/sudo_local is supported.
func SupportsSudoLocal() (bool, string) {
	out, err := exec.Command("/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return true, ""
	}
	ver := strings.TrimSpace(string(out))
	maj := MacOSMajorVersion(ver)
	if maj > 0 && maj < 14 {
		return false, ver
	}
	return true, ver
}

var commentedPamTidRe = regexp.MustCompile(`(?m)^#\s*(auth\s+.*pam_tid\.so.*)$`)

// BuildSudoLocalContent constructs the updated sudo_local PAM content without losing existing lines.
func BuildSudoLocalContent(existing, template []byte) []byte {
	var src string
	if len(existing) > 0 {
		src = string(existing)
	} else if len(template) > 0 {
		src = string(template)
	}
	if pamTidRe.MatchString(src) {
		return []byte(src)
	}
	if commentedPamTidRe.MatchString(src) {
		out := commentedPamTidRe.ReplaceAllString(src, "$1")
		if !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		return []byte(out)
	}
	if src != "" && !strings.HasSuffix(src, "\n") {
		src += "\n"
	}
	return []byte(src + "auth       sufficient     pam_tid.so\n")
}

// EnableTouchID configures <pamDir>/sudo_local atomically so macOS sudo uses Touch ID first
// and automatically falls back to password as the second option.
func EnableTouchID(ctx context.Context, pamDir string, out io.Writer) error {
	if pamDir == "" {
		pamDir = "/etc/pam.d"
	}
	if TouchIDEnabled(pamDir) {
		return nil
	}
	isSystem := filepath.Clean(pamDir) == "/etc/pam.d"
	if isSystem {
		if ok, ver := SupportsSudoLocal(); !ok {
			return fmt.Errorf("/etc/pam.d/sudo_local requires macOS 14 Sonoma or later (detected macOS %s)", ver)
		}
	}
	dst := filepath.Join(pamDir, "sudo_local")
	if info, err := os.Lstat(dst); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to modify symlink %s", dst)
	}
	existing, _ := os.ReadFile(dst)
	tmpl, _ := os.ReadFile(filepath.Join(pamDir, "sudo_local.template"))
	content := BuildSudoLocalContent(existing, tmpl)

	if !isSystem {
		// Custom test pamDir: write atomically without invoking host root sudo.
		tmp, err := os.CreateTemp(pamDir, ".sudo_local.tmp-*")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		if _, err := tmp.Write(content); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return err
		}
		_ = tmp.Chmod(0o444)
		_ = tmp.Sync()
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
		if err := os.Rename(tmpName, dst); err != nil {
			_ = os.Remove(tmpName)
			return err
		}
	} else {
		// Atomic root write via /usr/bin/sudo with 0444 root:wheel and symlink rejection.
		const script = `set -e; dst="$1"; [ ! -L "$dst" ]; tmp=$(/usr/bin/mktemp /etc/pam.d/.sudo_local.tmp.XXXXXX); trap '/bin/rm -f "$tmp"' EXIT; /bin/cat > "$tmp"; /bin/chmod 0444 "$tmp"; /usr/sbin/chown root:wheel "$tmp"; /bin/mv -f "$tmp" "$dst"; trap - EXIT`
		cmd := exec.CommandContext(ctx, "/usr/bin/sudo", "/bin/sh", "-c", script, "_", dst)
		cmd.Stdin = strings.NewReader(string(content))
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	if !TouchIDEnabled(pamDir) {
		return fmt.Errorf("pam_tid.so was not detected in %s/sudo_local after write", pamDir)
	}
	return nil
}

// BuildDisabledSudoLocalContent comments out active pam_tid.so entries from sudo_local.
// If no other active PAM directives remain in the file, removeFile is true so callers can
// cleanly remove a Touch ID-only sudo_local file without leaving stale artifacts behind.
func BuildDisabledSudoLocalContent(existing []byte) (content []byte, removeFile bool) {
	lines := strings.Split(strings.TrimSuffix(string(existing), "\n"), "\n")
	out := make([]string, 0, len(lines))
	otherActive := false
	for _, line := range lines {
		if pamTidRe.MatchString(line) {
			out = append(out, "# "+strings.TrimLeft(line, " \t"))
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			otherActive = true
		}
		out = append(out, line)
	}
	if !otherActive {
		return nil, true
	}
	return []byte(strings.Join(out, "\n") + "\n"), false
}

// DisableTouchID safely reverts pam_tid.so from <pamDir>/sudo_local without modifying Apple's
// /etc/pam.d/sudo or clobbering unrelated custom entries (such as pam_reattach.so).
func DisableTouchID(ctx context.Context, pamDir string, out io.Writer) error {
	if pamDir == "" {
		pamDir = "/etc/pam.d"
	}
	dst := filepath.Join(pamDir, "sudo_local")
	if info, err := os.Lstat(dst); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing to modify symlink %s", dst)
	}
	existing, err := os.ReadFile(dst)
	if err != nil {
		if os.IsNotExist(err) {
			if TouchIDEnabled(pamDir) {
				return fmt.Errorf("pam_tid.so is configured in %s/sudo (not sudo_local); edit %s/sudo manually", pamDir, pamDir)
			}
			return nil
		}
		return err
	}
	if !pamTidRe.Match(existing) {
		if TouchIDEnabled(pamDir) {
			return fmt.Errorf("pam_tid.so is configured in %s/sudo (not sudo_local); edit %s/sudo manually", pamDir, pamDir)
		}
		return nil
	}

	content, removeFile := BuildDisabledSudoLocalContent(existing)
	isSystem := filepath.Clean(pamDir) == "/etc/pam.d"
	if !isSystem {
		if removeFile {
			if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
				return err
			}
		} else {
			tmp, err := os.CreateTemp(pamDir, ".sudo_local.tmp-*")
			if err != nil {
				return err
			}
			tmpName := tmp.Name()
			if _, err := tmp.Write(content); err != nil {
				_ = tmp.Close()
				_ = os.Remove(tmpName)
				return err
			}
			_ = tmp.Chmod(0o444)
			_ = tmp.Sync()
			if err := tmp.Close(); err != nil {
				_ = os.Remove(tmpName)
				return err
			}
			if err := os.Rename(tmpName, dst); err != nil {
				_ = os.Remove(tmpName)
				return err
			}
		}
	} else if removeFile {
		const rmScript = `set -e; dst="$1"; [ ! -L "$dst" ]; /bin/rm -f -- "$dst"`
		cmd := exec.CommandContext(ctx, "/usr/bin/sudo", "/bin/sh", "-c", rmScript, "_", dst)
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			return err
		}
	} else {
		const writeScript = `set -e; dst="$1"; [ ! -L "$dst" ]; tmp=$(/usr/bin/mktemp /etc/pam.d/.sudo_local.tmp.XXXXXX); trap '/bin/rm -f "$tmp"' EXIT; /bin/cat > "$tmp"; /bin/chmod 0444 "$tmp"; /usr/sbin/chown root:wheel "$tmp"; /bin/mv -f "$tmp" "$dst"; trap - EXIT`
		cmd := exec.CommandContext(ctx, "/usr/bin/sudo", "/bin/sh", "-c", writeScript, "_", dst)
		cmd.Stdin = strings.NewReader(string(content))
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			return err
		}
	}
	if TouchIDEnabled(pamDir) {
		return fmt.Errorf("pam_tid.so is still active in %s (check %s/sudo)", pamDir, pamDir)
	}
	return nil
}

func (s *SudoManager) Valid() bool {
	return exec.Command("/usr/bin/sudo", "-n", "true").Run() == nil
}

// Prime asks for sudo once before launching the DAG (when needed and on a TTY),
// prefers Touch ID when configured (with automatic password fallback), offers
// one-key Touch ID setup if prefer_touchid is enabled and Touch ID isn't on yet,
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

		prefix := "⌘ "
		if s.ascii {
			prefix = "[sudo] "
		}
		if s.TouchIDOn() {
			dash := "—"
			if s.ascii {
				dash = "-"
			}
			_, _ = fmt.Fprintf(out, "%smacup needs admin auth once %s Touch ID (or enter password as fallback):\n", prefix, dash)
		} else {
			_, _ = fmt.Fprintf(out, "%smacup needs your admin password once (for cask/App Store updates):\n", prefix)
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/sudo", "-v")
		cmd.Stdin = os.Stdin
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			_, _ = fmt.Fprintf(out, "No auth given; steps needing sudo may fail.\n")
		} else if s.preferTouchID && !s.TouchIDOn() && s.isLocalSession() {
			if ok, _ := SupportsSudoLocal(); ok {
				// Sudo ticket is already warm — offer 1-key Touch ID setup so future runs default to Touch ID!
				_, _ = fmt.Fprintf(out, "Enable Touch ID as default for sudo (password as fallback)? [Y/n] ")
				rd := bufio.NewReader(os.Stdin)
				ans, _ := rd.ReadString('\n')
				ans = strings.TrimSpace(strings.ToLower(ans))
				if ans == "" || ans == "y" || ans == "yes" {
					if err := EnableTouchID(ctx, s.pamDir, out); err == nil {
						okMark := "✔"
						if s.ascii {
							okMark = "OK"
						}
						_, _ = fmt.Fprintf(out, "%s Touch ID enabled in /etc/pam.d/sudo_local (Touch ID first, password fallback).\n", okMark)
					} else {
						_, _ = fmt.Fprintf(out, "Couldn't enable Touch ID automatically (%v); run 'macup touchid --enable' later.\n", err)
					}
				} else {
					s.mu.Lock()
					cb := s.onDeclineTouchID
					s.mu.Unlock()
					if cb != nil {
						cb()
					}
				}
			}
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
				_ = exec.CommandContext(kctx, "/usr/bin/sudo", "-n", "true").Run()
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

		prefix := "⌘ "
		if s.ascii {
			prefix = "[sudo] "
		}
		_, _ = fmt.Fprintf(out, "\n%ssudo ticket expired; enter your admin %s:\n", prefix, s.Hint())
		cmd := exec.CommandContext(ctx, "/usr/bin/sudo", "-v")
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
