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

// SudoAuthSentinel is the stderr prompt marker emitted by `sudo -S -p` when
// authentication falls through to password input inside the TUI.
const SudoAuthSentinel = "__MACUP_SUDO_PW__"

var (
	pamTidRe      = regexp.MustCompile(`(?m)^\s*auth\s+.*pam_tid\.so`)
	pamReattachRe = regexp.MustCompile(`(?m)^\s*auth\s+.*pam_reattach\.so`)
	sudoExecPath  = "/usr/bin/sudo"
)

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

func pamReattachEnabled(pamDir string) bool {
	if pamDir == "" {
		pamDir = "/etc/pam.d"
	}
	for _, name := range []string{"sudo_local", "sudo"} {
		data, err := os.ReadFile(filepath.Join(pamDir, name))
		if err == nil && pamReattachRe.Match(data) {
			return true
		}
	}
	return false
}

// InTUIAuthSession drives a single open-pipe `sudo -S -p "<sentinel>\n" -v`
// process so macOS Touch ID runs at most once and password retries stay on the
// same stdin pipe without spawning a second sudo or signalling setuid-root.
type InTUIAuthSession struct {
	Prompts <-chan int
	Done    <-chan error
	Submit  func(pw []byte) error
	Close   func()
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
	ttySem           chan struct{}
	sudoPath         string
	asked            bool
	declined         bool // the user was asked this run and gave no password
	promptCount      int
	maybeReasked     []string
	holding          bool // a warm ticket is in use for this run; Stop revokes it
	keepaliveStop    context.CancelFunc
	keepaliveGen     uint64
	pauseTUI         func()
	resumeTUI        func()
	onDeclineTouchID func()
	inTUIAuth        func(ctx context.Context, reason string) bool
	tuiClosed        <-chan struct{}
	authSeq          uint64
}

// SetOnDeclineTouchID registers a callback fired if the user explicitly declines
// enabling Touch ID during sudo priming (so config can persist prefer_touchid = false).
func (s *SudoManager) SetOnDeclineTouchID(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onDeclineTouchID = fn
}

// SetExecPathForTesting overrides the sudo binary path for this SudoManager instance in tests.
func (s *SudoManager) SetExecPathForTesting(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sudoPath = path
}

func (s *SudoManager) sudoBinLocked() string {
	if s.sudoPath != "" {
		return s.sudoPath
	}
	return sudoExecPath
}

func (s *SudoManager) sudoBin() string {
	s.mu.Lock()
	p := s.sudoBinLocked()
	s.mu.Unlock()
	return p
}

func (s *SudoManager) ttyChan() chan struct{} {
	s.mu.Lock()
	if s.ttySem == nil {
		s.ttySem = make(chan struct{}, 1)
	}
	ch := s.ttySem
	s.mu.Unlock()
	return ch
}

func (s *SudoManager) acquireTTYCtx(ctx context.Context, closed <-chan struct{}) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	select {
	case <-closed:
		return false
	default:
	}
	sem := s.ttyChan()
	var ctxDone <-chan struct{}
	if ctx != nil {
		ctxDone = ctx.Done()
	}
	select {
	case sem <- struct{}{}:
		if ctx != nil && ctx.Err() != nil {
			<-sem
			return false
		}
		select {
		case <-closed:
			<-sem
			return false
		default:
		}
		return true
	case <-ctxDone:
		return false
	case <-closed:
		return false
	}
}

func (s *SudoManager) releaseTTY() {
	<-s.ttyChan()
}

func NewSudoManager(pamDir string, brewSudoReset, preferTouchID, ascii bool) *SudoManager {
	return &SudoManager{
		pamDir:        pamDir,
		brewSudoReset: brewSudoReset,
		preferTouchID: preferTouchID,
		isTTY:         term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())),
		ascii:         ascii,
		ttySem:        make(chan struct{}, 1),
	}
}

func (s *SudoManager) SetTUIHooks(pause, resume func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pauseTUI = pause
	s.resumeTUI = resume
}

// SetInTUIAuth routes mid-run sudo refreshes through an in-TUI auth callback
// instead of pausing the TUI or reading /dev/tty.
func (s *SudoManager) SetInTUIAuth(tuiClosed <-chan struct{}, fn func(ctx context.Context, reason string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tuiClosed = tuiClosed
	s.inTUIAuth = fn
	s.authSeq++
}

// InTUIMode reports whether an in-TUI authentication handler is active.
func (s *SudoManager) InTUIMode() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inTUIAuth != nil
}

func (s *SudoManager) IsTTY() bool         { return s.isTTY }
func (s *SudoManager) BrewSudoReset() bool { return s.brewSudoReset }
func (s *SudoManager) TouchIDOn() bool     { return TouchIDEnabled(s.pamDir) }

// IsLocalTouchIDReady reports whether local Aqua Touch ID authentication is usable
// (pam_tid.so enabled, non-SSH session, and either outside tmux/screen or pam_reattach.so enabled).
func (s *SudoManager) IsLocalTouchIDReady() bool {
	if !s.TouchIDOn() || !s.isLocalSession() {
		return false
	}
	if os.Getenv("TMUX") == "" && os.Getenv("STY") == "" {
		return true
	}
	return pamReattachEnabled(s.pamDir)
}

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

// ValidCtx checks whether a cached sudo ticket is currently warm, bounded by a 2s ceiling.
func (s *SudoManager) ValidCtx(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	vctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return exec.CommandContext(vctx, s.sudoBin(), "-n", "true").Run() == nil
}

func (s *SudoManager) Valid() bool {
	return s.ValidCtx(context.Background())
}

// StartInTUIAuth spawns a single open-pipe `sudo -S -p "<SudoAuthSentinel>\n" -v`
// process inheriting the Aqua GUI session (no Setsid). Touch ID succeeds with exit 0
// and zero Prompts; password fallback emits 1..N on Prompts and accepts credentials
// via Submit (which zeroes pw in defer). Close delivers clean EOF without kill(2).
func (s *SudoManager) StartInTUIAuth(ctx context.Context) (*InTUIAuthSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.asked = true
	s.promptCount++
	s.mu.Unlock()

	cmd := exec.Command(s.sudoBin(), "-S", "-p", SudoAuthSentinel+"\n", "-v")
	cmd.Stdout = io.Discard
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		return nil, err
	}

	promptsCh := make(chan int, 8)
	doneCh := make(chan error, 1)
	closedCh := make(chan struct{})
	stderrDone := make(chan struct{})
	waitDone := make(chan struct{})

	var (
		stdinMu     sync.Mutex
		stdinClosed bool
		closeOnce   sync.Once
	)

	closeStdin := func() {
		closeOnce.Do(func() {
			close(closedCh)
			stdinMu.Lock()
			stdinClosed = true
			_ = stdinPipe.Close()
			stdinMu.Unlock()
		})
	}

	submit := func(pw []byte) error {
		defer clear(pw)
		stdinMu.Lock()
		defer stdinMu.Unlock()
		if stdinClosed {
			return io.ErrClosedPipe
		}
		line := make([]byte, len(pw)+1)
		defer clear(line)
		copy(line, pw)
		line[len(pw)] = '\n'
		_, err := stdinPipe.Write(line)
		return err
	}

	go func() {
		defer close(stderrDone)
		defer close(promptsCh)
		buf := make([]byte, 4096)
		var pending string
		attempt := 0
		for {
			n, rerr := stderrPipe.Read(buf)
			if n > 0 {
				pending += string(buf[:n])
				for {
					idx := strings.Index(pending, SudoAuthSentinel)
					if idx < 0 {
						keep := len(SudoAuthSentinel) - 1
						if len(pending) > keep {
							pending = pending[len(pending)-keep:]
						}
						break
					}
					pending = pending[idx+len(SudoAuthSentinel):]
					attempt++
					select {
					case promptsCh <- attempt:
					case <-closedCh:
					}
				}
			}
			if rerr != nil {
				return
			}
		}
	}()

	go func() {
		select {
		case <-ctx.Done():
			closeStdin()
		case <-waitDone:
		}
	}()

	go func() {
		defer close(waitDone)
		defer close(doneCh)
		<-stderrDone
		werr := cmd.Wait()
		closeStdin()
		doneCh <- werr
	}()

	return &InTUIAuthSession{
		Prompts: promptsCh,
		Done:    doneCh,
		Submit:  submit,
		Close:   closeStdin,
	}, nil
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
		cmd := exec.CommandContext(ctx, s.sudoBin(), "-v")
		cmd.Stdin = os.Stdin
		cmd.Stdout = out
		cmd.Stderr = out
		if err := cmd.Run(); err != nil {
			if ctx.Err() == nil {
				s.MarkDeclined()
			}
			_, _ = fmt.Fprintf(out, "No password given: what needs admin will be skipped.\n")
		} else if s.preferTouchID && !s.TouchIDOn() && s.isLocalSession() {
			if ok, _ := SupportsSudoLocal(); ok {
				// Sudo ticket is already warm — offer 1-key Touch ID setup so future runs default to Touch ID!
				// It edits /etc/pam.d, so only an explicit yes does it. Enter is a no; end
				// of input is no answer and saves nothing.
				_, _ = fmt.Fprintf(out, "Enable Touch ID as default for sudo (password as fallback)? [y/N] ")
				rd := bufio.NewReader(os.Stdin)
				ans, readErr := rd.ReadString('\n')
				ans = strings.TrimSpace(strings.ToLower(ans))
				if ans == "y" || ans == "yes" {
					if err := EnableTouchID(ctx, s.pamDir, out); err == nil {
						okMark := "✔"
						if s.ascii {
							okMark = "OK"
						}
						_, _ = fmt.Fprintf(out, "%s Touch ID enabled in /etc/pam.d/sudo_local (Touch ID first, password fallback).\n", okMark)
					} else {
						_, _ = fmt.Fprintf(out, "Couldn't enable Touch ID automatically (%v); run 'macup touchid --enable' later.\n", err)
					}
				} else if ans != "" || readErr == nil {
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

// StartKeepalive begins a context-bound sudo keepalive loop when a ticket is warm.
func (s *SudoManager) StartKeepalive(parent context.Context) {
	s.startKeepalive(parent)
}

func (s *SudoManager) startKeepalive(parent context.Context) {
	if parent == nil {
		parent = context.Background()
	}
	if !s.ValidCtx(parent) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holding = true
	if s.keepaliveStop != nil {
		return
	}
	kctx, cancel := context.WithCancel(parent)
	s.keepaliveGen++
	gen := s.keepaliveGen
	s.keepaliveStop = cancel
	bin := s.sudoBinLocked()
	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			if s.keepaliveGen == gen {
				s.keepaliveStop = nil
			}
			s.mu.Unlock()
		}()
		ticker := time.NewTicker(45 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-kctx.Done():
				return
			case <-ticker.C:
				vctx, vcancel := context.WithTimeout(kctx, 2*time.Second)
				_ = exec.CommandContext(vctx, bin, "-n", "true").Run()
				vcancel()
			}
		}
	}()
}

// Stop ends the keepalive and, if this manager held a sudo ticket, revokes it so
// nothing that runs after macup can reuse it. A ticket it never used is left alone.
func (s *SudoManager) Stop() {
	s.mu.Lock()
	cancel := s.keepaliveStop
	s.keepaliveStop = nil
	s.keepaliveGen++
	held := s.holding
	s.holding = false
	s.declined = false // the next run may ask again
	bin := s.sudoBinLocked()
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if held {
		kctx, kcancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer kcancel()
		_ = exec.CommandContext(kctx, bin, "-k").Run()
	}
}

// Holding reports whether this manager is keeping a sudo ticket for its run.
func (s *SudoManager) Holding() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holding
}

// WithTTY serializes interactive terminal access (e.g. a cask needing a password
// when the sudo ticket expired), pausing the Bubble Tea TUI cleanly if active.
func (s *SudoManager) WithTTY(fn func()) {
	sem := s.ttyChan()
	sem <- struct{}{}
	defer func() { <-sem }()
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

// RefreshIfNeeded renews an expired sudo ticket under the serialized TTY gate.
// When SetInTUIAuth is configured, refreshes route through the in-TUI callback
// with cancel-safe selection on ctx.Done() and tuiClosed instead of /dev/tty.
func (s *SudoManager) RefreshIfNeeded(ctx context.Context, out io.Writer) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if s.ValidCtx(ctx) {
		return true
	}
	if s.Declined() {
		return false
	}

	s.mu.Lock()
	inTUI := s.inTUIAuth
	tuiClosed := s.tuiClosed
	seq := s.authSeq
	s.mu.Unlock()

	if inTUI != nil {
		if !s.acquireTTYCtx(ctx, tuiClosed) {
			return false
		}
		defer s.releaseTTY()

		if s.ValidCtx(ctx) {
			return true
		}
		if s.Declined() {
			return false
		}

		s.mu.Lock()
		if s.authSeq != seq || s.inTUIAuth == nil {
			s.mu.Unlock()
			return false
		}
		inTUI = s.inTUIAuth
		tuiClosed = s.tuiClosed
		s.mu.Unlock()

		authCtx, cancelAuth := context.WithCancel(ctx)
		defer cancelAuth()
		if tuiClosed != nil {
			stopBridge := make(chan struct{})
			defer close(stopBridge)
			go func() {
				select {
				case <-tuiClosed:
					cancelAuth()
				case <-stopBridge:
				}
			}()
		}

		reason := "Sudo session expired — re-authenticate to continue"
		if s.neverAsked() {
			reason = "Administrator access is needed to continue"
		}
		ok := inTUI(authCtx, reason)
		if ok {
			s.startKeepalive(ctx)
		} else if authCtx.Err() == nil && !isClosedChan(tuiClosed) {
			s.MarkDeclined()
		}
		return ok
	}

	if !s.isTTY {
		return false
	}
	ok := false
	s.WithTTY(func() {
		if s.ValidCtx(ctx) {
			ok = true
			return
		}
		first := s.neverAsked()
		s.mu.Lock()
		s.asked = true
		s.promptCount++
		s.mu.Unlock()

		prefix := "⌘ "
		if s.ascii {
			prefix = "[sudo] "
		}
		dash := "—"
		if s.ascii {
			dash = "-"
		}
		lead := "Sudo session expired"
		if first {
			lead = "Administrator access is needed"
		}
		_, _ = fmt.Fprintf(out, "\n%s%s %s enter your admin %s:\n", prefix, lead, dash, s.Hint())
		cmd := exec.CommandContext(ctx, s.sudoBin(), "-v")
		cmd.Stdin = os.Stdin
		cmd.Stdout = out
		cmd.Stderr = out
		if cmd.Run() == nil {
			ok = true
		} else if ctx.Err() == nil {
			s.MarkDeclined()
		}
	})
	if ok {
		s.startKeepalive(ctx)
	}
	return ok
}

func (s *SudoManager) neverAsked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.asked && !s.holding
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

// Declined reports that the password prompt was answered without a password.
// macup does not ask again until Stop ends the run.
func (s *SudoManager) Declined() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.declined
}

// MarkDeclined records a refused prompt.
func (s *SudoManager) MarkDeclined() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.declined = true
}

// isClosedChan reports whether ch has been closed; a nil channel has not.
func isClosedChan(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
