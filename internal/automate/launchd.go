package automate

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const (
	AgentLabel                 = "dev.macup.agent"
	FastTickIntervalSec        = 900             // 15m fast-tick (0 MB idle RAM; ~8ms no-op exit)
	DefaultThrottleIntervalSec = 120             // prevent rapid launchd respawn loops
	DefaultDaemonLogMaxBytes   = 2 * 1024 * 1024 // 2 MiB rotation threshold (keep 1 archive)
)

// PlistPath returns the LaunchAgent plist path for the current user.
// Honors MACUP_LAUNCHAGENTS_DIR so automated tests never touch ~/Library/LaunchAgents.
func PlistPath() string {
	if dir := strings.TrimSpace(os.Getenv("MACUP_LAUNCHAGENTS_DIR")); dir != "" {
		return filepath.Join(dir, AgentLabel+".plist")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", AgentLabel+".plist")
}

// AgentInfo summarizes the installed and runtime status of the macup LaunchAgent.
type AgentInfo struct {
	Installed  bool   `json:"installed"`
	Loaded     bool   `json:"loaded"`
	Paused     bool   `json:"paused"`
	Mode       string `json:"mode,omitempty"`
	Schedule   string `json:"schedule,omitempty"`
	BinaryPath string `json:"binary_path,omitempty"`
	StalePath  bool   `json:"stale_path,omitempty"` // the plist points inside a version folder
	PlistPath  string `json:"plist_path"`
	LogPath    string `json:"log_path"`
	PID        int    `json:"pid,omitempty"`
	LastExit   int    `json:"last_exit,omitempty"`
	// BinaryWarning says why the agent would not run the macup you expect.
	BinaryWarning string `json:"binary_warning,omitempty"`
}

// ResolveStableBinaryPath returns a symlink-stable binary path for launchd ProgramArguments
// so `brew upgrade macup` or `make install` never breaks the LaunchAgent.
// Never uses filepath.EvalSymlinks to dereference into a versioned /Cellar/ directory.
func ResolveStableBinaryPath(exePath string) string {
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		exePath, _ = os.Executable()
	}
	exePath = strings.TrimSpace(exePath)
	if exePath == "" {
		return ""
	}
	if abs, err := filepath.Abs(exePath); err == nil {
		exePath = abs
	} else {
		exePath = filepath.Clean(exePath)
	}

	brewPrefixes := []string{"/opt/workbrew", "/opt/homebrew", "/usr/local"}
	stableCandidates := make([]string, 0, len(brewPrefixes)+1)
	for _, pfx := range brewPrefixes {
		stableCandidates = append(stableCandidates, pfx+"/bin/macup")
	}
	if home, _ := os.UserHomeDir(); home != "" {
		stableCandidates = append(stableCandidates, filepath.Join(home, ".local", "bin", "macup"))
	}

	// Already a canonical stable path.
	for _, cand := range stableCandidates {
		if exePath == cand {
			return cand
		}
	}

	// If running from a versioned Homebrew/Workbrew Cellar path, map directly to its stable bin symlink.
	for _, pfx := range brewPrefixes {
		if strings.Contains(exePath, pfx+"/Cellar/") {
			if bin := pfx + "/bin/macup"; isExecutableFile(bin) {
				return bin
			}
		}
	}

	// If any stable candidate points to the exact same file/inode as exePath, prefer the stable path.
	if exeInfo, err := os.Stat(exePath); err == nil {
		for _, cand := range stableCandidates {
			if candInfo, cerr := os.Stat(cand); cerr == nil && os.SameFile(exeInfo, candInfo) {
				return cand
			}
		}
	}

	// Custom Homebrew prefixes, aqua and mise keep their own stable launcher.
	if v, ok := findVersionedInstall(exePath); ok && isExecutableFile(v.proxy) {
		return v.proxy
	}

	return exePath
}

func isExecutableFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

// FormatScheduleCadence formats the human-readable scan cadence from ScheduleConfig.
func FormatScheduleCadence(sc config.ScheduleConfig) string {
	if sc.Hour >= 0 && sc.Hour <= 23 {
		m := sc.Minute
		if m < 0 || m > 59 {
			m = 0
		}
		return fmt.Sprintf("daily at %02d:%02d", sc.Hour, m)
	}
	hrs := sc.IntervalHours
	if hrs < 1 {
		hrs = 6
	}
	return fmt.Sprintf("every %dh", hrs)
}

var (
	launchdCAPathKeys = map[string]bool{
		"SSL_CERT_FILE":       true,
		"SSL_CERT_DIR":        true,
		"NODE_EXTRA_CA_CERTS": true,
		"REQUESTS_CA_BUNDLE":  true,
		"CURL_CA_BUNDLE":      true,
		"GIT_SSL_CAINFO":      true,
		"HOMEBREW_CURLRC":     true,
	}
	// Config files (or lists of them) that aqua and mise launchers read.
	launchdConfigFileKeys = map[string]bool{
		"AQUA_CONFIG":             true,
		"AQUA_GLOBAL_CONFIG":      true,
		"MISE_GLOBAL_CONFIG_FILE": true,
	}
	launchdRoutingKeys = map[string]bool{
		"HOMEBREW_FORCE_BREW_WRAPPER": true,
		"HOMEBREW_API_DOMAIN":         true,
		"HOMEBREW_BOTTLE_DOMAIN":      true,
		"HOMEBREW_ARTIFACT_DOMAIN":    true,
		"HOMEBREW_CASK_OPTS":          true,
		"HOMEBREW_PREFIX":             true,
		"GOPRIVATE":                   true,
		"GONOPROXY":                   true,
		"GONOSUMDB":                   true,
		"GOPATH":                      true,
		"GOBIN":                       true,
		"NO_PROXY":                    true,
		"no_proxy":                    true,
		"MACUP_CONFIG":                true,
		"MACUP_BREW":                  true,
	}
	launchdDomainURLKeys = map[string]bool{
		"HOMEBREW_API_DOMAIN":      true,
		"HOMEBREW_BOTTLE_DOMAIN":   true,
		"HOMEBREW_ARTIFACT_DOMAIN": true,
	}
	launchdToolchainRootKeys = map[string]bool{
		"AQUA_ROOT_DIR":          true,
		"MISE_CONFIG_DIR":        true,
		"XDG_CONFIG_HOME":        true,
		"XDG_DATA_HOME":          true,
		"XDG_STATE_HOME":         true,
		"XDG_CACHE_HOME":         true,
		"HOMEBREW_CACHE":         true,
		"NVM_DIR":                true,
		"FNM_DIR":                true,
		"VOLTA_HOME":             true,
		"PNPM_HOME":              true,
		"NPM_CONFIG_PREFIX":      true,
		"CARGO_HOME":             true,
		"RUSTUP_HOME":            true,
		"UV_PYTHON_INSTALL_DIR":  true,
		"PIXI_HOME":              true,
		"PYENV_ROOT":             true,
		"RBENV_ROOT":             true,
		"SDKMAN_DIR":             true,
		"ASDF_DATA_DIR":          true,
		"MISE_DATA_DIR":          true,
		"GEM_HOME":               true,
		"MIX_HOME":               true,
		"OPAMROOT":               true,
		"ELAN_HOME":              true,
		"KREW_ROOT":              true,
		"HELM_PLUGINS":           true,
		"HELM_REPOSITORY_CONFIG": true,
		"AZURE_EXTENSION_DIR":    true,
		"AZURE_CONFIG_DIR":       true,
	}
)

func stripXMLControlBytes(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' {
			return -1
		}
		if r == 0x7f || r == 0xfffe || r == 0xffff {
			return -1
		}
		return r
	}, s)
}

func isValidEnvVarName(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isAlpha := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && (i == 0 || !isDigit) {
			return false
		}
	}
	return true
}

func hasUnsafeURLInRoutingValue(key, val string) bool {
	if launchdDomainURLKeys[key] {
		u, err := url.Parse(val)
		return err != nil || u.Scheme == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != ""
	}
	if !strings.Contains(val, "://") {
		return false
	}
	for _, tok := range strings.Fields(val) {
		if !strings.Contains(tok, "://") {
			continue
		}
		if idx := strings.Index(tok, "="); idx >= 0 && strings.Contains(tok[idx+1:], "://") {
			tok = tok[idx+1:]
		}
		tok = strings.Trim(tok, `"'`)
		u, err := url.Parse(tok)
		if err != nil || u.User != nil || u.RawQuery != "" {
			return true
		}
	}
	return false
}

// CaptureLaunchdEnv filters environ against a strict static non-secret allowlist
// suitable for persisting into a LaunchAgent plist (mode 0600).
// Tokens and dynamic proxy variables (HTTPS_PROXY/HTTP_PROXY/ALL_PROXY) are never captured.
func CaptureLaunchdEnv(environ []string) (env map[string]string, warnings []string) {
	env = make(map[string]string)
	for _, kv := range environ {
		k, rawVal, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		isCA := launchdCAPathKeys[k]
		isRoute := launchdRoutingKeys[k]
		isRoot := launchdToolchainRootKeys[k]
		if launchdConfigFileKeys[k] {
			if files := usableConfigFiles(rawVal); files != "" {
				env[k] = files
			}
			continue
		}
		if !isCA && !isRoute && !isRoot {
			continue
		}

		val := strings.TrimSpace(stripXMLControlBytes(rawVal))
		if val == "" {
			continue
		}
		if runner.RedactSecrets(rawVal) != rawVal || runner.RedactSecrets(val) != val {
			warnings = append(warnings, fmt.Sprintf("skipped %s: value appears to contain credentials or secrets", k))
			continue
		}

		switch {
		case isRoute:
			if hasUnsafeURLInRoutingValue(k, val) {
				warnings = append(warnings, fmt.Sprintf("skipped %s: URL must not include credentials or query parameters", k))
				continue
			}
			env[k] = val

		case isCA, isRoot:
			if !filepath.IsAbs(val) {
				continue
			}
			clean := filepath.Clean(val)
			if clean == "/" || protectedUserPath(clean) {
				continue
			}
			st, err := os.Stat(clean)
			if err != nil {
				continue
			}
			dirOnly := (isRoot && k != "HELM_REPOSITORY_CONFIG") || k == "SSL_CERT_DIR"
			if dirOnly && !st.IsDir() {
				continue
			}
			if !dirOnly && !st.Mode().IsRegular() && !st.IsDir() {
				continue
			}
			env[k] = clean
		}
	}
	return env, warnings
}

func defaultLaunchdPath(binPath string) string {
	var parts []string
	if strings.HasPrefix(binPath, "/opt/workbrew/") {
		parts = append(parts, "/opt/workbrew/bin")
	} else if st, err := os.Stat("/opt/workbrew/bin"); err == nil && st.IsDir() {
		parts = append(parts, "/opt/workbrew/bin")
	}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		parts = append(parts,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".cargo", "bin"),
			filepath.Join(home, ".bun", "bin"),
		)
	}
	parts = append(parts,
		"/usr/local/go/bin",
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/usr/local/bin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	)
	return strings.Join(parts, ":")
}

// usableConfigFiles keeps the existing absolute files of a ":" separated list.
func usableConfigFiles(raw string) string {
	var keep []string
	for _, p := range filepath.SplitList(stripXMLControlBytes(raw)) {
		p = filepath.Clean(strings.TrimSpace(p))
		if !filepath.IsAbs(p) || protectedUserPath(p) || runner.RedactSecrets(p) != p {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, string(filepath.ListSeparator))
}

// BuildLaunchdPlist generates a deterministic macOS LaunchAgent XML plist for `macup daemon`,
// using a 15-minute StartInterval fast-tick (0 MB resident RAM, ~8ms no-op exit),
// ThrottleInterval=120, LowPriorityIO + LowPriorityBackgroundIO, Nice=10, NO WatchPaths,
// omitting hardcoded `--mode` so mode changes in config.toml take effect immediately,
// and merging sanitized extraEnv variables (sorted by key) alongside the canonical default PATH.
func BuildLaunchdPlist(binPath, logDir string, extraEnv map[string]string) string {
	return renderLaunchdPlist(binPath, logDir, launchdEnvVars(binPath, extraEnv, nil))
}

// launchdEnvVars is the whole environment the agent starts with. pathDirs go
// after the standard directories.
func launchdEnvVars(binPath string, extraEnv map[string]string, pathDirs []string) map[string]string {
	envVars := map[string]string{
		"PATH": strings.Join(append([]string{defaultLaunchdPath(binPath)}, pathDirs...), ":"),
	}
	for k, v := range extraEnv {
		if k == "PATH" || !isValidEnvVarName(k) {
			continue
		}
		cleaned := stripXMLControlBytes(v)
		if strings.TrimSpace(cleaned) == "" {
			continue
		}
		if runner.RedactSecrets(v) != v || runner.RedactSecrets(cleaned) != cleaned {
			continue
		}
		envVars[k] = cleaned
	}
	return envVars
}

func renderLaunchdPlist(binPath, logDir string, envVars map[string]string) string {
	logPath := filepath.Join(logDir, "daemon.log")
	keys := make([]string, 0, len(envVars))
	for k := range envVars {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var envXML strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&envXML, "\t\t<key>%s</key>\n\t\t<string>%s</string>\n", xmlEscape(k), xmlEscape(envVars[k]))
	}

	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>daemon</string>
	</array>
	<key>StartInterval</key>
	<integer>%d</integer>
	<key>ThrottleInterval</key>
	<integer>%d</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>LowPriorityIO</key>
	<true/>
	<key>LowPriorityBackgroundIO</key>
	<true/>
	<key>Nice</key>
	<integer>10</integer>
	<key>EnvironmentVariables</key>
	<dict>
%s	</dict>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, xmlEscape(AgentLabel), xmlEscape(binPath), FastTickIntervalSec, DefaultThrottleIntervalSec, envXML.String(), xmlEscape(logPath), xmlEscape(logPath))
}

// RotateDaemonLog rotates daemon.log -> daemon.log.1 and truncates daemon.log in place
// whenever it exceeds maxBytes. Using copy-then-truncate keeps launchd's O_APPEND file
// descriptor writing cleanly at offset 0 without losing lines or leaking unlinked inodes.
func RotateDaemonLog(logPath string, maxBytes int64) (bool, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultDaemonLogMaxBytes
	}
	src, err := os.OpenFile(logPath, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	defer src.Close()

	info, err := src.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() <= maxBytes {
		return false, nil
	}

	dir := filepath.Dir(logPath)
	tmp, err := os.CreateTemp(dir, ".daemon.log.rot-*")
	if err != nil {
		return false, err
	}
	tmpPath := tmp.Name()
	closed, committed := false, false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, src); err != nil {
		return false, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		return false, err
	}
	closed = true
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tmpPath, logPath+".1"); err != nil {
		return false, err
	}
	committed = true
	if err := src.Truncate(0); err != nil {
		return false, err
	}
	return true, nil
}

func xmlEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func guiDomain() string {
	return fmt.Sprintf("gui/%d", os.Getuid())
}

func serviceTarget() string {
	return fmt.Sprintf("gui/%d/%s", os.Getuid(), AgentLabel)
}

// Only a missing service establishes absence. A failed lookup is inconclusive.
func agentLoaded(ctx context.Context, r runner.Runner) (bool, error) {
	res := r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"print", serviceTarget()}, Timeout: 4 * time.Second})
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if res.TimedOut || res.Stalled {
		return false, fmt.Errorf("launchctl print timed out")
	}
	if res.ExitCode == 113 { // launchctl: could not find service
		return false, nil
	}
	if res.ExitCode != 0 || res.Err != nil {
		// The service description can include environment variables.
		return false, fmt.Errorf("cannot verify schedule registration (launchctl print exit %d)", res.ExitCode)
	}
	return true, nil
}

// ErrLaunchctlTimeout is a launchctl call that did not answer in time.
var ErrLaunchctlTimeout = errors.New("timed out")

func launchctlAction(ctx context.Context, r runner.Runner, action string, args ...string) error {
	timeout := 5 * time.Second
	if action == "bootstrap" || action == "kickstart" {
		timeout = 10 * time.Second
	}
	res := r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: append([]string{action}, args...), Timeout: timeout})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if res.TimedOut || res.Stalled {
		return fmt.Errorf("launchctl %s %w", action, ErrLaunchctlTimeout)
	}
	if res.ExitCode == 0 && res.Err == nil {
		return nil
	}
	if action == "bootout" {
		if loaded, err := agentLoaded(ctx, r); err == nil && !loaded {
			return nil
		}
	}
	return fmt.Errorf("launchctl %s failed (exit %d): %s", action, res.ExitCode, state.ToASCIIPlain(runner.RedactSecrets(res.Output)))
}

// InstallAgent writes the LaunchAgent plist (mode 0600) with optional extraEnv and
// registers it with launchctl. A failure leaves the previous plist, or none.
func InstallAgent(ctx context.Context, r runner.Runner, binPath, logDir string, extraEnv map[string]string) error {
	plistPath := PlistPath()
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	pathDirs := customBrewDirs(r)
	stableBin, err := agentBinary(ctx, r, binPath, launchdEnvVars(binPath, extraEnv, pathDirs))
	if err != nil {
		return err
	}
	content := renderLaunchdPlist(stableBin, logDir, launchdEnvVars(stableBin, extraEnv, pathDirs))

	previous, readErr := os.ReadFile(plistPath)
	hadPrevious, wasLoaded := readErr == nil, false
	if hadPrevious {
		wasLoaded, _ = agentLoaded(ctx, r)
	}
	if err := state.WriteAtomic(plistPath, []byte(content), 0o600); err != nil {
		return err
	}
	restore := func() {
		if hadPrevious {
			_ = state.WriteAtomic(plistPath, previous, 0o600)
		} else {
			_ = os.Remove(plistPath)
		}
	}

	// Cleanly replace any existing registration.
	if err := launchctlAction(ctx, r, "bootout", serviceTarget()); err != nil {
		restore()
		return err
	}
	err = launchctlAction(ctx, r, "enable", serviceTarget())
	if err == nil {
		err = launchctlAction(ctx, r, "bootstrap", guiDomain(), plistPath)
	}
	if err != nil {
		restore()
		if wasLoaded {
			_ = launchctlAction(context.WithoutCancel(ctx), r, "bootstrap", guiDomain(), plistPath)
		}
	}
	return err
}

// UninstallAgent unloads and removes the LaunchAgent plist.
func UninstallAgent(ctx context.Context, r runner.Runner) error {
	if err := launchctlAction(ctx, r, "bootout", serviceTarget()); err != nil {
		return err
	}
	err := os.Remove(PlistPath())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// PauseAgent disables and unloads the LaunchAgent without removing its plist.
func PauseAgent(ctx context.Context, r runner.Runner) error {
	if _, err := os.Stat(PlistPath()); err != nil {
		return fmt.Errorf("schedule not installed (run: macup schedule install)")
	}
	if err := launchctlAction(ctx, r, "disable", serviceTarget()); err != nil {
		return err
	}
	return launchctlAction(ctx, r, "bootout", serviceTarget())
}

// ResumeAgent re-enables and reloads a paused LaunchAgent.
func ResumeAgent(ctx context.Context, r runner.Runner) error {
	plist := PlistPath()
	if _, err := os.Stat(plist); err != nil {
		return fmt.Errorf("schedule not installed (run: macup schedule install)")
	}
	if err := launchctlAction(ctx, r, "enable", serviceTarget()); err != nil {
		return err
	}
	// Repeated resume is a no-op when the job is already registered.
	if loaded, err := agentLoaded(ctx, r); err != nil || loaded {
		return err
	}
	return launchctlAction(ctx, r, "bootstrap", guiDomain(), plist)
}

// KickstartAgent triggers an immediate LaunchAgent run. A run already in
// progress is left alone: "-k" would kill it halfway.
func KickstartAgent(ctx context.Context, r runner.Runner) error {
	return launchctlAction(ctx, r, "kickstart", serviceTarget())
}

var (
	reInterval   = regexp.MustCompile(`<key>StartInterval</key>\s*<integer>(\d+)</integer>`)
	reCalHour    = regexp.MustCompile(`<key>Hour</key>\s*<integer>(\d+)</integer>`)
	reCalMinute  = regexp.MustCompile(`<key>Minute</key>\s*<integer>(\d+)</integer>`)
	reProgFirst  = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]+)</string>`)
	reLaunchPID  = regexp.MustCompile(`(?m)^\s*pid\s*=\s*(\d+)`)
	reLaunchExit = regexp.MustCompile(`(?m)^\s*last exit code\s*=\s*(-?\d+)`)
)

// InspectAgent reports whether the LaunchAgent plist exists, is loaded, or is paused.
// When optional ScheduleConfig is provided, Mode & Schedule reflect live config.toml values
// (matching runtime fast-tick behavior); otherwise falls back to plist inspection.
func InspectAgent(ctx context.Context, r runner.Runner, logDir string, scOpt ...config.ScheduleConfig) AgentInfo {
	plist := PlistPath()
	info := AgentInfo{
		PlistPath: plist,
		LogPath:   filepath.Join(logDir, "daemon.log"),
	}
	data, err := os.ReadFile(plist)
	if err == nil {
		info.Installed = true
		src := string(data)
		if m := reProgFirst.FindStringSubmatch(src); len(m) == 2 {
			info.BinaryPath = strings.TrimSpace(m[1])
			info.StalePath = IsVersionedBinaryPath(info.BinaryPath)
		}
		if len(scOpt) > 0 {
			info.Mode = config.NormalizeScheduleMode(scOpt[0].Mode)
			info.Schedule = FormatScheduleCadence(scOpt[0])
		} else {
			if strings.Contains(src, "<string>smart-apply</string>") || strings.Contains(src, "<string>safe-apply</string>") {
				info.Mode = "smart-apply"
			} else {
				info.Mode = "prefetch"
			}
			if m := reInterval.FindStringSubmatch(src); len(m) == 2 {
				if sec, err := strconv.Atoi(m[1]); err == nil && sec > 0 {
					if sec%3600 == 0 {
						info.Schedule = fmt.Sprintf("every %dh", sec/3600)
					} else {
						info.Schedule = fmt.Sprintf("every %dm", sec/60)
					}
				}
			} else if hm := reCalHour.FindStringSubmatch(src); len(hm) == 2 {
				h, _ := strconv.Atoi(hm[1])
				mn := 0
				if mm := reCalMinute.FindStringSubmatch(src); len(mm) == 2 {
					mn, _ = strconv.Atoi(mm[1])
				}
				info.Schedule = fmt.Sprintf("daily at %02d:%02d", h, mn)
			}
		}
	}

	if r == nil {
		if info.BinaryPath != "" {
			info.BinaryWarning = binaryWarning(info.BinaryPath)
		}
		return info
	}

	if info.BinaryPath != "" {
		if info.BinaryWarning = binaryWarning(info.BinaryPath); info.BinaryWarning == "" {
			_, env, _ := readAgentPlist()
			info.BinaryWarning = agentVersionWarning(ctx, r, info.BinaryPath, env)
		}
	}

	// Check runtime loaded state.
	pr := r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"print", serviceTarget()}, Timeout: 4 * time.Second})
	if pr.ExitCode == 0 {
		info.Loaded = true
		if m := reLaunchPID.FindStringSubmatch(pr.Output); len(m) == 2 {
			info.PID, _ = strconv.Atoi(m[1])
		}
		if m := reLaunchExit.FindStringSubmatch(pr.Output); len(m) == 2 {
			info.LastExit, _ = strconv.Atoi(m[1])
		}
	}

	// Check disabled state.
	dis := r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"print-disabled", guiDomain()}, Timeout: 4 * time.Second})
	if dis.ExitCode == 0 {
		needle := `"` + AgentLabel + `"`
		for _, line := range strings.Split(dis.Output, "\n") {
			if strings.Contains(line, needle) && (strings.Contains(line, "=> disabled") || strings.Contains(line, "=> true")) {
				info.Paused = true
				break
			}
		}
	}
	return info
}
