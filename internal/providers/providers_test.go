package providers

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func testIsolatedConfig(t *testing.T) *config.Config {
	t.Helper()
	root := t.TempDir()
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(root, "config.toml")
	cfg.StateDir = filepath.Join(root, "state")
	cfg.LogDir = filepath.Join(root, "logs")
	cfg.BackupDir = filepath.Join(root, "backups")
	cfg.NVMDir = filepath.Join(root, "nvm")
	cfg.ZSHDir = filepath.Join(root, "omz")
	return cfg
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFormatBrewVersionBump(t *testing.T) {
	cases := []struct {
		installed []string
		current   string
		want      string
	}{
		{[]string{"2.105.0"}, "2.106.0", "2.105.0 -> 2.106.0"},
		{[]string{"4.2,abc123"}, "4.3,def456", "4.2 -> 4.3"},
		// Same base version, different build suffix: must NOT become "0.0.424 -> 0.0.424"!
		{[]string{"0.0.424,build1"}, "0.0.424,build2", "0.0.424,build1 -> 0.0.424,build2"},
		// Identical version rebuild (e.g. ollama-app auto_updates):
		{[]string{"0.40.18"}, "0.40.18", "0.40.18 (rebuilt)"},
	}
	for _, tc := range cases {
		_, _, got := FormatBrewVersionBump(tc.installed, tc.current)
		if got != tc.want {
			t.Errorf("FormatBrewVersionBump(%v, %q) = %q, want %q", tc.installed, tc.current, got, tc.want)
		}
	}
}

func TestParseMASOutdatedHandlesLeadingSpaces(t *testing.T) {
	raw := ` 425264550  Blackmagic Disk Speed Test  (3.4.2 -> 3.4.3)
1474276998  HP                          (26.4.2 -> 26.4.3)
 497799835  Xcode                       (27.1 -> 27.2)
`
	apps := ParseMASOutdated(raw)
	if len(apps) != 3 {
		t.Fatalf("expected 3 apps (including leading-space 9-digit IDs), got %d: %+v", len(apps), apps)
	}
	if apps[0].ID != "425264550" || apps[0].Name != "Blackmagic Disk Speed Test" || apps[0].Version != "3.4.2 -> 3.4.3" {
		t.Errorf("unexpected app[0]: %+v", apps[0])
	}
	if apps[2].ID != "497799835" || apps[2].Name != "Xcode" {
		t.Errorf("unexpected app[2]: %+v", apps[2])
	}
}

func TestParseGoVersionM(t *testing.T) {
	sample := `/Users/test/go/bin/gopls: go1.27.4
	path	golang.org/x/tools/gopls
	mod	golang.org/x/tools/gopls	v0.24.0	h1:abc=
`
	info, ok := ParseGoVersionM("gopls", sample)
	if !ok || info.PkgPath != "golang.org/x/tools/gopls" || info.Version != "v0.24.0" {
		t.Fatalf("unexpected GoToolInfo: %+v ok=%v", info, ok)
	}

	develSample := `/Users/test/go/bin/localtool: go1.27.4
	path	example.com/localtool
	mod	example.com/localtool	(devel)
`
	if _, ok := ParseGoVersionM("localtool", develSample); ok {
		t.Fatalf("expected (devel) binary to be skipped")
	}
}

func TestParseUVChanges(t *testing.T) {
	out := `Updated ruff v0.8.0 -> v0.9.1
Modified nano-pdf environment
 - pypdf==5.0.0
 + pypdf==5.1.0
`
	changes, tools := ParseUVChanges(out)
	if len(changes) != 2 {
		t.Fatalf("expected 2 changes, got %d: %+v", len(changes), changes)
	}
	if changes[0].Name != "ruff" || changes[0].Old != "0.8.0" || changes[0].New != "0.9.1" {
		t.Errorf("unexpected change[0]: %+v", changes[0])
	}
	if changes[1].Display != "nano-pdf: pypdf 5.0.0 -> 5.1.0" {
		t.Errorf("unexpected change[1]: %+v", changes[1])
	}
	if strings.Join(tools, ",") != "ruff,nano-pdf" {
		t.Errorf("unexpected tools: %v", tools)
	}
}

func TestParseSparkleFeed(t *testing.T) {
	xml := `<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <item>
      <enclosure url="https://example.com/app-3.7.7.zip" sparkle:shortVersionString="3.7.7" sparkle:version="377"/>
    </item>
    <item>
      <enclosure url="https://example.com/app-3.9.0-beta1.zip" sparkle:shortVersionString="3.9.0-beta1" sparkle:version="390"/>
    </item>
    <item>
      <enclosure url="https://example.com/app-3.9.1-daily.20261128.zip" sparkle:shortVersionString="3.9.1-daily.20261128" sparkle:version="391"/>
    </item>
    <item>
      <enclosure url="https://example.com/app-3.8.2.zip" sparkle:shortVersionString="3.8.2" sparkle:version="382"/>
    </item>
  </channel>
</rss>`
	got := ParseSparkleFeed([]byte(xml))
	if got != "3.8.2" {
		t.Fatalf("expected highest stable 3.8.2, got %q", got)
	}
}

func TestExtractAppNamesFromRawArtifacts(t *testing.T) {
	raw := [][]interface{}{
		{":uninstall", map[string]interface{}{":quit": "com.googlecode.iterm2"}},
		{":app", []interface{}{"iTerm.app"}},
		{":app", []interface{}{"Src.app"}, map[string]interface{}{":target": "Custom Target.app"}},
	}
	apps := extractAppNamesFromRawArtifacts(raw)
	if strings.Join(apps, ",") != "iTerm.app,Custom Target.app" {
		t.Fatalf("unexpected raw artifact apps: %v", apps)
	}
}

func TestParseMacOSUpdatesAndReclaimedKiB(t *testing.T) {
	su := `Software Update Tool
Finding available software
* Label: macOS Tahoe 27.2.1-27C10
	Title: macOS 27.2.1, Version: 27.2.1, Size: 6065189KiB, Recommended: YES, Action: restart,
`
	ups := ParseMacOSUpdates(su)
	if len(ups) != 1 || ups[0].Name != "macOS 27.2.1" || ups[0].SizeKiB != 6065189 || !ups[0].Restart {
		t.Fatalf("unexpected macOS updates: %+v", ups)
	}
	if kib := ParseReclaimedKiB("Total reclaimed space: 1.3GB\n"); kib < 1200000 || kib > 1400000 {
		t.Fatalf("unexpected reclaimed KiB: %d", kib)
	}
}

func TestFindSupersededNvmVersions(t *testing.T) {
	dir := t.TempDir()
	for _, v := range []string{"v20.19.6", "v24.21.0", "v24.22.0", "v24.22.1", "v26.13.0", "v26.13.1"} {
		_ = os.MkdirAll(filepath.Join(dir, "versions", "node", v), 0o755)
	}
	old := FindSupersededNvmVersions(dir, "v26.13.1")
	want := "v24.21.0,v24.22.0,v26.13.0"
	if strings.Join(old, ",") != want {
		t.Fatalf("got %v, want %s", old, want)
	}
}

func TestClaudeStepDoesNotFalsePositiveOnFailedNpmInstall(t *testing.T) {
	// Keep HTTP client strictly offline so the test never queries live registry.npmjs.org
	// or writes cache files outside t.TempDir().
	offlineFeeds := runner.NewFeedClient(runner.FeedClientOptions{
		ReadOnly: true,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("offline test transport")
		})},
	})

	tmp := t.TempDir()
	npmBin := filepath.Join(tmp, "npm")
	claudeBin := filepath.Join(tmp, "claude")
	_ = os.WriteFile(npmBin, []byte("#!/bin/sh\n"), 0o755)
	_ = os.WriteFile(claudeBin, []byte("#!/bin/sh\n"), 0o755)

	brew := &BrewEnv{Bin: "/fake/brew", Prefix: tmp, NPM: npmBin, Node: "/fake/node", Claude: claudeBin}
	installAttempted := false
	r := &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		cmd := spec.Name + " " + strings.Join(spec.Args, " ")
		switch {
		case strings.Contains(cmd, "list --cask"):
			return runner.Result{ExitCode: 1}
		case strings.Contains(cmd, "--version"):
			// Old working binary stays on 2.1.331 even after npm install fails!
			return runner.Result{Output: "2.1.331 (Claude Code)\n", Stdout: "2.1.331 (Claude Code)\n", ExitCode: 0}
		case strings.Contains(cmd, "view @anthropic-ai/claude-code version"):
			return runner.Result{Output: "2.1.332\n", Stdout: "2.1.332\n", ExitCode: 0}
		case strings.Contains(cmd, "install -g"):
			installAttempted = true
			return runner.Result{Output: "npm ERR! EACCES\n", ExitCode: 1}
		default:
			return runner.Result{ExitCode: 0}
		}
	}}

	st := claudeStep(brew)
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{st},
		Runner: r,
		Feeds:  offlineFeeds,
		Config: testIsolatedConfig(t),
	})
	if !installAttempted {
		t.Fatal("expected to exercise the failed npm install")
	}
	if rec.Steps[0].Status != state.StatusWarn {
		t.Fatalf("expected warn on failed claude npm install (not false-positive ok), got %s (%q)", rec.Steps[0].Status, rec.Steps[0].Summary)
	}
	if len(rec.Steps[0].Changes) != 0 {
		t.Fatalf("expected 0 changes recorded when install failed, got %+v", rec.Steps[0].Changes)
	}
}

func TestCustomTOMLStep(t *testing.T) {
	vFile := filepath.Join(t.TempDir(), "ver")
	_ = os.WriteFile(vFile, []byte("1.0.0\n"), 0o644)

	cs := config.CustomStep{
		ID:         "my-tool",
		Name:       "My Tool",
		Lane:       "toolchains",
		CheckCmd:   "true",
		VersionCmd: "cat " + vFile,
		UpdateCmd:  "echo 2.0.0 > " + vFile,
	}
	st := buildCustomStep(cs)
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{st},
		Runner: runner.NewExecRunner(nil),
		Config: testIsolatedConfig(t),
	})
	if rec.Result != "ok" {
		t.Fatalf("expected ok, got %s", rec.Result)
	}
	if len(rec.Steps[0].Changes) != 1 || rec.Steps[0].Changes[0].Display != "1.0.0 -> 2.0.0" {
		t.Fatalf("expected custom step change 1.0.0 -> 2.0.0, got %+v", rec.Steps[0].Changes)
	}
}

func TestCurrentPlanFingerprintSkipsSymlinkedProtectedAppDirs(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	desktop := filepath.Join(realHome, "Desktop")
	docs := filepath.Join(realHome, "Documents")
	for _, d := range []string{desktop, docs} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	future := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	for _, d := range []string{desktop, docs} {
		if err := os.Chtimes(d, future, future); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	symDesktop := filepath.Join(base, "sym-appdir")
	if err := os.Symlink(filepath.Join(linkHome, "Desktop"), symDesktop); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(realHome, "Documents"), filepath.Join(realHome, "Applications")); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", linkHome)
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+symDesktop)
	fp := CurrentPlanFingerprint(config.Default(), nil)
	if fp.AppsMtimeUnix == future.UnixNano() {
		t.Fatalf("CurrentPlanFingerprint followed symlinked appdir into Desktop: %+v", fp)
	}
	if fp.UserAppsMtimeUnix != 0 {
		t.Fatalf("CurrentPlanFingerprint followed symlinked ~/Applications into Documents: %+v", fp)
	}
}

func TestMacOSStepDoesNotReportUpToDateOnTimedOutOrStalledOutput(t *testing.T) {
	for _, mode := range []string{"timeout", "stall"} {
		t.Run(mode, func(t *testing.T) {
			cfg := testIsolatedConfig(t)
			cfg.ReportMacOS = true
			cfg.CheckSecurityAdvisories = false
			r := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
				if spec.Name == "/usr/sbin/softwareupdate" {
					return runner.Result{
						Output:   "Software Update Tool\nNo new software available.\n",
						TimedOut: mode == "timeout",
						Stalled:  mode == "stall",
					}
				}
				return runner.Result{}
			}}
			rec := engine.Execute(t.Context(), engine.Options{
				Steps:  []*engine.Step{macOSStep(cfg, true)},
				Runner: r,
				Config: cfg,
			})
			step := rec.Steps[0]
			if !step.Incomplete || step.Status != state.StatusWarn || step.Summary != "couldn't check" {
				t.Fatalf("mode=%s reported false up-to-date: status=%s incomplete=%v summary=%q", mode, step.Status, step.Incomplete, step.Summary)
			}
		})
	}
}

func TestFindBrokenDockAppsAndAppScanSkipSymlinkedTCCPaths(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	desktop := filepath.Join(realHome, "Desktop")
	docs := filepath.Join(realHome, "Documents")
	prefsDir := filepath.Join(realHome, "Library", "Preferences")
	safeApps := filepath.Join(base, "Apps")
	for _, d := range []string{
		filepath.Join(desktop, "DeskSecret.app"),
		filepath.Join(docs, "DocSecret.app"),
		prefsDir,
		filepath.Join(safeApps, "Normal.app"),
		filepath.Join(safeApps, "Sub"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	symDesktop := filepath.Join(base, "sym-desktop")
	if err := os.Symlink(desktop, symDesktop); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(docs, "DocSecret.app"), filepath.Join(safeApps, "Sneaky.app")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(desktop, "DeskSecret.app"), filepath.Join(safeApps, "Sub", "SneakySub.app")); err != nil {
		t.Fatal(err)
	}

	dockPlist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>persistent-apps</key><array>
  <dict><key>tile-data</key><dict><key>file-label</key><string>ViaSymDesktop</string><key>file-data</key><dict><key>_CFURLString</key><string>file://` + filepath.Join(symDesktop, "MissingDesktop.app") + `</string></dict></dict></dict>
  <dict><key>tile-data</key><dict><key>file-label</key><string>ViaLinkHomeDocs</string><key>file-data</key><dict><key>_CFURLString</key><string>file://` + filepath.Join(linkHome, "Documents", "MissingDocs.app") + `</string></dict></dict></dict>
  <dict><key>tile-data</key><dict><key>file-label</key><string>ActuallyMissing</string><key>file-data</key><dict><key>_CFURLString</key><string>file://` + filepath.Join(safeApps, "ActuallyMissing.app") + `</string></dict></dict></dict>
</array></dict></plist>`
	if err := os.WriteFile(filepath.Join(prefsDir, "com.apple.dock.plist"), []byte(dockPlist), 0o600); err != nil {
		t.Fatal(err)
	}

	broken := FindBrokenDockApps(linkHome)
	if len(broken) != 1 || broken[0].Name != "ActuallyMissing" {
		t.Fatalf("FindBrokenDockApps(%q) = %+v; want only [ActuallyMissing]", linkHome, broken)
	}

	t.Setenv("HOME", linkHome)
	var seen []string
	scanAppBundlesDepth2([]string{symDesktop, safeApps}, func(_, baseName string) {
		seen = append(seen, baseName)
	})
	if len(seen) != 1 || seen[0] != "Normal.app" {
		t.Fatalf("scanAppBundlesDepth2 followed symlinked TCC path: seen=%v, want [Normal.app]", seen)
	}
}
