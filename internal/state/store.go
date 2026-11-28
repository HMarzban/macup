package state

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
func (s *Store) BrewfilePath() string    { return filepath.Join(s.StateDir, "Brewfile") }
func (s *Store) LockPath() string        { return filepath.Join(s.StateDir, "macup.lock") }

// Lock represents a single-instance run lock.
type Lock struct {
	path string
}

// AcquireLock atomically acquires a per-user lock in StateDir.
// Recovers stale locks cleanly and verifies PID identity so recycled PIDs don't deadlock.
func (s *Store) AcquireLock() (*Lock, error) {
	if err := os.MkdirAll(s.StateDir, 0o755); err != nil {
		return nil, err
	}
	lp := s.LockPath()
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			return &Lock{path: lp}, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		// Inspect existing lock.
		data, rerr := os.ReadFile(lp)
		if rerr != nil {
			if errors.Is(rerr, os.ErrNotExist) {
				continue
			}
			return nil, rerr
		}
		pidStr := strings.TrimSpace(string(data))
		pid, perr := strconv.Atoi(pidStr)
		if perr == nil && pid > 0 && pid != os.Getpid() && isMacupProcess(pid) {
			return nil, fmt.Errorf("macup is already running (pid %d). Wait for it, or stop it with: kill %d", pid, pid)
		}
		// Stale lock: only remove if older than 2s or PID is dead/not macup.
		if info, serr := os.Stat(lp); serr == nil && pidStr == "" && time.Since(info.ModTime()) < 2*time.Second {
			time.Sleep(150 * time.Millisecond)
			continue
		}
		_ = os.Remove(lp)
	}
	return nil, fmt.Errorf("could not acquire lock %s", lp)
}

func (l *Lock) Release() {
	if l == nil || l.path == "" {
		return
	}
	// Only remove if we still own it.
	if data, err := os.ReadFile(l.path); err == nil {
		if strings.TrimSpace(string(data)) == strconv.Itoa(os.Getpid()) {
			_ = os.Remove(l.path)
		}
	}
}

func isMacupProcess(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return true // conservative if ps fails
	}
	cmd := strings.ToLower(string(out))
	return strings.Contains(cmd, "macup")
}

// CreateLogFile creates a timestamped log file and prunes old logs + orphan .act/.vers files.
func (s *Store) CreateLogFile(ts time.Time) (*os.File, string, error) {
	if err := os.MkdirAll(s.LogDir, 0o755); err != nil {
		return nil, "", err
	}
	name := fmt.Sprintf("macup-%s.log", ts.Format("20060102-150405"))
	path := filepath.Join(s.LogDir, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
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
	var logs []string
	for _, e := range entries {
		name := e.Name()
		// Clean up orphan v3 .act / .vers temp files left over from interrupted runs.
		if strings.HasSuffix(name, ".log.act") || strings.HasSuffix(name, ".log.vers") {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > time.Hour {
				_ = os.Remove(filepath.Join(s.LogDir, name))
			}
			continue
		}
		if strings.HasPrefix(name, "macup-") && strings.HasSuffix(name, ".log") {
			logs = append(logs, name)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(logs)))
	for i := s.LogsKeep; i < len(logs); i++ {
		_ = os.Remove(filepath.Join(s.LogDir, logs[i]))
	}
}

// SaveRun atomically persists the RunRecord and its rendered reports.
func (s *Store) SaveRun(rec *RunRecord, summaryASCII, fullASCII, markdown string) error {
	if err := os.MkdirAll(s.RunsDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	base := fmt.Sprintf("macup-%s.json", rec.Start.Format("20060102-150405"))
	runFile := filepath.Join(s.RunsDir, base)
	if err := WriteAtomic(runFile, data, 0o644); err != nil {
		return err
	}
	if err := WriteAtomic(s.LastJSONPath(), data, 0o644); err != nil {
		return err
	}
	if summaryASCII != "" {
		_ = WriteAtomic(s.LastSummaryPath(), []byte(summaryASCII), 0o644)
	}
	if fullASCII != "" {
		_ = WriteAtomic(s.LastFullPath(), []byte(fullASCII), 0o644)
	}
	if markdown != "" {
		_ = WriteAtomic(s.LastMDPath(), []byte(markdown), 0o644)
	}
	s.pruneRuns()
	return nil
}

func (s *Store) pruneRuns() {
	entries, err := os.ReadDir(s.RunsDir)
	if err != nil {
		return
	}
	var files []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "macup-") && strings.HasSuffix(e.Name(), ".json") {
			files = append(files, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	for i := s.RunsKeep; i < len(files); i++ {
		_ = os.Remove(filepath.Join(s.RunsDir, files[i]))
	}
}

// ListRunFiles returns saved v4 JSON run paths newest-first.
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
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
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
	data, err := os.ReadFile(path)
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

// LoadEstimates computes the average duration of the last 5 non-skipped runs
// per step ID (and falls back to legacy v3 history.tsv labels if no v4 runs exist yet).
func (s *Store) LoadEstimates() map[string]int {
	est := make(map[string]int)
	samples := make(map[string][]int)

	for _, path := range s.ListRunFiles() {
		rec, err := loadRunJSON(path)
		if err != nil || rec.DryRun {
			continue
		}
		for _, st := range rec.Steps {
			if st.Status == StatusSkip || st.Status == StatusPending {
				continue
			}
			if len(samples[st.ID]) < 5 {
				samples[st.ID] = append(samples[st.ID], st.DurationSec)
			}
		}
	}
	for id, vals := range samples {
		sum := 0
		for _, v := range vals {
			sum += v
		}
		est[id] = sum / len(vals)
	}

	// Fallback: seed from legacy v3 history.tsv for any step without v4 samples yet.
	if len(est) == 0 {
		for id, v := range s.loadLegacyHistoryTSV() {
			if _, ok := est[id]; !ok {
				est[id] = v
			}
		}
	}
	return est
}

var legacyLabelToID = map[string]string{
	"Homebrew: update":                       "brew-update",
	"Homebrew: upgrade formulae and casks":   "brew-upgrade",
	"Homebrew: cleanup":                      "brew-cleanup",
	"Supabase CLI":                           "supabase-cli",
	"Node via nvm":                           "nvm",
	"Homebrew's npm":                         "brew-npm",
	"Claude Code":                            "claude-code",
	"Rust":                                   "rust",
	"uv tools":                               "uv",
	"bun":                                    "bun",
	"Go tools":                               "go-tools",
	"oh-my-zsh and custom plugins":           "shell-plugins",
	"macOS updates (report only)":            "macos-updates",
	"Mac App Store":                          "mas",
	"OrbStack engine":                        "docker",
	"Raycast":                                "raycast",
	"Housekeeping":                           "housekeeping",
	"Final check":                            "final-check",
}

func (s *Store) loadLegacyHistoryTSV() map[string]int {
	out := make(map[string]int)
	f, err := os.Open(filepath.Join(s.StateDir, "history.tsv"))
	if err != nil {
		return out
	}
	defer f.Close()
	vals := make(map[string][]int)
	sc := bufio.NewScanner(f)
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
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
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
