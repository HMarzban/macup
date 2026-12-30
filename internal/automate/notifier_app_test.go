package automate

import (
	"context"
	"encoding/xml"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

func TestEmbeddedAppIconICNSValid(t *testing.T) {
	if len(embeddedAppIconICNS) < 1024 {
		t.Fatalf("embedded AppIcon.icns unexpectedly small: %d bytes", len(embeddedAppIconICNS))
	}
	if string(embeddedAppIconICNS[:4]) != "icns" {
		t.Fatalf("embedded AppIcon.icns missing 'icns' magic header: %q", string(embeddedAppIconICNS[:4]))
	}
}

func TestParseDeepLinkAllowlistAndSecurity(t *testing.T) {
	valid := []struct {
		raw       string
		wantRoute string
		wantArgs  string
	}{
		{"", "report", "report"},
		{"macup://report", "report", "report"},
		{"macup://overview", "report", "report"},
		{"macup://plan", "plan", "plan"},
		{"macup://check", "check", "check"},
		{"macup://attention", "attention", "report --tab attention"},
		{"macup://report/attention", "attention", "report --tab attention"},
		{"macup://changes", "changes", "report --tab changes"},
		{"macup://apps", "apps", "report --tab apps"},
		{"macup://history", "history", "report --tab history"},
		{"macup://rollback", "rollback", "rollback"},
		{"macup://autopilot", "autopilot", "autopilot"},
		{"macup://doctor", "doctor", "doctor"},
		{"macup://settings", "settings", "settings"},
		{"attention", "attention", "report --tab attention"},
	}
	for _, tc := range valid {
		route, args, ok := ParseDeepLink(tc.raw)
		if !ok || route != tc.wantRoute || strings.Join(args, " ") != tc.wantArgs {
			t.Errorf("ParseDeepLink(%q) = (%q, %v, %v); want (%q, %q, true)", tc.raw, route, args, ok, tc.wantRoute, tc.wantArgs)
		}
	}

	rejected := []string{
		"https://evil.example/attention",
		"javascript:alert(1)",
		"macup://user:pass@attention",
		"macup://attention?cmd=id",
		"macup://attention?",
		"macup://attention#frag",
		"macup://attention#",
		"macup://report/attention?x=1",
		"macup://report/attention#top",
		"macup://attention;rm -rf /",
		"macup://exec/whoami",
		"macup://../etc/passwd",
		"macup://unknown-route",
		// A web page or another app can open macup:// URLs; none may start an upgrade.
		"macup://run",
		"run",
		"--force",
	}
	for _, raw := range rejected {
		if route, args, ok := ParseDeepLink(raw); ok {
			t.Errorf("ParseDeepLink(%q) should reject, got (%q, %v)", raw, route, args)
		}
	}

	// Verify declarative route table parity with IsInteractiveRoute.
	if !IsInteractiveRoute("report") || !IsInteractiveRoute("attention") || !IsInteractiveRoute("autopilot") {
		t.Errorf("expected report/attention/autopilot to be interactive")
	}
	if IsInteractiveRoute("rollback") || IsInteractiveRoute("doctor") || IsInteractiveRoute("status") || IsInteractiveRoute("") {
		t.Errorf("expected rollback/doctor/status/empty to be non-interactive")
	}
}

func TestNormalizeTerminalAppAllowlist(t *testing.T) {
	cases := map[string]string{
		"iTerm.app":      "iTerm",
		"iTerm2":         "iTerm",
		"ghostty":        "Ghostty",
		"WarpTerminal":   "Warp",
		"WezTerm":        "WezTerm",
		"kitty":          "kitty",
		"Alacritty":      "Alacritty",
		"Apple_Terminal": "Terminal",
		"Evil.app;id":    "",
		"":               "",
	}
	for in, want := range cases {
		if got := NormalizeTerminalApp(in); got != want {
			t.Errorf("NormalizeTerminalApp(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDecideNotificationMatureCopyAndDeepLink(t *testing.T) {
	t14 := time.Date(2026, 12, 7, 14, 0, 0, 0, time.Local)

	// 1. Auto-updated + 10 pending items: must use middle-dot (never "1 - 10") and preview top 3 names.
	items := []ActionableItem{
		{Kind: "cask", Name: "Slack", Reason: "app running"},
		{Kind: "formula", Name: "node", Reason: "major bump", Critical: true},
		{Kind: "app", Name: "AppCleaner", Reason: "outdated"},
		{Kind: "cask", Name: "Zoom", Reason: "app running"},
	}
	d := DecideNotification(NotifyInput{
		Policy:           "actionable",
		Now:              t14,
		AutoAppliedCount: 1,
		ActionableItems:  items,
	})
	if !d.Send {
		t.Fatalf("expected Send=true, got reason=%q", d.Reason)
	}
	if d.Title != "macup" {
		t.Errorf("Title = %q, want macup", d.Title)
	}
	if d.Subtitle != "1 auto-updated · 4 ready for review" {
		t.Errorf("Subtitle = %q, want '1 auto-updated · 4 ready for review'", d.Subtitle)
	}
	if strings.Contains(d.Subtitle, " - ") || strings.Contains(d.Body, " - ") {
		t.Errorf("notification must not use ambiguous ' - ' dash separator: sub=%q body=%q", d.Subtitle, d.Body)
	}
	if d.Body != "node (major), AppCleaner, Slack + 1 more" {
		t.Errorf("unexpected Body = %q", d.Body)
	}
	// Prefetch saves findings but no run, so the report would have nothing to show.
	if d.DeepLink != "macup://plan" {
		t.Errorf("DeepLink = %q, want macup://plan", d.DeepLink)
	}

	// 2. Rollback alert routes straight to macup://rollback.
	dRB := DecideNotification(NotifyInput{
		Policy:     "critical",
		Now:        t14,
		RolledBack: []string{"slack"},
	})
	if !dRB.Send || dRB.Title != "macup · Rollback Alert" || dRB.DeepLink != "macup://rollback" {
		t.Errorf("unexpected rollback decision: %+v", dRB)
	}
	if !strings.Contains(dRB.Subtitle, "Restored slack") {
		t.Errorf("unexpected rollback subtitle: %q", dRB.Subtitle)
	}

	// 3. Weekly all-clean auto-applied summary routes to macup://report.
	dWeek := DecideNotification(NotifyInput{
		Policy:           "weekly",
		Now:              t14,
		AutoAppliedCount: 5,
	})
	if !dWeek.Send || dWeek.DeepLink != "macup://report" || !strings.Contains(dWeek.Subtitle, "5 auto-updated") || dWeek.Body != "See updated packages in Changes" {
		t.Errorf("unexpected weekly decision: %+v", dWeek)
	}
}

func TestSaveLoadNotifyActionAndLaunchDeepLink(t *testing.T) {
	dir := t.TempDir()
	if err := SaveNotifyAction(dir, NotifyAction{URL: "macup://attention", Terminal: "iTerm.app"}); err != nil {
		t.Fatalf("SaveNotifyAction: %v", err)
	}
	st, err := os.Stat(filepath.Join(dir, notifyActionFile))
	if err != nil {
		t.Fatalf("stat action file: %v", err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("notify-action.json perms = %o, want 0600", st.Mode().Perm())
	}
	act, err := LoadNotifyAction(dir)
	if err != nil || act.URL != "macup://attention" || act.Terminal != "iTerm" {
		t.Fatalf("LoadNotifyAction = (%+v, %v)", act, err)
	}

	// Invalid URL clamps safely to macup://report.
	if err := SaveNotifyAction(dir, NotifyAction{URL: "macup://;evil"}); err != nil {
		t.Fatalf("SaveNotifyAction invalid: %v", err)
	}
	act2, _ := LoadNotifyAction(dir)
	if act2.URL != "macup://report" {
		t.Errorf("invalid URL should clamp to macup://report, got %q", act2.URL)
	}

	// A terminal might not read its script until after a second menu click.
	var paths []string
	mr := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		if spec.Name != "/usr/bin/open" || len(spec.Args) == 0 {
			t.Fatalf("unexpected launch: %+v", spec)
		}
		paths = append(paths, spec.Args[len(spec.Args)-1])
		return runner.Result{}
	}}
	route, err := LaunchDeepLink(context.Background(), mr, dir, "/opt/homebrew/bin/macup", "macup://attention", "Terminal")
	if err != nil || route != "attention" {
		t.Fatalf("LaunchDeepLink = (%q, %v)", route, err)
	}
	if _, err := LaunchDeepLink(t.Context(), mr, dir, "/opt/homebrew/bin/macup", "macup://check", "Terminal"); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 {
		t.Fatalf("expected two terminal launches, got %v", paths)
	}
	scriptPath := paths[0]
	sst, err := os.Stat(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if sst.Mode().Perm() != 0o700 {
		t.Fatalf("launcher script perms = %o", sst.Mode().Perm())
	}
	rawScript, _ := os.ReadFile(scriptPath)
	if !strings.Contains(string(rawScript), "'/opt/homebrew/bin/macup' 'report' '--tab' 'attention'") {
		t.Errorf("unexpected launcher script:\n%s", string(rawScript))
	}
	if script, err := os.ReadFile(paths[1]); err != nil || !strings.Contains(string(script), "'/opt/homebrew/bin/macup' 'check'") {
		t.Errorf("unexpected second launcher: %s (%v)", script, err)
	}

	// Malicious deeplink is rejected without invoking /usr/bin/open.
	if _, err := LaunchDeepLink(context.Background(), mr, dir, "/opt/homebrew/bin/macup", "macup://evil;id", "Terminal"); err == nil {
		t.Fatalf("expected LaunchDeepLink to reject malicious URL")
	}
	if len(paths) != 2 {
		t.Fatalf("malicious URL triggered a launch: %v", paths)
	}
}

// Compile and sign the real bundle without registering a temporary URL handler
// in the user's LaunchServices database.
type notifierBuildRunner struct {
	*runner.ExecRunner
	t             *testing.T
	registrations [][]string
}

func (r *notifierBuildRunner) Run(ctx context.Context, spec runner.CmdSpec) runner.Result {
	switch spec.Name {
	case lsRegisterBin:
		r.registrations = append(r.registrations, spec.Args)
		return runner.Result{}
	case "/usr/bin/osacompile", "/usr/bin/codesign":
		res := r.ExecRunner.Run(ctx, spec)
		if res.ExitCode != 0 {
			r.t.Logf("%s: %s", spec.Name, res.Output)
		}
		return res
	default:
		r.t.Fatalf("unexpected notifier build command: %s", spec.Name)
		return runner.Result{ExitCode: 1}
	}
}

func TestEnsureNotifierAppBuildVerifyAndCache(t *testing.T) {
	if _, err := os.Stat("/usr/bin/osacompile"); err != nil {
		t.Skip("osacompile not available")
	}
	t.Setenv("HOME", t.TempDir())
	appDir := filepath.Join(t.TempDir(), "app-support")
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	execR := &notifierBuildRunner{ExecRunner: runner.NewExecRunner(nil), t: t}
	cfg := NotifierConfig{
		AppDir:   appDir,
		StateDir: stateDir,
		MacupBin: "/opt/homebrew/bin/macup",
		Terminal: "Terminal",
	}

	appPath, created, err := EnsureNotifierApp(context.Background(), execR, cfg)
	if err != nil {
		t.Fatalf("EnsureNotifierApp failed: %v", err)
	}
	if !created {
		t.Fatalf("expected first EnsureNotifierApp call to create bundle")
	}
	if !NotifierInstalled(appDir) {
		t.Fatalf("NotifierInstalled(%q) = false after creation", appDir)
	}

	// Verify ad-hoc codesign signature + Info.plist validity + AppIcon.icns presence.
	ver := execR.Run(context.Background(), runner.CmdSpec{
		Name:    "/usr/bin/codesign",
		Args:    []string{"--verify", "--deep", "--strict", "--", appPath},
		Timeout: 10 * time.Second,
	})
	if ver.ExitCode != 0 {
		t.Fatalf("codesign --verify failed (exit %d): %s", ver.ExitCode, ver.Output)
	}
	plistBytes, err := os.ReadFile(filepath.Join(appPath, "Contents", "Info.plist"))
	if err != nil {
		t.Fatalf("read Info.plist: %v", err)
	}
	plistStr := string(plistBytes)
	for _, want := range []string{"<string>AppIcon.icns</string>", "<string>dev.macup.app</string>", "<key>LSUIElement</key>", "<string>macup</string>"} {
		if !strings.Contains(plistStr, want) {
			t.Errorf("Info.plist missing %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "Resources", "AppIcon.icns")); err != nil {
		t.Fatalf("AppIcon.icns missing from bundle: %v", err)
	}

	// Second call hits stamp cache and skips rebuild.
	appPath2, created2, err := EnsureNotifierApp(context.Background(), execR, cfg)
	if err != nil || created2 || appPath2 != appPath {
		t.Fatalf("expected cached no-op on 2nd EnsureNotifierApp: path=%q created=%v err=%v", appPath2, created2, err)
	}

	// Changing MacupBin triggers atomic rebuild over existing bundle and stays validly signed.
	cfg2 := cfg
	cfg2.MacupBin = "/opt/workbrew/bin/macup"
	appPath3, created3, err := EnsureNotifierApp(context.Background(), execR, cfg2)
	if err != nil || !created3 || appPath3 != appPath {
		t.Fatalf("expected atomic rebuild on changed MacupBin: path=%q created=%v err=%v", appPath3, created3, err)
	}
	ver2 := execR.Run(context.Background(), runner.CmdSpec{
		Name:    "/usr/bin/codesign",
		Args:    []string{"--verify", "--deep", "--strict", "--", appPath3},
		Timeout: 10 * time.Second,
	})
	if ver2.ExitCode != 0 {
		t.Fatalf("codesign --verify after atomic swap failed (exit %d): %s", ver2.ExitCode, ver2.Output)
	}
	want := []string{"-f", appPath}
	if len(execR.registrations) != 2 || !slices.Equal(execR.registrations[0], want) || !slices.Equal(execR.registrations[1], want) {
		t.Fatalf("expected registration after each build only: %v", execR.registrations)
	}

	// Refuse symlinked appDir (AppSec guard).
	linkDir := filepath.Join(t.TempDir(), "sym-app")
	if err := os.Symlink(appDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := EnsureNotifierApp(context.Background(), execR, NotifierConfig{AppDir: linkDir, StateDir: stateDir, MacupBin: "/opt/homebrew/bin/macup"}); err == nil {
		t.Fatalf("expected symlinked appDir to be rejected")
	}
}

func TestSendRichNotificationFallbackToOsascriptWithSubtitle(t *testing.T) {
	mr := &mockRunner{}

	// With empty AppDir/StateDir, SendRichNotification falls back to osascript with -- and subtitle.
	usedApp, err := SendRichNotification(context.Background(), mr, Notification{
		Title:    "macup",
		Subtitle: "1 auto-updated · 3 ready for review",
		Body:     "node (major), Slack",
		DeepLink: "macup://attention",
	}, NotifierConfig{})
	if err != nil {
		t.Fatalf("SendRichNotification fallback failed: %v", err)
	}
	if usedApp {
		t.Fatalf("expected usedApp=false on osascript fallback")
	}
	if len(mr.calls) != 1 {
		t.Fatalf("expected 1 osascript call, got %d: %v", len(mr.calls), mr.calls)
	}
	call := mr.calls[0]
	if !strings.HasPrefix(call, "/usr/bin/osascript ") || !strings.Contains(call, "-- macup 1 auto-updated") || !strings.Contains(call, "subtitle (item 2 of argv)") {
		t.Errorf("unexpected osascript call: %q", call)
	}
}

func TestSendRichNotificationTokenDeliveryAndStaleCleanup(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "app-support")
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(filepath.Join(appDir, NotifierAppName, "Contents", "MacOS"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, NotifierAppName, "Contents", "MacOS", "applet"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	macupBin := "/opt/homebrew/bin/macup"
	stamp := notifierBundleStamp(appDir, macupBin)
	if err := os.WriteFile(filepath.Join(appDir, ".notifier-stamp"), []byte(stamp+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Seed one stale (>5m) and one fresh (<5m) payload file in appDir.
	stalePath := filepath.Join(appDir, "notify-00000000000000000000000000000001.txt")
	freshPath := filepath.Join(appDir, "notify-00000000000000000000000000000002.txt")
	if err := os.WriteFile(stalePath, []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(stalePath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshPath, []byte("fresh\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var capturedArgs []string
	var capturedPayload string
	var capturedPerm os.FileMode
	mr := &mockRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/bin/open" {
				capturedArgs = append([]string(nil), spec.Args...)
				for i, a := range spec.Args {
					if a == "--env" && i+1 < len(spec.Args) {
						if tok, ok := strings.CutPrefix(spec.Args[i+1], "MACUP_NOTIFY_TOKEN="); ok {
							p := filepath.Join(appDir, "notify-"+tok+".txt")
							if st, serr := os.Stat(p); serr == nil {
								capturedPerm = st.Mode().Perm()
							}
							if b, rerr := os.ReadFile(p); rerr == nil {
								capturedPayload = string(b)
							}
						}
					}
				}
			}
			return runner.Result{ExitCode: 0}
		},
	}

	usedApp, err := SendRichNotification(context.Background(), mr, Notification{
		Title:    "macup",
		Subtitle: "2 updated · 1 ready",
		Body:     "node (major)",
		DeepLink: "macup://attention",
	}, NotifierConfig{
		AppDir:   appDir,
		StateDir: stateDir,
		MacupBin: macupBin,
		Terminal: "WarpTerminal",
	})
	if err != nil || !usedApp {
		t.Fatalf("SendRichNotification = (usedApp=%v, err=%v), want (true, nil)", usedApp, err)
	}
	if len(capturedArgs) < 7 || capturedArgs[0] != "-g" || capturedArgs[1] != "-W" || capturedArgs[2] != "-n" || capturedArgs[3] != "--env" || !strings.HasPrefix(capturedArgs[4], "MACUP_NOTIFY_TOKEN=") || capturedArgs[5] != "--" {
		t.Fatalf("unexpected open args: %v", capturedArgs)
	}
	tok := strings.TrimPrefix(capturedArgs[4], "MACUP_NOTIFY_TOKEN=")
	if len(tok) != 32 {
		t.Errorf("expected 32-char hex token, got %q (len %d)", tok, len(tok))
	}
	if capturedPerm != 0o600 {
		t.Errorf("notify payload perms = %o, want 0600", capturedPerm)
	}
	if capturedPayload != "macup\n2 updated · 1 ready\nnode (major) · Opens the latest alert\n" {
		t.Errorf("unexpected native banner payload: %q", capturedPayload)
	}
	// The applet gets no banner ID on click. A failed delivery must not redirect
	// an existing security banner to a rollback that only reached the fallback.
	mr.handler = func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/usr/bin/open" {
			return runner.Result{ExitCode: 1}
		}
		if spec.Name != "/usr/bin/osascript" || spec.Args[len(spec.Args)-1] != "Restored example" {
			t.Errorf("unexpected fallback command: %s %v", spec.Name, spec.Args)
		}
		return runner.Result{}
	}
	usedApp, err = SendRichNotification(t.Context(), mr,
		Notification{Body: "Restored example", DeepLink: "macup://rollback"},
		NotifierConfig{AppDir: appDir, StateDir: stateDir, MacupBin: macupBin, Terminal: "Terminal"})
	if err != nil || usedApp {
		t.Fatalf("expected successful fallback, usedApp=%v err=%v", usedApp, err)
	}
	if action, err := LoadNotifyAction(stateDir); err != nil || action.URL != "macup://attention" || action.Terminal != "Warp" {
		t.Fatalf("failed delivery replaced previous action: %+v, %v", action, err)
	}
	// A test banner must not take over the click target of a real alert.
	mr.handler = func(runner.CmdSpec) runner.Result { return runner.Result{} }
	usedApp, err = SendRichNotification(t.Context(), mr,
		Notification{Body: "Test banner", DeepLink: "macup://report", Transient: true},
		NotifierConfig{AppDir: appDir, StateDir: stateDir, MacupBin: macupBin})
	if err != nil || !usedApp {
		t.Fatalf("test banner: usedApp=%v err=%v", usedApp, err)
	}
	if action, err := LoadNotifyAction(stateDir); err != nil || action.URL != "macup://attention" {
		t.Fatalf("test banner replaced the alert's target: %+v, %v", action, err)
	}
	if _, err := os.Stat(stalePath); !os.IsNotExist(err) {
		t.Errorf("expected stale notify payload to be cleaned up, stat err=%v", err)
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Errorf("expected fresh notify payload to be retained, stat err=%v", err)
	}
}

type ctxCapturingRunner struct {
	handler func(ctx context.Context, spec runner.CmdSpec) runner.Result
}

func (c *ctxCapturingRunner) Run(ctx context.Context, spec runner.CmdSpec) runner.Result {
	return c.handler(ctx, spec)
}
func (c *ctxCapturingRunner) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (c *ctxCapturingRunner) BaseEnv() []string                    { return nil }

func TestSendRichNotificationColdBuildExpiryFallsBackWithFreshCtx(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "app-support")
	stateDir := filepath.Join(t.TempDir(), "state")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	var fallbackCtxErr error
	sawFallback := false
	cr := &ctxCapturingRunner{
		handler: func(runCtx context.Context, spec runner.CmdSpec) runner.Result {
			if spec.Name == "/usr/bin/osacompile" {
				<-ctx.Done() // simulate cold build exceeding caller deadline
				return runner.Result{ExitCode: 124, TimedOut: true}
			}
			if spec.Name == "/usr/bin/osascript" {
				sawFallback = true
				fallbackCtxErr = runCtx.Err()
				return runner.Result{ExitCode: 0}
			}
			return runner.Result{ExitCode: 0}
		},
	}

	usedApp, err := SendRichNotification(ctx, cr, Notification{
		Title: "macup",
		Body:  "2 updates ready",
	}, NotifierConfig{
		AppDir:   appDir,
		StateDir: stateDir,
		MacupBin: "/opt/homebrew/bin/macup",
	})
	if err != nil || usedApp {
		t.Fatalf("expected clean osascript fallback after cold build timeout, got usedApp=%v err=%v", usedApp, err)
	}
	if !sawFallback || fallbackCtxErr != nil {
		t.Fatalf("expected osascript fallback to run with fresh non-expired ctx, saw=%v ctxErr=%v", sawFallback, fallbackCtxErr)
	}
}

func TestNotifierAppleScriptTokenDeliverOnlyAndLauncherPaths(t *testing.T) {
	src, err := buildNotifierAppleScript("/Users/test/Library/Application Support/macup", "/opt/workbrew/bin/macup")
	if err != nil {
		t.Fatalf("buildNotifierAppleScript: %v", err)
	}
	// Deliver-only branch checks MACUP_NOTIFY_TOKEN first, validates hex, and returns BEFORE macup open.
	tokIdx := strings.Index(src, `system attribute "MACUP_NOTIFY_TOKEN"`)
	retIdx := strings.Index(src[tokIdx:], "\n\t\treturn\n\tend if")
	openIdx := strings.Index(src, `open >/dev/null 2>&1 &`)
	if tokIdx < 0 || retIdx < 0 || openIdx < 0 || !(tokIdx < tokIdx+retIdx && tokIdx+retIdx < openIdx) {
		t.Fatalf("AppleScript handleTrigger must return inside MACUP_NOTIFY_TOKEN branch before macup open:\n%s", src)
	}
	for _, want := range []string{"isValidHexToken", "/opt/workbrew/bin", `LANG=\"${LANG:-en_US.UTF-8}\"`, `appDir & "/notify-" & tok & ".txt"`} {
		if !strings.Contains(src, want) {
			t.Errorf("AppleScript missing %q", want)
		}
	}

	// Generated .command launcher includes Workbrew PATH, UTF-8 LANG, and POSIX single-quoting.
	script := BuildLaunchCommandScript("/opt/workbrew/bin/macup", "rollback", []string{"rollback"})
	for _, want := range []string{"/opt/workbrew/bin", `export LANG="${LANG:-en_US.UTF-8}"`, "'/opt/workbrew/bin/macup' 'rollback'", "Press Enter to close"} {
		if !strings.Contains(script, want) {
			t.Errorf("launcher script missing %q:\n%s", want, script)
		}
	}

	// Terminal open args: Warp/iTerm/Terminal stay unchanged; Ghostty/Alacritty/WezTerm/kitty pass -n
	// so macOS open(1) delivers --args even when an instance is already running.
	for termApp, want := range map[string][]string{
		"Warp":      {"-a", "Warp", "--", "/tmp/a.command"},
		"iTerm":     {"-a", "iTerm", "--", "/tmp/a.command"},
		"Terminal":  {"-a", "Terminal", "--", "/tmp/a.command"},
		"Ghostty":   {"-n", "-a", "Ghostty", "--args", "-e", "/bin/sh", "/tmp/a.command"},
		"Alacritty": {"-n", "-a", "Alacritty", "--args", "-e", "/bin/sh", "/tmp/a.command"},
		"WezTerm":   {"-n", "-a", "WezTerm", "--args", "start", "--", "/bin/sh", "/tmp/a.command"},
		"kitty":     {"-n", "-a", "kitty", "--args", "/bin/sh", "/tmp/a.command"},
		"Unknown":   {"--", "/tmp/a.command"},
	} {
		if got := terminalOpenArgs(termApp, "/tmp/a.command"); !slices.Equal(got, want) {
			t.Errorf("terminalOpenArgs(%s) = %v; want %v", termApp, got, want)
		}
	}
}

func TestBuildNotifierInfoPlistXMLEscapeAndSwapRollback(t *testing.T) {
	xmlOut := buildNotifierInfoPlist(`6.2.0-rc1<dev>&"test"`)
	var parsed any
	if err := xml.Unmarshal([]byte(xmlOut), &parsed); err != nil {
		t.Fatalf("buildNotifierInfoPlist produced invalid XML: %v\n%s", err, xmlOut)
	}
	if !strings.Contains(xmlOut, "6.2.0-rc1&lt;dev&gt;&amp;&#34;test&#34;") {
		t.Errorf("expected XML-escaped version in Info.plist:\n%s", xmlOut)
	}

	// Verify swapNotifierBundle restores existing bundle if new bundle rename fails.
	dir := t.TempDir()
	appPath := filepath.Join(dir, NotifierAppName)
	marker := filepath.Join(appPath, "Contents", "marker.txt")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmpDir := filepath.Join(dir, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Missing tmpApp forces second os.Rename to fail -> original bundle must be restored intact.
	if err := swapNotifierBundle(filepath.Join(tmpDir, "missing.app"), appPath, tmpDir); err == nil {
		t.Fatalf("expected swapNotifierBundle to fail when tmpApp is missing")
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "original" {
		t.Fatalf("expected original macup.app restored after failed swap, got (%q, %v)", string(got), err)
	}
}

func TestNotifierTerminalSearchSkipsSymlinkedTCCAndSafeActionLoad(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	docs := filepath.Join(realHome, "Documents")
	desktop := filepath.Join(realHome, "Desktop")
	for _, d := range []string{
		filepath.Join(docs, "Ghostty.app"),
		filepath.Join(desktop, "Alacritty.app"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	// Symlinked ~/Applications -> ~/Documents must be excluded before any stat.
	if err := os.Symlink(docs, filepath.Join(realHome, "Applications")); err != nil {
		t.Fatal(err)
	}
	realHomeCanon := canonicalHomeDir(linkHome)
	if got := terminalAppSearchDirs(linkHome, realHomeCanon); !slices.Equal(got, []string{"/Applications"}) {
		t.Fatalf("terminalAppSearchDirs followed symlinked ~/Applications into Documents: %v", got)
	}

	// Real app dir containing a symlinked .app -> ~/Desktop must be ignored while real apps work.
	safeApps := filepath.Join(base, "safe-apps")
	if err := os.MkdirAll(filepath.Join(safeApps, "Warp.app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(desktop, "Alacritty.app"), filepath.Join(safeApps, "Alacritty.app")); err != nil {
		t.Fatal(err)
	}
	if isTerminalAppInstalledInDirs("Alacritty", []string{safeApps}, linkHome, realHomeCanon) {
		t.Fatal("expected symlinked Alacritty.app -> ~/Desktop to be ignored")
	}
	if !isTerminalAppInstalledInDirs("Warp", []string{safeApps}, linkHome, realHomeCanon) {
		t.Fatal("expected real unprotected Warp.app to be detected")
	}

	// LoadNotifyAction uses ReadSafeFile: refuses symlinked notify-action.json, reads normal file.
	stateDir := filepath.Join(base, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.json")
	if err := os.WriteFile(outside, []byte(`{"url":"macup://plan","terminal":"Ghostty"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	symAction := filepath.Join(stateDir, notifyActionFile)
	if err := os.Symlink(outside, symAction); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadNotifyAction(stateDir); err == nil {
		t.Fatal("expected LoadNotifyAction to refuse symlinked notify-action.json")
	}
	if err := os.Remove(symAction); err != nil {
		t.Fatal(err)
	}
	if err := SaveNotifyAction(stateDir, NotifyAction{URL: "macup://plan", Terminal: "Ghostty"}); err != nil {
		t.Fatalf("SaveNotifyAction: %v", err)
	}
	act, err := LoadNotifyAction(stateDir)
	if err != nil || act.URL != "macup://plan" || act.Terminal != "Ghostty" {
		t.Fatalf("LoadNotifyAction = (%+v, %v)", act, err)
	}

	// Empty version fallback uses current config.Version (not stale 6.2.0).
	fallbackPlist := buildNotifierInfoPlist("")
	if !strings.Contains(fallbackPlist, "<string>"+config.Version+"</string>") {
		t.Errorf("buildNotifierInfoPlist(\"\") missing config.Version %q:\n%s", config.Version, fallbackPlist)
	}
}
