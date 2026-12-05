package providers

import (
	"context"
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
	pkgs := partitionBrewOutdatedCasks(sc, nil, out, cat, "all", nil, "27.2", time.Now(), false)
	if len(pkgs) != 1 || !pkgs[0].Greedy {
		t.Fatalf("expected greedyMode=all to mark :latest cask Greedy=true, got %+v", pkgs)
	}
}

func TestClassifyBrewErrorAppManagement(t *testing.T) {
	tri := ClassifyBrewError("discord", "cask", "Error: Operation not permitted @ dir_s_rmdir - /Applications/Discord.app", 1)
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
	calls []runner.CmdSpec
	fn    func(spec runner.CmdSpec) runner.Result
}

func (m *mockStepRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	m.calls = append(m.calls, spec)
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
