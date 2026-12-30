package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// CmdSpec describes a command execution.
type CmdSpec struct {
	Name            string
	Args            []string
	Dir             string
	Env             []string          // extra KEY=VAL entries appended to base env
	RemoveEnv       []string          // env keys to strip
	Timeout         time.Duration     // 0 = rely on ctx only
	StallTimeout    time.Duration     // 0 = disabled; kills silent hung non-TTY processes (always off when AttachTTY)
	DisableStall    bool              // true = suppress automatic StallTimeout injection for silent installers/compilers
	Stdin           io.Reader         // nil = /dev/null
	OnLine          func(line string) // called concurrently-safe for each output line
	AttachTTY       bool              // bind stdin/stdout/stderr to controlling tty when needed
	SeparateStreams bool              // true = capture raw Stdout (4 MiB) & Stderr (1 MiB) separately without bufio.Scanner line caps
}

// Result is the outcome of a command invocation.
type Result struct {
	Output   string
	Stdout   string
	Stderr   string
	ExitCode int
	TimedOut bool
	Stalled  bool
	Err      error
}

// Runner abstracts command execution so providers are cleanly unit-testable.
type Runner interface {
	Run(ctx context.Context, spec CmdSpec) Result
	LookPath(file string) (string, error)
	BaseEnv() []string
}

type lookCacheEntry struct {
	path string
	err  error
}

// ExecRunner executes real OS subprocesses with process-group isolation (Setpgid),
// clean cancellation (SIGTERM -> SIGKILL to -pgid), and streaming line callbacks.
type ExecRunner struct {
	mu            sync.RWMutex
	baseEnv       []string
	hasBasePath   bool
	basePathVal   string
	cachedPathVal string
	pathDirs      []string
	lookCache     map[string]lookCacheEntry
}

func NewExecRunner(baseEnv []string) *ExecRunner {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	r := &ExecRunner{}
	r.SetBaseEnv(baseEnv)
	return r
}

func (r *ExecRunner) SetBaseEnv(env []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.baseEnv = append([]string(nil), env...)
	r.basePathVal, r.hasBasePath = envLookup(r.baseEnv, "PATH")
	r.cachedPathVal = ""
	r.pathDirs = nil
	r.lookCache = nil
	if r.hasBasePath {
		r.cachedPathVal = r.basePathVal
		r.pathDirs = parseAbsPathDirs(r.basePathVal)
		r.lookCache = make(map[string]lookCacheEntry)
	}
}

func (r *ExecRunner) BaseEnv() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.baseEnv...)
}

func (r *ExecRunner) currentPathLocked() string {
	if r.hasBasePath {
		return r.basePathVal
	}
	return os.Getenv("PATH")
}

func (r *ExecRunner) LookPath(file string) (string, error) {
	if file == "" {
		return "", exec.ErrNotFound
	}
	if strings.Contains(file, "/") {
		if !filepath.IsAbs(file) {
			return "", exec.ErrNotFound
		}
		if info, err := os.Stat(file); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return file, nil
		}
		return "", exec.ErrNotFound
	}

	var dirs []string
	r.mu.RLock()
	pathVal := r.currentPathLocked()
	if r.lookCache != nil && r.cachedPathVal == pathVal {
		if entry, ok := r.lookCache[file]; ok {
			r.mu.RUnlock()
			return entry.path, entry.err
		}
		dirs = r.pathDirs
		r.mu.RUnlock()
	} else {
		r.mu.RUnlock()
		r.mu.Lock()
		pathVal = r.currentPathLocked()
		if r.lookCache == nil || r.cachedPathVal != pathVal {
			r.cachedPathVal = pathVal
			r.pathDirs = parseAbsPathDirs(pathVal)
			r.lookCache = make(map[string]lookCacheEntry)
		}
		if entry, ok := r.lookCache[file]; ok {
			r.mu.Unlock()
			return entry.path, entry.err
		}
		dirs = r.pathDirs
		r.mu.Unlock()
	}

	p, err := lookPathInDirs(file, dirs)
	r.mu.Lock()
	if r.lookCache != nil && r.cachedPathVal == pathVal {
		r.lookCache[file] = lookCacheEntry{path: p, err: err}
	}
	r.mu.Unlock()
	return p, err
}

func (r *ExecRunner) Run(ctx context.Context, spec CmdSpec) Result {
	runCtx := ctx
	var cancel context.CancelFunc
	if spec.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
		defer cancel()
	}

	cmdPath := spec.Name
	if !strings.Contains(cmdPath, "/") {
		if resolved, err := r.LookPath(cmdPath); err == nil {
			cmdPath = resolved
		}
	}

	cmd := exec.Command(cmdPath, spec.Args...)
	cmd.Dir = spec.Dir
	cmd.Env = mergeEnv(r.BaseEnv(), spec.Env, spec.RemoveEnv)
	cmd.WaitDelay = 2 * time.Second
	if spec.Stdin != nil {
		cmd.Stdin = spec.Stdin
	} else {
		cmd.Stdin = nil // os/exec connects to /dev/null
	}

	// Put child in its own process group unless attaching interactively to TTY.
	if !spec.AttachTTY {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}

	const (
		maxCapturedBytes = 4 * 1024 * 1024
		maxStderrBytes   = 1 * 1024 * 1024
	)

	if spec.SeparateStreams {
		return runSeparateStreams(runCtx, cmd, spec, maxCapturedBytes, maxStderrBytes)
	}

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return Result{ExitCode: 127, Err: err}
	}

	// Watch context cancellation/timeout AND optional output-stall timeout (strictly disabled when AttachTTY).
	doneCh := make(chan struct{})
	watchDone := make(chan struct{})
	stallReset := make(chan struct{}, 1)
	timedOut := false
	stalled := false
	var watchMu sync.Mutex
	useStall := spec.StallTimeout > 0 && !spec.AttachTTY && !spec.DisableStall
	go func() {
		defer close(watchDone)
		var stallTimer *time.Timer
		var stallC <-chan time.Time
		if useStall {
			stallTimer = time.NewTimer(spec.StallTimeout)
			defer stallTimer.Stop()
			stallC = stallTimer.C
		}
		for {
			select {
			case <-doneCh:
				return
			case <-stallReset:
				if stallTimer != nil {
					if !stallTimer.Stop() {
						select {
						case <-stallTimer.C:
						default:
						}
					}
					stallTimer.Reset(spec.StallTimeout)
				}
			case <-stallC:
				watchMu.Lock()
				timedOut = true
				stalled = true
				watchMu.Unlock()
				killProcessGroup(cmd.Process.Pid, !spec.AttachTTY, doneCh)
				return
			case <-runCtx.Done():
				watchMu.Lock()
				if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
					timedOut = true
				}
				watchMu.Unlock()
				killProcessGroup(cmd.Process.Pid, !spec.AttachTTY, doneCh)
				return
			}
		}
	}()

	// Stream combined stdout+stderr line by line (splitting on \r or \n), capped at 4 MiB in memory.
	// Reset stall timer on any raw read bytes so progress output without newlines stays alive.
	// Buffer OnLine delivery so slow line handlers cannot stall os/exec's io.Copy past cmd.WaitDelay.
	var (
		lineCh     chan string
		onLineDone chan struct{}
	)
	if spec.OnLine != nil {
		lineCh = make(chan string, 4096)
		onLineDone = make(chan struct{})
		go func() {
			defer close(onLineDone)
			for line := range lineCh {
				spec.OnLine(line)
			}
		}()
	}

	var buf bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		if lineCh != nil {
			defer close(lineCh)
		}
		var src io.Reader = pr
		if useStall {
			src = &stallResetReader{r: pr, ch: stallReset}
		}
		sc := bufio.NewScanner(src)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		sc.Split(scanCRorLF)
		for sc.Scan() {
			line := sc.Text()
			if buf.Len() < maxCapturedBytes {
				remain := maxCapturedBytes - buf.Len()
				if len(line)+1 <= remain {
					buf.WriteString(line)
					buf.WriteByte('\n')
				} else if remain > 1 {
					buf.WriteString(line[:remain-1])
					buf.WriteByte('\n')
				}
			}
			if lineCh != nil {
				lineCh <- line
			}
		}
		if sc.Err() != nil {
			_, _ = io.Copy(io.Discard, src)
		}
	}()

	waitErr := cmd.Wait()
	close(doneCh)
	<-watchDone
	_ = pw.Close()
	<-readDone
	_ = pr.Close()
	if onLineDone != nil {
		<-onLineDone
	}

	watchMu.Lock()
	to := timedOut
	st := stalled
	watchMu.Unlock()

	code, waitErr := exitStatus(waitErr, to)
	return Result{
		Output:   buf.String(),
		ExitCode: code,
		TimedOut: to,
		Stalled:  st,
		Err:      waitErr,
	}
}

// cappedResetWriter captures raw bytes up to maxBytes while ALWAYS returning len(p), nil
// so os/exec pipe copy goroutines can never block or deadlock when a subprocess overflows.
type cappedResetWriter struct {
	mu       *sync.Mutex
	buf      bytes.Buffer
	combined *bytes.Buffer
	maxBytes int
	maxComb  int
	stallCh  chan struct{}
}

func (w *cappedResetWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if w.stallCh != nil {
		select {
		case w.stallCh <- struct{}{}:
		default:
		}
	}
	if w.buf.Len() < w.maxBytes {
		rem := w.maxBytes - w.buf.Len()
		if len(p) <= rem {
			_, _ = w.buf.Write(p)
		} else {
			_, _ = w.buf.Write(p[:rem])
		}
	}
	if w.combined != nil && w.mu != nil {
		w.mu.Lock()
		if w.combined.Len() < w.maxComb {
			rem := w.maxComb - w.combined.Len()
			if len(p) <= rem {
				_, _ = w.combined.Write(p)
			} else {
				_, _ = w.combined.Write(p[:rem])
			}
		}
		w.mu.Unlock()
	}
	return len(p), nil
}

func runSeparateStreams(runCtx context.Context, cmd *exec.Cmd, spec CmdSpec, maxStdout, maxStderr int) Result {
	stallReset := make(chan struct{}, 1)
	useStall := spec.StallTimeout > 0 && !spec.AttachTTY && !spec.DisableStall
	var stallCh chan struct{}
	if useStall {
		stallCh = stallReset
	}

	var combMu sync.Mutex
	var combined bytes.Buffer
	outW := &cappedResetWriter{mu: &combMu, combined: &combined, maxBytes: maxStdout, maxComb: maxStdout, stallCh: stallCh}
	errW := &cappedResetWriter{mu: &combMu, combined: &combined, maxBytes: maxStderr, maxComb: maxStdout, stallCh: stallCh}
	cmd.Stdout = outW
	cmd.Stderr = errW

	if err := cmd.Start(); err != nil {
		return Result{ExitCode: 127, Err: err}
	}

	doneCh := make(chan struct{})
	watchDone := make(chan struct{})
	timedOut := false
	stalled := false
	var watchMu sync.Mutex
	go func() {
		defer close(watchDone)
		var stallTimer *time.Timer
		var stallC <-chan time.Time
		if useStall {
			stallTimer = time.NewTimer(spec.StallTimeout)
			defer stallTimer.Stop()
			stallC = stallTimer.C
		}
		for {
			select {
			case <-doneCh:
				return
			case <-stallReset:
				if stallTimer != nil {
					if !stallTimer.Stop() {
						select {
						case <-stallTimer.C:
						default:
						}
					}
					stallTimer.Reset(spec.StallTimeout)
				}
			case <-stallC:
				watchMu.Lock()
				timedOut = true
				stalled = true
				watchMu.Unlock()
				killProcessGroup(cmd.Process.Pid, !spec.AttachTTY, doneCh)
				return
			case <-runCtx.Done():
				watchMu.Lock()
				if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
					timedOut = true
				}
				watchMu.Unlock()
				killProcessGroup(cmd.Process.Pid, !spec.AttachTTY, doneCh)
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	close(doneCh)
	<-watchDone

	watchMu.Lock()
	to := timedOut
	st := stalled
	watchMu.Unlock()

	code, waitErr := exitStatus(waitErr, to)
	return Result{
		Output:   combined.String(),
		Stdout:   outW.buf.String(),
		Stderr:   errW.buf.String(),
		ExitCode: code,
		TimedOut: to,
		Stalled:  st,
		Err:      waitErr,
	}
}

type stallResetReader struct {
	r  io.Reader
	ch chan<- struct{}
}

func (s *stallResetReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		select {
		case s.ch <- struct{}{}:
		default:
		}
	}
	return n, err
}

// exitStatus maps cmd.Wait's error to an exit code. ErrWaitDelay means the
// command succeeded but left a background process holding its pipes.
func exitStatus(waitErr error, timedOut bool) (int, error) {
	code := 0
	var exitErr *exec.ExitError
	switch {
	case errors.Is(waitErr, exec.ErrWaitDelay):
		waitErr = nil
	case errors.As(waitErr, &exitErr):
		code = exitErr.ExitCode()
	case waitErr != nil:
		code = 1
	}
	if timedOut {
		code = 124
	}
	return code, waitErr
}

// killProcessGroup asks the child (or its whole group) to stop and forces it
// after a grace period. A group can outlive its leader, so for a group the direct
// child exiting is not enough. doneCh closes once the child has been reaped.
func killProcessGroup(pid int, isGroup bool, doneCh <-chan struct{}) {
	target := pid
	if isGroup {
		target = -pid
	}
	_ = syscall.Kill(target, syscall.SIGTERM)
	grace := time.NewTimer(3 * time.Second)
	defer grace.Stop()
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	reaped := false
	for {
		select {
		case <-doneCh:
			if !isGroup {
				return
			}
			reaped, doneCh = true, nil
		case <-poll.C:
		case <-grace.C:
			_ = syscall.Kill(target, syscall.SIGKILL)
			return
		}
		if reaped && errors.Is(syscall.Kill(target, 0), syscall.ESRCH) {
			return
		}
	}
}

func scanCRorLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	lf := bytes.IndexByte(data, '\n')
	cr := bytes.IndexByte(data, '\r')
	if lf >= 0 && (cr < 0 || lf < cr) {
		return lf + 1, data[:lf], nil
	}
	if cr >= 0 {
		if cr+1 < len(data) && data[cr+1] == '\n' {
			return cr + 2, data[:cr], nil
		}
		return cr + 1, data[:cr], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func mergeEnv(base, add, remove []string) []string {
	rm := make(map[string]bool, len(remove))
	for _, k := range remove {
		rm[k] = true
	}
	addKeys := make(map[string]bool, len(add))
	for _, kv := range add {
		if k, _, ok := strings.Cut(kv, "="); ok {
			addKeys[k] = true
		}
	}
	out := make([]string, 0, len(base)+len(add))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || rm[k] || addKeys[k] {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, add...)
	return out
}

func envLookup(env []string, key string) (string, bool) {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return strings.TrimPrefix(env[i], prefix), true
		}
	}
	return "", false
}

func parseAbsPathDirs(pathVal string) []string {
	if pathVal == "" {
		return nil
	}
	parts := strings.Split(pathVal, ":")
	seen := make(map[string]struct{}, len(parts))
	dirs := make([]string, 0, len(parts))
	for _, dir := range parts {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cleaned := filepath.Clean(dir)
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		dirs = append(dirs, cleaned)
	}
	return dirs
}

func lookPathInDirs(file string, dirs []string) (string, error) {
	for _, dir := range dirs {
		full := filepath.Join(dir, file)
		if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return full, nil
		}
	}
	return "", exec.ErrNotFound
}

func isSafeOwnedDir(info os.FileInfo) bool {
	if info == nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return false
	}
	if info.Mode().Perm()&0o022 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

func tryCreateTempWorkDir(tmp string) string {
	if tmp == "" {
		return ""
	}
	cleanTmp := filepath.Clean(tmp)
	info, err := os.Lstat(cleanTmp)
	if err != nil || !isSafeOwnedDir(info) {
		return ""
	}
	d, err := os.MkdirTemp(cleanTmp, "macup-cwd-")
	if err != nil {
		return ""
	}
	if err := os.Chmod(d, 0o700); err != nil {
		_ = os.RemoveAll(d)
		return ""
	}
	di, err := os.Lstat(d)
	if err != nil || !isSafeOwnedDir(di) {
		_ = os.RemoveAll(d)
		return ""
	}
	return d
}

// PrepareNeutralWorkDir returns a clean, user-owned 0700 working directory so
// subprocesses (pip, npm, composer, bundler, etc.) never inherit project files
// from an arbitrary caller CWD.
func PrepareNeutralWorkDir(fallbackStateDir string) (dir string, cleanup func()) {
	noop := func() {}
	if d := tryCreateTempWorkDir(strings.TrimSpace(os.TempDir())); d != "" {
		return d, func() { _ = os.RemoveAll(d) }
	}
	if fallbackStateDir == "" {
		return "", noop
	}
	d := filepath.Join(filepath.Clean(fallbackStateDir), "cwd")
	if info, err := os.Lstat(d); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return "", noop
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", noop
	}
	if info, err := os.Lstat(d); err == nil && isSafeOwnedDir(info) {
		return d, noop
	}
	return "", noop
}

var noiseLineRe = regexp.MustCompile(`^[#=O\s-]*[0-9.]+%$|^#+$`)

// CleanActivityLine redacts secrets, strips all ANSI/CSI/OSC/DCS/C0/C1 control sequences,
// invalid UTF-8, Bidi/LineSep/BOM runes, and brew/check noise prefixes, bounding output to 160 runes.
func CleanActivityLine(s string) string {
	redacted := RedactSecrets(s)
	s = strings.ToValidUTF8(ansi.Strip(redacted), "")
	s = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || state.IsUnsafeBidiOrLineSep(r) {
			return -1
		}
		// Strip 4-byte emoji (supplementary plane) that break terminal cell width math.
		if r >= 0x1F000 {
			return -1
		}
		return r
	}, s)
	if s != redacted {
		// Re-run secret scrubbing if ANSI/control stripping unmasked adjacent token boundaries.
		s = RedactSecrets(s)
	}
	s = strings.TrimSpace(s)
	if s == "" || noiseLineRe.MatchString(s) {
		return ""
	}
	s = strings.TrimPrefix(s, "==> ")
	s = strings.TrimPrefix(s, "✔ ")
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > 160 {
		s = string(runes[:160])
	}
	return s
}

// ShellQuote wraps s in POSIX single quotes so $(...), `...`, and $VAR never expand.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}
