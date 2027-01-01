package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestBrewCleanupPreservesRollbackKegsAndSafeModeSkips(t *testing.T) {
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")
	for _, pkg := range []string{"gh", "jq", "ripgrep"} {
		if err := os.MkdirAll(filepath.Join(prefix, "Cellar", pkg, "1.0.0"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	st := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	if err := st.SaveRollback(&state.RollbackRecord{
		ID:        "rb-gh",
		Timestamp: time.Now(),
		Kind:      "formula",
		Name:      "gh",
		OldVer:    "2.104.0",
		NewVer:    "2.105.0",
		Status:    "active",
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}

	brew := &BrewEnv{Bin: "/fake/brew", Prefix: prefix}
	step := brewCleanupStep(brew)
	if step.Autonomy != engine.AutonomyInteractiveOnly {
		t.Fatalf("brew-cleanup Autonomy = %v, want AutonomyInteractiveOnly", step.Autonomy)
	}

	// 1. SafeMode must skip brew-cleanup completely.
	var called []string
	r := &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		called = append(called, spec.Name+" "+strings.Join(spec.Args, " "))
		return runner.Result{ExitCode: 0}
	}}
	recSafe := engine.Execute(context.Background(), engine.Options{
		Steps:    []*engine.Step{step},
		SafeMode: true,
		Store:    st,
		Config:   testIsolatedConfig(t),
		Runner:   r,
	})
	if recSafe.Steps[0].Status != state.StatusSkip || len(called) != 0 {
		t.Fatalf("expected brew-cleanup skipped in SafeMode, got status=%s called=%v", recSafe.Steps[0].Status, called)
	}

	// 2. Interactive brew-cleanup must preserve protected formula "gh" and use --prune=7 (never --prune=all).
	recInt := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{step},
		Store:  st,
		Config: testIsolatedConfig(t),
		Runner: r,
	})
	if recInt.Steps[0].Status != state.StatusOK || len(called) != 1 {
		t.Fatalf("expected 1 cleanup call, got status=%s called=%v", recInt.Steps[0].Status, called)
	}
	cmd := called[0]
	if strings.Contains(cmd, "--prune=all") {
		t.Errorf("cleanup must not use --prune=all while rollback retention is active: %q", cmd)
	}
	if !strings.Contains(cmd, "--prune=7") {
		t.Errorf("expected --prune=7, got %q", cmd)
	}
	if strings.Contains(cmd, " gh") || strings.HasSuffix(cmd, "gh") {
		t.Errorf("protected rollback formula gh must NOT be passed to brew cleanup: %q", cmd)
	}
	if !strings.Contains(cmd, "jq") || !strings.Contains(cmd, "ripgrep") {
		t.Errorf("expected unprotected formulae jq & ripgrep in cleanup call: %q", cmd)
	}
}

func TestSafeModeFormulaKindCalVerAndRollbackHook(t *testing.T) {
	tmp := t.TempDir()
	brewPrefix := filepath.Join(tmp, "brew")
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: brewPrefix}
	cfg := testIsolatedConfig(t)
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	cfg.BatchBrewFormulae = true
	cfg.Schedule.AutoApplyMajor = false
	cfg.Schedule.RollbackRetentionDays = 7
	st := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)

	// Seed old + new Cellar kegs so TxManager captures rollback intents and runs VerifyFormula.
	for _, dir := range []string{
		filepath.Join(brewPrefix, "Cellar", "yt-dlp", "2026.11.18"),
		filepath.Join(brewPrefix, "Cellar", "yt-dlp", "2027.01.05", "bin"),
		filepath.Join(brewPrefix, "Cellar", "jq", "1.7.1"),
		filepath.Join(brewPrefix, "Cellar", "jq", "1.7.2", "bin"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, bin := range []string{
		filepath.Join(brewPrefix, "Cellar", "yt-dlp", "2027.01.05", "bin", "yt-dlp"),
		filepath.Join(brewPrefix, "Cellar", "jq", "1.7.2", "bin", "jq"),
	} {
		if err := os.WriteFile(bin, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	outdatedJSON := `{
		"formulae": [
			{"name":"node","installed_versions":["24.13.0"],"current_version":"26.0.0","pinned":false},
			{"name":"yt-dlp","installed_versions":["2026.11.18"],"current_version":"2027.01.05","pinned":false},
			{"name":"jq","installed_versions":["1.7.1"],"current_version":"1.7.2","pinned":false}
		],
		"casks": []
	}`

	var mu sync.Mutex
	var upgradeEnv []string
	var upgradedCmds []string
	r := &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		cmd := spec.Name + " " + strings.Join(spec.Args, " ")
		mu.Lock()
		if res, ok := dryRunPlanReply(spec, nil); ok {
			mu.Unlock()
			return res
		}
		if len(spec.Args) >= 2 && spec.Args[0] == "upgrade" {
			upgradedCmds = append(upgradedCmds, cmd)
			upgradeEnv = append(upgradeEnv, spec.Env...)
		}
		mu.Unlock()
		if filepath.Base(spec.Name) == "jq" && len(spec.Args) == 1 && spec.Args[0] == "--version" {
			return runner.Result{ExitCode: 134, Output: "dyld: Library not loaded: /opt/homebrew/lib/libonig.5.dylib"}
		}
		if len(spec.Args) >= 1 && spec.Args[0] == "outdated" {
			return runner.Result{ExitCode: 0, Output: outdatedJSON}
		}
		return runner.Result{ExitCode: 0}
	}}

	shared := engine.NewSharedState()
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:    []*engine.Step{brewUpgradeStep(brew)},
		SafeMode: true,
		Shared:   shared,
		Store:    st,
		Config:   cfg,
		Runner:   r,
	})

	stRec := rec.Steps[0]
	// node (24 -> 26) must be deferred with Kind == "formula" (Bug #3 fix!).
	if len(stRec.DeferredCasks) != 1 {
		t.Fatalf("expected 1 deferred item (node), got %+v", stRec.DeferredCasks)
	}
	dc := stRec.DeferredCasks[0]
	if dc.Cask != "node" || dc.EffectiveKind() != "formula" || dc.RiskTier != state.RiskHigh {
		t.Fatalf("unexpected deferred formula record: %+v", dc)
	}
	if !shared.IsDeferred("formula", "node") || shared.IsDeferred("cask", "node") {
		t.Fatalf("SharedState deferred kind isolation failed for node")
	}

	// yt-dlp (CalVer 2026.11 -> 2027.01) must NOT be deferred as major bump; it must upgrade!
	joinedUpgrades := strings.Join(upgradedCmds, "\n")
	if !strings.Contains(joinedUpgrades, "yt-dlp") || !strings.Contains(joinedUpgrades, "jq") {
		t.Fatalf("expected upgrade calls for yt-dlp and jq, got %v", upgradedCmds)
	}
	hasNoCleanup := false
	for _, kv := range upgradeEnv {
		if kv == "HOMEBREW_NO_INSTALL_CLEANUP=1" {
			hasNoCleanup = true
			break
		}
	}
	if !hasNoCleanup {
		t.Fatalf("SafeMode brew upgrade MUST pass HOMEBREW_NO_INSTALL_CLEANUP=1; env=%v", upgradeEnv)
	}
	// jq fails dyld smoke check -> TxManager auto-rolls back into Shared.RolledBack & RunRecord.Autonomous!
	if rec.Autonomous == nil || len(rec.Autonomous.RolledBack) != 1 || rec.Autonomous.RolledBack[0] != "jq" {
		t.Fatalf("expected jq in Autonomous.RolledBack, got %+v", rec.Autonomous)
	}
}

func TestPrefetchPlanHandoffReuseAndInvalidation(t *testing.T) {
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")
	cellar := filepath.Join(prefix, "Cellar")
	caskroom := filepath.Join(prefix, "Caskroom")
	_ = os.MkdirAll(cellar, 0o755)
	_ = os.MkdirAll(caskroom, 0o755)

	brew := &BrewEnv{Bin: "/fake/brew", Prefix: prefix}
	cfg := testIsolatedConfig(t)
	cfg.StateDir = filepath.Join(tmp, "state")
	st := state.NewStore(cfg.StateDir, filepath.Join(tmp, "logs"), 10, 10)

	outJSON := `{"formulae":[{"name":"jq","installed_versions":["1.7.1"],"current_version":"1.7.2","pinned":false}],"casks":[]}`
	fp := CurrentPlanFingerprint(cfg, brew)
	plan := &state.PrefetchPlan{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().Add(-5 * time.Minute),
		Fingerprint:   fp,
		BrewOutdated:  json.RawMessage(outJSON),
		Fetched:       map[string]bool{"formula:jq": true},
	}
	if err := st.SavePlan(plan); err != nil {
		t.Fatal(err)
	}

	var calls []string
	r := &ecoMockRunner{allFound: true, runFn: func(spec runner.CmdSpec) runner.Result {
		calls = append(calls, spec.Name+" "+strings.Join(spec.Args, " "))
		if len(spec.Args) >= 1 && spec.Args[0] == "upgrade" {
			_ = os.MkdirAll(filepath.Join(cellar, "jq", "1.7.2"), 0o755)
		}
		if len(spec.Args) >= 1 && spec.Args[0] == "vulns" {
			return runner.Result{Stdout: `{"findings":[],"complete":true,"checked":1}`}
		}
		return runner.Result{ExitCode: 0}
	}}

	loaded, err := st.LoadPlan()
	if err != nil {
		t.Fatal(err)
	}
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{brewUpdateStep(brew), brewUpgradeStep(brew)},
		Plan:   loaded,
		Store:  st,
		Config: cfg,
		Runner: r,
	})
	if rec.Result != "ok" {
		t.Fatalf("expected ok, got %s (warns=%v fails=%v)", rec.Result, rec.Warnings, rec.Failures)
	}
	for _, c := range calls {
		if strings.Contains(c, "brew update") || strings.Contains(c, "brew fetch") {
			t.Errorf("fresh PrefetchPlan should skip brew update & already-fetched brew fetch; saw %q", c)
		}
	}
	// After mutating brew-upgrade, plan.json must be invalidated!
	if _, err := st.LoadPlan(); !os.IsNotExist(err) {
		t.Fatalf("expected plan.json invalidated after upgrade, err=%v", err)
	}

	// Mutating Cellar mtime must invalidate freshness check immediately.
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(cellar, future, future)
	if loaded.IsBrewFresh(time.Now(), CurrentPlanFingerprint(cfg, brew), 30*time.Minute) {
		t.Fatalf("Cellar mtime drift must invalidate PrefetchPlan freshness")
	}
}

func TestCellarGraphOrphansAndDependents(t *testing.T) {
	prefix := t.TempDir()
	writeReceipt := func(name, ver string, onReq bool, deps ...string) {
		dir := filepath.Join(prefix, "Cellar", name, ver)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		var rdeps []map[string]string
		for _, d := range deps {
			rdeps = append(rdeps, map[string]string{"full_name": d})
		}
		doc := map[string]any{
			"installed_on_request": onReq,
			"runtime_dependencies": rdeps,
		}
		b, _ := json.Marshal(doc)
		if err := os.WriteFile(filepath.Join(dir, "INSTALL_RECEIPT.json"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeReceipt("app-cli", "1.0.0", true, "lib-mid")
	writeReceipt("lib-mid", "2.0.0", false, "lib-base")
	writeReceipt("lib-base", "3.0.0", false)
	writeReceipt("orphan-lib", "0.5.0", false)
	writeReceipt("cask-dep", "1.2.0", false)

	g := LoadCellarGraph(prefix)
	if g == nil {
		t.Fatalf("LoadCellarGraph returned nil")
	}
	if cnt := g.DependentsCount("lib-base"); cnt != 2 {
		t.Errorf("DependentsCount(lib-base) = %d, want 2 (lib-mid, app-cli)", cnt)
	}
	orphans := g.OrphanedLeaves(map[string]bool{"cask-dep": true})
	if len(orphans) != 1 || orphans[0] != "orphan-lib" {
		t.Fatalf("OrphanedLeaves = %v, want [orphan-lib]", orphans)
	}
}

func TestBrew7CatalogExtendedMetadataAndPureAppSafe(t *testing.T) {
	casksJSON := []byte(`{
		"iterm2": {
			"version": "3.7.9",
			"auto_updates": true,
			"raw_artifacts": [[":uninstall", {":quit": "com.googlecode.iterm2"}], [":app", ["iTerm.app"]], [":zap", {":trash": ["~/Library/Caches/iterm"]}]]
		},
		"raycast": {
			"version": "2.14.1.0",
			"auto_updates": false,
			"raw_artifacts": [[":uninstall", {":quit": "com.raycast.macos", ":login_item": "Raycast"}], [":app", ["Raycast.app"]]]
		},
		"ngrok": {
			"version": "3.20.0",
			"raw_artifacts": [[":binary", ["ngrok"]], [":postflight_steps", ["echo hi"]]]
		},
		"helper-app": {
			"version": "1.2.0",
			"depends_on_args": {":formula": ["openssl@3"]},
			"raw_artifacts": [[":app", ["Helper.app"]]]
		}
	}`)
	cat := ParseBrew7CatalogSections(casksJSON, nil, "2026-11-28")

	it := cat.Casks["iterm2"]
	if it.Version != "3.7.9" || !it.PureAppSafe || it.NeedsSudo || len(it.QuitBundleIDs) != 1 || it.QuitBundleIDs[0] != "com.googlecode.iterm2" {
		t.Errorf("unexpected iterm2 meta: %+v", it)
	}
	rc := cat.Casks["raycast"]
	if rc.PureAppSafe {
		t.Errorf("raycast with :login_item must have PureAppSafe=false, got %+v", rc)
	}
	ng := cat.Casks["ngrok"]
	if !ng.NeedsSudo || ng.PureAppSafe {
		t.Errorf("ngrok with :postflight_steps must have NeedsSudo=true PureAppSafe=false, got %+v", ng)
	}
	ha := cat.Casks["helper-app"]
	if len(ha.DependsOnFormulae) != 1 || ha.DependsOnFormulae[0] != "openssl@3" {
		t.Errorf("expected helper-app DependsOnFormulae=[openssl@3], got %+v", ha.DependsOnFormulae)
	}
}

func TestReadGoBinaryInfoSelfAndGitShortHEAD(t *testing.T) {
	// 1. ReadGoBinaryInfo on our own compiled test executable (zero subprocesses!).
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, _ := ReadGoBinaryInfo("testbin", exe)
	// Test binary has Version "(devel)", so ok is false, but PkgPath and Arch must be extracted!
	if info.PkgPath == "" || info.Arch == "" {
		t.Errorf("expected non-empty PkgPath & Arch from debug/buildinfo, got %+v", info)
	}

	// 2. Pure-Go readGitShortHEAD handles both loose refs and packed-refs.
	repo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo, ".git", "refs", "heads"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, ".git", "refs", "heads", "main"), []byte("abcdef1234567890\n"), 0o644)
	if got := readGitShortHEAD(repo); got != "abcdef1" {
		t.Errorf("readGitShortHEAD(loose) = %q, want abcdef1", got)
	}
	_ = os.Remove(filepath.Join(repo, ".git", "refs", "heads", "main"))
	_ = os.WriteFile(filepath.Join(repo, ".git", "packed-refs"), []byte("# pack-refs\n9876543210fedcba refs/heads/main\n"), 0o644)
	if got := readGitShortHEAD(repo); got != "9876543" {
		t.Errorf("readGitShortHEAD(packed) = %q, want 9876543", got)
	}
}

func TestTmuxPluginsDecoupledFromOMZ(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	_ = os.MkdirAll(filepath.Join(fakeHome, ".tmux", "plugins", "tpm", ".git"), 0o755)
	gitBin := filepath.Join(fakeHome, "bin", "git")
	_ = os.MkdirAll(filepath.Dir(gitBin), 0o755)
	_ = os.WriteFile(gitBin, []byte("#!/bin/sh\n"), 0o755)

	st := tmuxPluginsStep()
	if st.Autonomy != engine.AutonomyIdleOnly {
		t.Errorf("tmux-plugins Autonomy = %v, want AutonomyIdleOnly", st.Autonomy)
	}
	if !st.Detect(context.Background(), binRunner("git", gitBin), testIsolatedConfig(t)) {
		t.Fatalf("tmux-plugins must activate even when ~/.oh-my-zsh does not exist")
	}
}

func TestSparkleMinOSVersionElectronAndFeedCache(t *testing.T) {
	xmlFeed := []byte(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <item>
      <sparkle:minimumSystemVersion>99.0</sparkle:minimumSystemVersion>
      <enclosure url="https://example.com/future.zip" sparkle:shortVersionString="9.0.0"/>
    </item>
    <item>
      <sparkle:minimumSystemVersion>14.0</sparkle:minimumSystemVersion>
      <enclosure url="https://example.com/compat.zip" sparkle:shortVersionString="4.2.1"/>
    </item>
  </channel>
</rss>`)
	rel := parseSparkleRelease(xmlFeed, "15.2")
	ver, dl := rel.Version, rel.DownloadURL
	if ver != "4.2.1" || dl != "https://example.com/compat.zip" {
		t.Fatalf("parseSparkleRelease = (%q, %q), want (4.2.1, https://example.com/compat.zip)", ver, dl)
	}

	// Electron app-update.yml parsing (GitHub + generic).
	ghCfg, ok := ParseElectronUpdateYML("owner: wulkano\nrepo: kap\nprovider: github\n")
	if !ok || ghCfg.Provider != "github" || ghCfg.Owner != "wulkano" || ghCfg.Repo != "kap" {
		t.Fatalf("unexpected github app-update.yml parse: %+v ok=%v", ghCfg, ok)
	}
	if tag := extractGitHubTagFromLocation("https://github.com/wulkano/kap/releases/tag/v3.6.0"); tag != "v3.6.0" {
		t.Errorf("extractGitHubTagFromLocation = %q, want v3.6.0", tag)
	}
	if v := ParseElectronLatestMacYML("version: 7.44.1\nfiles:\n  - url: app.zip\n"); v != "7.44.1" {
		t.Errorf("ParseElectronLatestMacYML = %q, want 7.44.1", v)
	}

	// Safe Brew7 catalog version comparison guard.
	if !isSafeCatalogVersionCompare("3.7.7", "3.7.9") {
		t.Errorf("expected 3.7.7 vs 3.7.9 safe")
	}
	if isSafeCatalogVersionCompare("1.0", "2026.11") || isSafeCatalogVersionCompare("1.0", "14.2") {
		t.Errorf("expected mismatched version schemes rejected")
	}

	// FeedCache ETag 304 Not Modified round-trip.
	hits := 0
	const feedURL = "https://updates.example.com/appcast.xml"
	client := feedTestClient(t, feedURL, func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("If-None-Match") == `"v421"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if hits > 1 {
			t.Fatal("missing ETag validator on second feed request")
		}
		w.Header().Set("ETag", `"v421"`)
		_, _ = w.Write(xmlFeed)
	})

	fcPath := filepath.Join(t.TempDir(), "feeds.json")
	fc := LoadFeedCache(fcPath)
	feeds := runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: client})
	r1, ok1, _ := fetchSparkleLatestCached(context.Background(), feeds, fc, feedURL, "15.2")
	v1, dl1 := r1.Version, r1.DownloadURL
	if !ok1 || v1 != "4.2.1" || dl1 != "https://example.com/compat.zip" || hits != 1 {
		t.Fatalf("first fetch = (%q, %q, %v) hits=%d", v1, dl1, ok1, hits)
	}
	// Fresh TTL hit -> 0 extra HTTP requests!
	r2, ok2, _ := fetchSparkleLatestCached(context.Background(), feeds, fc, feedURL, "15.2")
	v2 := r2.Version
	if !ok2 || v2 != "4.2.1" || hits != 1 {
		t.Fatalf("TTL cache hit should not re-fetch; got (%q, %v) hits=%d", v2, ok2, hits)
	}
	// Expire CheckedAt -> sends If-None-Match -> server returns 304!
	e, _ := fc.Get(feedURL)
	e.CheckedAt = time.Now().Add(-2 * time.Hour)
	fc.Put(feedURL, e)
	r3, ok3, _ := fetchSparkleLatestCached(context.Background(), feeds, fc, feedURL, "15.2")
	v3 := r3.Version
	if !ok3 || v3 != "4.2.1" || hits != 2 {
		t.Fatalf("304 ETag revalidate failed: got (%q, %v) hits=%d", v3, ok3, hits)
	}
	if err := fc.Save(); err != nil {
		t.Fatalf("FeedCache.Save failed: %v", err)
	}
}

func TestParseMacOSUpdatesCLTAndHousekeepingAgeGate(t *testing.T) {
	su := `Software Update Tool
* Label: Command Line Tools for Xcode-26.2
	Title: Command Line Tools for Xcode, Version: 26.2, Size: 842100KiB, Recommended: YES, Action: restart,
* Label: macOS Tahoe 27.2.1-27C10
	Title: macOS 27.2.1, Version: 27.2.1, Size: 6065189KiB, Recommended: YES, Action: restart,
`
	ups := ParseMacOSUpdates(su)
	if len(ups) != 2 {
		t.Fatalf("expected 2 updates, got %+v", ups)
	}
	if !ups[0].IsCLT || ups[0].Restart {
		t.Errorf("CLT update must have IsCLT=true and Restart=false: %+v", ups[0])
	}
	if ups[1].IsCLT || !ups[1].Restart {
		t.Errorf("OS update must have IsCLT=false and Restart=true: %+v", ups[1])
	}

	// Age-gated npx pruning removes >14d entries and preserves fresh ones.
	npxDir := t.TempDir()
	oldDir := filepath.Join(npxDir, "old-pkg")
	newDir := filepath.Join(npxDir, "fresh-pkg")
	_ = os.MkdirAll(oldDir, 0o755)
	_ = os.MkdirAll(newDir, 0o755)
	oldTime := time.Now().Add(-20 * 24 * time.Hour)
	_ = os.Chtimes(oldDir, oldTime, oldTime)
	_, removed := pruneAgedSubdirs(npxDir, time.Now().Add(-npxMaxAge), nil)
	if removed != 1 {
		t.Fatalf("expected 1 old subdir removed, got %d", removed)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("expected oldDir removed")
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Errorf("expected freshDir preserved: %v", err)
	}
}

func TestBuildStepsAutonomyTiers(t *testing.T) {
	cfg := testIsolatedConfig(t)
	cfg.CustomSteps = []config.CustomStep{{ID: "my-custom", UpdateCmd: "true"}}
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: t.TempDir()}
	steps, _ := BuildSteps(context.Background(), cfg, emptyRunner(), brew)

	byID := make(map[string]*engine.Step, len(steps))
	for _, st := range steps {
		byID[st.ID] = st
	}
	for _, id := range []string{"brew-cleanup", "housekeeping", "my-custom"} {
		if st, ok := byID[id]; ok && st.Autonomy != engine.AutonomyInteractiveOnly {
			t.Errorf("step %q Autonomy = %v, want AutonomyInteractiveOnly", id, st.Autonomy)
		}
	}
	for _, id := range []string{"brew-update", "brew-upgrade", "macos-updates", "apps-audit", "final-check"} {
		if st, ok := byID[id]; !ok || st.Autonomy != engine.AutonomySafe {
			t.Errorf("step %q expected AutonomySafe, got %+v", id, st)
		}
	}
}
