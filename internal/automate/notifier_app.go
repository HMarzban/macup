package automate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

//go:embed assets/AppIcon.icns
var embeddedAppIconICNS []byte

const (
	NotifierBundleID        = "dev.macup.app"
	NotifierAppName         = "macup.app"
	notifierSchemaVersion   = "v2"
	notifyActionFile        = "notify-action.json"
	notifyPayloadPrefix     = "notify-"
	notifyPayloadSuffix     = ".txt"
	notifierLockFile        = "notifier.lock"
	notifierBuildTimeout    = 20 * time.Second
	notifierDeliverTimeout  = 6 * time.Second
	notifierFallbackTimeout = 5 * time.Second
	notifyStalePayloadAge   = 5 * time.Minute
)

// Notification describes a structured macOS Notification Center alert with
// title, subtitle, body, and an optional macup:// click deeplink.
type Notification struct {
	Title    string
	Subtitle string
	Body     string
	DeepLink string
	// Transient banners (the test one) leave a real alert's click target alone.
	Transient bool
}

// NotifierConfig controls where the native macup.app notification helper and
// action files live. Tests must populate AppDir and StateDir inside t.TempDir().
type NotifierConfig struct {
	AppDir   string // default: ~/Library/Application Support/macup
	StateDir string // default: ~/.local/share/macup
	MacupBin string // resolved executable path for click-to-open callbacks
	Terminal string // optional preferred terminal app (from $TERM_PROGRAM / daemon-state)
}

// NotifyAction is persisted to notify-action.json (0600) so clicking the banner
// opens the exact matching macup view in the user's preferred terminal.
type NotifyAction struct {
	URL       string    `json:"url"`
	Terminal  string    `json:"terminal,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type deepLinkRouteSpec struct {
	canonical   string
	args        []string
	interactive bool
}

// deepLinkRoutes is the single source of truth for allowlisted macup:// routes,
// their CLI arguments, and whether they launch a full-screen interactive TUI.
// No route may start an upgrade: any web page or app can open a macup:// URL.
var deepLinkRoutes = map[string]deepLinkRouteSpec{
	"":          {canonical: "report", args: []string{"report"}, interactive: true},
	"report":    {canonical: "report", args: []string{"report"}, interactive: true},
	"overview":  {canonical: "report", args: []string{"report"}, interactive: true},
	"changes":   {canonical: "changes", args: []string{"report", "--tab", "changes"}, interactive: true},
	"attention": {canonical: "attention", args: []string{"report", "--tab", "attention"}, interactive: true},
	"steps":     {canonical: "steps", args: []string{"report", "--tab", "steps"}, interactive: true},
	"logs":      {canonical: "logs", args: []string{"report", "--tab", "logs"}, interactive: true},
	"apps":      {canonical: "apps", args: []string{"report", "--tab", "apps"}, interactive: true},
	"history":   {canonical: "history", args: []string{"report", "--tab", "history"}, interactive: true},
	"autopilot": {canonical: "autopilot", args: []string{"autopilot"}, interactive: true},
	"rollback":  {canonical: "rollback", args: []string{"rollback"}, interactive: false},
	"doctor":    {canonical: "doctor", args: []string{"doctor"}, interactive: false},
	"plan":      {canonical: "plan", args: []string{"plan"}, interactive: false},
	"status":    {canonical: "status", args: []string{"status"}, interactive: false},
	"settings":  {canonical: "settings", args: []string{"settings"}, interactive: true},
	"check":     {canonical: "check", args: []string{"check"}, interactive: true},
}

// DefaultNotifierAppDir returns ~/Library/Application Support/macup.
func DefaultNotifierAppDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, "Library", "Application Support", "macup")
}

// NotifierAppPath returns the full path to macup.app inside appDir.
func NotifierAppPath(appDir string) string {
	if strings.TrimSpace(appDir) == "" {
		appDir = DefaultNotifierAppDir()
	}
	if appDir == "" {
		return ""
	}
	return filepath.Join(appDir, NotifierAppName)
}

// NotifierInstalled reports whether the ad-hoc signed macup.app helper bundle exists on disk.
func NotifierInstalled(appDir string) bool {
	appPath := NotifierAppPath(appDir)
	if appPath == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(appPath, "Contents", "MacOS", "applet"))
	return err == nil && !st.IsDir()
}

// ParseDeepLink validates a macup:// URL (or bare route name) against a strict
// static allowlist and returns the canonical route and CLI arguments to execute.
func ParseDeepLink(raw string) (route string, args []string, ok bool) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "://") {
		if strings.ContainsAny(s, "?#") {
			return "", nil, false
		}
		u, err := url.Parse(s)
		// An opaque URL (macup:run://x) has no host or path and would read as "report".
		if err != nil || u.Opaque != "" || !strings.EqualFold(u.Scheme, "macup") {
			return "", nil, false
		}
		// Reject userinfo, queries, fragments, or nested paths beyond a single route token.
		if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return "", nil, false
		}
		host := strings.ToLower(strings.TrimSpace(u.Host))
		pathSeg := strings.ToLower(strings.Trim(strings.TrimSpace(u.Path), "/"))
		if host != "" && pathSeg != "" {
			if host == "report" {
				s = pathSeg
			} else {
				return "", nil, false
			}
		} else if host != "" {
			s = host
		} else {
			s = pathSeg
		}
	} else {
		s = strings.ToLower(s)
	}

	spec, found := deepLinkRoutes[s]
	if !found {
		return "", nil, false
	}
	return spec.canonical, append([]string(nil), spec.args...), true
}

// IsInteractiveRoute reports whether a validated deeplink route launches a full-screen TUI
// (as opposed to a static report card that should pause before closing a fresh terminal window).
func IsInteractiveRoute(route string) bool {
	key := strings.ToLower(strings.TrimSpace(route))
	if key == "" {
		return false
	}
	spec, found := deepLinkRoutes[key]
	return found && spec.interactive
}

// NormalizeTerminalApp maps $TERM_PROGRAM or user preference to a strictly allowlisted
// macOS terminal application name. Returns "" when unrecognized.
func NormalizeTerminalApp(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, ".app")
	switch s {
	case "iterm", "iterm2":
		return "iTerm"
	case "ghostty":
		return "Ghostty"
	case "warp", "warpterminal":
		return "Warp"
	case "wezterm":
		return "WezTerm"
	case "kitty":
		return "kitty"
	case "alacritty":
		return "Alacritty"
	case "apple_terminal", "terminal":
		return "Terminal"
	default:
		return ""
	}
}

// DetectInstalledTerminal returns preferred (if valid and installed) or the best
// available macOS terminal app, falling back to "Terminal".
func DetectInstalledTerminal(preferred string) string {
	home, _ := os.UserHomeDir()
	realHome := canonicalHomeDir(home)
	dirs := terminalAppSearchDirs(home, realHome)
	if norm := NormalizeTerminalApp(preferred); norm != "" && isTerminalAppInstalledInDirs(norm, dirs, home, realHome) {
		return norm
	}
	for _, cand := range []string{"Ghostty", "iTerm", "Warp", "WezTerm", "kitty", "Alacritty", "Terminal"} {
		if isTerminalAppInstalledInDirs(cand, dirs, home, realHome) {
			return cand
		}
	}
	return "Terminal"
}

func terminalAppSearchDirs(home, realHome string) []string {
	dirs := []string{"/Applications"}
	if home != "" {
		userApps := filepath.Join(home, "Applications")
		if _, ok := unprotectedPathWithRealHome(userApps, home, realHome); ok {
			dirs = append(dirs, userApps)
		}
	}
	return dirs
}

func isTerminalAppInstalled(appName string) bool {
	home, _ := os.UserHomeDir()
	realHome := canonicalHomeDir(home)
	return isTerminalAppInstalledInDirs(appName, terminalAppSearchDirs(home, realHome), home, realHome)
}

func isTerminalAppInstalledInDirs(appName string, dirs []string, home, realHome string) bool {
	if appName == "Terminal" {
		return true
	}
	bundle := appName + ".app"
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, bundle)
		if home != "" {
			if _, ok := unprotectedPathWithRealHome(cand, home, realHome); !ok {
				continue
			}
		}
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

// SaveNotifyAction persists the latest clickable deeplink target into stateDir/notify-action.json (0600).
func SaveNotifyAction(stateDir string, act NotifyAction) error {
	if strings.TrimSpace(stateDir) == "" {
		return fmt.Errorf("empty stateDir")
	}
	if act.UpdatedAt.IsZero() {
		act.UpdatedAt = time.Now()
	}
	if _, _, ok := ParseDeepLink(act.URL); !ok {
		act.URL = "macup://report"
	}
	act.Terminal = NormalizeTerminalApp(act.Terminal)
	data, err := json.MarshalIndent(act, "", "  ")
	if err != nil {
		return err
	}
	return state.WriteAtomic(filepath.Join(stateDir, notifyActionFile), append(data, '\n'), 0o600)
}

// LoadNotifyAction reads the last persisted deeplink action from stateDir/notify-action.json.
func LoadNotifyAction(stateDir string) (NotifyAction, error) {
	if strings.TrimSpace(stateDir) == "" {
		return NotifyAction{}, fmt.Errorf("empty stateDir")
	}
	data, err := state.ReadSafeFile(stateDir, notifyActionFile, 64*1024)
	if err != nil {
		return NotifyAction{}, err
	}
	var act NotifyAction
	if err := json.Unmarshal(data, &act); err != nil {
		return NotifyAction{}, err
	}
	return act, nil
}

// BuildLaunchCommandScript builds a strict POSIX sh launcher script that invokes
// macupBin with strictly allowlisted arguments (zero unquoted user input).
func BuildLaunchCommandScript(macupBin string, route string, args []string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("# macup deeplink launcher (auto-generated)\n")
	b.WriteString("export PATH=\"$HOME/.local/bin:/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH\"\n")
	b.WriteString("export LANG=\"${LANG:-en_US.UTF-8}\"\n")
	if exports := launcherExports(macupBin); exports != "" {
		b.WriteString(strings.TrimSuffix(exports, "; ") + "\n")
	}
	b.WriteString(runner.ShellQuote(macupBin))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(runner.ShellQuote(a))
	}
	b.WriteByte('\n')
	if !IsInteractiveRoute(route) {
		b.WriteString("printf '\\nPress Enter to close... '\n")
		b.WriteString("read -r _\n")
	}
	return b.String()
}

// LaunchDeepLink writes a 0700 launcher script inside stateDir and opens it in
// the user's preferred macOS terminal via /usr/bin/open (zero TCC/Automation prompts).
func LaunchDeepLink(ctx context.Context, r runner.Runner, stateDir, macupBin, rawURL, preferredTerm string) (route string, err error) {
	if r == nil {
		return "", fmt.Errorf("nil runner")
	}
	route, args, ok := ParseDeepLink(rawURL)
	if !ok {
		return "", fmt.Errorf("unsupported macup deeplink %q", rawURL)
	}
	if strings.TrimSpace(stateDir) == "" {
		return "", fmt.Errorf("empty stateDir")
	}
	if strings.TrimSpace(macupBin) == "" {
		macupBin = ResolveStableBinaryPath("")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", err
	}
	// Terminal may read the script after the next click. Keep one per allowlisted route.
	scriptPath := filepath.Join(stateDir, "open-"+route+".command")
	script := BuildLaunchCommandScript(macupBin, route, args)
	if err := state.WriteAtomic(scriptPath, []byte(script), 0o700); err != nil {
		return "", err
	}

	termApp := DetectInstalledTerminal(preferredTerm)
	openArgs := terminalOpenArgs(termApp, scriptPath)
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/bin/open",
		Args:    openArgs,
		Timeout: 5 * time.Second,
	})
	if res.ExitCode != 0 {
		return route, fmt.Errorf("open terminal failed (exit %d)", res.ExitCode)
	}
	return route, nil
}

func terminalOpenArgs(termApp, scriptPath string) []string {
	switch termApp {
	case "Ghostty":
		return []string{"-n", "-a", "Ghostty", "--args", "-e", "/bin/sh", scriptPath}
	case "Alacritty":
		return []string{"-n", "-a", "Alacritty", "--args", "-e", "/bin/sh", scriptPath}
	case "WezTerm":
		return []string{"-n", "-a", "WezTerm", "--args", "start", "--", "/bin/sh", scriptPath}
	case "kitty":
		return []string{"-n", "-a", "kitty", "--args", "/bin/sh", scriptPath}
	case "Warp":
		return []string{"-a", "Warp", "--", scriptPath}
	case "iTerm":
		return []string{"-a", "iTerm", "--", scriptPath}
	case "Terminal":
		return []string{"-a", "Terminal", "--", scriptPath}
	default:
		return []string{"--", scriptPath}
	}
}

func notifierStampMatches(appPath, stampPath, wantStamp string) bool {
	if st, serr := os.Stat(filepath.Join(appPath, "Contents", "MacOS", "applet")); serr != nil || st.IsDir() {
		return false
	}
	cur, rerr := os.ReadFile(stampPath)
	return rerr == nil && strings.TrimSpace(string(cur)) == wantStamp
}

func lockNotifierDir(appDir string) (unlock func(), err error) {
	lockPath := filepath.Join(appDir, notifierLockFile)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open notifier lock: %w", err)
	}
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			_ = f.Close()
			return nil, fmt.Errorf("lock notifier dir: %w", err)
		}
		break
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// swapNotifierBundle atomically replaces appPath with tmpApp, restoring the previous
// bundle if the rename into place fails. Backup lives inside tmpDir so the caller's
// deferred os.RemoveAll(tmpDir) removes it cleanly on success.
func swapNotifierBundle(tmpApp, appPath, tmpDir string) error {
	var (
		backupApp string
		hasBackup bool
	)
	if st, lerr := os.Lstat(appPath); lerr == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to overwrite symlinked %s", appPath)
		}
		backupApp = filepath.Join(tmpDir, "backup-"+NotifierAppName)
		if err := os.Rename(appPath, backupApp); err != nil {
			return err
		}
		hasBackup = true
	} else if !os.IsNotExist(lerr) {
		return lerr
	}

	if err := os.Rename(tmpApp, appPath); err != nil {
		if hasBackup {
			_ = os.Rename(backupApp, appPath)
		}
		return err
	}
	return nil
}

// EnsureNotifierApp creates or refreshes the ad-hoc signed macup.app helper bundle
// with the embedded macup AppIcon.icns and macup:// URL scheme handler.
func EnsureNotifierApp(ctx context.Context, r runner.Runner, cfg NotifierConfig) (appPath string, created bool, err error) {
	if r == nil {
		return "", false, fmt.Errorf("nil runner")
	}
	appDir := strings.TrimSpace(cfg.AppDir)
	if appDir == "" {
		appDir = DefaultNotifierAppDir()
	}
	if appDir == "" {
		return "", false, fmt.Errorf("notifier requires appDir")
	}
	macupBin := strings.TrimSpace(cfg.MacupBin)
	if macupBin == "" {
		macupBin = ResolveStableBinaryPath("")
	}

	appPath = filepath.Join(appDir, NotifierAppName)
	stampPath := filepath.Join(appDir, ".notifier-stamp")
	wantStamp := notifierBundleStamp(appDir, macupBin)

	// Reject symlinked appDir or appPath before reading cache or touching disk.
	if st, lerr := os.Lstat(appDir); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("refusing symlinked notifier app dir")
	}
	if st, lerr := os.Lstat(appPath); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("refusing symlinked notifier bundle %s", appPath)
	}

	if notifierStampMatches(appPath, stampPath, wantStamp) {
		return appPath, false, nil
	}

	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return "", false, err
	}
	if st, lerr := os.Lstat(appDir); lerr != nil || st.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("refusing symlinked notifier app dir")
	}

	unlock, err := lockNotifierDir(appDir)
	if err != nil {
		return "", false, err
	}
	defer unlock()

	// Re-check symlinks and stamp cache under the lock in case a concurrent process just rebuilt it.
	if st, lerr := os.Lstat(appPath); lerr == nil && st.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("refusing symlinked notifier bundle %s", appPath)
	}
	if notifierStampMatches(appPath, stampPath, wantStamp) {
		return appPath, false, nil
	}

	if _, err := r.LookPath("/usr/bin/osacompile"); err != nil {
		return "", false, fmt.Errorf("osacompile unavailable: %w", err)
	}

	tmpDir, err := os.MkdirTemp(appDir, ".macup-notifier-build-*")
	if err != nil {
		return "", false, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	srcPath := filepath.Join(tmpDir, "notifier.applescript")
	scriptSrc, err := buildNotifierAppleScript(appDir, macupBin)
	if err != nil {
		return "", false, err
	}
	if err := os.WriteFile(srcPath, []byte(scriptSrc), 0o600); err != nil {
		return "", false, err
	}

	tmpApp := filepath.Join(tmpDir, NotifierAppName)
	comp := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/bin/osacompile",
		Args:    []string{"-o", tmpApp, "--", srcPath},
		Timeout: 12 * time.Second,
	})
	if comp.ExitCode != 0 {
		return "", false, fmt.Errorf("osacompile failed (exit %d)", comp.ExitCode)
	}

	resDir := filepath.Join(tmpApp, "Contents", "Resources")
	if err := os.MkdirAll(resDir, 0o755); err != nil {
		return "", false, err
	}
	if err := os.WriteFile(filepath.Join(resDir, "AppIcon.icns"), embeddedAppIconICNS, 0o644); err != nil {
		return "", false, err
	}
	// Remove default applet.icns so macOS never falls back to the AppleScript scroll icon.
	_ = os.Remove(filepath.Join(resDir, "applet.icns"))

	plistXML := buildNotifierInfoPlist(config.Version)
	if err := os.WriteFile(filepath.Join(tmpApp, "Contents", "Info.plist"), []byte(plistXML), 0o644); err != nil {
		return "", false, err
	}

	sign := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/bin/codesign",
		Args:    []string{"--force", "--deep", "--sign", "-", "--", tmpApp},
		Timeout: 8 * time.Second,
	})
	if sign.ExitCode != 0 {
		return "", false, fmt.Errorf("codesign notifier failed (exit %d)", sign.ExitCode)
	}

	if err := swapNotifierBundle(tmpApp, appPath, tmpDir); err != nil {
		return "", false, err
	}
	_ = state.WriteAtomic(stampPath, []byte(wantStamp+"\n"), 0o600)

	// Register bundle icon and macup:// URL scheme in LaunchServices (best-effort).
	RefreshLaunchServices(ctx, r, appPath)
	return appPath, true, nil
}

func generateNotifyToken() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func writeNotifyPayload(appDir, token string, payload []byte) (string, error) {
	st, err := os.Lstat(appDir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("refusing unsafe notifier appDir")
	}
	payloadPath := filepath.Join(appDir, notifyPayloadPrefix+token+notifyPayloadSuffix)
	if err := state.WriteAtomic(payloadPath, payload, 0o600); err != nil {
		return "", err
	}
	return payloadPath, nil
}

func cleanupStaleNotifyPayloads(appDir string, maxAge time.Duration) {
	if appDir == "" || maxAge <= 0 {
		return
	}
	entries, err := os.ReadDir(appDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, notifyPayloadPrefix) || !strings.HasSuffix(name, notifyPayloadSuffix) {
			continue
		}
		if e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, ierr := e.Info()
		if ierr != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(appDir, name))
	}
}

func notifierBundleStamp(appDir, macupBin string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(notifierSchemaVersion + "|" + config.Version + "|" + appDir + "|" + macupBin + "|" + launcherExports(macupBin) + "|"))
	_, _ = h.Write(embeddedAppIconICNS)
	return hex.EncodeToString(h.Sum(nil))
}

func escapeAppleScriptString(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", fmt.Errorf("invalid control character in path")
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s, nil
}

func buildNotifierAppleScript(appDir, macupBin string) (string, error) {
	escDir, err := escapeAppleScriptString(appDir)
	if err != nil {
		return "", err
	}
	escBin, err := escapeAppleScriptString(macupBin)
	if err != nil {
		return "", err
	}
	escExports, err := escapeAppleScriptString(launcherExports(macupBin))
	if err != nil {
		return "", err
	}
	// Declare the system dictionary explicitly. In a background session osacompile
	// may otherwise fail to resolve "path to", "display notification" and "open location".
	return fmt.Sprintf(`using terms from application "/System/Library/ScriptingAdditions/StandardAdditions.osax"
property appDir : "%s"
property defaultBin : "%s"
property launcherEnv : "%s"

on resolveMacupBin()
	set candidates to {defaultBin, (POSIX path of (path to home folder)) & ".local/bin/macup", "/opt/workbrew/bin/macup", "/opt/homebrew/bin/macup", "/usr/local/bin/macup"}
	repeat with p in candidates
		try
			do shell script "/bin/test -x " & quoted form of (p as text)
			return p as text
		end try
	end repeat
	return defaultBin
end resolveMacupBin

on isValidHexToken(tok)
	set hexChars to "0123456789abcdefABCDEF"
	set n to length of tok
	if n < 16 or n > 64 then return false
	repeat with i from 1 to n
		if hexChars does not contain (character i of tok) then return false
	end repeat
	return true
end isValidHexToken

on handleTrigger()
	set tok to ""
	try
		set tok to (system attribute "MACUP_NOTIFY_TOKEN") as text
	end try
	if tok is not "" then
		if not my isValidHexToken(tok) then return
		set payloadPath to appDir & "/%s" & tok & "%s"
		set hasPayload to false
		try
			set rawTxt to read (POSIX file payloadPath) as «class utf8»
			set hasPayload to true
		end try
		try
			do shell script "/bin/rm -f -- " & quoted form of payloadPath
		end try
		if hasPayload then
			set ls to paragraphs of rawTxt
			set nTitle to "macup"
			set nSub to ""
			set nBody to ""
			if (count of ls) >= 1 and (item 1 of ls) is not "" then set nTitle to item 1 of ls
			if (count of ls) >= 2 then set nSub to item 2 of ls
			if (count of ls) >= 3 then set nBody to item 3 of ls
			if nBody is not "" then
				if nSub is not "" then
					display notification nBody with title nTitle subtitle nSub
				else
					display notification nBody with title nTitle
				end if
			end if
		end if
		return
	end if
	set binPath to my resolveMacupBin()
	try
		do shell script "export PATH=\"$HOME/.local/bin:/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH\"; export LANG=\"${LANG:-en_US.UTF-8}\"; " & launcherEnv & (quoted form of binPath) & " open >/dev/null 2>&1 &"
	end try
end handleTrigger

on run
	my handleTrigger()
end run

on reopen
	my handleTrigger()
end reopen

on open location theURL
	set binPath to my resolveMacupBin()
	try
		do shell script "export PATH=\"$HOME/.local/bin:/opt/workbrew/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:$PATH\"; export LANG=\"${LANG:-en_US.UTF-8}\"; " & launcherEnv & (quoted form of binPath) & " open -- " & quoted form of (theURL as text) & " >/dev/null 2>&1 &"
	end try
end open location
end using terms from
`, escDir, escBin, escExports, notifyPayloadPrefix, notifyPayloadSuffix), nil
}

func buildNotifierInfoPlist(version string) string {
	ver := strings.TrimSpace(stripXMLControlBytes(version))
	if ver == "" {
		ver = strings.TrimSpace(stripXMLControlBytes(config.Version))
	}
	if ver == "" {
		ver = "6.4.0"
	}
	escVer := xmlEscape(ver)
	escID := xmlEscape(NotifierBundleID)
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleDisplayName</key>
	<string>macup</string>
	<key>CFBundleExecutable</key>
	<string>applet</string>
	<key>CFBundleIconFile</key>
	<string>AppIcon.icns</string>
	<key>CFBundleIdentifier</key>
	<string>%s</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>macup</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>%s</string>
	<key>CFBundleSignature</key>
	<string>aplt</string>
	<key>CFBundleVersion</key>
	<string>%s</string>
	<key>LSMinimumSystemVersion</key>
	<string>13.0</string>
	<key>LSUIElement</key>
	<true/>
	<key>CFBundleURLTypes</key>
	<array>
		<dict>
			<key>CFBundleURLName</key>
			<string>%s.deeplink</string>
			<key>CFBundleURLSchemes</key>
			<array>
				<string>macup</string>
			</array>
		</dict>
	</array>
</dict>
</plist>
`, escID, escVer, escVer, escID)
}

func sanitizeNotifyLine(s string) string {
	return state.SanitizeSingleLine(s)
}
