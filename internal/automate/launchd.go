package automate

import (
	"context"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

const AgentLabel = "dev.macup.agent"

// PlistPath returns the LaunchAgent plist path for the current user.
func PlistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", AgentLabel+".plist")
}

// AgentInfo summarizes the installed and runtime status of the macup LaunchAgent.
type AgentInfo struct {
	Installed bool   `json:"installed"`
	Loaded    bool   `json:"loaded"`
	Paused    bool   `json:"paused"`
	Mode      string `json:"mode,omitempty"`
	Schedule  string `json:"schedule,omitempty"`
	PlistPath string `json:"plist_path"`
	LogPath   string `json:"log_path"`
	PID       int    `json:"pid,omitempty"`
	LastExit  int    `json:"last_exit,omitempty"`
}

// BuildLaunchdPlist generates a valid macOS LaunchAgent XML plist for `macup daemon`.
func BuildLaunchdPlist(binPath string, sc config.ScheduleConfig, logDir string) string {
	mode := sc.Mode
	if mode != "safe-apply" {
		mode = "prefetch"
	}
	logPath := filepath.Join(logDir, "daemon.log")

	var schedBlock string
	if sc.Hour >= 0 && sc.Hour <= 23 {
		min := sc.Minute
		if min < 0 || min > 59 {
			min = 0
		}
		schedBlock = fmt.Sprintf(`	<key>StartCalendarInterval</key>
	<dict>
		<key>Hour</key>
		<integer>%d</integer>
		<key>Minute</key>
		<integer>%d</integer>
	</dict>`, sc.Hour, min)
	} else {
		hrs := sc.IntervalHours
		if hrs < 1 {
			hrs = 6
		}
		schedBlock = fmt.Sprintf(`	<key>StartInterval</key>
	<integer>%d</integer>`, hrs*3600)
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
		<string>--mode</string>
		<string>%s</string>
	</array>
%s
	<key>ProcessType</key>
	<string>Background</string>
	<key>LowPriorityIO</key>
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
`, xmlEscape(AgentLabel), xmlEscape(binPath), xmlEscape(mode), schedBlock, xmlEscape(logPath), xmlEscape(logPath))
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
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	content := BuildLaunchdPlist(binPath, sc, logDir)
	tmp := fmt.Sprintf("%s.tmp.%d", plist, os.Getpid())
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, plist); err != nil {
		return err
	}

	// Cleanly replace any existing registration.
	_ = r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"bootout", serviceTarget()}, Timeout: 5 * time.Second})
	_ = r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"enable", serviceTarget()}, Timeout: 5 * time.Second})
	res := r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"bootstrap", guiDomain(), plist}, Timeout: 10 * time.Second})
	if res.ExitCode != 0 {
		return fmt.Errorf("launchctl bootstrap failed: %s", strings.TrimSpace(res.Output))
	}
	return nil
}

// UninstallAgent unloads and removes the LaunchAgent plist.
func UninstallAgent(ctx context.Context, r runner.Runner) error {
	_ = r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"bootout", serviceTarget()}, Timeout: 5 * time.Second})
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
	_ = r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"disable", serviceTarget()}, Timeout: 5 * time.Second})
	_ = r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"bootout", serviceTarget()}, Timeout: 5 * time.Second})
	return nil
}

// ResumeAgent re-enables and reloads a paused LaunchAgent.
func ResumeAgent(ctx context.Context, r runner.Runner) error {
	plist := PlistPath()
	if _, err := os.Stat(plist); err != nil {
		return fmt.Errorf("schedule not installed (run: macup schedule install)")
	}
	_ = r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"enable", serviceTarget()}, Timeout: 5 * time.Second})
	res := r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"bootstrap", guiDomain(), plist}, Timeout: 10 * time.Second})
	if res.ExitCode != 0 && !strings.Contains(strings.ToLower(res.Output), "already") {
		return fmt.Errorf("launchctl bootstrap failed: %s", strings.TrimSpace(res.Output))
	}
	return nil
}

// KickstartAgent triggers an immediate LaunchAgent run.
func KickstartAgent(ctx context.Context, r runner.Runner) error {
	res := r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"kickstart", "-k", serviceTarget()}, Timeout: 10 * time.Second})
	if res.ExitCode != 0 {
		return fmt.Errorf("launchctl kickstart failed: %s", strings.TrimSpace(res.Output))
	}
	return nil
}

var (
	reInterval    = regexp.MustCompile(`<key>StartInterval</key>\s*<integer>(\d+)</integer>`)
	reCalHour     = regexp.MustCompile(`<key>Hour</key>\s*<integer>(\d+)</integer>`)
	reCalMinute   = regexp.MustCompile(`<key>Minute</key>\s*<integer>(\d+)</integer>`)
	reLaunchPID   = regexp.MustCompile(`(?m)^\s*pid\s*=\s*(\d+)`)
	reLaunchExit  = regexp.MustCompile(`(?m)^\s*last exit code\s*=\s*(-?\d+)`)
)

// InspectAgent reports whether the LaunchAgent plist exists, is loaded, or is paused.
func InspectAgent(ctx context.Context, r runner.Runner, logDir string) AgentInfo {
	plist := PlistPath()
	info := AgentInfo{
		PlistPath: plist,
		LogPath:   filepath.Join(logDir, "daemon.log"),
	}
	data, err := os.ReadFile(plist)
	if err == nil {
		info.Installed = true
		src := string(data)
		if strings.Contains(src, "<string>safe-apply</string>") {
			info.Mode = "safe-apply"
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

	// Check runtime loaded state.
	pr := r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"print", serviceTarget()}, Timeout: 4 * time.Second})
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
	dis := r.Run(ctx, runner.CmdSpec{Name: "launchctl", Args: []string{"print-disabled", guiDomain()}, Timeout: 4 * time.Second})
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
