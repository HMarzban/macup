package automate

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
	StalePath  bool   `json:"stale_path,omitempty"` // true if legacy plist points inside /Cellar/
	PlistPath  string `json:"plist_path"`
	LogPath    string `json:"log_path"`
	PID        int    `json:"pid,omitempty"`
	LastExit   int    `json:"last_exit,omitempty"`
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

	home, _ := os.UserHomeDir()
	stableCandidates := []string{
		"/opt/homebrew/bin/macup",
		"/usr/local/bin/macup",
	}
	if home != "" {
		stableCandidates = append(stableCandidates, filepath.Join(home, ".local", "bin", "macup"))
	}

	// Already a canonical stable path.
	for _, cand := range stableCandidates {
		if exePath == cand {
			return cand
		}
	}

	// If running from a versioned Homebrew Cellar path, map directly to Homebrew's stable bin symlink.
	if strings.Contains(exePath, "/opt/homebrew/Cellar/") {
		if isExecutableFile("/opt/homebrew/bin/macup") {
			return "/opt/homebrew/bin/macup"
		}
	}
	if strings.Contains(exePath, "/usr/local/Cellar/") {
		if isExecutableFile("/usr/local/bin/macup") {
			return "/usr/local/bin/macup"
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

// BuildLaunchdPlist generates a valid macOS LaunchAgent XML plist for `macup daemon`.
// Uses a 15-minute StartInterval fast-tick (0 MB resident RAM, ~8ms no-op exit),
// ThrottleInterval=120, LowPriorityIO + LowPriorityBackgroundIO, Nice=10, NO WatchPaths,
// and omits hardcoded `--mode` so mode changes in config.toml take effect immediately.
func BuildLaunchdPlist(binPath string, _ config.ScheduleConfig, logDir string) string {
	logPath := filepath.Join(logDir, "daemon.log")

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
		<key>PATH</key>
		<string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
	</dict>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, xmlEscape(AgentLabel), xmlEscape(binPath), FastTickIntervalSec, DefaultThrottleIntervalSec, xmlEscape(logPath), xmlEscape(logPath))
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
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return false, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return false, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return false, err
	}
	if err := os.Rename(tmpPath, logPath+".1"); err != nil {
		_ = os.Remove(tmpPath)
		return false, err
	}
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

// InstallAgent writes the LaunchAgent plist and registers it with launchctl.
func InstallAgent(ctx context.Context, r runner.Runner, binPath string, sc config.ScheduleConfig, logDir string) error {
	plist := PlistPath()
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return err
	}
	stableBin := ResolveStableBinaryPath(binPath)
	if stableBin == "" || !filepath.IsAbs(stableBin) {
		return fmt.Errorf("cannot resolve absolute binary path for LaunchAgent")
	}
	content := BuildLaunchdPlist(stableBin, sc, logDir)
	if err := state.WriteAtomic(plist, []byte(content), 0o644); err != nil {
		return err
	}

	// Cleanly replace any existing registration.
	_ = r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"bootout", serviceTarget()}, Timeout: 5 * time.Second})
	_ = r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"enable", serviceTarget()}, Timeout: 5 * time.Second})
	res := r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"bootstrap", guiDomain(), plist}, Timeout: 10 * time.Second})
	if res.ExitCode != 0 {
		return fmt.Errorf("launchctl bootstrap failed: %s", strings.TrimSpace(res.Output))
	}
	return nil
}

// UninstallAgent unloads and removes the LaunchAgent plist.
func UninstallAgent(ctx context.Context, r runner.Runner) error {
	_ = r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"bootout", serviceTarget()}, Timeout: 5 * time.Second})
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
	_ = r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"disable", serviceTarget()}, Timeout: 5 * time.Second})
	_ = r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"bootout", serviceTarget()}, Timeout: 5 * time.Second})
	return nil
}

// ResumeAgent re-enables and reloads a paused LaunchAgent.
func ResumeAgent(ctx context.Context, r runner.Runner) error {
	plist := PlistPath()
	if _, err := os.Stat(plist); err != nil {
		return fmt.Errorf("schedule not installed (run: macup schedule install)")
	}
	_ = r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"enable", serviceTarget()}, Timeout: 5 * time.Second})
	res := r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"bootstrap", guiDomain(), plist}, Timeout: 10 * time.Second})
	if res.ExitCode != 0 && !strings.Contains(strings.ToLower(res.Output), "already") {
		return fmt.Errorf("launchctl bootstrap failed: %s", strings.TrimSpace(res.Output))
	}
	return nil
}

// KickstartAgent triggers an immediate LaunchAgent run.
func KickstartAgent(ctx context.Context, r runner.Runner) error {
	res := r.Run(ctx, runner.CmdSpec{Name: "/bin/launchctl", Args: []string{"kickstart", "-k", serviceTarget()}, Timeout: 10 * time.Second})
	if res.ExitCode != 0 {
		return fmt.Errorf("launchctl kickstart failed: %s", strings.TrimSpace(res.Output))
	}
	return nil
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
			info.StalePath = strings.Contains(info.BinaryPath, "/Cellar/")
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
		return info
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
