package state

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Store struct {
	StateDir      string
	LogDir        string
	RunsDir       string
	RunsKeep      int
	LogsKeep      int
	SnapshotsKeep int
}

// Operational snapshots are JSON objects. In particular, null must
// never decode as an empty set of rules or quarantine entries.
func readStateObject(path string, dst any) error {
	data, err := ReadSafeFile(filepath.Dir(path), filepath.Base(path), 8<<20)
	if err != nil {
		// Callers test for a missing file with os.IsNotExist, which does not unwrap.
		if os.IsNotExist(err) {
			return err
		}
		return &FileError{path, err}
	}
	if data = bytes.TrimSpace(data); len(data) == 0 || data[0] != '{' {
		return &FileError{path, errors.New("expected a JSON object")}
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return &FileError{path, err}
	}
	return nil
}

func NewStore(stateDir, logDir string, runsKeep, logsKeep int) *Store {
	if runsKeep <= 0 {
		runsKeep = 20
	}
	if logsKeep <= 0 {
		logsKeep = 15
	}
	return &Store{
		StateDir:      stateDir,
		LogDir:        logDir,
		RunsDir:       filepath.Join(stateDir, "runs"),
		RunsKeep:      runsKeep,
		LogsKeep:      logsKeep,
		SnapshotsKeep: 15,
	}
}

func (s *Store) LastJSONPath() string    { return filepath.Join(s.StateDir, "last-run.json") }
func (s *Store) LastSummaryPath() string { return filepath.Join(s.StateDir, "last-summary.txt") }
func (s *Store) LastFullPath() string    { return filepath.Join(s.StateDir, "last-run.txt") }
func (s *Store) LastMDPath() string      { return filepath.Join(s.StateDir, "last-report.md") }
func (s *Store) SnapshotPath() string    { return filepath.Join(s.StateDir, "snapshot.json") }
func (s *Store) SnapshotsDir() string    { return filepath.Join(s.StateDir, "snapshots") }
func (s *Store) PendingPath() string     { return filepath.Join(s.StateDir, "pending.json") }
func (s *Store) CacheDir() string        { return filepath.Join(s.StateDir, "cache") }
func (s *Store) FeedCachePath() string   { return filepath.Join(s.CacheDir(), "feeds.json") }
func (s *Store) BrewfilePath() string    { return filepath.Join(s.StateDir, "Brewfile") }
func (s *Store) LockPath() string        { return filepath.Join(s.StateDir, "macup.lock") }

// Lock represents a kernel flock(2)-backed single-instance run lock.
type Lock struct {
	file *os.File
}

// AcquireLock atomically acquires a non-blocking exclusive advisory lock via syscall.Flock.
// Because the kernel automatically releases flock on process exit or SIGKILL, there is zero
// TOCTOU race and zero need to shell out to `ps` or unlink live lock files.
func (s *Store) AcquireLock() (*Lock, error) {
	lp := s.LockPath()
	f, err := openStateFile(s.StateDir, filepath.Base(lp), os.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		defer f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			var data [32]byte
			if n, rerr := f.Read(data[:]); rerr == nil && n < len(data) {
				if pid, perr := strconv.Atoi(strings.TrimSpace(string(data[:n]))); perr == nil && pid > 0 {
					if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
						return nil, fmt.Errorf("a brew command left by an earlier macup run is still working; try again when it finishes (see: lsof '%s')", lp)
					}
					return nil, fmt.Errorf("macup is already running (pid %d). Wait for it, or stop it with: kill %d", pid, pid)
				}
			}
			return nil, fmt.Errorf("macup is already running (lock held: %s)", lp)
		}
		return nil, fmt.Errorf("could not acquire lock %s: %w", lp, err)
	}
	// Record current PID for human-readable contention messages.
	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	_ = f.Sync()
	held.add(f)
	return &Lock{file: f}, nil
}

// held are the run locks this process owns.
var held heldLocks

type heldLocks struct {
	mu    sync.Mutex
	files []*os.File
}

func (h *heldLocks) add(f *os.File) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files = append(h.files, f)
}

func (h *heldLocks) remove(f *os.File) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files = slices.DeleteFunc(h.files, func(x *os.File) bool { return x == f })
}

// HeldLockFiles returns the open files of the run locks held right now. A
// child that inherits one keeps the lock if this process dies, which is how an
// orphaned brew stays visible to the next run.
func HeldLockFiles() []*os.File {
	held.mu.Lock()
	defer held.mu.Unlock()
	return slices.Clone(held.files)
}

// HoldsRunLock reports whether this process holds this store's run lock, which
// anything that removes files another run may be using has to do.
func (s *Store) HoldsRunLock() bool {
	want, err := os.Stat(s.LockPath())
	if err != nil {
		return false
	}
	return slices.ContainsFunc(HeldLockFiles(), func(f *os.File) bool {
		got, err := f.Stat()
		return err == nil && os.SameFile(want, got)
	})
}

// Release releases the kernel flock and closes the descriptor without unlinking the inode.
func (l *Lock) Release() {
	if l == nil || l.file == nil {
		return
	}
	held.remove(l.file)
	_ = l.file.Truncate(0)
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}

const daemonLogPrefix = "macup-bg-"

// CreateLogFile creates a timestamped log file and prunes old logs + orphan .act/.vers files.
func (s *Store) CreateLogFile(ts time.Time) (*os.File, string, error) {
	return s.createLog("macup-", ts)
}

// CreateDaemonLogFile is CreateLogFile for a background pass. Those logs have
// their own limit, so frequent passes never push out the ones a person made.
func (s *Store) CreateDaemonLogFile(ts time.Time) (*os.File, string, error) {
	return s.createLog(daemonLogPrefix, ts)
}

func (s *Store) createLog(prefix string, ts time.Time) (*os.File, string, error) {
	name := prefix + ts.Format("20060102-150405") + ".log"
	path := filepath.Join(s.LogDir, name)
	f, err := openStateFile(s.LogDir, name, os.O_APPEND|os.O_WRONLY)
	if err != nil {
		return nil, "", err
	}
	s.pruneLogs()
	return f, path, nil
}

func (s *Store) pruneLogs() {
	entries, err := os.ReadDir(s.LogDir)
	if err != nil {
		return
	}
	// A log that a saved run points at lives as long as the run.
	referenced := make(map[string]bool)
	for _, rec := range s.LoadRecentRuns(0) {
		if rec.LogPath != "" {
			referenced[filepath.Base(rec.LogPath)] = true
		}
	}
	var logs, background []string
	for _, e := range entries {
		name := e.Name()
		// Clean up orphan v3 .act / .vers temp files left over from interrupted runs.
		if strings.HasSuffix(name, ".log.act") || strings.HasSuffix(name, ".log.vers") {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
				_ = os.Remove(filepath.Join(s.LogDir, name))
			}
			continue
		}
		switch {
		case !strings.HasSuffix(name, ".log"):
		case strings.HasPrefix(name, daemonLogPrefix):
			background = append(background, name)
		case strings.HasPrefix(name, "macup-"):
			logs = append(logs, name)
		}
	}
	for _, group := range [][]string{logs, background} {
		sort.Sort(sort.Reverse(sort.StringSlice(group)))
		for i := s.LogsKeep; i < len(group); i++ {
			if !referenced[group[i]] {
				_ = os.Remove(filepath.Join(s.LogDir, group[i]))
			}
		}
	}
}

// SaveRun atomically persists the RunRecord and its rendered reports.
func (s *Store) SaveRun(rec *RunRecord, summaryASCII, fullASCII, markdown string) error {
	if err := os.MkdirAll(s.RunsDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	base := fmt.Sprintf("macup-%s.json", rec.Start.Format("20060102-150405"))
	runFile := filepath.Join(s.RunsDir, base)
	if err := WriteAtomic(runFile, data, 0o600); err != nil {
		return err
	}
	if err := WriteAtomic(s.LastJSONPath(), data, 0o600); err != nil {
		return err
	}
	if summaryASCII != "" {
		_ = WriteAtomic(s.LastSummaryPath(), []byte(summaryASCII), 0o600)
	}
	if fullASCII != "" {
		_ = WriteAtomic(s.LastFullPath(), []byte(fullASCII), 0o600)
	}
	if markdown != "" {
		_ = WriteAtomic(s.LastMDPath(), []byte(markdown), 0o600)
	}
	s.pruneRuns()
	return nil
}

func (s *Store) pruneRuns() {
	if s.RunsKeep <= 0 {
		return
	}
	files := s.ListRunFiles()
	for i := s.RunsKeep; i < len(files); i++ {
		_ = os.Remove(files[i])
	}
}

// ListRunFiles returns saved v4+ JSON run paths newest-first.
func (s *Store) ListRunFiles() []string {
	entries, err := os.ReadDir(s.RunsDir)
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "macup-") && strings.HasSuffix(e.Name(), ".json") {
			files = append(files, filepath.Join(s.RunsDir, e.Name()))
		}
	}
	sortNewestFirst(files, "start")
	return files
}

// LoadRun loads the Nth newest run (1 = latest).
func (s *Store) LoadRun(n int) (*RunRecord, error) {
	if n <= 1 {
		if rec, err := loadRunJSON(s.LastJSONPath()); err == nil {
			return rec, nil
		}
	}
	files := s.ListRunFiles()
	if n < 1 || n > len(files) {
		return nil, os.ErrNotExist
	}
	return loadRunJSON(files[n-1])
}

// LoadRecentRuns loads up to limit newest valid runs (newest-first).
// If limit <= 0, loads all retained runs.
func (s *Store) LoadRecentRuns(limit int) []*RunRecord {
	files := s.ListRunFiles()
	if limit > 0 && len(files) > limit {
		files = files[:limit]
	}
	out := make([]*RunRecord, 0, len(files))
	for _, f := range files {
		if rec, err := loadRunJSON(f); err == nil {
			out = append(out, rec)
		}
	}
	return out
}

func loadRunJSON(path string) (*RunRecord, error) {
	data, err := ReadSafeFile(filepath.Dir(path), filepath.Base(path), 64<<20)
	if err != nil {
		return nil, err
	}
	var rec RunRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, err
	}
	if rec.Version == "" || rec.Start.IsZero() {
		return nil, fmt.Errorf("not a valid macup run record")
	}
	return &rec, nil
}

// defaultStepPriors provides cold-start duration estimates (seconds) before local history exists
// so critical-path b-level DAG scheduling prioritizes heavy steps from Day 1.
var defaultStepPriors = map[string]int{
	"brew-update":       6,
	"brew-upgrade":      35,
	"brew-cleanup":      5,
	"brew-npm":          4,
	"claude-code":       5,
	"supabase-cli":      4,
	"nvm":               10,
	"rust":              12,
	"uv":                5,
	"pipx":              6,
	"bun":               5,
	"go-tools":          8,
	"shell-plugins":     4,
	"tmux-plugins":      3,
	"editor-extensions": 10,
	"nvim-lazy":         8,
	"pnpm-global":       6,
	"yarn-global":       6,
	"gh-extensions":     5,
	"composer-global":   8,
	"asdf":              6,
	"mise":              8,
	"deno-self":         5,
	"flutter":           25,
	"agy-cli":           5,
	"gcloud":            20,
	"npm-global":        8,
	"fnm":               8,
	"volta":             6,
	"uv-python":         8,
	"poetry":            6,
	"pdm":               6,
	"pixi":              8,
	"conda":             20,
	"pyenv":             4,
	"sdkman":            10,
	"coursier":          10,
	"jbang":             6,
	"rbenv":             4,
	"ruby-gems":         12,
	"dotnet-tools":      10,
	"elixir-mix":        6,
	"ghcup":             12,
	"juliaup":           10,
	"opam":              18,
	"elan":              10,
	"zvm":               8,
	"proto":             8,
	"krew":              8,
	"helm-plugins":      5,
	"azure-cli":         18,
	"cocoapods":         10,
	"nix-profile":       20,
	"macports":          30,
	"tldr":              3,
	"chezmoi-self":      5,
	"vim-plug":          6,
	"macos-updates":     8,
	"mas":               20,
	"apps-audit":        4,
	"docker":            5,
	"containers":        4,
	"raycast":           1,
	"housekeeping":      6,
	"final-check":       3,
}

const ewmaAlpha = 0.45

// LoadEstimates computes an exponentially weighted moving average (alpha = 0.45) over up to
// the 10 most recent non-skipped runs per step ID, falling back to legacy history.tsv and
// cold-start priors so Day-1 critical-path DAG scheduling stays smart.
func (s *Store) LoadEstimates() map[string]int {
	est := make(map[string]int, len(defaultStepPriors))
	for id, sec := range defaultStepPriors {
		est[id] = sec
	}

	// Collect up to 10 samples per step (ListRunFiles is newest-first).
	samplesNewestFirst := make(map[string][]int)
	for _, path := range s.ListRunFiles() {
		rec, err := loadRunJSON(path)
		// Only work that finished says how long it takes.
		if err != nil || rec.DryRun || rec.Result == "interrupted" {
			continue
		}
		for _, st := range rec.Steps {
			if st.Status == StatusSkip || st.Status == StatusPending || st.Status == StatusFail {
				continue
			}
			if len(samplesNewestFirst[st.ID]) < 10 {
				samplesNewestFirst[st.ID] = append(samplesNewestFirst[st.ID], st.DurationSec)
			}
		}
	}

	if len(samplesNewestFirst) > 0 {
		for id, rev := range samplesNewestFirst {
			// Fold oldest -> newest with EWMA (alpha = 0.45).
			val := float64(rev[len(rev)-1])
			for i := len(rev) - 2; i >= 0; i-- {
				val = ewmaAlpha*float64(rev[i]) + (1.0-ewmaAlpha)*val
			}
			est[id] = int(math.Round(val))
		}
		return est
	}

	// Fallback: seed from legacy v3 history.tsv when no v4+ runs exist yet.
	for id, v := range s.loadLegacyHistoryTSV() {
		est[id] = v
	}
	return est
}

var legacyLabelToID = map[string]string{
	"Homebrew: update":                     "brew-update",
	"Homebrew: upgrade formulae and casks": "brew-upgrade",
	"Homebrew: cleanup":                    "brew-cleanup",
	"Supabase CLI":                         "supabase-cli",
	"Node via nvm":                         "nvm",
	"Homebrew's npm":                       "brew-npm",
	"Claude Code":                          "claude-code",
	"Rust":                                 "rust",
	"uv tools":                             "uv",
	"bun":                                  "bun",
	"Go tools":                             "go-tools",
	"oh-my-zsh and custom plugins":         "shell-plugins",
	"macOS updates (report only)":          "macos-updates",
	"Mac App Store":                        "mas",
	"OrbStack engine":                      "docker",
	"Raycast":                              "raycast",
	"Housekeeping":                         "housekeeping",
	"Final check":                          "final-check",
}

func (s *Store) loadLegacyHistoryTSV() map[string]int {
	out := make(map[string]int)
	data, err := ReadSafeFile(s.StateDir, "history.tsv", 8<<20)
	if err != nil {
		return out
	}
	vals := make(map[string][]int)
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		parts := strings.Split(sc.Text(), "\t")
		if len(parts) < 4 || parts[3] == "skip" {
			continue
		}
		id, ok := legacyLabelToID[parts[1]]
		if !ok {
			continue
		}
		secs, err := strconv.Atoi(parts[2])
		if err != nil {
			continue
		}
		vals[id] = append(vals[id], secs)
	}
	for id, list := range vals {
		start := len(list) - 5
		if start < 0 {
			start = 0
		}
		sum := 0
		for _, v := range list[start:] {
			sum += v
		}
		out[id] = sum / (len(list) - start)
	}
	return out
}

func WriteAtomic(path string, data []byte, perm os.FileMode) error {
	clean := filepath.Clean(path)
	if strings.TrimSpace(path) == "" || clean == "." {
		return fmt.Errorf("empty atomic write path")
	}
	return WriteSafeAtomic(filepath.Dir(clean), filepath.Base(clean), data, perm)
}

// ShortPath replaces $HOME prefix with ~ for display.
func ShortPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+"/") {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

// FreeDiskKiB returns available KiB on the volume holding $HOME.
func FreeDiskKiB() int64 {
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(home, &st); err != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize) / 1024
}
