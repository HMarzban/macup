package providers

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestIsOnDiskAtOrNewer(t *testing.T) {
	cases := []struct {
		short, build, target string
		want                 bool
	}{
		{"0.0.425", "425", "0.0.424", true},
		{"0.0.425", "425", "0.0.425", true},
		{"0.0.424", "424", "0.0.425", false},
		{"1.43.6", "10500", "1.43.5,abc123", true},
		{"1.43.6", "10500", "latest", false},
		{"", "2026.12", "2026.11", true},
		{"", "", "1.0.0", false},
	}
	for _, tc := range cases {
		if got := state.IsOnDiskAtOrNewer(tc.short, tc.build, tc.target); got != tc.want {
			t.Errorf("IsOnDiskAtOrNewer(%q, %q, %q) = %v, want %v", tc.short, tc.build, tc.target, got, tc.want)
		}
	}
}

func TestLoadHomebrewCaskMapsSkipsPkgOnlyAndHonorsTarget(t *testing.T) {
	cat := &Brew7Catalog{
		Casks: map[string]Brew7CaskMeta{
			"zoom": {
				Token:         "zoom",
				AppNames:      nil, // .pkg-only cask
				QuitBundleIDs: []string{"us.zoom.xos"},
			},
			"discord": {
				Token:         "discord",
				AppNames:      []string{"Discord.app"},
				QuitBundleIDs: []string{"com.hnc.Discord"},
			},
		},
	}
	byApp, byBundle := loadHomebrewCaskMapsFrom(cat)
	if byApp["discord.app"] != "discord" || byBundle["com.hnc.discord"] != "discord" {
		t.Fatalf("expected discord indexed in both maps, got byApp=%v byBundle=%v", byApp, byBundle)
	}
	if _, exists := byBundle["us.zoom.xos"]; exists {
		t.Fatalf("expected .pkg-only cask zoom to be excluded from byBundle")
	}

	rb := `cask "example" do
  app "SourceName.app", target: "RenamedApp.app"
  app "Plain.app"
end`
	apps := extractAppsFromCaskRB(rb)
	if len(apps) != 2 || apps[0] != "RenamedApp.app" || apps[1] != "Plain.app" {
		t.Fatalf("expected target: honored in extractAppsFromCaskRB, got %+v", apps)
	}
}

func TestBrewCatalogPureAppSafeTighteningAndZapNoSudo(t *testing.T) {
	casksJSON := []byte(`{
		"zap-only-sudo": {
			"version": "1.0",
			"raw_artifacts": [[":app", ["ZapApp.app"]], [":zap", {":delete": ["/Library/Preferences/zap.plist"]}]]
		},
		"multi-app": {
			"version": "1.0",
			"raw_artifacts": [[":app", ["One.app"]], [":app", ["Two.app"]]]
		},
		"app-plus-bin": {
			"version": "1.0",
			"raw_artifacts": [[":app", ["CliApp.app"]], [":binary", ["CliApp.app/Contents/MacOS/cli"]]]
		},
		"app-uninstall-trash": {
			"version": "1.0",
			"raw_artifacts": [[":app", ["TrashApp.app"]], [":uninstall", {":trash": ["~/Library/Foo"]}]]
		}
	}`)
	cat := ParseBrew7CatalogSections(casksJSON, nil, "2026-12-06")
	if z := cat.Casks["zap-only-sudo"]; z.NeedsSudo || !z.PureAppSafe {
		t.Fatalf("zap stanza should not mark NeedsSudo on upgrade: %+v", z)
	}
	if m := cat.Casks["multi-app"]; m.PureAppSafe {
		t.Fatalf("multi-app cask must have PureAppSafe=false: %+v", m)
	}
	if b := cat.Casks["app-plus-bin"]; b.PureAppSafe {
		t.Fatalf("cask with binary artifact must have PureAppSafe=false: %+v", b)
	}
	if tr := cat.Casks["app-uninstall-trash"]; tr.PureAppSafe {
		t.Fatalf("cask with uninstall trash must have PureAppSafe=false: %+v", tr)
	}
}

func TestPartitionBrewOutdatedCasksGreedyAllIncludesLatest(t *testing.T) {
	cfg := config.Default()
	cfg.GreedyCasks = "all"
	sc := &engine.StepContext{Config: cfg}
	cat := &Brew7Catalog{
		Casks: map[string]Brew7CaskMeta{
			"rolling": {Token: "rolling", Version: "latest", AutoUpdates: false},
		},
	}
	out := []BrewOutdatedCask{{Name: "rolling", InstalledVersions: []string{"latest"}, CurrentVersion: "latest"}}
	cls := ClassifyBrewOutdated(BrewClassifyInput{
		Outdated: &BrewOutdatedJSON{Casks: out},
		Config:   cfg,
		Catalog:  cat,
		CurMacOS: "27.2",
		Now:      time.Now(),
	})
	pkgs := partitionClassifiedCasks(sc, cls.Casks, false)
	if len(pkgs) != 1 || !pkgs[0].Greedy {
		t.Fatalf("expected greedyMode=all to mark :latest cask Greedy=true, got %+v", pkgs)
	}
}

func TestClassifyBrewErrorAppManagement(t *testing.T) {
	tri := automate.ClassifyBrewError("discord", "cask", "Error: Operation not permitted @ dir_s_rmdir - /Applications/Discord.app", 1)
	if tri.Tag != "app-mgmt" || !strings.Contains(tri.Summary, "App Management") {
		t.Fatalf("expected app-mgmt triage, got %+v", tri)
	}
}

func TestFindBrokenCaskLinksAndDockApps(t *testing.T) {
	tmp := t.TempDir()
	brewPrefix := filepath.Join(tmp, "brew")
	crDir := filepath.Join(brewPrefix, "Caskroom", "plex-media-server", "1.43.6")
	binDir := filepath.Join(brewPrefix, "bin")
	if err := os.MkdirAll(crDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missingApp := filepath.Join(tmp, "MissingApps", "Plex Media Server.app")
	if err := os.Symlink(missingApp, filepath.Join(crDir, "Plex Media Server.app")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(missingApp, "Contents", "MacOS", "plexms"), filepath.Join(binDir, "plexms")); err != nil {
		t.Fatal(err)
	}

	links := FindBrokenCaskLinks(&BrewEnv{Prefix: brewPrefix})
	if len(links) != 2 {
		t.Fatalf("expected 2 broken links (caskroom + bin), got %+v", links)
	}

	// Synthetic com.apple.dock.plist with one existing app and one deleted Squirrel app.
	goodApp := filepath.Join(tmp, "Existing.app")
	if err := os.MkdirAll(goodApp, 0o755); err != nil {
		t.Fatal(err)
	}
	missingSquirrel := filepath.Join(tmp, "Application Support", "discord", "app-0.0.424", "Discord.app")
	tccDownloadApp := filepath.Join(tmp, "Downloads", "Installer.app")
	prefsDir := filepath.Join(tmp, "Library", "Preferences")
	if err := os.MkdirAll(prefsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dockXML := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>persistent-apps</key>
  <array>
    <dict><key>tile-data</key><dict>
      <key>file-label</key><string>Existing</string>
      <key>file-data</key><dict><key>_CFURLString</key><string>file://` + goodApp + `/</string></dict>
    </dict></dict>
    <dict><key>tile-data</key><dict>
      <key>file-label</key><string>Discord</string>
      <key>file-data</key><dict><key>_CFURLString</key><string>file://` + strings.ReplaceAll(missingSquirrel, " ", "%20") + `/</string></dict>
    </dict></dict>
    <dict><key>tile-data</key><dict>
      <key>file-label</key><string>TCCSkip</string>
      <key>file-data</key><dict><key>_CFURLString</key><string>file://` + tccDownloadApp + `/</string></dict>
    </dict></dict>
  </array>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(prefsDir, "com.apple.dock.plist"), []byte(dockXML), 0o644); err != nil {
		t.Fatal(err)
	}

	dockBroken := FindBrokenDockApps(tmp)
	if len(dockBroken) != 1 || dockBroken[0].Name != "Discord" || dockBroken[0].Target != missingSquirrel {
		t.Fatalf("expected 1 broken Dock app (Discord -> %s, skipping ~/Downloads TCC path), got %+v", missingSquirrel, dockBroken)
	}
}

func TestFindBrokenCaskLinksSkipsTCCProtectedPaths(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	brewPrefix := filepath.Join(fakeHome, "brew")
	binDir := filepath.Join(brewPrefix, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Symlinks pointing into TCC-protected ~/Desktop, ~/Documents, ~/Downloads (both Caskroom .app and bin).
	for _, tc := range []struct {
		token string
		dir   string
		app   string
		bin   string
	}{
		{"desk-app", "Desktop", "Desk.app", "deskcli"},
		{"docs-app", "Documents", "Docs.app", "docscli"},
		{"dl-app", "Downloads", "Dl.app", "dlcli"},
	} {
		crDir := filepath.Join(brewPrefix, "Caskroom", tc.token, "1.0.0")
		if err := os.MkdirAll(crDir, 0o755); err != nil {
			t.Fatal(err)
		}
		targetApp := filepath.Join(fakeHome, tc.dir, tc.app)
		if err := os.Symlink(targetApp, filepath.Join(crDir, tc.app)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(targetApp, "Contents", "MacOS", tc.bin), filepath.Join(binDir, tc.bin)); err != nil {
			t.Fatal(err)
		}
	}

	// Relative symlink resolving into ~/Downloads must also be skipped.
	relCR := filepath.Join(brewPrefix, "Caskroom", "rel-dl", "1.0.0")
	if err := os.MkdirAll(relCR, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "..", "..", "..", "Downloads", "Rel.app"), filepath.Join(relCR, "Rel.app")); err != nil {
		t.Fatal(err)
	}

	// Non-TCC broken symlinks (under ~/Applications) must still be reported.
	okCR := filepath.Join(brewPrefix, "Caskroom", "regular-app", "2.0.0")
	if err := os.MkdirAll(okCR, 0o755); err != nil {
		t.Fatal(err)
	}
	missingApp := filepath.Join(fakeHome, "Applications", "Regular.app")
	if err := os.Symlink(missingApp, filepath.Join(okCR, "Regular.app")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(missingApp, "Contents", "MacOS", "regular"), filepath.Join(binDir, "regular")); err != nil {
		t.Fatal(err)
	}

	links := FindBrokenCaskLinks(&BrewEnv{Prefix: brewPrefix})
	if len(links) != 2 {
		t.Fatalf("expected only 2 non-TCC broken links (caskroom + bin), got %+v", links)
	}
	if links[0].Kind != "bin" || links[0].Name != "regular" || links[1].Kind != "caskroom" || links[1].Name != "regular-app" {
		t.Fatalf("unexpected broken links returned: %+v", links)
	}
}

func TestCurrentPlanFingerprintTracksCaskroomChildMtime(t *testing.T) {
	tmp := t.TempDir()
	brewPrefix := filepath.Join(tmp, "brew")
	cr := filepath.Join(brewPrefix, "Caskroom")
	tokDir := filepath.Join(cr, "discord")
	if err := os.MkdirAll(tokDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldT := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(cr, oldT, oldT)
	_ = os.Chtimes(tokDir, oldT, oldT)

	brew := &BrewEnv{Prefix: brewPrefix}
	fp1 := CurrentPlanFingerprint(config.Default(), brew)

	// Update child dir mtime while keeping top-level Caskroom mtime old!
	newT := time.Now()
	_ = os.Chtimes(tokDir, newT, newT)
	_ = os.Chtimes(cr, oldT, oldT)

	fp2 := CurrentPlanFingerprint(config.Default(), brew)
	if fp2.CaskroomMtimeUnix <= fp1.CaskroomMtimeUnix {
		t.Fatalf("expected CaskroomMtimeUnix to advance on child token update (%d <= %d)", fp2.CaskroomMtimeUnix, fp1.CaskroomMtimeUnix)
	}
}

type mockStepRunner struct {
	mu    sync.Mutex // the fetch pool calls Run concurrently
	calls []runner.CmdSpec
	fn    func(spec runner.CmdSpec) runner.Result
}

func (m *mockStepRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	m.mu.Lock()
	m.calls = append(m.calls, spec)
	m.mu.Unlock()
	if m.fn != nil {
		return m.fn(spec)
	}
	return runner.Result{ExitCode: 0}
}

func (m *mockStepRunner) LookPath(name string) (string, error) { return name, nil }
func (m *mockStepRunner) BaseEnv() []string                    { return nil }

func TestUpgradeBrewCasksSkipsOnDiskNewerAndDefersMidRunReopened(t *testing.T) {
	tmp := t.TempDir()
	brewPrefix := filepath.Join(tmp, "brew")
	appsDir := filepath.Join(tmp, "Applications")
	t.Setenv("HOMEBREW_CASK_OPTS", "--appdir="+appsDir)

	// Self-updated Discord already on 0.0.425 while Homebrew catalog has 0.0.424.
	discApp := filepath.Join(appsDir, "Discord.app")
	if err := os.MkdirAll(filepath.Join(discApp, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(discApp, "Contents", "Info.plist"), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleShortVersionString</key><string>0.0.425</string></dict></plist>`), 0o644)

	cat := &Brew7Catalog{
		Casks: map[string]Brew7CaskMeta{
			"discord": {Token: "discord", AppNames: []string{"Discord.app"}, AutoUpdates: true, PureAppSafe: true},
			"slack":   {Token: "slack", AppNames: []string{"Slack.app"}, AutoUpdates: false, PureAppSafe: true},
		},
	}

	psCalls := 0
	mr := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/bin/ps" {
			psCalls++
			// First ps scan (before loop): neither running. Second/later ps scan (inside loop): Slack opened mid-run!
			if psCalls >= 2 {
				return runner.Result{ExitCode: 0, Output: "/Applications/Slack.app/Contents/MacOS/Slack\n"}
			}
			return runner.Result{ExitCode: 0, Output: ""}
		}
		return runner.Result{ExitCode: 0}
	}}

	cfg := config.Default()
	cfg.DeferRunningApps = true
	casks := []brewPkg{
		{Kind: "cask", Name: "discord", Installed: []string{"0.0.420"}, Current: "0.0.424", Greedy: true},
		{Kind: "cask", Name: "slack", Installed: []string{"4.39.0"}, Current: "4.40.0"},
	}
	step := &engine.Step{
		ID: "brew-upgrade",
		Run: func(ctx context.Context, sc *engine.StepContext) {
			tr := &brewUpgradeTracker{total: 2}
			upgradeBrewCasks(ctx, sc, &BrewEnv{Bin: "/usr/bin/brew", Prefix: brewPrefix}, casks, cat, map[string]bool{}, tr)
		},
	}
	runRec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{step},
		Config: cfg,
		Runner: mr,
		Shared: engine.NewSharedState(),
	})

	for _, c := range mr.calls {
		if c.Name == "/usr/bin/brew" && len(c.Args) > 0 && c.Args[0] == "upgrade" {
			t.Fatalf("expected neither self-updated discord nor mid-run-opened slack to be upgraded, got brew call: %+v", c.Args)
		}
	}
	rec := runRec.Steps[0]
	if len(rec.DeferredCasks) != 1 || rec.DeferredCasks[0].Cask != "slack" {
		t.Fatalf("expected slack deferred mid-run and discord skipped silently, got %+v", rec.DeferredCasks)
	}
}

func TestBrewCleanupProtectsStagedCaskCaches(t *testing.T) {
	tmp := t.TempDir()
	store := state.NewStore(tmp, tmp, 5, 5)
	ds := state.NewDaemonState()
	ds.StagedCasks["slack"] = state.StagedCask{Token: "slack", AppName: "Slack.app", NewVer: "4.40.0", SafeAuto: true}
	if err := store.SaveDaemonState(ds); err != nil {
		t.Fatal(err)
	}
	brewPrefix := filepath.Join(tmp, "brew")
	_ = os.MkdirAll(filepath.Join(brewPrefix, "Cellar", "jq", "1.7"), 0o755)
	_ = os.MkdirAll(filepath.Join(brewPrefix, "Caskroom", "slack", "4.39"), 0o755)

	mr := &mockStepRunner{}
	cfg := config.Default()
	cfg.Schedule.RollbackRetentionDays = 0 // would trigger --prune=all if staged casks weren't protected!
	step := brewCleanupStep(&BrewEnv{Bin: "/usr/bin/brew", Prefix: brewPrefix})
	engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{step},
		Config: cfg,
		Store:  store,
		Runner: mr,
		Shared: engine.NewSharedState(),
	})

	if len(mr.calls) != 1 {
		t.Fatalf("expected 1 brew cleanup call, got %d", len(mr.calls))
	}
	joined := strings.Join(mr.calls[0].Args, " ")
	if strings.Contains(joined, "--prune=all") {
		t.Fatalf("brew cleanup must NOT pass --prune=all when StagedCasks exist: %q", joined)
	}
	if strings.Contains(joined, "slack") {
		t.Fatalf("brew cleanup must NOT target staged cask slack: %q", joined)
	}
}

func TestBrewCatalogExtractsZapKnownBundleIDs(t *testing.T) {
	casksJSON := []byte(`{
		"telegram": {
			"version": "13.4.0,283679",
			"raw_artifacts": [
				[":uninstall", {":quit": "ru.keepcoder.Telegram"}],
				[":app", ["Telegram.app"]],
				[":zap", {":trash": [
					"~/Library/Application Scripts/*.ru.keepcoder.Telegram",
					"~/Library/Caches/com.plausiblelabs.crashreporter.data/ru.keepcoder.Telegram",
					"~/Library/Preferences/ru.keepcoder.Telegram.plist",
					"~/Library/Preferences/com.apple.systempreferences.plist",
					"~/Library/Saved Application State/ru.keepcoder.Telegram.savedState"
				]}]
			]
		},
		"telegram-desktop": {
			"version": "7.5.1",
			"raw_artifacts": [
				[":app", ["Telegram.app"], {":target": "Telegram Desktop.app"}],
				[":zap", {":trash": [
					"~/Library/Application Support/Telegram Desktop",
					"~/Library/Preferences/com.tdesktop.Telegram.plist",
					"~/Library/Saved Application State/com.tdesktop.Telegram.savedState"
				]}]
			]
		}
	}`)
	cat := ParseBrew7CatalogSections(casksJSON, nil, "2026-12-06")
	tg := cat.Casks["telegram"]
	if len(tg.QuitBundleIDs) != 1 || tg.QuitBundleIDs[0] != "ru.keepcoder.Telegram" {
		t.Fatalf("expected telegram QuitBundleIDs=[ru.keepcoder.Telegram], got %+v", tg.QuitBundleIDs)
	}
	if len(tg.KnownBundleIDs) != 1 || tg.KnownBundleIDs[0] != "ru.keepcoder.Telegram" {
		t.Fatalf("expected telegram KnownBundleIDs filtered cleanly to [ru.keepcoder.Telegram], got %+v", tg.KnownBundleIDs)
	}
	tgd := cat.Casks["telegram-desktop"]
	if len(tgd.QuitBundleIDs) != 0 {
		t.Fatalf("expected telegram-desktop QuitBundleIDs empty, got %+v", tgd.QuitBundleIDs)
	}
	if len(tgd.AppNames) != 1 || tgd.AppNames[0] != "Telegram Desktop.app" {
		t.Fatalf("expected telegram-desktop target AppNames=[Telegram Desktop.app], got %+v", tgd.AppNames)
	}
	if len(tgd.KnownBundleIDs) != 1 || tgd.KnownBundleIDs[0] != "com.tdesktop.Telegram" {
		t.Fatalf("expected telegram-desktop KnownBundleIDs=[com.tdesktop.Telegram], got %+v", tgd.KnownBundleIDs)
	}

	// Legacy JWS format must extract zap KnownBundleIDs identically.
	legacyJSON := []byte(`[{
		"token": "telegram-desktop",
		"version": "7.5.1",
		"artifacts": [
			{"app": ["Telegram.app", {"target": "Telegram Desktop.app"}]},
			{"zap": [{"trash": ["~/Library/Preferences/com.tdesktop.Telegram.plist"]}]}
		]
	}]`)
	legacyCat := ParseLegacyBrewJWS(legacyJSON, nil)
	ltgd := legacyCat.Casks["telegram-desktop"]
	if !ltgd.MatchesBundleID("com.tdesktop.Telegram") {
		t.Fatalf("expected legacy JWS telegram-desktop to extract com.tdesktop.Telegram, got %+v", ltgd.KnownBundleIDs)
	}
}

func TestMatchHomebrewCaskForAppIdentityAndCollisions(t *testing.T) {
	cat := &Brew7Catalog{
		Casks: map[string]Brew7CaskMeta{
			"telegram": {
				Token:          "telegram",
				AppNames:       []string{"Telegram.app"},
				KnownBundleIDs: []string{"ru.keepcoder.Telegram"},
			},
			"telegram-desktop": {
				Token:          "telegram-desktop",
				AppNames:       []string{"Telegram Desktop.app"},
				KnownBundleIDs: []string{"com.tdesktop.Telegram"},
			},
			"cleanmymac": {
				Token:          "cleanmymac",
				AppNames:       []string{"CleanMyMac.app"},
				KnownBundleIDs: []string{"com.macpaw.CleanMyMac5"},
			},
			"zen": {
				Token:          "zen",
				AppNames:       []string{"Zen.app"},
				KnownBundleIDs: []string{"app.zen-browser.zen"},
			},
			"irbis-zen": {
				Token:          "irbis-zen",
				AppNames:       []string{"Zen.app"},
				KnownBundleIDs: []string{"net.zenprivacy.zen"},
			},
			"chatgpt": {
				Token:          "chatgpt",
				AppNames:       []string{"ChatGPT.app"},
				KnownBundleIDs: []string{"com.openai.codex"},
			},
			"codex-app": {
				Token:          "codex-app",
				AppNames:       []string{"Codex.app"},
				KnownBundleIDs: []string{"com.openai.codex"},
			},
			"vincelwt-chatgpt": {
				Token:          "vincelwt-chatgpt",
				AppNames:       []string{"Chatgpt.app"},
				KnownBundleIDs: []string{"com.vincelwt.chatgptmac"},
			},
			"blender": {
				Token:          "blender",
				AppNames:       []string{"Blender.app"},
				KnownBundleIDs: []string{"org.blenderfoundation.blender"},
			},
			"blender@lts": {
				Token:          "blender@lts",
				AppNames:       []string{"Blender.app"},
				KnownBundleIDs: []string{"org.blenderfoundation.blender"},
			},
			"couchbase-server-community": {
				Token:          "couchbase-server-community",
				AppNames:       []string{"Couchbase Server.app"},
				KnownBundleIDs: []string{"com.couchbase.couchbase-server"},
			},
			"couchbase-server-enterprise": {
				Token:          "couchbase-server-enterprise",
				AppNames:       []string{"Couchbase Server.app"},
				KnownBundleIDs: []string{"com.couchbase.couchbase-server"},
			},
			"camtasia": {
				Token:    "camtasia",
				AppNames: []string{"Camtasia.app"},
			},
			"helper-only": {
				Token:          "helper-only",
				AppNames:       []string{"HelperApp.app"},
				KnownBundleIDs: []string{"com.vendor.HelperApp.Daemon"},
			},
		},
	}

	cases := []struct {
		name     string
		appBase  string
		bundleID string
		want     string
	}{
		{"telegram desktop installed as Telegram.app must NOT match telegram", "Telegram.app", "com.tdesktop.Telegram", ""},
		{"telegram swift installed as Telegram.app matches telegram", "Telegram.app", "ru.keepcoder.Telegram", "telegram"},
		{"telegram desktop installed as Telegram Desktop.app matches telegram-desktop", "Telegram Desktop.app", "com.tdesktop.Telegram", "telegram-desktop"},
		{"target-renamed CleanMyMac_5.app must NOT match cleanmymac in-place", "CleanMyMac_5.app", "com.macpaw.CleanMyMac5", ""},
		{"colliding Zen.app resolves zen by BundleID", "Zen.app", "app.zen-browser.zen", "zen"},
		{"colliding Zen.app resolves irbis-zen by BundleID", "Zen.app", "net.zenprivacy.zen", "irbis-zen"},
		{"colliding Zen.app with unknown BundleID refuses to guess", "Zen.app", "com.other.zen", ""},
		{"colliding ChatGPT.app resolves chatgpt", "ChatGPT.app", "com.openai.codex", "chatgpt"},
		{"shared BundleID Codex.app resolves codex-app by filename+BundleID", "Codex.app", "com.openai.codex", "codex-app"},
		{"colliding ChatGPT.app resolves vincelwt-chatgpt", "ChatGPT.app", "com.vincelwt.chatgptmac", "vincelwt-chatgpt"},
		{"canonical blender preferred over blender@lts", "Blender.app", "org.blenderfoundation.blender", "blender"},
		{"ambiguous Community vs Enterprise editions refuse to guess", "Couchbase Server.app", "com.couchbase.couchbase-server", ""},
		{"unambiguous cask with no catalog BundleID falls back to filename", "Camtasia.app", "com.techsmith.camtasia", "camtasia"},
		{"helper sub-bundle ID still matches parent app BundleID", "HelperApp.app", "com.vendor.HelperApp", "helper-only"},
	}

	// Repeat 20x to guarantee deterministic output independent of Go map iteration order.
	for range 20 {
		idx := buildHomebrewCaskIndex(cat)
		for _, tc := range cases {
			if got := idx.match(tc.appBase, tc.bundleID); got != tc.want {
				t.Fatalf("%s: match(%q, %q) = %q, want %q", tc.name, tc.appBase, tc.bundleID, got, tc.want)
			}
		}
	}
}

func TestValidateAdoptAndUpgradeCaskIdentityAndPartitionSkip(t *testing.T) {
	tmp := t.TempDir()
	appsDir := filepath.Join(tmp, "Applications")
	tgPath := filepath.Join(appsDir, "Telegram.app")
	if err := os.MkdirAll(filepath.Join(tgPath, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	plistBody := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleIdentifier</key><string>com.tdesktop.Telegram</string>
  <key>CFBundleShortVersionString</key><string>7.5.1</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(tgPath, "Contents", "Info.plist"), []byte(plistBody), 0o644); err != nil {
		t.Fatal(err)
	}

	cat := &Brew7Catalog{
		Casks: map[string]Brew7CaskMeta{
			"telegram": {
				Token:          "telegram",
				Version:        "13.4.0,283679",
				AppNames:       []string{"Telegram.app"},
				KnownBundleIDs: []string{"ru.keepcoder.Telegram"},
			},
			"telegram-desktop": {
				Token:          "telegram-desktop",
				Version:        "7.5.1",
				AppNames:       []string{"Telegram Desktop.app"},
				KnownBundleIDs: []string{"com.tdesktop.Telegram"},
			},
		},
	}

	if err := ValidateAdoptCaskIdentity(cat, "telegram", tgPath); err == nil || !strings.Contains(err.Error(), "com.tdesktop.Telegram") {
		t.Fatalf("expected adopt BundleID contradiction error for telegram, got %v", err)
	}
	if err := ValidateAdoptCaskIdentity(cat, "telegram-desktop", tgPath); err == nil || !strings.Contains(err.Error(), "duplicate app") {
		t.Fatalf("expected adopt target-name mismatch error for telegram-desktop on Telegram.app, got %v", err)
	}
	if err := ValidateCaskBundleIdentity(cat, "telegram", tgPath); err == nil || !strings.Contains(err.Error(), "brew uninstall --cask telegram") {
		t.Fatalf("expected upgrade identity mismatch error with unlink hint, got %v", err)
	}

	// Partitioning outdated casks must skip mismatched telegram BEFORE brew fetch!
	brewPrefix := filepath.Join(tmp, "brew")
	crDir := filepath.Join(brewPrefix, "Caskroom", "telegram", "13.3.0")
	if err := os.MkdirAll(crDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tgPath, filepath.Join(crDir, "Telegram.app")); err != nil {
		t.Fatal(err)
	}
	outCasks := []BrewOutdatedCask{{Name: "telegram", InstalledVersions: []string{"13.3.0"}, CurrentVersion: "13.4.0,283679"}}
	var got []brewPkg
	shared := engine.NewSharedState()
	rec := engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{{
			ID: "partition-test",
			Run: func(_ context.Context, sc *engine.StepContext) {
				cls := ClassifyBrewOutdated(BrewClassifyInput{
					Outdated: &BrewOutdatedJSON{Casks: outCasks},
					Config:   sc.Config,
					Brew:     &BrewEnv{Prefix: brewPrefix},
					Catalog:  cat,
					CurMacOS: "27.2",
					Now:      time.Now(),
				})
				got = partitionClassifiedCasks(sc, cls.Casks, false)
			},
		}},
		Config: config.Default(),
		Shared: shared,
		Runner: &mockStepRunner{},
	})
	if len(got) != 0 {
		t.Fatalf("expected mismatched telegram excluded before fetch/upgrade, got %+v", got)
	}
	if !shared.IsDeferred("cask", "telegram") {
		t.Fatalf("expected mismatched telegram marked deferred")
	}
	if len(rec.Steps[0].DeferredCasks) != 1 || rec.Steps[0].DeferredCasks[0].SafeAutoApply || !strings.Contains(rec.Steps[0].DeferredCasks[0].Reason, "com.tdesktop.Telegram") {
		t.Fatalf("expected DeferredCask recording BundleID mismatch with SafeAutoApply=false, got %+v", rec.Steps[0].DeferredCasks)
	}
}

func TestBrewCleanupDryRunRegexAndUntrustedTapFiltering(t *testing.T) {
	// 1. Dry-run "would free approximately 8.9GB" must parse and normalize spacing.
	mr := &mockStepRunner{
		fn: func(spec runner.CmdSpec) runner.Result {
			return runner.Result{
				ExitCode: 0,
				Output:   "Would remove: /cache/foo.zip (8.9GB)\n==> This operation would free approximately 8.9GB of disk space.\n",
			}
		},
	}
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{brewCleanupStep(&BrewEnv{Bin: "/usr/bin/brew", Prefix: t.TempDir()})},
		DryRun: true,
		Config: config.Default(),
		Runner: mr,
		Shared: engine.NewSharedState(),
	})
	if rec.Steps[0].Summary != "would free 8.9 GB" {
		t.Fatalf("expected summary %q on dry-run, got %q", "would free 8.9 GB", rec.Steps[0].Summary)
	}

	// 2. listUnprotectedCellarFormulae must skip third-party tap formulae absent from core catalog.
	brewPrefix := t.TempDir()
	for _, f := range []string{"gh", "jq", "idb-companion"} {
		if err := os.MkdirAll(filepath.Join(brewPrefix, "Cellar", f, "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cat := &Brew7Catalog{
		Formulae: map[string]Brew7FormulaMeta{
			"gh": {Name: "gh"},
			"jq": {Name: "jq"},
		},
	}
	got := listUnprotectedCellarFormulae(brewPrefix, map[string]bool{"gh": true}, cat)
	if len(got) != 1 || got[0] != "jq" {
		t.Fatalf("expected strictly [jq] (protected gh & untrusted tap idb-companion excluded), got %+v", got)
	}
}
