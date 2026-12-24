package automate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// BrewShortToken strips any tap prefix ("org/tap/pkg" -> "pkg") before Cellar/Caskroom joins.
func BrewShortToken(token string) string {
	token = strings.TrimSpace(token)
	if idx := strings.LastIndex(token, "/"); idx >= 0 {
		return token[idx+1:]
	}
	return token
}

func stripAPFSDataPrefix(cleanLower string) string {
	const prefix = "/system/volumes/data/"
	if strings.HasPrefix(cleanLower, prefix) {
		return "/" + strings.TrimPrefix(cleanLower, prefix)
	}
	if cleanLower == "/system/volumes/data" {
		return "/"
	}
	return cleanLower
}

// IsTCCProtectedPath reports whether target falls inside a TCC-protected macOS user folder.
// Comparisons are case-insensitive to match default case-insensitive APFS volumes.
func IsTCCProtectedPath(target, homeDir string) bool {
	if strings.TrimSpace(homeDir) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	cleanTarget := stripAPFSDataPrefix(strings.ToLower(filepath.Clean(target)))
	cleanHome := stripAPFSDataPrefix(strings.ToLower(filepath.Clean(homeDir)))
	for _, rel := range []string{
		"desktop",
		"documents",
		"downloads",
		filepath.Join("library", "cloudstorage"),
		filepath.Join("library", "mobile documents"),
		filepath.Join("library", "calendars"),
		filepath.Join("library", "mail"),
		filepath.Join("library", "messages"),
		filepath.Join("library", "reminders"),
		filepath.Join("library", "safari"),
		filepath.Join("library", "application support", "com.apple.tcc"),
	} {
		p := filepath.Join(cleanHome, rel)
		if cleanTarget == p || strings.HasPrefix(cleanTarget, p+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func canonicalHomeDir(home string) string {
	clean := filepath.Clean(strings.TrimSpace(home))
	if clean == "" || clean == "." {
		return ""
	}
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return ""
	}
	return filepath.Clean(real)
}

func isTCCProtectedAnyHome(target, home, realHome string) bool {
	if IsTCCProtectedPath(target, home) {
		return true
	}
	return realHome != "" && realHome != home && IsTCCProtectedPath(target, realHome)
}

// Resolve aliases one component at a time. EvalSymlinks on the whole path
// would probe the protected target before we could check it.
func unprotectedPath(path, home string) (string, bool) {
	return unprotectedPathWithRealHome(path, home, canonicalHomeDir(home))
}

func unprotectedPathWithRealHome(path, home, realHome string) (string, bool) {
	if strings.TrimSpace(home) == "" {
		return "", false
	}
	abs := path
	if !filepath.IsAbs(abs) {
		wd, err := os.Getwd()
		if err != nil {
			return "", false
		}
		abs = wd + "/" + abs
	}
	cleanHome := filepath.Clean(home)
resolve:
	for range 40 {
		if isTCCProtectedAnyHome(abs, cleanHome, realHome) {
			return "", false
		}
		dir := "/"
		parts := strings.Split(strings.TrimPrefix(abs, "/"), "/")
		for i, part := range parts {
			if part == "" || part == "." {
				continue
			}
			next := filepath.Join(dir, part)
			if isTCCProtectedAnyHome(next, cleanHome, realHome) {
				return "", false
			}
			info, err := os.Lstat(next)
			if os.IsNotExist(err) {
				// A configured destination may not have been created yet.
				if slices.Contains(parts[i+1:], "..") {
					return "", false
				}
				cleaned := filepath.Clean(abs)
				if isTCCProtectedAnyHome(cleaned, cleanHome, realHome) {
					return "", false
				}
				return cleaned, true
			}
			if err != nil {
				return "", false
			}
			if info.Mode()&os.ModeSymlink != 0 {
				target, err := os.Readlink(next)
				if err != nil {
					return "", false
				}
				if !filepath.IsAbs(target) {
					target = strings.TrimRight(dir, "/") + "/" + target
				}
				if isTCCProtectedAnyHome(target, cleanHome, realHome) {
					return "", false
				}
				if rest := strings.Join(parts[i+1:], "/"); rest != "" {
					abs = strings.TrimRight(target, "/") + "/" + rest
				} else {
					abs = target
				}
				continue resolve
			}
			dir = next
		}
		return dir, true
	}
	return "", false
}

// IsProtectedUserPath reports whether path (or any symlink component along it)
// resolves inside a TCC-protected folder under home or its canonical target.
func IsProtectedUserPath(path, home string) bool {
	_, ok := unprotectedPath(path, home)
	return !ok
}

func protectedUserPath(path string) bool {
	home, _ := os.UserHomeDir()
	return IsProtectedUserPath(path, home)
}

// MacAppSystem encapsulates macOS application bundle resolution, process inspection,
// zero-TCC SIGTERM quitting, and detached reopening behind instance-scoped seams.
type MacAppSystem struct {
	Runner       runner.Runner
	HomeDir      string   // optional override for ~ and TCC checks; defaults to os.UserHomeDir()
	AppRoots     []string // optional override for search roots; defaults to HOMEBREW_CASK_OPTS + /Applications + ~/Applications
	GetUID       func() int
	GetPID       func() int
	SignalTerm   func(pid int) error
	Reopen       func(args ...string) error
	PollTimeout  time.Duration
	PollInterval time.Duration
}

// DefaultMacAppSystem returns a production MacAppSystem using r (or runner.ExecRunner{} if nil).
func DefaultMacAppSystem(r runner.Runner) *MacAppSystem {
	if r == nil {
		r = runner.NewExecRunner(nil)
	}
	return &MacAppSystem{
		Runner:       r,
		GetUID:       os.Getuid,
		GetPID:       os.Getpid,
		PollTimeout:  8 * time.Second,
		PollInterval: 250 * time.Millisecond,
	}
}

func (s *MacAppSystem) home() string {
	if s != nil && strings.TrimSpace(s.HomeDir) != "" {
		return filepath.Clean(s.HomeDir)
	}
	if h, err := os.UserHomeDir(); err == nil && strings.TrimSpace(h) != "" {
		return filepath.Clean(h)
	}
	return ""
}

func (s *MacAppSystem) uid() int {
	if s != nil && s.GetUID != nil {
		return s.GetUID()
	}
	return os.Getuid()
}

func (s *MacAppSystem) pid() int {
	if s != nil && s.GetPID != nil {
		return s.GetPID()
	}
	return os.Getpid()
}

func (s *MacAppSystem) run() runner.Runner {
	if s != nil && s.Runner != nil {
		return s.Runner
	}
	return runner.NewExecRunner(nil)
}

func (s *MacAppSystem) sendTerm(pid int) error {
	if pid <= 1 || pid == s.pid() {
		return syscall.EPERM
	}
	if s != nil && s.SignalTerm != nil {
		return s.SignalTerm(pid)
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

func (s *MacAppSystem) openDetached(args ...string) error {
	if s != nil && s.Reopen != nil {
		return s.Reopen(args...)
	}
	cmd := exec.Command("/usr/bin/open", args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (s *MacAppSystem) expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home := s.home(); home != "" {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

func (s *MacAppSystem) searchRoots(explicitAppDir string, canonicalize bool) []string {
	home := s.home()
	return s.searchRootsWithRealHome(explicitAppDir, home, canonicalHomeDir(home), canonicalize)
}

func (s *MacAppSystem) searchRootsWithRealHome(explicitAppDir, home, realHome string, canonicalize bool) []string {
	var dirs []string
	addDir := func(d string) {
		d = s.expandHome(d)
		if d == "" {
			return
		}
		resolved, ok := unprotectedPathWithRealHome(d, home, realHome)
		if !ok {
			return
		}
		if canonicalize {
			d = resolved
		}
		for _, ex := range dirs {
			if ex == d {
				return
			}
		}
		dirs = append(dirs, d)
	}
	addDir(explicitAppDir)
	if s != nil && len(s.AppRoots) > 0 {
		for _, root := range s.AppRoots {
			addDir(root)
		}
		return dirs
	}
	addDir(ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS")))
	addDir("/Applications")
	if home != "" {
		addDir(filepath.Join(home, "Applications"))
	}
	return dirs
}

func isRealAppBundleDir(p, homeDir string) bool {
	return isRealAppBundleDirWithRealHome(p, homeDir, canonicalHomeDir(homeDir))
}

func isRealAppBundleDirWithRealHome(p, homeDir, realHome string) bool {
	if isTCCProtectedAnyHome(p, homeDir, realHome) {
		return false
	}
	info, err := os.Lstat(p)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func realAppBundleDirWithRealHome(p, homeDir, realHome string, canonicalizeParent bool) string {
	clean := filepath.Clean(p)
	realParent, ok := unprotectedPathWithRealHome(filepath.Dir(clean), homeDir, realHome)
	if !ok {
		return ""
	}
	if canonicalizeParent {
		clean = filepath.Join(realParent, filepath.Base(clean))
	}
	if !isRealAppBundleDirWithRealHome(clean, homeDir, realHome) {
		return ""
	}
	return clean
}

// ResolveBundle resolves a real (non-symlink), non-TCC-protected ".app" directory path on disk
// with parent symlinks canonicalized so it matches kernel `ps comm=` output.
// Lookup order: explicitPath -> Caskroom symlink -> .metadata/config.json -> explicitAppDir ->
// AppRoots / HOMEBREW_CASK_OPTS / /Applications / ~/Applications (including depth-2 subdirs).
// Returns ("", false) when no real bundle exists on disk.
func (s *MacAppSystem) ResolveBundle(brewPrefix, token, appName, explicitPath, explicitAppDir string) (string, bool) {
	return s.resolveBundle(brewPrefix, token, appName, explicitPath, explicitAppDir, true)
}

func (s *MacAppSystem) resolveBundle(brewPrefix, token, appName, explicitPath, explicitAppDir string, canonicalizeParent bool) (string, bool) {
	home := s.home()
	realHome := canonicalHomeDir(home)
	if p := strings.TrimSpace(explicitPath); p != "" && !strings.ContainsAny(p, "\x00\r\n") {
		clean := filepath.Clean(p)
		if filepath.IsAbs(clean) && strings.HasSuffix(strings.ToLower(clean), ".app") && !strings.EqualFold(filepath.Base(clean), ".app") {
			if resolved := realAppBundleDirWithRealHome(clean, home, realHome, canonicalizeParent); resolved != "" {
				return resolved, true
			}
		}
	}

	name := strings.TrimSpace(appName)
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\\\x00\r\n") || strings.Contains(name, "..") {
		return "", false
	}
	bundle := name
	if !strings.HasSuffix(strings.ToLower(bundle), ".app") {
		bundle += ".app"
	}
	if strings.EqualFold(bundle, ".app") || !isSafePathComponent(bundle) {
		return "", false
	}

	shortTok := BrewShortToken(token)
	if brewPrefix != "" && shortTok != "" && isSafePathComponent(shortTok) {
		caskRoot := filepath.Join(brewPrefix, "Caskroom", shortTok)
		// 1. Authoritative Caskroom/<token>/<ver>/<bundle> symlink -> real .app path.
		matches, _ := filepath.Glob(filepath.Join(caskRoot, "*", bundle))
		for _, m := range matches {
			target, err := os.Readlink(m)
			if err != nil || target == "" {
				continue
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(m), target)
			}
			if resolved := realAppBundleDirWithRealHome(filepath.Clean(target), home, realHome, canonicalizeParent); resolved != "" {
				return resolved, true
			}
		}
		// 2. Per-cask persisted appdir in Caskroom/<token>/.metadata/config.json.
		if explicitAppDir == "" {
			if cfgDir := s.readCaskMetadataAppDir(filepath.Join(caskRoot, ".metadata", "config.json")); cfgDir != "" {
				explicitAppDir = cfgDir
			}
		}
	}

	// Check each root once. Below it we only descend into real directories.
	for _, d := range s.searchRootsWithRealHome(explicitAppDir, home, realHome, canonicalizeParent) {
		cand := filepath.Join(d, bundle)
		if isRealAppBundleDirWithRealHome(cand, home, realHome) {
			return cand, true
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") || strings.EqualFold(filepath.Ext(e.Name()), ".app") {
				continue
			}
			subDir := filepath.Join(d, e.Name())
			if isTCCProtectedAnyHome(subDir, home, realHome) {
				continue
			}
			subCand := filepath.Join(subDir, bundle)
			if isRealAppBundleDirWithRealHome(subCand, home, realHome) {
				return subCand, true
			}
		}
	}
	return "", false
}

// ResolveAdoptAppDir resolves an app's canonical bundle path and returns an explicit
// `--appdir=<dir>` flag whenever the bundle lives outside Homebrew's effective default appdir.
func (s *MacAppSystem) ResolveAdoptAppDir(appName, appPath string) (resolvedBundle, appDirFlag string) {
	resolved, ok := s.ResolveBundle("", "", appName, appPath, "")
	if !ok {
		return "", ""
	}
	dir := filepath.Dir(resolved)
	defDir := s.expandHome(ParseHomebrewCaskAppDir(os.Getenv("HOMEBREW_CASK_OPTS")))
	if defDir == "" {
		defDir = "/Applications"
	}
	if realDef, ok := unprotectedPath(defDir, s.home()); ok {
		defDir = filepath.Clean(realDef)
	} else {
		defDir = filepath.Clean(defDir)
	}
	if dir != defDir && filepath.IsAbs(dir) && !strings.ContainsRune(dir, '\x00') {
		return resolved, "--appdir=" + dir
	}
	return resolved, ""
}

// DetectRunningApps returns a typed RunningSet of currently running macOS apps.
func (s *MacAppSystem) DetectRunningApps(ctx context.Context) RunningSet {
	return DetectRunningApps(ctx, s.run())
}

// ReadProcessTable queries `/bin/ps -axo pid=,ppid=,uid=,comm=` in a single fork.
func (s *MacAppSystem) ReadProcessTable(ctx context.Context) (ProcessTable, error) {
	output, err := readProcesses(ctx, s.run(), "pid=,ppid=,uid=,comm=")
	if err != nil {
		return ProcessTable{}, err
	}
	return ParsePSProcesses(output), nil
}

// QuitAndVerify cleanly asks a macOS app to quit using zero-TCC SIGTERM strictly to
// UID-owned main executables under Contents/MacOS/ (never SIGKILL, never our own ancestor
// terminal/IDE, failing closed on other-user sessions and Squirrel alternate-path instances).
// Returns (didQuit, exited, reason): callers MUST refuse mutating the bundle when !exited.
func (s *MacAppSystem) QuitAndVerify(ctx context.Context, appName, appPath string, out io.Writer) (didQuit bool, exited bool, reason string) {
	resolvedPath, _ := s.ResolveBundle("", "", appName, appPath, "")
	if resolvedPath == "" && strings.TrimSpace(appName) == "" {
		return false, false, "still running after quit request — close it manually and retry"
	}
	readTable := func() (ProcessTable, error) {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return s.ReadProcessTable(pctx)
	}
	table, err := readTable()
	if err != nil {
		return false, false, "could not inspect running processes — close app manually and retry"
	}
	uid := s.uid()
	selfPID := s.pid()
	rep := table.InspectApp(uid, selfPID, resolvedPath, appName)

	if len(rep.OtherUserPIDs) > 0 {
		return false, false, "running in another macOS user session — close it there and retry"
	}
	if len(rep.MainPIDs) == 0 {
		if len(rep.HelperPIDs) > 0 {
			return false, false, "helper process still running — close app manually and retry"
		}
		if len(rep.AlternatePathPIDs) > 0 {
			return false, false, "running from another path (e.g. self-updater) — close it manually and retry"
		}
		return false, true, ""
	}
	if rep.IsAncestor {
		return false, false, "cannot quit current terminal/host app — close it from another terminal and retry"
	}

	if out != nil {
		safeApp := runner.CleanActivityLine(strings.TrimSpace(appName))
		if safeApp == "" && resolvedPath != "" {
			safeApp = runner.CleanActivityLine(TrimAppSuffix(filepath.Base(resolvedPath)))
		}
		if safeApp != "" {
			_, _ = fmt.Fprintf(out, "==> Quitting %s cleanly…\n", safeApp)
		}
	}

	ancestors := table.AncestorPIDs(selfPID)
	sentAny := false
	for _, pid := range rep.MainPIDs {
		if pid <= 1 || pid == selfPID || ancestors[pid] {
			continue
		}
		if serr := s.sendTerm(pid); serr == nil || errors.Is(serr, syscall.ESRCH) {
			sentAny = true
		}
	}
	if !sentAny {
		if postTable, perr := readTable(); perr == nil {
			postRep := postTable.InspectApp(uid, selfPID, resolvedPath, appName)
			if !postRep.HasAnyRunning() {
				return false, true, ""
			}
		}
		return false, false, "still running after quit request — close it manually and retry"
	}

	timeout := s.PollTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	interval := s.PollInterval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	for {
		if postTable, perr := readTable(); perr == nil {
			postRep := postTable.InspectApp(uid, selfPID, resolvedPath, appName)
			if !postRep.HasAnyRunning() {
				return true, true, ""
			}
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return true, false, "still running after quit request — close it manually and retry"
		}
		sleep := interval
		if rem < sleep {
			sleep = rem
		}
		time.Sleep(sleep)
	}
}

// ReopenDetached relaunches a macOS app in the background without blocking or
// allowing leading-`-` flag injection into `/usr/bin/open`.
func (s *MacAppSystem) ReopenDetached(appName, appPath string) {
	if resolved, ok := s.ResolveBundle("", "", appName, appPath, ""); ok {
		_ = s.openDetached("-g", "--", resolved)
		return
	}
	name := strings.TrimSpace(appName)
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\x00\r\n") {
		return
	}
	_ = s.openDetached("-g", "-a", name)
}

func (s *MacAppSystem) readCaskMetadataAppDir(configPath string) string {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}
	var parsed struct {
		Explicit map[string]string `json:"explicit"`
		Default  map[string]string `json:"default"`
	}
	if json.Unmarshal(data, &parsed) != nil {
		return ""
	}
	if v := strings.TrimSpace(parsed.Explicit["appdir"]); v != "" {
		return s.expandHome(v)
	}
	if v := strings.TrimSpace(parsed.Default["appdir"]); v != "" {
		return s.expandHome(v)
	}
	return ""
}

// ParseHomebrewCaskAppDir extracts an explicit --appdir value from HOMEBREW_CASK_OPTS,
// properly honoring single- and double-quoted paths containing spaces.
func ParseHomebrewCaskAppDir(caskOpts string) string {
	fields := splitShellWords(caskOpts)
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if v, ok := strings.CutPrefix(f, "--appdir="); ok {
			return expandHomePath(strings.Trim(v, `"'`))
		}
		if f == "--appdir" && i+1 < len(fields) {
			return expandHomePath(strings.Trim(fields[i+1], `"'`))
		}
	}
	return ""
}

func splitShellWords(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	inTok := false
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote = r
			inTok = true
		case r == ' ' || r == '\t' || r == '\n':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
		default:
			cur.WriteRune(r)
			inTok = true
		}
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
}

func expandHomePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}

// ResolveCaskAppPath finds the actual installation directory and path for a cask's .app bundle,
// falling back to the primary target dir when the bundle does not yet exist on disk.
func ResolveCaskAppPath(appName, explicitAppDir string) (appDir, appPath string) {
	appName = strings.TrimSpace(appName)
	if !isSafePathComponent(appName) {
		return "", ""
	}
	sys := DefaultMacAppSystem(nil)
	if resolved, ok := sys.resolveBundle("", "", appName, "", explicitAppDir, false); ok {
		return filepath.Dir(resolved), resolved
	}
	roots := sys.searchRoots(explicitAppDir, false)
	if len(roots) > 0 {
		return roots[0], filepath.Join(roots[0], appName)
	}
	return "/Applications", filepath.Join("/Applications", appName)
}

// ResolveInstalledCaskPath resolves an installed Homebrew cask's actual on-disk .app bundle
// using Homebrew's authoritative Caskroom symlink and `.metadata/config.json` before falling back.
func ResolveInstalledCaskPath(brewPrefix, token, appName, explicitAppDir string) (appDir, appPath string) {
	sys := DefaultMacAppSystem(nil)
	if resolved, ok := sys.resolveBundle(brewPrefix, token, appName, "", explicitAppDir, false); ok {
		return filepath.Dir(resolved), resolved
	}
	if brewPrefix != "" && token != "" && explicitAppDir == "" {
		shortTok := BrewShortToken(token)
		if isSafePathComponent(shortTok) {
			if cfgDir := sys.readCaskMetadataAppDir(filepath.Join(brewPrefix, "Caskroom", shortTok, ".metadata", "config.json")); cfgDir != "" {
				explicitAppDir = cfgDir
			}
		}
	}
	return ResolveCaskAppPath(appName, explicitAppDir)
}

// RefreshLaunchServices re-registers an updated or restored .app bundle with macOS
// LaunchServices (`lsregister -f <appPath>` without `--`, which lsregister rejects with exit 255).
func RefreshLaunchServices(ctx context.Context, r runner.Runner, appPath string) {
	if r == nil || strings.ContainsAny(appPath, "\x00\r\n") {
		return
	}
	appPath = filepath.Clean(strings.TrimSpace(appPath))
	if !filepath.IsAbs(appPath) || strings.HasPrefix(appPath, "-") {
		return
	}
	if !strings.HasSuffix(strings.ToLower(appPath), ".app") || strings.EqualFold(filepath.Base(appPath), ".app") {
		return
	}
	if protectedUserPath(appPath) {
		return
	}
	info, err := os.Lstat(appPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return
	}
	if _, err := os.Stat(lsRegisterBin); err != nil {
		return
	}
	_ = r.Run(ctx, runner.CmdSpec{
		Name:    lsRegisterBin,
		Args:    []string{"-f", appPath},
		Timeout: 5 * time.Second,
	})
}
