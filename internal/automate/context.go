package automate

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const (
	defaultConnectivityURL = "https://formulae.brew.sh"
	wakeGraceSeconds       = 90
	idleWindowSeconds      = 300
	highLoadRatio          = 0.85
)

// SystemContext captures a single TCC-free parallel snapshot of macOS power, thermal,
// disk, wake, CPU load, user idle/lock, network, call/presentation, and build signals.
type SystemContext struct {
	OnAC               bool            `json:"on_ac"`
	BatteryPct         int             `json:"battery_pct"` // -1 on desktops without an internal battery
	LowPower           bool            `json:"low_power"`
	ThermalLevel       string          `json:"thermal_level,omitempty"` // Great | OK | Bad | Warning
	ThermalThrottled   bool            `json:"thermal_throttled"`
	FreeDiskKiB        int64           `json:"free_disk_kib"`
	FreeDiskGB         float64         `json:"free_disk_gb"`
	WakeAt             time.Time       `json:"wake_at,omitempty"`
	SinceWakeSec       int             `json:"since_wake_sec"` // -1 if unknown
	LoadAvg1           float64         `json:"load_avg_1"`
	LoadAvg5           float64         `json:"load_avg_5"`
	LoadAvg15          float64         `json:"load_avg_15"`
	NumCPU             int             `json:"num_cpu"`
	IdleSec            int             `json:"idle_sec"` // -1 if unknown
	ScreenLocked       bool            `json:"screen_locked"`
	Online             bool            `json:"online"`
	CaptivePortal      bool            `json:"captive_portal"`
	Metered            bool            `json:"metered"`
	MeteredIface       string          `json:"metered_iface,omitempty"`
	NetworkDetail      string          `json:"network_detail,omitempty"`
	ActiveCall         string          `json:"active_call,omitempty"`
	ActivePresentation string          `json:"active_presentation,omitempty"`
	ActiveBuild        string          `json:"active_build,omitempty"`
	RunningApps        map[string]bool `json:"-"`
	ProbedAt           time.Time       `json:"probed_at"`
	ProbeDurationMs    int64           `json:"probe_duration_ms"`
}

// ProbeOptions lets callers or unit tests inject deterministic clocks, HTTP clients, and syscall hooks.
type ProbeOptions struct {
	SkipNetHead   bool
	CheckEndpoint string
	HTTPClient    *http.Client
	Now           func() time.Time
	DiskFreeKiBFn func() int64
	WakeTimeFn    func() time.Time
	LoadAvgFn     func() (load1, load5, load15 float64, ncpu int, ok bool)
}

// ProbeContext collects macOS runtime signals in parallel (~15ms typical, 0 TCC prompts).
func ProbeContext(ctx context.Context, r runner.Runner, sc config.ScheduleConfig, optList ...ProbeOptions) SystemContext {
	var opts ProbeOptions
	if len(optList) > 0 {
		opts = optList[0]
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	diskFn := opts.DiskFreeKiBFn
	if diskFn == nil {
		diskFn = state.FreeDiskKiB
	}
	wakeFn := opts.WakeTimeFn
	if wakeFn == nil {
		wakeFn = readSysctlWakeTime
	}
	loadFn := opts.LoadAvgFn
	if loadFn == nil {
		loadFn = readSysctlLoadAvg
	}
	endpoint := strings.TrimSpace(opts.CheckEndpoint)
	if endpoint == "" {
		endpoint = resolveConnectivityEndpoint()
	}

	start := nowFn()
	pctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	res := SystemContext{
		OnAC:         true,
		BatteryPct:   -1,
		ThermalLevel: "OK",
		SinceWakeSec: -1,
		IdleSec:      -1,
		Online:       true,
		RunningApps:  make(map[string]bool),
		ProbedAt:     start,
	}

	// Zero-fork kernel syscalls first (<0.1ms total).
	res.FreeDiskKiB = diskFn()
	if res.FreeDiskKiB > 0 {
		res.FreeDiskGB = float64(res.FreeDiskKiB) / (1024.0 * 1024.0)
	}
	if wt := wakeFn(); !wt.IsZero() {
		res.WakeAt = wt
		if diff := int(start.Sub(wt).Seconds()); diff >= 0 {
			res.SinceWakeSec = diff
		}
	}
	if l1, l5, l15, ncpu, ok := loadFn(); ok {
		res.LoadAvg1, res.LoadAvg5, res.LoadAvg15, res.NumCPU = l1, l5, l15, ncpu
	}

	if r == nil {
		res.ProbeDurationMs = time.Since(start).Milliseconds()
		return res
	}

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	// 1. Power + Low Power Mode (handles BOTH legacy lowpowermode and Apple Silicon powermode).
	wg.Add(1)
	go func() {
		defer wg.Done()
		batt := r.Run(pctx, runner.CmdSpec{Name: "/usr/bin/pmset", Args: []string{"-g", "batt"}, Timeout: 2 * time.Second})
		pm := r.Run(pctx, runner.CmdSpec{Name: "/usr/bin/pmset", Args: []string{"-g"}, Timeout: 2 * time.Second})
		mu.Lock()
		if batt.ExitCode == 0 && strings.TrimSpace(batt.Output) != "" {
			res.OnAC, res.BatteryPct = ParsePmsetBattery(batt.Output)
		}
		if pm.ExitCode == 0 && strings.TrimSpace(pm.Output) != "" {
			res.LowPower = ParseLowPowerMode(pm.Output)
		}
		mu.Unlock()
	}()

	// 2. Thermal pressure via pmset -g sysload (works on Apple Silicon), falling back to pmset -g therm.
	wg.Add(1)
	go func() {
		defer wg.Done()
		sysload := r.Run(pctx, runner.CmdSpec{Name: "/usr/bin/pmset", Args: []string{"-g", "sysload"}, Timeout: 2 * time.Second})
		lvl, throttled := ParseSysloadThermal(sysload.Output)
		if lvl == "" {
			therm := r.Run(pctx, runner.CmdSpec{Name: "/usr/bin/pmset", Args: []string{"-g", "therm"}, Timeout: 2 * time.Second})
			if ParsePmsetThermFallback(therm.Output) {
				lvl, throttled = "Throttled", true
			}
		}
		mu.Lock()
		if lvl != "" {
			res.ThermalLevel = lvl
		}
		res.ThermalThrottled = throttled
		mu.Unlock()
	}()

	// 3. Selective power assertions (camera/calls/screen-share/presentations, zero Electron/Spotify false positives).
	wg.Add(1)
	go func() {
		defer wg.Done()
		ass := r.Run(pctx, runner.CmdSpec{Name: "/usr/bin/pmset", Args: []string{"-g", "assertions"}, Timeout: 2 * time.Second})
		if ass.ExitCode != 0 {
			return
		}
		call, pres := ParseAssertionsActivity(ass.Output)
		mu.Lock()
		if call != "" && res.ActiveCall == "" {
			res.ActiveCall = call
		}
		if pres != "" {
			res.ActivePresentation = pres
		}
		mu.Unlock()
	}()

	// 4. Single `ps -axo comm=` reused for active calls, active builds, and running .app bundles.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ps := r.Run(pctx, runner.CmdSpec{Name: "/bin/ps", Args: []string{"-axo", "comm="}, Timeout: 2 * time.Second})
		if ps.ExitCode != 0 {
			return
		}
		psCall := DetectActiveCall(ps.Output)
		build := DetectActiveBuild(ps.Output)
		apps := ParseRunningAppNames(ps.Output)
		mu.Lock()
		if psCall != "" {
			res.ActiveCall = psCall
		}
		res.ActiveBuild = build
		res.RunningApps = apps
		mu.Unlock()
	}()

	// 5. User idle time & screen lock state via IOKit (zero TCC).
	wg.Add(1)
	go func() {
		defer wg.Done()
		hid := r.Run(pctx, runner.CmdSpec{Name: "/usr/sbin/ioreg", Args: []string{"-c", "IOHIDSystem", "-d", "4"}, Timeout: 2 * time.Second})
		root := r.Run(pctx, runner.CmdSpec{Name: "/usr/sbin/ioreg", Args: []string{"-n", "Root", "-d", "1"}, Timeout: 2 * time.Second})
		idle := ParseHIDIdleSec(hid.Output)
		locked := ParseScreenLocked(root.Output)
		mu.Lock()
		res.IdleSec = idle
		res.ScreenLocked = locked
		mu.Unlock()
	}()

	// 6. Corporate-VPN-safe network reachability, metered/Low-Data detection, and captive portal check.
	wg.Add(1)
	go func() {
		defer wg.Done()
		online, detail := HasActiveNetworkRoute(pctx, r)

		metered := false
		meteredIface := ""
		if online && sc.SkipOnMetered {
			iface := defaultRouteInterface(pctx, r)
			if iface != "" {
				sum := r.Run(pctx, runner.CmdSpec{Name: "/usr/sbin/ipconfig", Args: []string{"getsummary", iface}, Timeout: 2 * time.Second}).Output
				if ParseExpensiveInterface(sum, "") {
					metered = true
					meteredIface = iface
					detail = "metered (" + iface + ")"
				}
			}
		}

		captive := false
		if online && !metered && !opts.SkipNetHead {
			netOK, isCaptive, probeDetail := probeBrewHTTPS(pctx, opts.HTTPClient, endpoint)
			if isCaptive {
				captive = true
				detail = probeDetail
			} else if !netOK {
				online = false
				detail = probeDetail
			} else if probeDetail != "" {
				detail = probeDetail
			}
		}

		mu.Lock()
		res.Online = online
		res.CaptivePortal = captive
		res.Metered = metered
		res.MeteredIface = meteredIface
		res.NetworkDetail = detail
		mu.Unlock()
	}()

	wg.Wait()
	res.ProbeDurationMs = nowFn().Sub(start).Milliseconds()
	return res
}

func resolveConnectivityEndpoint() string {
	if raw := strings.TrimSpace(os.Getenv("HOMEBREW_API_DOMAIN")); raw != "" {
		if u, err := runner.ValidateExternalURL(raw, false); err == nil {
			return u.String()
		}
	}
	return defaultConnectivityURL
}

// HasActiveNetworkRoute probes macOS network route and DNS readiness via
// `/usr/sbin/scutil --nwi` (~2ms, zero network traffic, zero TCC prompts).
func HasActiveNetworkRoute(ctx context.Context, r runner.Runner) (online bool, detail string) {
	return runner.CheckNetworkRoute(ctx, r)
}

// ProbeNetworkHealth runs a fast zero-network route check via scutil --nwi first,
// then probes HTTPS connectivity (3s timeout) only when a route is active so
// mid-run captive portals are detected cleanly.
func ProbeNetworkHealth(ctx context.Context, r runner.Runner) (online bool, captive bool, detail string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false, false, "cancelled"
	}
	if ok, d := runner.CheckNetworkRoute(ctx, r); !ok {
		return false, false, d
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	online, captive, detail = probeBrewHTTPS(pctx, nil, "")
	if captive {
		return false, true, detail
	}
	return online, false, detail
}

// probeBrewHTTPS performs a corporate-CA and proxy-aware HEAD request to $HOMEBREW_API_DOMAIN
// (when set to a valid HTTPS URL) or formulae.brew.sh (no redirects).
// Same-host 2xx/3xx = online; cross-host/non-TLS login redirect, HTTP 511, TLS hostname
// mismatch, or non-TLS record header on port 443 = captive portal;
// x509.UnknownAuthorityError = corporate TLS inspection (online, NOT captive portal);
// dial/timeout error = offline. Works cleanly behind corporate VPNs & HTTPS proxies.
func probeBrewHTTPS(ctx context.Context, client *http.Client, endpoint string) (online bool, captive bool, detail string) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		endpoint = resolveConnectivityEndpoint()
	}
	if client == nil {
		tr := &http.Transport{
			TLSClientConfig: runner.TLSConfigWithCorpCA(),
			Proxy: func(r *http.Request) (*url.URL, error) {
				return runner.ParseProxyEnvForURL(r.URL)
			},
			TLSHandshakeTimeout:   2 * time.Second,
			ResponseHeaderTimeout: 2200 * time.Millisecond,
		}
		defer tr.CloseIdleConnections()
		client = &http.Client{
			Timeout:   2200 * time.Millisecond,
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, endpoint, nil)
	if err != nil {
		return true, false, "online"
	}
	req.Header.Set("User-Agent", "macup/"+config.Version)
	resp, err := client.Do(req)
	if err != nil {
		var recErr tls.RecordHeaderError
		if errors.Is(err, http.ErrSchemeMismatch) || errors.As(err, &recErr) {
			return false, true, "captive portal detected (non-TLS response)"
		}
		var unkAuth x509.UnknownAuthorityError
		if errors.As(err, &unkAuth) {
			return true, false, "corporate TLS inspection (untrusted CA; set SSL_CERT_FILE)"
		}
		var hostErr x509.HostnameError
		if errors.As(err, &hostErr) {
			return false, true, "captive portal detected (TLS hostname mismatch)"
		}
		var certInv x509.CertificateInvalidError
		if errors.As(err, &certInv) {
			return true, false, "TLS certificate verification failed (check proxy/CA)"
		}
		return false, false, "endpoint unreachable"
	}
	_ = resp.Body.Close()

	if resp.StatusCode == http.StatusNetworkAuthenticationRequired {
		return false, true, "captive portal detected"
	}
	if resp.StatusCode < 300 || resp.StatusCode >= 400 {
		return true, false, "online"
	}
	loc := strings.TrimSpace(resp.Header.Get("Location"))
	if loc == "" {
		return true, false, "online"
	}
	origURL, err1 := url.Parse(endpoint)
	locURL, err2 := url.Parse(loc)
	if err1 != nil || err2 != nil {
		return true, false, "online"
	}
	if strings.EqualFold(origURL.Scheme, "https") && strings.EqualFold(locURL.Scheme, "http") {
		host := locURL.Host
		if host == "" {
			host = origURL.Host
		}
		return true, true, "non-TLS redirect to " + host
	}
	origHost := strings.ToLower(origURL.Host)
	locHost := strings.ToLower(locURL.Host)
	sameBrewFamily := (origHost == "brew.sh" || strings.HasSuffix(origHost, ".brew.sh")) &&
		strings.HasSuffix(locHost, ".brew.sh")
	if locHost != "" && locHost != origHost && !sameBrewFamily {
		return true, true, "redirected to " + locURL.Host
	}
	return true, false, "online"
}

// ---- Zero-fork Darwin kernel sysctl readers ----

func readSysctlWakeTime() time.Time {
	if s, err := syscall.Sysctl("kern.waketime"); err == nil {
		if t := parseTimevalBytes([]byte(s)); !t.IsZero() {
			return t
		}
	}
	if s, err := syscall.Sysctl("kern.boottime"); err == nil {
		return parseTimevalBytes([]byte(s))
	}
	return time.Time{}
}

func parseTimevalBytes(b []byte) time.Time {
	if len(b) < 8 {
		return time.Time{}
	}
	var raw [16]byte
	copy(raw[:], b)
	sec := int64(binary.LittleEndian.Uint64(raw[0:8]))
	if sec <= 0 {
		return time.Time{}
	}
	usec := int64(int32(binary.LittleEndian.Uint32(raw[8:12])))
	return time.Unix(sec, usec*1000)
}

func readSysctlLoadAvg() (l1, l5, l15 float64, ncpu int, ok bool) {
	s, err := syscall.Sysctl("vm.loadavg")
	if err != nil {
		return 0, 0, 0, 0, false
	}
	l1, l5, l15, ok = parseLoadAvgBytes([]byte(s))
	if !ok {
		return 0, 0, 0, 0, false
	}
	if n, err := syscall.SysctlUint32("hw.ncpu"); err == nil && n > 0 {
		ncpu = int(n)
	}
	return l1, l5, l15, ncpu, true
}

func parseLoadAvgBytes(b []byte) (l1, l5, l15 float64, ok bool) {
	if len(b) < 18 {
		return 0, 0, 0, false
	}
	// Darwin struct loadavg (arm64/amd64): uint32 ldavg[3] (12B), 4B pad, int64 fscale (8B).
	// syscall.Sysctl strips at most 1 trailing NUL; copying into zeroed [24]byte restores it.
	var raw [24]byte
	copy(raw[:], b)
	scale := int64(binary.LittleEndian.Uint64(raw[16:24]))
	if scale <= 0 {
		scale = 2048
	}
	f := float64(scale)
	l1 = float64(binary.LittleEndian.Uint32(raw[0:4])) / f
	l5 = float64(binary.LittleEndian.Uint32(raw[4:8])) / f
	l15 = float64(binary.LittleEndian.Uint32(raw[8:12])) / f
	return l1, l5, l15, true
}

// ---- Pure Parsers (TCC-free, unit-testable) ----

var (
	reBattPct       = regexp.MustCompile(`(\d+)%`)
	reHIDIdle       = regexp.MustCompile(`"HIDIdleTime"\s*=\s*(\d+)`)
	reAssertProc    = regexp.MustCompile(`pid\s+\d+\(([^)]+)\):.*?(\S+Assertion|\S+Sleep\S*)\s+named:\s*"([^"]*)"`)
	reCPUSpeedLimit = regexp.MustCompile(`CPU_Speed_Limit\s*=\s*(\d+)`)
)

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

// ParseLowPowerMode checks `pmset -g` for EITHER legacy `lowpowermode 1`
// OR modern Apple Silicon `powermode 1` (0=Automatic, 1=Low Power, 2=High Power).
func ParseLowPowerMode(out string) bool {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(strings.ToLower(line))
		if len(f) >= 2 && (f[0] == "lowpowermode" || f[0] == "powermode") && f[1] == "1" {
			return true
		}
	}
	return false
}

// ParseSysloadThermal parses `pmset -g sysload` for thermal/combined advisory levels.
func ParseSysloadThermal(out string) (level string, throttled bool) {
	var thermal, combined string
	for _, line := range strings.Split(out, "\n") {
		low := strings.ToLower(strings.TrimSpace(line))
		if strings.Contains(low, "thermal level") {
			if _, rhs, ok := strings.Cut(line, "="); ok {
				thermal = strings.TrimSpace(rhs)
			}
		} else if strings.Contains(low, "combined level") {
			if _, rhs, ok := strings.Cut(line, "="); ok {
				combined = strings.TrimSpace(rhs)
			}
		}
	}
	if thermal == "" {
		return "", false
	}
	tl := strings.ToLower(thermal)
	cl := strings.ToLower(combined)
	throttled = tl == "bad" || tl == "warning" || tl == "critical" || tl == "heavy" ||
		(cl == "bad" && tl != "great")
	return thermal, throttled
}

// ParsePmsetThermFallback parses Intel `pmset -g therm` CPU_Speed_Limit (< 80 => throttled).
func ParsePmsetThermFallback(out string) bool {
	if m := reCPUSpeedLimit.FindStringSubmatch(out); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v < 80 {
			return true
		}
	}
	return false
}

// ParseAssertionsActivity inspects `pmset -g assertions` per-process rows ONLY (never global
// PreventUserIdleDisplaySleep or generic Electron/Spotify assertions) to detect active calls,
// camera usage, screen sharing, AirPlay, and live Keynote/PowerPoint presentations.
func ParseAssertionsActivity(out string) (activeCall, presentation string) {
	inListed := false
	for _, raw := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(raw)
		if strings.HasPrefix(trim, "Listed by owning process:") {
			inListed = true
			continue
		}
		if strings.HasPrefix(trim, "Kernel Assertions:") {
			break
		}
		if !inListed || trim == "" {
			continue
		}
		m := reAssertProc.FindStringSubmatch(trim)
		if len(m) != 4 {
			continue
		}
		proc := strings.TrimSpace(m[1])
		kind := strings.ToLower(strings.TrimSpace(m[2]))
		name := strings.TrimSpace(m[3])
		lowProc := strings.ToLower(proc)
		lowName := strings.ToLower(name)

		// Unambiguous active camera / conferencing daemons.
		switch {
		case lowProc == "cameracaptured" || lowProc == "vdcassistant" || lowProc == "applecameraassistant":
			if activeCall == "" {
				activeCall = "camera active"
			}
		case lowProc == "avconferenced":
			if activeCall == "" {
				activeCall = "FaceTime / AV call"
			}
		case lowProc == "cpthost":
			activeCall = "Zoom meeting"
		case lowProc == "coreaudiod":
			// Only voice/mic input assertions — NEVER block on Spotify/Music playback!
			if strings.Contains(lowName, "vpio") ||
				strings.Contains(lowName, "voiceprocessing") ||
				strings.Contains(lowName, "audioinput") ||
				strings.Contains(lowName, "input") ||
				strings.Contains(lowName, "hfp") {
				if activeCall == "" {
					activeCall = "active mic / call"
				}
			}
		case lowProc == "screensharingd" || lowProc == "screensharingagent":
			if presentation == "" {
				presentation = "Screen Sharing"
			}
		case strings.Contains(lowProc, "airplay"):
			if presentation == "" {
				presentation = "AirPlay"
			}
		case (lowProc == "keynote" || strings.Contains(lowProc, "powerpoint")) &&
			(strings.Contains(kind, "displaysleep") || strings.Contains(kind, "nodisplaysleep")):
			if presentation == "" {
				presentation = proc + " presentation"
			}
		case isBrowserOrChatProcess(lowProc):
			// Ignore generic IDE/Electron "Electron" assertions (e.g. Antigravity/VS Code).
			if lowName == "electron" || lowName == "" {
				continue
			}
			if strings.Contains(lowName, "webrtc") ||
				strings.Contains(lowName, "meet") ||
				strings.Contains(lowName, "huddle") ||
				strings.Contains(lowName, "audiocapture") ||
				strings.Contains(lowName, "screencapture") ||
				strings.Contains(lowName, "camera") ||
				strings.Contains(lowName, "video call") ||
				strings.Contains(lowName, "voice call") {
				if activeCall == "" {
					activeCall = proc + " call"
				}
			}
		}
	}
	return activeCall, presentation
}

func isBrowserOrChatProcess(lowProc string) bool {
	for _, p := range []string{"chrome", "safari", "firefox", "arc", "brave", "zen", "edge", "slack", "discord", "zoom", "teams", "webex", "meet"} {
		if strings.Contains(lowProc, p) {
			return true
		}
	}
	return false
}

// ParseHIDIdleSec extracts idle seconds from `ioreg -c IOHIDSystem -d 4` ("HIDIdleTime" in ns).
func ParseHIDIdleSec(out string) int {
	if m := reHIDIdle.FindStringSubmatch(out); len(m) == 2 {
		if ns, err := strconv.ParseInt(m[1], 10, 64); err == nil && ns >= 0 {
			return int(ns / 1_000_000_000)
		}
	}
	return -1
}

// ParseScreenLocked detects CGSSessionScreenIsLocked = Yes from `ioreg -n Root -d 1`.
func ParseScreenLocked(out string) bool {
	low := strings.ToLower(out)
	return strings.Contains(low, "cgssessionscreenislocked\"=yes") ||
		strings.Contains(low, "cgssessionscreenislocked = yes") ||
		strings.Contains(low, "cgssessionscreenislocked\"=1")
}

// ParseScutilNWI delegates to runner.ParseScutilNWI for backwards compatibility.
func ParseScutilNWI(out string) bool {
	return runner.ParseScutilNWI(out)
}

func defaultRouteInterface(ctx context.Context, r runner.Runner) string {
	res := r.Run(ctx, runner.CmdSpec{Name: "/sbin/route", Args: []string{"-n", "get", "default"}, Timeout: 2 * time.Second})
	for _, line := range strings.Split(res.Output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "interface:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "interface:"))
		}
	}
	return ""
}

// ParseExpensiveInterface detects macOS Personal Hotspot, iPhone USB tethering, and Low Data Mode
// from `ipconfig getsummary <iface>` (and optional legacy wifiOut for backwards compatibility).
func ParseExpensiveInterface(summary, wifiOut string) bool {
	low := strings.ToLower(summary)
	if strings.Contains(low, "isexpensive : true") ||
		strings.Contains(low, "isconstrained : true") ||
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

// DetectActiveBuild inspects `ps -axo comm=` for heavy active local builds that should defer mutations.
func DetectActiveBuild(psOut string) string {
	for _, line := range strings.Split(psOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		base := strings.ToLower(filepath.Base(line))
		switch base {
		case "xcodebuild", "cargo", "rustc", "swiftc", "docker-buildx", "clang++",
			"javac", "gradle", "mvn", "ghc", "bazel", "zig":
			return base
		}
	}
	return ""
}

// ParseRunningAppNames extracts lowercased top-level ".app" bundle names from `ps -axo comm=`,
// excluding macOS app extensions (`Contents/PlugIns/`) and XPC services (`Contents/XPCServices/`).
func ParseRunningAppNames(psOut string) map[string]bool {
	running := make(map[string]bool)
	for _, line := range strings.Split(psOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		idx := strings.Index(line, ".app/")
		if idx < 0 {
			continue
		}
		tail := strings.ToLower(line[idx+5:])
		if strings.HasPrefix(tail, "contents/plugins/") || strings.HasPrefix(tail, "contents/xpcservices/") {
			continue
		}
		base := filepath.Base(line[:idx+4])
		if strings.HasSuffix(strings.ToLower(base), ".app") {
			running[strings.ToLower(base)] = true
		}
	}
	return running
}
