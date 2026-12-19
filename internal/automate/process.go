package automate

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// NormalizeAppKey returns the canonical lowercased macOS application key without any trailing
// ".app" suffix (e.g. "/Applications/Slack.app/" -> "slack", "Notion.APP" -> "notion").
// Returns "" for empty or invalid bundle names (".", "..", ".app").
func NormalizeAppKey(name string) string {
	s := strings.TrimSpace(name)
	if s == "" {
		return ""
	}
	s = strings.TrimRight(s, "/")
	if s == "" {
		return ""
	}
	if strings.ContainsRune(s, '/') {
		s = filepath.Base(s)
	}
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "" || low == "." || low == ".." || low == ".app" {
		return ""
	}
	low = strings.TrimSuffix(low, ".app")
	if low == "" || low == "." || low == ".." {
		return ""
	}
	return low
}

// TrimAppSuffix strips a single trailing ".app" suffix (case-insensitive) while preserving
// display casing (e.g. "Notion.APP" -> "Notion").
func TrimAppSuffix(name string) string {
	s := strings.TrimSpace(name)
	if strings.HasSuffix(strings.ToLower(s), ".app") {
		return s[:len(s)-4]
	}
	return s
}

// RunningSet holds canonicalized (lowercased, ".app"-stripped) names of currently running
// macOS desktop applications. Using a typed struct prevents ".app" key-convention drift.
type RunningSet struct {
	keys map[string]bool
}

// NewRunningSet constructs a RunningSet from arbitrary app names or bundle paths.
func NewRunningSet(names ...string) RunningSet {
	if len(names) == 0 {
		return RunningSet{}
	}
	keys := make(map[string]bool, len(names))
	for _, n := range names {
		if k := NormalizeAppKey(n); k != "" {
			keys[k] = true
		}
	}
	return RunningSet{keys: keys}
}

// Len reports how many unique running applications are in the set.
func (s RunningSet) Len() int {
	return len(s.keys)
}

// IsRunning reports whether name (with or without ".app", or a full path) is running.
func (s RunningSet) IsRunning(name string) bool {
	if len(s.keys) == 0 {
		return false
	}
	k := NormalizeAppKey(name)
	return k != "" && s.keys[k]
}

// IsCaskRunning checks whether a cask's app is running. It inspects appPath basename first,
// then appName, and ONLY falls back to the cask token when both appName and appPath are empty.
func (s RunningSet) IsCaskRunning(cask, appName, appPath string) bool {
	if len(s.keys) == 0 {
		return false
	}
	if p := strings.TrimSpace(appPath); p != "" {
		base := filepath.Base(strings.TrimRight(p, "/"))
		if strings.HasSuffix(strings.ToLower(base), ".app") && s.IsRunning(base) {
			return true
		}
	}
	if strings.TrimSpace(appName) != "" && s.IsRunning(appName) {
		return true
	}
	if strings.TrimSpace(appName) == "" && strings.TrimSpace(appPath) == "" {
		ck := strings.ToLower(strings.TrimSpace(BrewShortToken(cask)))
		if ck != "" && (s.keys[ck] || s.keys[strings.ReplaceAll(ck, "-", " ")]) {
			return true
		}
	}
	return false
}

// RawKeys returns a copy of the canonical lowercased suffix-free key map for UI boundaries.
func (s RunningSet) RawKeys() map[string]bool {
	if len(s.keys) == 0 {
		return nil
	}
	out := make(map[string]bool, len(s.keys))
	for k := range s.keys {
		out[k] = true
	}
	return out
}

func isIgnoredAppSubprocess(rest string) bool {
	return strings.HasPrefix(rest, "contents/plugins/") || strings.HasPrefix(rest, "contents/xpcservices/")
}

// ParseRunningApps extracts canonical running macOS ".app" bundle names from `ps -axo comm=`,
// ignoring launchd-spawned app extensions (Contents/PlugIns/) and XPC services (Contents/XPCServices/).
func ParseRunningApps(psCommOut string) RunningSet {
	keys := make(map[string]bool)
	for _, line := range strings.Split(psCommOut, "\n") {
		low := strings.ToLower(strings.TrimSpace(line))
		idx := strings.Index(low, ".app/")
		if idx < 0 {
			continue
		}
		if isIgnoredAppSubprocess(low[idx+5:]) {
			continue
		}
		if key := NormalizeAppKey(low[:idx+4]); key != "" {
			keys[key] = true
		}
	}
	return RunningSet{keys: keys}
}

// DetectRunningApps queries `/bin/ps -axo comm=` (~5ms) via r and parses running app bundles.
func DetectRunningApps(ctx context.Context, r runner.Runner) RunningSet {
	apps, _ := inspectRunningApps(ctx, r)
	return apps
}

// Replacement and rollback must distinguish a failed probe from a closed app.
func inspectRunningApps(ctx context.Context, r runner.Runner) (RunningSet, error) {
	output, err := readProcesses(ctx, r, "comm=")
	if err != nil {
		return RunningSet{}, err
	}
	return ParseRunningApps(output), nil
}

func readProcesses(ctx context.Context, r runner.Runner, columns string) (string, error) {
	if r == nil {
		return "", errors.New("cannot inspect running apps")
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/ps",
		Args:    []string{"-axo", columns},
		Timeout: 3 * time.Second,
	})
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if res.ExitCode != 0 || res.Err != nil || res.TimedOut || res.Stalled {
		return "", errors.New("could not check running apps")
	}
	return res.Output, nil
}

// PSProcess represents one parsed process entry from `/bin/ps -axo pid=,ppid=,uid=,comm=`.
type PSProcess struct {
	PID  int
	PPID int
	UID  int
	Comm string
}

// ProcessTable wraps a parsed process snapshot for cycle-safe ancestor checks and bundle inspection.
type ProcessTable struct {
	Procs []PSProcess
}

// ParsePSProcesses parses 4-column `/bin/ps -axo pid=,ppid=,uid=,comm=` output in a single pass,
// preserving spaces inside macOS .app executable paths.
func ParsePSProcesses(psOut string) ProcessTable {
	var procs []PSProcess
	for _, line := range strings.Split(psOut, "\n") {
		pid, rest, ok := parseLeadingInt(line)
		if !ok {
			continue
		}
		ppid, rest, ok := parseLeadingInt(rest)
		if !ok {
			continue
		}
		uid, rest, ok := parseLeadingInt(rest)
		if !ok {
			continue
		}
		if comm := strings.TrimSpace(rest); comm != "" {
			procs = append(procs, PSProcess{PID: pid, PPID: ppid, UID: uid, Comm: comm})
		}
	}
	return ProcessTable{Procs: procs}
}

// AncestorPIDs walks the parent-PID chain starting at selfPID (stopping at PID <= 1 or cycles)
// so callers never terminate themselves or their enclosing terminal/IDE app.
func (t ProcessTable) AncestorPIDs(selfPID int) map[int]bool {
	ancestors := make(map[int]bool)
	if selfPID > 1 {
		ancestors[selfPID] = true
	}
	ppidOf := make(map[int]int, len(t.Procs))
	for _, p := range t.Procs {
		if p.PID > 0 {
			ppidOf[p.PID] = p.PPID
		}
	}
	cur := selfPID
	for cur > 1 {
		next, ok := ppidOf[cur]
		if !ok || next <= 1 || ancestors[next] {
			break
		}
		ancestors[next] = true
		cur = next
	}
	return ancestors
}

// AppProcessReport classifies all running processes associated with an application bundle.
type AppProcessReport struct {
	MainPIDs          []int // own-UID executables directly under Contents/MacOS/ (safe SIGTERM targets)
	HelperPIDs        []int // own-UID non-PlugIn/non-XPC helper processes inside the target bundle
	OtherUserPIDs     []int // processes belonging to another macOS UID (Fast User Switching fail-closed)
	AlternatePathPIDs []int // own-UID processes with the same app key running from another path (e.g. Squirrel)
	IsAncestor        bool  // true if any matched own-UID process is in selfPID's ancestor chain
}

// HasAnyRunning reports whether any process (main, helper, other user, or alternate path) is still running.
func (r AppProcessReport) HasAnyRunning() bool {
	return len(r.MainPIDs) > 0 || len(r.HelperPIDs) > 0 || len(r.OtherUserPIDs) > 0 || len(r.AlternatePathPIDs) > 0
}

// InspectApp inspects a ProcessTable for processes matching resolvedPath and/or appName,
// separating own-UID main executables, helpers, other-user sessions, and Squirrel alternate paths.
func (t ProcessTable) InspectApp(targetUID, selfPID int, resolvedPath, appName string) AppProcessReport {
	var rep AppProcessReport

	var matchPrefix string
	if p := strings.TrimSpace(resolvedPath); p != "" {
		low := strings.ToLower(filepath.Clean(p))
		if strings.HasSuffix(low, ".app") && filepath.Base(low) != ".app" {
			matchPrefix = low + "/"
		}
	}

	appKey := NormalizeAppKey(appName)
	if appKey == "" && matchPrefix != "" {
		appKey = NormalizeAppKey(filepath.Base(strings.TrimSuffix(matchPrefix, "/")))
	}
	if matchPrefix == "" && appKey == "" {
		return rep
	}

	ancestors := t.AncestorPIDs(selfPID)
	seenMain := make(map[int]bool)
	seenHelper := make(map[int]bool)
	seenOther := make(map[int]bool)
	seenAlt := make(map[int]bool)

	for _, proc := range t.Procs {
		if proc.PID <= 1 {
			continue
		}
		lowComm := strings.ToLower(proc.Comm)

		if matchPrefix != "" && strings.HasPrefix(lowComm, matchPrefix) {
			rest := lowComm[len(matchPrefix):]
			if isIgnoredAppSubprocess(rest) {
				continue
			}
			if proc.UID != targetUID {
				if !seenOther[proc.PID] {
					seenOther[proc.PID] = true
					rep.OtherUserPIDs = append(rep.OtherUserPIDs, proc.PID)
				}
				continue
			}
			if ancestors[proc.PID] {
				rep.IsAncestor = true
			}
			if strings.HasPrefix(rest, "contents/macos/") {
				if !seenMain[proc.PID] {
					seenMain[proc.PID] = true
					rep.MainPIDs = append(rep.MainPIDs, proc.PID)
				}
			} else if !seenHelper[proc.PID] {
				seenHelper[proc.PID] = true
				rep.HelperPIDs = append(rep.HelperPIDs, proc.PID)
			}
			continue
		}

		// Match by top-level ".app/" bundle name (either primary when resolvedPath=="" or Squirrel alternate path).
		if appKey == "" {
			continue
		}
		idx := strings.Index(lowComm, ".app/")
		if idx < 0 {
			continue
		}
		if NormalizeAppKey(lowComm[:idx+4]) != appKey {
			continue
		}
		rest := lowComm[idx+5:]
		if isIgnoredAppSubprocess(rest) {
			continue
		}
		if proc.UID != targetUID {
			if !seenOther[proc.PID] {
				seenOther[proc.PID] = true
				rep.OtherUserPIDs = append(rep.OtherUserPIDs, proc.PID)
			}
			continue
		}
		if matchPrefix != "" {
			// Running under the same app key from a different path (e.g. Squirrel Application Support).
			if ancestors[proc.PID] {
				rep.IsAncestor = true
			}
			if !seenAlt[proc.PID] {
				seenAlt[proc.PID] = true
				rep.AlternatePathPIDs = append(rep.AlternatePathPIDs, proc.PID)
			}
			continue
		}
		if ancestors[proc.PID] {
			rep.IsAncestor = true
		}
		if strings.HasPrefix(rest, "contents/macos/") {
			if !seenMain[proc.PID] {
				seenMain[proc.PID] = true
				rep.MainPIDs = append(rep.MainPIDs, proc.PID)
			}
		} else if !seenHelper[proc.PID] {
			seenHelper[proc.PID] = true
			rep.HelperPIDs = append(rep.HelperPIDs, proc.PID)
		}
	}
	return rep
}

func parseLeadingInt(s string) (val int, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return 0, "", false
	}
	i := strings.IndexAny(s, " \t")
	if i <= 0 {
		return 0, "", false
	}
	v, err := strconv.Atoi(s[:i])
	if err != nil {
		return 0, "", false
	}
	return v, s[i:], true
}
