package automate

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

// GuardResult reports whether macOS power, network, and active-call conditions
// permit an autonomous background macup run right now.
type GuardResult struct {
	Allowed    bool   `json:"allowed"`
	Reason     string `json:"reason,omitempty"`
	OnAC       bool   `json:"on_ac"`
	BatteryPct int    `json:"battery_pct"` // -1 if desktop / no battery
	LowPower   bool   `json:"low_power"`
	Online     bool   `json:"online"`
	Metered    bool   `json:"metered"`
	ActiveCall string `json:"active_call,omitempty"`
}

// EvaluateGuards inspects macOS battery/AC power, Low Power Mode, network reachability,
// Personal Hotspot / metered interfaces, and active video calls.
func EvaluateGuards(ctx context.Context, r runner.Runner, sc config.ScheduleConfig) GuardResult {
	res := GuardResult{
		Allowed:    true,
		OnAC:       true,
		BatteryPct: -1,
		Online:     true,
	}

	// 1. Battery & AC power state (`pmset -g batt`).
	batt := r.Run(ctx, runner.CmdSpec{Name: "pmset", Args: []string{"-g", "batt"}, Timeout: 3 * time.Second})
	if batt.ExitCode == 0 {
		res.OnAC, res.BatteryPct = ParsePmsetBattery(batt.Output)
	}

	// 2. Low Power Mode (`pmset -g`).
	pm := r.Run(ctx, runner.CmdSpec{Name: "pmset", Args: []string{"-g"}, Timeout: 3 * time.Second})
	if pm.ExitCode == 0 {
		res.LowPower = ParseLowPowerMode(pm.Output)
	}

	if !res.OnAC {
		if res.LowPower {
			res.Allowed = false
			res.Reason = "Low Power Mode active on battery"
			return res
		}
		if res.BatteryPct >= 0 && res.BatteryPct < sc.MinBatteryPct {
			res.Allowed = false
			res.Reason = fmt.Sprintf("battery at %d%% (min %d%% on battery)", res.BatteryPct, sc.MinBatteryPct)
			return res
		}
	}

	// 3. Network reachability (`scutil -r 1.1.1.1`).
	reach := r.Run(ctx, runner.CmdSpec{Name: "scutil", Args: []string{"-r", "1.1.1.1"}, Timeout: 3 * time.Second})
	if reach.ExitCode == 0 && strings.Contains(reach.Output, "Not Reachable") {
		res.Online = false
		res.Allowed = false
		res.Reason = "offline (network unreachable)"
		return res
	}

	// 4. Metered / Personal Hotspot check.
	if sc.SkipOnMetered {
		iface := defaultRouteInterface(ctx, r)
		if iface != "" {
			sum := r.Run(ctx, runner.CmdSpec{Name: "ipconfig", Args: []string{"getsummary", iface}, Timeout: 3 * time.Second}).Output
			wifi := r.Run(ctx, runner.CmdSpec{Name: "networksetup", Args: []string{"-getairportnetwork", iface}, Timeout: 3 * time.Second}).Output
			if ParseExpensiveInterface(sum, wifi) {
				res.Metered = true
				res.Allowed = false
				res.Reason = "metered or Personal Hotspot network (" + iface + ")"
				return res
			}
		}
	}

	// 5. Active video call guard.
	if sc.SkipDuringCalls {
		ps := r.Run(ctx, runner.CmdSpec{Name: "ps", Args: []string{"-axo", "comm="}, Timeout: 3 * time.Second})
		if call := DetectActiveCall(ps.Output); call != "" {
			res.ActiveCall = call
			res.Allowed = false
			res.Reason = "active call detected (" + call + ")"
			return res
		}
	}

	return res
}

var reBattPct = regexp.MustCompile(`(\d+)%`)

// ParsePmsetBattery parses `pmset -g batt` output into (onAC, batteryPct).
// Returns (true, -1) on desktops without an internal battery.
func ParsePmsetBattery(out string) (onAC bool, pct int) {
	onAC = true
	pct = -1
	if strings.Contains(out, "Battery Power") {
		onAC = false
	} else if strings.Contains(out, "AC Power") {
		onAC = true
	}
	if m := reBattPct.FindStringSubmatch(out); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			pct = v
		}
	}
	return onAC, pct
}

// ParseLowPowerMode checks `pmset -g` output for `lowpowermode 1`.
func ParseLowPowerMode(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(strings.ToLower(line))
		if len(f) >= 2 && f[0] == "lowpowermode" && f[1] == "1" {
			return true
		}
	}
	return false
}

func defaultRouteInterface(ctx context.Context, r runner.Runner) string {
	res := r.Run(ctx, runner.CmdSpec{Name: "route", Args: []string{"-n", "get", "default"}, Timeout: 3 * time.Second})
	for _, line := range strings.Split(res.Output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "interface:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "interface:"))
		}
	}
	return ""
}

// ParseExpensiveInterface detects macOS Personal Hotspot / tethered / metered interfaces
// from `ipconfig getsummary <iface>` and `networksetup -getairportnetwork <iface>`.
func ParseExpensiveInterface(summary, wifiOut string) bool {
	low := strings.ToLower(summary)
	if strings.Contains(low, "isexpensive : true") ||
		strings.Contains(low, "personal hotspot") ||
		strings.Contains(low, "iphone usb") {
		return true
	}
	wlow := strings.ToLower(wifiOut)
	if strings.Contains(wlow, "iphone") && strings.Contains(wlow, "hotspot") {
		return true
	}
	if strings.Contains(wlow, "'s iphone") || strings.Contains(wlow, "’s iphone") {
		return true
	}
	return false
}

// DetectActiveCall inspects `ps -axo comm=` for unambiguous active video/audio call processes.
func DetectActiveCall(psOut string) string {
	for _, line := range strings.Split(psOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		base := filepath.Base(line)
		lowLine := strings.ToLower(line)
		switch {
		case base == "CptHost":
			return "Zoom meeting"
		case strings.Contains(lowLine, "/facetime.app/contents/macos/facetime"):
			return "FaceTime"
		case strings.Contains(lowLine, "webex") && strings.Contains(lowLine, "meeting"):
			return "Webex meeting"
		case strings.Contains(lowLine, "msteams") && strings.Contains(lowLine, "call"):
			return "Microsoft Teams call"
		}
	}
	return ""
}
