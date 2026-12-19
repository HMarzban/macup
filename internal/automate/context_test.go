package automate

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

func TestParsePmsetBatteryAndLowPowerModernAppleSilicon(t *testing.T) {
	acOut := "Now drawing from 'AC Power'\n -InternalBattery-0 (id=123)\t88%; charging; 0:30 remaining\n"
	if ac, pct := ParsePmsetBattery(acOut); !ac || pct != 88 {
		t.Errorf("AC parse = (%v, %d), want (true, 88)", ac, pct)
	}
	battOut := "Now drawing from 'Battery Power'\n -InternalBattery-0 (id=123)\t32%; discharging; 2:10 remaining\n"
	if ac, pct := ParsePmsetBattery(battOut); ac || pct != 32 {
		t.Errorf("Battery parse = (%v, %d), want (false, 32)", ac, pct)
	}
	deskOut := "Now drawing from 'AC Power'\n"
	if ac, pct := ParsePmsetBattery(deskOut); !ac || pct != -1 {
		t.Errorf("Desktop parse = (%v, %d), want (true, -1)", ac, pct)
	}

	// Legacy lowpowermode key.
	if !ParseLowPowerMode("System-wide power settings:\n lowpowermode         1\n") {
		t.Errorf("expected legacy lowpowermode 1 -> true")
	}
	if ParseLowPowerMode("System-wide power settings:\n lowpowermode         0\n") {
		t.Errorf("expected legacy lowpowermode 0 -> false")
	}
	// Modern Apple Silicon macOS 15+/26/27 powermode key (0=Auto, 1=Low Power, 2=High Power).
	if !ParseLowPowerMode("Currently in use:\n powermode            1\n") {
		t.Errorf("expected Apple Silicon powermode 1 -> true")
	}
	if ParseLowPowerMode("Currently in use:\n powermode            0\n") {
		t.Errorf("expected Apple Silicon powermode 0 -> false")
	}
	if ParseLowPowerMode("Currently in use:\n powermode            2\n") {
		t.Errorf("expected Apple Silicon powermode 2 (High Power) -> false")
	}
}

func TestParseSysloadThermalAndFallback(t *testing.T) {
	okOut := "2026-11-28 21:14:05 +0330\n  combined level = OK\n  - user level = OK\n  - battery level = Great\n  - thermal level = Great\n"
	if lvl, thr := ParseSysloadThermal(okOut); lvl != "Great" || thr {
		t.Errorf("expected (Great, false), got (%q, %v)", lvl, thr)
	}
	badOut := "  combined level = Bad\n  - thermal level = Bad\n"
	if lvl, thr := ParseSysloadThermal(badOut); lvl != "Bad" || !thr {
		t.Errorf("expected (Bad, true), got (%q, %v)", lvl, thr)
	}
	if !ParsePmsetThermFallback("CPU_Speed_Limit = 65\n") {
		t.Errorf("expected Intel CPU_Speed_Limit=65 -> throttled")
	}
	if ParsePmsetThermFallback("Note: No thermal warning level has been recorded\n") {
		t.Errorf("expected empty Apple Silicon pmset therm -> not throttled")
	}
}

func TestParseAssertionsNoFalsePositivesAndRealCalls(t *testing.T) {
	// Real macOS snapshot: Antigravity Electron + Plex + powerd + Spotify coreaudiod MUST NOT trigger.
	idleSnapshot := `Assertion status system-wide:
   PreventUserIdleDisplaySleep    1
   PreventUserIdleSystemSleep     1
Listed by owning process:
   pid 89984(Antigravity): [0x00008af100059ccf] 10:05:49 NoDisplaySleepAssertion named: "Electron"
   pid 7576(Plex Media Server): [0x000118d000019580] 00:00:30 PreventUserIdleSystemSleep named: "PreventUserIdleDisplaySleep"
   pid 557(powerd): [0x0000007c00018009] 19:56:34 PreventUserIdleSystemSleep named: "Powerd - Prevent sleep while display is on"
   pid 412(coreaudiod): [0x00001234] 00:12:00 PreventUserIdleSystemSleep named: "com.apple.audio.BuiltInSpeakerDevice.context.preventuseridlesleep"
Kernel Assertions: 0x104=USB,MAGICWAKE`

	if call, pres := ParseAssertionsActivity(idleSnapshot); call != "" || pres != "" {
		t.Fatalf("expected ZERO false positives on idle IDE/Plex/Spotify, got call=%q pres=%q", call, pres)
	}

	// Browser Google Meet / WebRTC + Screen Sharing + Keynote + camera + mic VPIO MUST trigger.
	cases := []struct {
		name     string
		line     string
		wantCall bool
		wantPres bool
	}{
		{"camera", `pid 301(cameracaptured): [0x1] 00:01:00 PreventUserIdleSystemSleep named: "Camera"`, true, false},
		{"avconferenced", `pid 302(avconferenced): [0x1] 00:01:00 NoIdleSleepAssertion named: "AVConference"`, true, false},
		{"mic vpio", `pid 412(coreaudiod): [0x1] 00:01:00 PreventUserIdleSystemSleep named: "com.apple.audio.VPIO.Input"`, true, false},
		{"chrome webrtc", `pid 900(Google Chrome): [0x1] 00:05:00 NoDisplaySleepAssertion named: "WebRTC has active PeerConnections"`, true, false},
		{"slack huddle", `pid 901(Slack): [0x1] 00:05:00 NoDisplaySleepAssertion named: "Slack Huddle active"`, true, false},
		{"screenshare", `pid 902(screensharingd): [0x1] 00:02:00 PreventUserIdleDisplaySleep named: "ScreenSharing"`, false, true},
		{"keynote", `pid 903(Keynote): [0x1] 00:10:00 NoDisplaySleepAssertion named: "Keynote Slideshow"`, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := "Listed by owning process:\n   " + tc.line + "\nKernel Assertions:\n"
			call, pres := ParseAssertionsActivity(raw)
			if tc.wantCall && call == "" {
				t.Errorf("expected active call for %q", tc.name)
			}
			if tc.wantPres && pres == "" {
				t.Errorf("expected presentation for %q", tc.name)
			}
		})
	}
}

func TestParseExpensiveNetworkIdleAndBuilds(t *testing.T) {
	if !ParseExpensiveInterface("IsExpensive : TRUE\n", "") {
		t.Errorf("expected IsExpensive true")
	}
	if !ParseExpensiveInterface("IsConstrained : TRUE\n", "") {
		t.Errorf("expected Low Data Mode (IsConstrained) true")
	}
	if !ParseExpensiveInterface("", "Current Wi-Fi Network: Harvey's iPhone") {
		t.Errorf("expected legacy iPhone hotspot true")
	}
	if ParseExpensiveInterface("IsExpensive : FALSE\nIsConstrained : FALSE\n", "Current Wi-Fi Network: HomeFiber5G") {
		t.Errorf("expected normal Wi-Fi false")
	}

	if !ParseScutilNWI("en0 : flags : 0x5 (IPv4,DNS)\n reach : 0x2 (Reachable)\n") {
		t.Errorf("expected scutil --nwi reachable+DNS -> true")
	}
	if ParseScutilNWI("REACH : flags 0x0 (Not Reachable)\n") {
		t.Errorf("expected scutil --nwi not reachable -> false")
	}

	if sec := ParseHIDIdleSec(`"HIDIdleTime" = 77647607041`); sec != 77 {
		t.Errorf("ParseHIDIdleSec = %d, want 77", sec)
	}
	if !ParseScreenLocked(`"IOConsoleUsers" = ({"CGSSessionScreenIsLocked"=Yes})`) {
		t.Errorf("expected screen locked true")
	}
	if ParseScreenLocked(`"IOConsoleUsers" = ({"kCGSSessionOnConsoleKey"=Yes})`) {
		t.Errorf("expected screen locked false")
	}

	psOut := "/Applications/zoom.us.app/Contents/Frameworks/CptHost\n/Users/me/.cargo/bin/cargo\n/Applications/Cursor.app/Contents/MacOS/Cursor\n"
	if call := DetectActiveCall(psOut); call != "Zoom meeting" {
		t.Errorf("DetectActiveCall = %q, want Zoom meeting", call)
	}
	if b := DetectActiveBuild(psOut); b != "cargo" {
		t.Errorf("DetectActiveBuild = %q, want cargo", b)
	}
	apps := ParseRunningApps(psOut)
	if !apps.IsRunning("Cursor.app") || !apps.IsRunning("zoom.us") {
		t.Errorf("ParseRunningApps missing apps: %+v", apps)
	}
}

func TestSysctlBinaryParsersAndLiveLoadAvg(t *testing.T) {
	// Test 15-byte NUL-stripped timeval buffer (simulating syscall.Sysctl trailing NUL trim).
	var tv [16]byte
	binary.LittleEndian.PutUint64(tv[0:8], 1795815933)
	binary.LittleEndian.PutUint32(tv[8:12], 500000)
	gotT := parseTimevalBytes(tv[:15])
	if gotT.Unix() != 1795815933 {
		t.Errorf("parseTimevalBytes = %d, want 1795815933", gotT.Unix())
	}

	// Test 23-byte NUL-stripped loadavg buffer (fscale=2048 -> trailing 0x00 trimmed).
	var la [24]byte
	binary.LittleEndian.PutUint32(la[0:4], 2048*3)  // 3.0
	binary.LittleEndian.PutUint32(la[4:8], 2048*2)  // 2.0
	binary.LittleEndian.PutUint32(la[8:12], 2048*1) // 1.0
	binary.LittleEndian.PutUint64(la[16:24], 2048)
	l1, l5, l15, ok := parseLoadAvgBytes(la[:23])
	if !ok || l1 != 3.0 || l5 != 2.0 || l15 != 1.0 {
		t.Errorf("parseLoadAvgBytes = (%v, %v, %v, %v), want (3, 2, 1, true)", l1, l5, l15, ok)
	}

	// Verify real Darwin kernel read succeeds with sensible CPU count & non-negative load.
	rl1, _, _, ncpu, rok := readSysctlLoadAvg()
	if !rok || ncpu < 1 || rl1 < 0 {
		t.Errorf("live readSysctlLoadAvg = (l1=%v, ncpu=%d, ok=%v)", rl1, ncpu, rok)
	}
}

func TestProbeBrewHTTPSCaptiveAndOnline(t *testing.T) {
	// 1. Healthy 200 OK endpoint -> online, not captive.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()
	if on, cap, _ := probeBrewHTTPS(context.Background(), okSrv.Client(), okSrv.URL); !on || cap {
		t.Errorf("200 OK expected (true, false), got (%v, %v)", on, cap)
	}

	// 2. Cross-host 302 redirect -> captive portal!
	capSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://wifi-login.hotel.example/portal", http.StatusFound)
	}))
	defer capSrv.Close()
	noRedir := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if on, cap, detail := probeBrewHTTPS(context.Background(), noRedir, capSrv.URL); !on || !cap {
		t.Errorf("cross-host 302 expected captive=true, got (on=%v, cap=%v, detail=%q)", on, cap, detail)
	}

	// 3. TLS untrusted cert -> corporate TLS inspection (NOT captive Wi-Fi portal!).
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsSrv.Close()
	// Default http.Client does NOT trust httptest's self-signed CA.
	if on, cap, detail := probeBrewHTTPS(context.Background(), &http.Client{Timeout: 2 * time.Second}, tlsSrv.URL); !on || cap || !strings.Contains(detail, "corporate TLS") {
		t.Errorf("untrusted TLS expected online corporate TLS (cap=false), got (on=%v, cap=%v, detail=%q)", on, cap, detail)
	}

	// 4. Explicit defaultConnectivityURL must NOT be clobbered by HOMEBREW_API_DOMAIN; empty endpoint resolves it.
	t.Setenv("HOMEBREW_API_DOMAIN", "https://mirror.corp.example/api")
	var seenURL string
	stubClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			seenURL = req.URL.String()
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
		}),
	}
	probeBrewHTTPS(context.Background(), stubClient, defaultConnectivityURL)
	if seenURL != defaultConnectivityURL {
		t.Errorf("explicit defaultConnectivityURL was clobbered: got %q, want %q", seenURL, defaultConnectivityURL)
	}
	probeBrewHTTPS(context.Background(), stubClient, "")
	if seenURL != "https://mirror.corp.example/api" {
		t.Errorf("empty endpoint should resolve HOMEBREW_API_DOMAIN: got %q", seenURL)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEvaluateGuardsFromContextAllCases(t *testing.T) {
	baseSC := config.Default().Schedule
	cleanCtx := SystemContext{
		OnAC:         true,
		BatteryPct:   100,
		ThermalLevel: "Great",
		FreeDiskKiB:  25 * 1024 * 1024,
		FreeDiskGB:   25.0,
		SinceWakeSec: 600,
		LoadAvg1:     2.0,
		NumCPU:       10,
		IdleSec:      60,
		Online:       true,
	}

	res := EvaluateGuardsFromContext(baseSC, cleanCtx)
	if !res.Allowed || !res.ApplyAllowed || len(res.Rows) != 6 {
		t.Fatalf("expected clean context allowed with 6 rows, got %+v", res)
	}

	// Bug #5 regression: Low Power Mode MUST block EVEN ON AC!
	lpmAC := cleanCtx
	lpmAC.LowPower = true
	res = EvaluateGuardsFromContext(baseSC, lpmAC)
	if res.Allowed || !strings.Contains(res.Reason, "Low Power") {
		t.Errorf("Low Power Mode on AC must block by default, got %+v", res)
	}
	allowLPM := baseSC
	allowLPM.AllowLowPower = true
	if res = EvaluateGuardsFromContext(allowLPM, lpmAC); !res.Allowed {
		t.Errorf("AllowLowPower=true should permit Low Power Mode, got %+v", res)
	}

	// 90s wake-from-sleep settle grace.
	justWoke := cleanCtx
	justWoke.SinceWakeSec = 25
	if res = EvaluateGuardsFromContext(baseSC, justWoke); res.Allowed || !strings.Contains(res.Reason, "woke") {
		t.Errorf("expected 90s wake grace block, got %+v", res)
	}

	unknownDisk := cleanCtx
	unknownDisk.FreeDiskKiB, unknownDisk.FreeDiskGB = 0, 0
	if got := EvaluateGuardsFromContext(baseSC, unknownDisk); got.Allowed || got.ApplyAllowed || !strings.Contains(got.Reason, "disk") {
		t.Fatalf("empty or unknown disk must block background work: %+v", got)
	}

	// Low disk headroom (<5 GB).
	lowDisk := cleanCtx
	lowDisk.FreeDiskKiB = 2 * 1024 * 1024
	lowDisk.FreeDiskGB = 2.0
	if res = EvaluateGuardsFromContext(baseSC, lowDisk); res.Allowed || !strings.Contains(res.Reason, "disk") {
		t.Errorf("expected low disk block, got %+v", res)
	}

	// Active local build allows prefetch (Allowed=true) but defers mutations (ApplyAllowed=false).
	building := cleanCtx
	building.ActiveBuild = "cargo"
	res = EvaluateGuardsFromContext(baseSC, building)
	if !res.Allowed || res.ApplyAllowed || !strings.Contains(res.ApplyReason, "cargo") {
		t.Errorf("active build should allow prefetch but block apply, got Allowed=%v ApplyAllowed=%v ApplyReason=%q", res.Allowed, res.ApplyAllowed, res.ApplyReason)
	}

	// Screen lock marks IsIdleWindow=true.
	locked := cleanCtx
	locked.ScreenLocked = true
	if res = EvaluateGuardsFromContext(baseSC, locked); !res.IsIdleWindow {
		t.Errorf("screen lock should set IsIdleWindow=true")
	}

	// Smoke-test parallel ProbeContext with deterministic mock runner (zero live network).
	mr := &mockRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			switch strings.TrimPrefix(spec.Name, "/usr/bin/") {
			case "pmset":
				if len(spec.Args) == 2 && spec.Args[1] == "batt" {
					return runner.Result{Output: "Now drawing from 'AC Power'\n -InternalBattery-0 95%; charged"}
				}
				if len(spec.Args) == 2 && spec.Args[1] == "sysload" {
					return runner.Result{Output: "  combined level = OK\n  - thermal level = Great\n"}
				}
				return runner.Result{Output: " powermode 0\n"}
			case "/usr/sbin/scutil", "scutil":
				return runner.Result{Output: "en0 : flags : 0x5 (IPv4,DNS)\n reach : 0x2 (Reachable)\n"}
			case "/usr/sbin/ioreg", "ioreg":
				return runner.Result{Output: `"HIDIdleTime" = 400000000000`}
			default:
				return runner.Result{Output: ""}
			}
		},
	}
	probed := ProbeContext(context.Background(), mr, baseSC, ProbeOptions{
		SkipNetHead:   true,
		DiskFreeKiBFn: func() int64 { return 20 * 1024 * 1024 },
		WakeTimeFn:    func() time.Time { return time.Now().Add(-10 * time.Minute) },
		LoadAvgFn:     func() (float64, float64, float64, int, bool) { return 1.5, 1.2, 1.0, 8, true },
	})
	if !probed.OnAC || probed.BatteryPct != 95 || probed.IdleSec != 400 || !probed.Online {
		t.Errorf("unexpected ProbeContext output: %+v", probed)
	}
}

func TestProbeBrewHTTPSCaptivePortalVariantsAndCorporateCA(t *testing.T) {
	// 1. HTTP 511 Network Authentication Required -> (online: false, captive: true).
	srv511 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNetworkAuthenticationRequired)
	}))
	defer srv511.Close()
	if on, cap, detail := probeBrewHTTPS(context.Background(), srv511.Client(), srv511.URL); on || !cap || !strings.Contains(detail, "captive portal") {
		t.Errorf("HTTP 511 expected (false, true, captive), got (on=%v, cap=%v, detail=%q)", on, cap, detail)
	}

	// 2. x509.HostnameError (trusted CA serving mismatched captive portal cert) -> (online: false, captive: true).
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer tlsSrv.Close()
	mismatchTr := tlsSrv.Client().Transport.(*http.Transport).Clone()
	mismatchTr.TLSClientConfig.ServerName = "formulae.brew.sh"
	mismatchClient := &http.Client{Timeout: 2 * time.Second, Transport: mismatchTr}
	if on, cap, detail := probeBrewHTTPS(context.Background(), mismatchClient, tlsSrv.URL); on || !cap || !strings.Contains(detail, "captive portal") {
		t.Errorf("x509.HostnameError expected (false, true, captive), got (on=%v, cap=%v, detail=%q)", on, cap, detail)
	}

	// 3. tls.RecordHeaderError (plaintext HTTP portal speaking on TLS port 443) -> (online: false, captive: true).
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer plainSrv.Close()
	httpsToPlainURL := "https://" + strings.TrimPrefix(plainSrv.URL, "http://")
	if on, cap, detail := probeBrewHTTPS(context.Background(), &http.Client{Timeout: 2 * time.Second}, httpsToPlainURL); on || !cap || !strings.Contains(detail, "captive portal") {
		t.Errorf("tls.RecordHeaderError (real HTTP on TLS) expected (false, true, captive), got (on=%v, cap=%v, detail=%q)", on, cap, detail)
	}

	// Also test direct tls.RecordHeaderError (HTML body on TLS port) and x509.HostnameError via RoundTripper.
	htmlRecClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, tls.RecordHeaderError{
				Msg:          "first record does not look like a TLS handshake",
				RecordHeader: [5]byte{'<', 'h', 't', 'm', 'l'},
			}
		}),
	}
	if on, cap, detail := probeBrewHTTPS(context.Background(), htmlRecClient, defaultConnectivityURL); on || !cap || !strings.Contains(detail, "captive portal") {
		t.Errorf("synthetic tls.RecordHeaderError expected (false, true, captive), got (on=%v, cap=%v, detail=%q)", on, cap, detail)
	}

	// 4. x509.UnknownAuthorityError MUST remain (online: true, captive: false) for corporate TLS CA inspection.
	unkClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, x509.UnknownAuthorityError{}
		}),
	}
	if on, cap, detail := probeBrewHTTPS(context.Background(), unkClient, defaultConnectivityURL); !on || cap || !strings.Contains(detail, "corporate TLS") {
		t.Errorf("x509.UnknownAuthorityError expected (true, false, corporate TLS), got (on=%v, cap=%v, detail=%q)", on, cap, detail)
	}

	// 5. ProbeContext + EvaluateGuardsFromContext with HTTP 511 classifies as captive portal (not generic offline).
	baseSC := config.Default().Schedule
	mr := &mockRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/sbin/scutil" {
				return runner.Result{Output: "en0 : flags : 0x5 (IPv4,DNS)\n reach : 0x2 (Reachable)\n"}
			}
			return runner.Result{}
		},
	}
	scx := ProbeContext(context.Background(), mr, baseSC, ProbeOptions{
		CheckEndpoint: srv511.URL,
		HTTPClient:    srv511.Client(),
		DiskFreeKiBFn: func() int64 { return 20 * 1024 * 1024 },
		WakeTimeFn:    func() time.Time { return time.Now().Add(-10 * time.Minute) },
		LoadAvgFn:     func() (float64, float64, float64, int, bool) { return 1.0, 1.0, 1.0, 8, true },
	})
	if !scx.CaptivePortal {
		t.Fatalf("expected ProbeContext.CaptivePortal=true on HTTP 511, got %+v", scx)
	}
	guard := EvaluateGuardsFromContext(baseSC, scx)
	if guard.Allowed || !strings.Contains(guard.Reason, "captive") {
		t.Errorf("expected guard to block with captive portal reason, got %+v", guard)
	}
}

func TestScutilDelegationHasActiveRouteAndProbeNetworkHealth(t *testing.T) {
	// ParseScutilNWI delegates to runner.ParseScutilNWI (Hotspot, VPN utun, Intervention Required).
	if !ParseScutilNWI("en0 : flags : 0x5 (IPv4,DNS)\n reach : 0x3 (Reachable,Transient Connection)\n") {
		t.Errorf("expected Personal Hotspot Transient Connection -> true")
	}
	if !ParseScutilNWI("utun4 : flags : 0x5 (IPv4,DNS)\n reach : 0x20002 (Reachable,Directly Reachable Address)\n") {
		t.Errorf("expected VPN utun Directly Reachable Address -> true")
	}
	if ParseScutilNWI("en0 : flags : 0x5 (IPv4,DNS)\n reach : 0x12 (Reachable,Intervention Required)\n") {
		t.Errorf("expected Intervention Required -> false")
	}

	// HasActiveNetworkRoute + ProbeNetworkHealth short-circuit offline with zero network calls.
	offRunner := &mockRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/sbin/scutil" {
				return runner.Result{Output: "No network configuration\n"}
			}
			return runner.Result{}
		},
	}
	if on, detail := HasActiveNetworkRoute(context.Background(), offRunner); on || detail != "no active network route" {
		t.Errorf("HasActiveNetworkRoute offline = (%v, %q), want (false, \"no active network route\")", on, detail)
	}
	if on, cap, detail := ProbeNetworkHealth(context.Background(), offRunner); on || cap || detail != "no active network route" {
		t.Errorf("ProbeNetworkHealth offline = (%v, %v, %q), want (false, false, \"no active network route\")", on, cap, detail)
	}

	// Cancelled ctx returns immediately without network dial.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if on, cap, detail := ProbeNetworkHealth(cctx, nil); on || cap || detail != "cancelled" {
		t.Errorf("ProbeNetworkHealth cancelled = (%v, %v, %q), want (false, false, \"cancelled\")", on, cap, detail)
	}
}
