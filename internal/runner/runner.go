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

	"github.com/charmbracelet/x/ansi"
)

// CmdSpec describes a command execution.
type CmdSpec struct {
	Name         string
	Args         []string
	Dir          string
	Env          []string          // extra KEY=VAL entries appended to base env
	RemoveEnv    []string          // env keys to strip
	Timeout      time.Duration     // 0 = rely on ctx only
	StallTimeout time.Duration     // 0 = disabled; kills silent hung non-TTY processes (always off when AttachTTY)
	DisableStall bool              // true = suppress automatic StallTimeout injection for silent installers/compilers
	Stdin        io.Reader         // nil = /dev/null
	OnLine       func(line string) // called concurrently-safe for each output line
	AttachTTY    bool              // bind stdin/stdout/stderr to controlling tty when needed
}

// Result is the outcome of a command invocation.
type Result struct {
	Output   string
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

// ExecRunner executes real OS subprocesses with process-group isolation (Setpgid),
// clean cancellation (SIGTERM -> SIGKILL to -pgid), and streaming line callbacks.
type ExecRunner struct {
	mu      sync.RWMutex
	baseEnv []string
}

func NewExecRunner(baseEnv []string) *ExecRunner {
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	return &ExecRunner{baseEnv: baseEnv}
}

func (r *ExecRunner) SetBaseEnv(env []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.baseEnv = append([]string(nil), env...)
}

func (r *ExecRunner) BaseEnv() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]string(nil), r.baseEnv...)
}

func (r *ExecRunner) LookPath(file string) (string, error) {
	// Search PATH from baseEnv first so Homebrew/cargo/bun/local bins are respected.
	pathVal := envGet(r.BaseEnv(), "PATH")
	if pathVal != "" {
		if p, err := lookPathIn(file, pathVal); err == nil {
			return p, nil
		}
	}
	return exec.LookPath(file)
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
	useStall := spec.StallTimeout > 0 && !spec.AttachTTY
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
	const maxCapturedBytes = 4 * 1024 * 1024
	var buf bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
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
			if spec.OnLine != nil {
				spec.OnLine(line)
			}
		}
	}()

	waitErr := cmd.Wait()
	close(doneCh)
	<-watchDone
	_ = pw.Close()
	<-readDone
	_ = pr.Close()

	watchMu.Lock()
	to := timedOut
	st := stalled
	watchMu.Unlock()

	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 1
		}
	}
	if to {
		code = 124
	}
	return Result{
		Output:   buf.String(),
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

func killProcessGroup(pid int, isGroup bool, doneCh <-chan struct{}) {
	target := pid
	if isGroup {
		target = -pid
	}
	_ = syscall.Kill(target, syscall.SIGTERM)
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-doneCh:
		return
	case <-timer.C:
		_ = syscall.Kill(target, syscall.SIGKILL)
	}
}

func scanCRorLF(data []byte, atEOF bool) (advance int, token []byte, err error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	for i := 0; i < len(data); i++ {
		if data[i] == '\n' {
			return i + 1, data[:i], nil
		}
		if data[i] == '\r' {
			if i+1 < len(data) && data[i+1] == '\n' {
				return i + 2, data[:i], nil
			}
			return i + 1, data[:i], nil
		}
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

func envGet(env []string, key string) string {
	prefix := key + "="
	for i := len(env) - 1; i >= 0; i-- {
		if strings.HasPrefix(env[i], prefix) {
			return strings.TrimPrefix(env[i], prefix)
		}
	}
	return ""
}

func lookPathIn(file, pathVal string) (string, error) {
	for _, dir := range strings.Split(pathVal, ":") {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		full := filepath.Join(dir, file)
		if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return full, nil
		}
	}
	return "", exec.ErrNotFound
}

var (
	noiseLineRe = regexp.MustCompile(`^[#=O\s-]*[0-9.]+%$|^#+$`)
)

// CleanActivityLine strips all ANSI/CSI/OSC/DCS/C0/C1 control sequences and brew/check noise prefixes.
func CleanActivityLine(s string) string {
	s = ansi.Strip(s)
	s = strings.Map(func(r rune) rune {
		if r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		// Strip 4-byte emoji (supplementary plane) that break terminal cell width math.
		if r >= 0x1F000 {
			return -1
		}
		return r
	}, s)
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
