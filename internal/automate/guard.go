package automate

import (
	"context"
	"fmt"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

// GuardRow describes one dimension in the live macOS guard matrix (for UI & CLI status).
type GuardRow struct {
	ID     string `json:"id"`     // power | thermal | network | activity | disk | load
	Label  string `json:"label"`  // Power | Thermal | Network | Calls/Idle | Disk | Load
	Status string `json:"status"` // ok | warn | block
	Detail string `json:"detail"` // concise human-readable reading
}

// GuardResult reports whether macOS power, thermal, disk, wake, network, activity, and load
// conditions permit an autonomous background macup run right now.
type GuardResult struct {
	Allowed            bool          `json:"allowed"`
	Reason             string        `json:"reason,omitempty"`
	ApplyAllowed       bool          `json:"apply_allowed"`
	ApplyReason        string        `json:"apply_reason,omitempty"`
	IsIdleWindow       bool          `json:"is_idle_window"`
	OnAC               bool          `json:"on_ac"`
	BatteryPct         int           `json:"battery_pct"` // -1 if desktop / no battery
	LowPower           bool          `json:"low_power"`
	ThermalLevel       string        `json:"thermal_level,omitempty"`
	ThermalThrottled   bool          `json:"thermal_throttled"`
	Online             bool          `json:"online"`
	CaptivePortal      bool          `json:"captive_portal"`
	Metered            bool          `json:"metered"`
	FreeDiskGB         float64       `json:"free_disk_gb"`
	IdleSec            int           `json:"idle_sec"`
	ScreenLocked       bool          `json:"screen_locked"`
	SinceWakeSec       int           `json:"since_wake_sec"`
	LoadAvg1           float64       `json:"load_avg_1"`
	NumCPU             int           `json:"num_cpu"`
	ActiveCall         string        `json:"active_call,omitempty"`
	ActivePresentation string        `json:"active_presentation,omitempty"`
	ActiveBuild        string        `json:"active_build,omitempty"`
	Rows               []GuardRow    `json:"rows,omitempty"`
	Context            SystemContext `json:"-"`
}

// EvaluateGuards probes the live macOS SystemContext and evaluates all autonomous guards.
func EvaluateGuards(ctx context.Context, r runner.Runner, sc config.ScheduleConfig, optList ...ProbeOptions) GuardResult {
	scx := ProbeContext(ctx, r, sc, optList...)
	return EvaluateGuardsFromContext(sc, scx)
}

// EvaluateGuardsFromContext deterministically evaluates every guard against a probed SystemContext.
func EvaluateGuardsFromContext(sc config.ScheduleConfig, scx SystemContext) GuardResult {
	minBatt := sc.MinBatteryPct
	if minBatt < 0 || minBatt > 100 {
		minBatt = 40
	}
	minDiskGB := sc.MinFreeDiskGB
	if minDiskGB < 1 {
		minDiskGB = 5
	}

	isIdle := scx.ScreenLocked || scx.IdleSec >= idleWindowSeconds

	res := GuardResult{
		Allowed:            true,
		ApplyAllowed:       true,
		IsIdleWindow:       isIdle,
		OnAC:               scx.OnAC,
		BatteryPct:         scx.BatteryPct,
		LowPower:           scx.LowPower,
		ThermalLevel:       scx.ThermalLevel,
		ThermalThrottled:   scx.ThermalThrottled,
		Online:             scx.Online,
		CaptivePortal:      scx.CaptivePortal,
		Metered:            scx.Metered,
		FreeDiskGB:         scx.FreeDiskGB,
		IdleSec:            scx.IdleSec,
		ScreenLocked:       scx.ScreenLocked,
		SinceWakeSec:       scx.SinceWakeSec,
		LoadAvg1:           scx.LoadAvg1,
		NumCPU:             scx.NumCPU,
		ActiveCall:         scx.ActiveCall,
		ActivePresentation: scx.ActivePresentation,
		ActiveBuild:        scx.ActiveBuild,
		Context:            scx,
	}

	block := func(reason string) {
		if res.Allowed {
			res.Allowed = false
			res.Reason = reason
		}
		if res.ApplyAllowed {
			res.ApplyAllowed = false
			res.ApplyReason = reason
		}
	}
	blockApply := func(reason string) {
		if res.ApplyAllowed {
			res.ApplyAllowed = false
			res.ApplyReason = reason
		}
	}

	// 1. Power & Low Power Mode (enforced EVEN on AC unless AllowLowPower == true).
	powerRow := GuardRow{ID: "power", Label: "Power", Status: "ok"}
	switch {
	case scx.LowPower && !sc.AllowLowPower:
		powerRow.Status = "block"
		if scx.OnAC {
			powerRow.Detail = "Low Power Mode (AC)"
			block("Low Power Mode active")
		} else {
			powerRow.Detail = fmt.Sprintf("Low Power Mode (%d%%)", scx.BatteryPct)
			block("Low Power Mode active on battery")
		}
	case !scx.OnAC && scx.BatteryPct >= 0 && scx.BatteryPct < minBatt:
		powerRow.Status = "block"
		powerRow.Detail = fmt.Sprintf("battery %d%% (<%d%%)", scx.BatteryPct, minBatt)
		block(fmt.Sprintf("battery at %d%% (min %d%% on battery)", scx.BatteryPct, minBatt))
	default:
		if scx.OnAC {
			if scx.BatteryPct >= 0 {
				powerRow.Detail = fmt.Sprintf("AC %d%%", scx.BatteryPct)
			} else {
				powerRow.Detail = "AC power"
			}
		} else if scx.BatteryPct >= 0 {
			powerRow.Detail = fmt.Sprintf("battery %d%%", scx.BatteryPct)
		} else {
			powerRow.Detail = "battery"
		}
		if scx.LowPower && sc.AllowLowPower {
			powerRow.Detail += " (LPM allowed)"
		}
	}

	// 2. Thermal pressure.
	thermRow := GuardRow{ID: "thermal", Label: "Thermal", Status: "ok", Detail: scx.ThermalLevel}
	if thermRow.Detail == "" {
		thermRow.Detail = "OK"
	}
	if scx.ThermalThrottled {
		thermRow.Status = "block"
		thermRow.Detail = "throttled (" + thermRow.Detail + ")"
		block("thermal pressure (" + scx.ThermalLevel + ")")
	}

	// 3. Network & Wake settle grace.
	netRow := GuardRow{ID: "network", Label: "Network", Status: "ok", Detail: "online"}
	switch {
	case scx.SinceWakeSec >= 0 && scx.SinceWakeSec < wakeGraceSeconds:
		netRow.Status = "block"
		netRow.Detail = fmt.Sprintf("woke %ds ago (settling)", scx.SinceWakeSec)
		block(fmt.Sprintf("woke from sleep %ds ago (90s settle grace)", scx.SinceWakeSec))
	case !scx.Online:
		netRow.Status = "block"
		netRow.Detail = "offline"
		block("offline (network unreachable)")
	case scx.CaptivePortal:
		netRow.Status = "block"
		netRow.Detail = "captive portal"
		if scx.NetworkDetail != "" {
			netRow.Detail = "captive (" + scx.NetworkDetail + ")"
		}
		block("captive Wi-Fi portal detected")
	case sc.SkipOnMetered && scx.Metered:
		netRow.Status = "block"
		netRow.Detail = "metered"
		if scx.MeteredIface != "" {
			netRow.Detail = "metered (" + scx.MeteredIface + ")"
		}
		block("metered or Personal Hotspot network (" + scx.MeteredIface + ")")
	}

	// 4. Calls, Presentations & Idle / Screen Lock.
	actRow := GuardRow{ID: "activity", Label: "Calls/Idle", Status: "ok"}
	switch {
	case sc.SkipDuringCalls && scx.ActiveCall != "":
		actRow.Status = "block"
		actRow.Detail = scx.ActiveCall
		block("active call detected (" + scx.ActiveCall + ")")
	case sc.SkipDuringCalls && scx.ActivePresentation != "":
		actRow.Status = "block"
		actRow.Detail = scx.ActivePresentation
		block("active presentation / screen share (" + scx.ActivePresentation + ")")
	case scx.ScreenLocked:
		actRow.Detail = "screen locked (idle)"
	case scx.IdleSec >= idleWindowSeconds:
		actRow.Detail = fmt.Sprintf("idle %dm", scx.IdleSec/60)
	case scx.IdleSec >= 0:
		actRow.Detail = "clear (active)"
	default:
		actRow.Detail = "clear"
	}

	// 5. APFS free disk headroom.
	diskRow := GuardRow{ID: "disk", Label: "Disk", Status: "ok"}
	if scx.FreeDiskKiB > 0 {
		diskRow.Detail = fmt.Sprintf("%.1f GB free", scx.FreeDiskGB)
		if scx.FreeDiskKiB < int64(minDiskGB)*1024*1024 {
			diskRow.Status = "block"
			diskRow.Detail = fmt.Sprintf("%.1f GB (<%d GB)", scx.FreeDiskGB, minDiskGB)
			block(fmt.Sprintf("low disk headroom (%.1f GB free, min %d GB)", scx.FreeDiskGB, minDiskGB))
		}
	} else {
		diskRow.Status = "block"
		diskRow.Detail = "Disk full or free space unavailable"
		block("disk full or free space unavailable")
	}

	// 6. Active local builds & CPU load (defers mutations; prefetch remains light).
	loadRow := GuardRow{ID: "load", Label: "Load", Status: "ok"}
	highLoad := scx.NumCPU > 0 && scx.LoadAvg1 > float64(scx.NumCPU)*highLoadRatio
	switch {
	case scx.ActiveBuild != "":
		loadRow.Status = "warn"
		loadRow.Detail = "build: " + scx.ActiveBuild
		blockApply("active local build (" + scx.ActiveBuild + ")")
	case highLoad:
		loadRow.Status = "warn"
		loadRow.Detail = fmt.Sprintf("load %.1f / %d CPU", scx.LoadAvg1, scx.NumCPU)
		blockApply(fmt.Sprintf("high CPU load (%.1f on %d cores)", scx.LoadAvg1, scx.NumCPU))
	case scx.NumCPU > 0:
		loadRow.Detail = fmt.Sprintf("%.1f / %d CPU", scx.LoadAvg1, scx.NumCPU)
	default:
		loadRow.Detail = "normal"
	}

	res.Rows = []GuardRow{powerRow, thermRow, netRow, actRow, diskRow, loadRow}
	return res
}
