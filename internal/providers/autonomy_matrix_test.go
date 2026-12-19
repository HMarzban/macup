package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func seedTempBrew7Catalog(t *testing.T, home string, casks []map[string]any) {
	t.Helper()
	payloadBytes, err := json.Marshal(casks)
	if err != nil {
		t.Fatalf("marshal casks payload: %v", err)
	}
	envelope, err := json.Marshal(map[string]string{"payload": string(payloadBytes)})
	if err != nil {
		t.Fatalf("marshal jws envelope: %v", err)
	}
	mkFile(t, filepath.Join(home, "Library", "Caches", "Homebrew", "api", "cask.jws.json"), string(envelope), 0o644)
	resetBrew7CatalogCache()
	t.Cleanup(resetBrew7CatalogCache)
}

func resetBrew7CatalogCache() {
	brew7Mu.Lock()
	brew7Catalog = nil
	brew7LoadedFn = ""
	brew7LoadedAt = 0
	brew7Mu.Unlock()
}

func TestLockedAutonomyMatrixAll65CatalogProviders(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AutoDiscoverEcosystems = true
	cfg.UpdateMacPorts = true
	cfg.ContainerFilter = "supabase"

	brewDir := filepath.Join(home, "brew")
	brew := &BrewEnv{
		Bin:    filepath.Join(brewDir, "bin", "brew"),
		Prefix: brewDir,
		NPM:    filepath.Join(brewDir, "bin", "npm"),
		Node:   filepath.Join(brewDir, "bin", "node"),
		Claude: filepath.Join(brewDir, "bin", "claude"),
	}
	spy := &ecoMockRunner{}

	_, catalog := BuildStepsForMode(context.Background(), cfg, spy, brew, false)
	if spy.callCount() != 0 {
		t.Fatalf("BuildStepsForMode forked %d subprocesses during Detect, want 0", spy.callCount())
	}

	safeIDs := []string{
		"brew-update", "brew-upgrade", "supabase-cli", "go-tools",
		"macos-updates", "apps-audit", "final-check", "tldr",
		"cocoapods", "pyenv", "rbenv", "asdf",
	}
	idleIDs := []string{
		"brew-npm", "claude-code", "nvm", "fnm", "rust", "uv", "uv-python",
		"pipx", "bun", "sdkman", "gh-extensions", "deno-self", "flutter",
		"agy-cli", "gcloud", "poetry", "pdm", "ghcup", "juliaup", "elan",
		"zvm", "proto", "chezmoi-self", "jbang", "shell-plugins",
		"tmux-plugins", "editor-extensions", "nvim-lazy", "mise",
	}
	interactiveIDs := []string{
		"brew-cleanup", "mas", "docker", "containers", "raycast", "macports",
		"housekeeping", "npm-global", "volta", "pnpm-global", "yarn-global",
		"composer-global", "pixi", "conda", "coursier", "ruby-gems",
		"dotnet-tools", "elixir-mix", "opam", "krew", "helm-plugins",
		"azure-cli", "nix-profile", "vim-plug",
	}

	if len(safeIDs) != 12 || len(idleIDs) != 29 || len(interactiveIDs) != 24 || len(safeIDs)+len(idleIDs)+len(interactiveIDs) != 65 {
		t.Fatalf("autonomy matrix counts broken: safe=%d idle=%d interactive=%d", len(safeIDs), len(idleIDs), len(interactiveIDs))
	}

	want := make(map[string]engine.Autonomy, 65)
	for _, id := range safeIDs {
		want[id] = engine.AutonomySafe
	}
	for _, id := range idleIDs {
		want[id] = engine.AutonomyIdleOnly
	}
	for _, id := range interactiveIDs {
		want[id] = engine.AutonomyInteractiveOnly
	}

	if len(catalog) != 65 {
		t.Fatalf("built-in catalog count = %d, want exact 65", len(catalog))
	}

	validLanes := make(map[state.Lane]bool, len(state.LaneOrder))
	for _, l := range state.LaneOrder {
		validLanes[l] = true
	}

	seen := make(map[string]ProviderInfo, len(catalog))
	for _, p := range catalog {
		if _, dup := seen[p.ID]; dup {
			t.Errorf("duplicate provider ID in catalog: %q", p.ID)
		}
		seen[p.ID] = p
		if !IsValidBrewToken(p.ID) {
			t.Errorf("provider ID %q failed IsValidBrewToken", p.ID)
		}
		if strings.TrimSpace(p.Name) == "" {
			t.Errorf("provider %q has empty Name", p.ID)
		}
		if strings.TrimSpace(p.ShortName) == "" {
			t.Errorf("provider %q has empty ShortName", p.ID)
		}
		if !validLanes[p.Lane] {
			t.Errorf("provider %q has invalid Lane %q", p.ID, p.Lane)
		}
		if p.Autonomy != engine.AutonomyInteractiveOnly && p.Autonomy != engine.AutonomyIdleOnly && p.Autonomy != engine.AutonomySafe {
			t.Errorf("provider %q has invalid Autonomy %v", p.ID, p.Autonomy)
		}
		wantAut, ok := want[p.ID]
		if !ok {
			t.Errorf("unexpected built-in provider %q not in 65-ID autonomy matrix", p.ID)
			continue
		}
		if p.Autonomy != wantAut {
			t.Errorf("provider %q Autonomy = %v, want %v", p.ID, p.Autonomy, wantAut)
		}
	}
	for id := range want {
		if _, ok := seen[id]; !ok {
			t.Errorf("expected provider %q missing from catalog", id)
		}
	}
	for _, id := range []string{
		"npm-global", "fnm", "volta",
		"uv-python", "poetry", "pdm", "pixi", "conda", "pyenv",
		"sdkman", "coursier", "jbang", "rbenv", "ruby-gems", "dotnet-tools", "elixir-mix",
		"ghcup", "juliaup", "opam", "elan", "zvm", "proto",
		"krew", "helm-plugins", "azure-cli", "cocoapods", "nix-profile", "macports", "tldr", "chezmoi-self",
		"vim-plug",
	} {
		if p, ok := seen[id]; !ok || !p.AutoDiscovered {
			t.Errorf("expected universal step %q to be in catalog with AutoDiscovered=true", id)
		}
	}

	// Any [[custom_steps]] must be strictly AutonomyInteractiveOnly and never execute Detect in safeMode.
	cfg.CustomSteps = []config.CustomStep{
		{ID: "my-custom-tool", Name: "My Custom Tool", Lane: "toolchains", CheckCmd: "true", UpdateCmd: "true"},
	}
	spyInteractive := &ecoMockRunner{}
	activeInt, catInt := BuildStepsForMode(context.Background(), cfg, spyInteractive, brew, false)
	if len(catInt) != 66 {
		t.Fatalf("catalog with 1 custom step = %d, want 66", len(catInt))
	}
	foundCustomCat := false
	for _, p := range catInt {
		if p.ID == "my-custom-tool" {
			foundCustomCat = true
			if !p.Custom || p.Autonomy != engine.AutonomyInteractiveOnly {
				t.Errorf("custom catalog entry = %+v, want Custom=true AutonomyInteractiveOnly", p)
			}
		}
	}
	if !foundCustomCat {
		t.Fatal("custom step missing from catalog")
	}
	for _, st := range activeInt {
		if st.ID == "my-custom-tool" && st.Autonomy != engine.AutonomyInteractiveOnly {
			t.Errorf("active custom step Autonomy = %v, want AutonomyInteractiveOnly", st.Autonomy)
		}
	}

	spySafe := &ecoMockRunner{}
	activeSafe, _ := BuildStepsForMode(context.Background(), cfg, spySafe, brew, true)
	if spySafe.callCount() != 0 {
		t.Fatalf("safeMode BuildStepsForMode must not run custom CheckCmd; got %d calls", spySafe.callCount())
	}
	for _, st := range activeSafe {
		if st.ID == "my-custom-tool" {
			t.Fatal("custom step must not activate in safeMode")
		}
	}
}

func buildAll65ActiveStepsForTest(t *testing.T, cfg *config.Config, r runner.Runner, brew *BrewEnv) []*engine.Step {
	t.Helper()
	steps := builtinCoreSteps(cfg, r, brew, false)
	steps = append(steps, optionalEcosystemSteps(brew)...)
	applyDynamicMiseDeps(steps, r)

	upIDs := make([]string, 0, len(steps))
	for _, st := range steps {
		upIDs = append(upIDs, st.ID)
	}
	return append(steps, housekeepingStep(brew, upIDs), finalCheckStep(brew))
}

func TestFull65StepGraphAcyclicityAndDynamicMiseEdges(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AutoDiscoverEcosystems = true
	cfg.UpdateMacPorts = true
	cfg.ContainerFilter = "app"

	brewDir := filepath.Join(home, "brew")
	brew := &BrewEnv{
		Bin: filepath.Join(brewDir, "bin", "brew"), Prefix: brewDir,
		NPM: filepath.Join(brewDir, "bin", "npm"), Node: filepath.Join(brewDir, "bin", "node"),
		Claude: filepath.Join(brewDir, "bin", "claude"),
	}

	// Map every stepPrimaryBins binary into ~/.local/share/mise/shims so applyDynamicMiseDeps
	// exercises its maximum possible dynamic edge set alongside all static + WaitFor* edges.
	miseShims := filepath.Join(home, ".local", "share", "mise", "shims")
	mkDir(t, miseShims)
	_, catalog := BuildStepsForMode(context.Background(), cfg, &ecoMockRunner{}, brew, false)
	misePaths := map[string]string{"orb": filepath.Join(home, "bin", "orb")}
	for _, p := range catalog {
		for _, bin := range stepPrimaryBins(p.ID) {
			shim := filepath.Join(miseShims, bin)
			mkExec(t, shim)
			misePaths[bin] = shim
		}
	}
	miseRunner := &ecoMockRunner{paths: misePaths}

	all65 := buildAll65ActiveStepsForTest(t, cfg, miseRunner, brew)
	if len(all65) != 65 {
		t.Fatalf("assembled %d steps, want 65", len(all65))
	}

	byID := make(map[string]*engine.Step, len(all65))
	for _, st := range all65 {
		if byID[st.ID] != nil {
			t.Fatalf("duplicate step ID %q", st.ID)
		}
		byID[st.ID] = st
	}
	for _, p := range catalog {
		if byID[p.ID] == nil {
			t.Fatalf("catalog ID %q missing from full 65-step assembly", p.ID)
		}
	}

	// Verify dynamic mise edges were actually injected on mise-managed binaries.
	for _, id := range []string{"go-tools", "uv", "uv-python", "ruby-gems", "krew", "supabase-cli"} {
		if !slices.Contains(byID[id].DependsOn, "mise") {
			t.Errorf("expected applyDynamicMiseDeps to attach mise dependency onto %q, DependsOn=%v", id, byID[id].DependsOn)
		}
	}

	// Verify EVERY static DependsOn / HardDependsOn target exists in the 65-step catalog.
	for _, st := range all65 {
		for _, dep := range st.DependsOn {
			if byID[dep] == nil {
				t.Errorf("step %q DependsOn unknown target %q", st.ID, dep)
			}
		}
		for _, dep := range st.HardDependsOn {
			if byID[dep] == nil {
				t.Errorf("step %q HardDependsOn unknown target %q", st.ID, dep)
			}
		}
	}

	// Build complete worst-case edge graph (static + dynamic mise + both brew-update & brew-upgrade
	// edges for WaitForCask / WaitForFormulae / WaitForAnyOutdatedCask).
	// Edge direction: prereq -> dependent.
	prereqs := make(map[string]map[string]bool, len(all65))
	dependents := make(map[string][]string, len(all65))
	for _, st := range all65 {
		prereqs[st.ID] = make(map[string]bool)
	}
	addDep := func(stepID, prereqID string) {
		if prereqs[stepID][prereqID] {
			return
		}
		prereqs[stepID][prereqID] = true
		dependents[prereqID] = append(dependents[prereqID], stepID)
	}
	for _, st := range all65 {
		for _, dep := range st.DependsOn {
			addDep(st.ID, dep)
		}
		for _, dep := range st.HardDependsOn {
			addDep(st.ID, dep)
		}
		if st.WaitForCask != "" || len(st.WaitForFormulae) > 0 || st.WaitForAnyOutdatedCask {
			addDep(st.ID, "brew-update")
			addDep(st.ID, "brew-upgrade")
		}
	}

	// 1. Kahn's topological sort must visit all 65 nodes (zero cycles).
	inDeg := make(map[string]int, len(all65))
	var queue []string
	for _, st := range all65 {
		inDeg[st.ID] = len(prereqs[st.ID])
		if inDeg[st.ID] == 0 {
			queue = append(queue, st.ID)
		}
	}
	visited := 0
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		visited++
		for _, v := range dependents[u] {
			inDeg[v]--
			if inDeg[v] == 0 {
				queue = append(queue, v)
			}
		}
	}
	if visited != len(all65) {
		var stuck []string
		for id, deg := range inDeg {
			if deg > 0 {
				stuck = append(stuck, id)
			}
		}
		sort.Strings(stuck)
		t.Fatalf("dependency cycle detected in 65-step DAG (Kahn visited %d/65); cyclic/blocked=%v", visited, stuck)
	}

	// 2. 3-color DFS confirms zero back-edges.
	color := make(map[string]uint8, len(all65))
	var dfs func(u string)
	dfs = func(u string) {
		color[u] = 1
		for p := range prereqs[u] {
			if color[p] == 1 {
				t.Fatalf("3-color DFS detected cycle edge %q -> %q", u, p)
			}
			if color[p] == 0 {
				dfs(p)
			}
		}
		color[u] = 2
	}
	for _, st := range all65 {
		if color[st.ID] == 0 {
			dfs(st.ID)
		}
	}

	// 3. Execute all 65 steps through engine.Execute concurrently with WaitFor* edges active!
	for _, st := range all65 {
		if st.ID == "apps-audit" && !st.WaitForAnyOutdatedCask {
			t.Fatal("apps-audit must set WaitForAnyOutdatedCask=true so /Applications is never scanned mid-cask-upgrade")
		}
	}
	var orderMu sync.Mutex
	finishPos := make(map[string]int, len(all65))
	seq := 0
	cloned := make([]*engine.Step, 0, len(all65))
	for _, orig := range all65 {
		stCopy := *orig
		id := stCopy.ID
		stCopy.Run = func(_ context.Context, sc *engine.StepContext) {
			if id == "brew-update" {
				sc.Shared.SetOutdated([]string{"go", "uv", "ruby", "mise", "git", "node"}, []string{"orbstack", "raycast"})
			}
			sc.OK("ok")
			orderMu.Lock()
			seq++
			finishPos[id] = seq
			orderMu.Unlock()
		}
		cloned = append(cloned, &stCopy)
	}

	rec := engine.Execute(context.Background(), engine.Options{
		Steps:      cloned,
		Parallel:   true,
		MaxWorkers: 8,
		DryRun:     true,
		Config:     cfg,
		Runner:     miseRunner,
	})
	if len(rec.Steps) != 65 {
		t.Fatalf("engine.Execute returned %d step records, want 65", len(rec.Steps))
	}
	for _, sr := range rec.Steps {
		if sr.Status != state.StatusOK {
			t.Errorf("step %q finished with status=%s summary=%q, want ok", sr.ID, sr.Status, sr.Summary)
		}
	}
	for _, pair := range [][2]string{
		{"brew-update", "brew-upgrade"},
		{"brew-upgrade", "supabase-cli"},
		{"supabase-cli", "brew-cleanup"},
		{"brew-upgrade", "mise"},
		{"mise", "go-tools"},
		{"mise", "ruby-gems"},
		{"uv-python", "uv"},
		{"nvim-lazy", "vim-plug"},
		{"ruby-gems", "cocoapods"},
		{"sdkman", "coursier"},
		{"sdkman", "jbang"},
		{"npm-global", "pnpm-global"},
		{"npm-global", "yarn-global"},
		{"docker", "containers"},
		{"brew-cleanup", "housekeeping"},
		{"housekeeping", "final-check"},
	} {
		if finishPos[pair[0]] >= finishPos[pair[1]] {
			t.Errorf("expected %q (pos %d) to finish before %q (pos %d)", pair[0], finishPos[pair[0]], pair[1], finishPos[pair[1]])
		}
	}
}

func TestMacOSUpdatesSafeModeSudo(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.InstallMacOSCLT = true

	safeStep := macOSStep(cfg, true)
	if safeStep.NeedsSudo {
		t.Fatal("macos-updates must have NeedsSudo=false when SafeMode=true even if InstallMacOSCLT=true")
	}
	if safeStep.Autonomy != engine.AutonomySafe {
		t.Fatalf("macos-updates Autonomy = %v, want AutonomySafe", safeStep.Autonomy)
	}

	intStep := macOSStep(cfg, false)
	if !intStep.NeedsSudo {
		t.Fatal("macos-updates must have NeedsSudo=true when SafeMode=false and InstallMacOSCLT=true")
	}

	cfgOff := testIsolatedConfig(t)
	cfgOff.InstallMacOSCLT = false
	if macOSStep(cfgOff, false).NeedsSudo || macOSStep(cfgOff, true).NeedsSudo {
		t.Fatal("macos-updates must have NeedsSudo=false when InstallMacOSCLT=false")
	}

	// Verify via BuildStepsForMode AND engine.Execute in SafeMode (must NOT skip with requires sudo!).
	activeSafe, _ := BuildStepsForMode(context.Background(), cfg, &ecoMockRunner{}, nil, true)
	builtSafe := findStepByID(t, activeSafe, "macos-updates")
	if builtSafe.NeedsSudo {
		t.Fatal("BuildStepsForMode(safeMode=true) must produce macos-updates with NeedsSudo=false")
	}
	// Match the mock's "up to date" result without consulting the live advisory feed.
	version := fallbackStr(currentMacOSFullVersion(), "26.0")
	body, err := json.Marshal(sofaV2Feed{OSVersions: []sofaOSVersion{{
		Latest:           sofaRelease{ProductVersion: version},
		SecurityReleases: []sofaSecurityRelease{{ProductVersion: version}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	client := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	feeds := runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: client, ReadOnly: true})
	defer feeds.CloseIdleConnections()
	r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
		if spec.Name == "/usr/bin/sw_vers" {
			return runner.Result{Output: version}
		}
		if spec.Name == "/usr/sbin/softwareupdate" {
			return runner.Result{Output: "Software Update Tool\nNo new software available.\n"}
		}
		return runner.Result{}
	})
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:       []*engine.Step{builtSafe},
		Runner:      r,
		Feeds:       feeds,
		Config:      cfg,
		SafeMode:    true,
		MinAutonomy: engine.AutonomySafe,
	})
	if rec.Steps[0].Status != state.StatusOK || rec.Steps[0].Incomplete {
		t.Fatalf("macos-updates in SafeMode with InstallMacOSCLT=true must run read-only check, got status=%s summary=%q", rec.Steps[0].Status, rec.Steps[0].Summary)
	}
	calls := r.recordedSpecs()
	if len(calls) == 2 && calls[1].Name == "/usr/bin/sw_vers" && slices.Equal(calls[1].Args, []string{"-productVersion"}) {
		calls = calls[:1]
	}
	if len(calls) != 1 || calls[0].Name != "/usr/sbin/softwareupdate" || !slices.Equal(calls[0].Args, []string{"-l"}) {
		t.Fatalf("expected only softwareupdate -l and optional version lookup, got %+v", calls)
	}

	activeInt, _ := BuildStepsForMode(context.Background(), cfg, &ecoMockRunner{}, nil, false)
	if !findStepByID(t, activeInt, "macos-updates").NeedsSudo {
		t.Fatal("BuildStepsForMode(safeMode=false) with InstallMacOSCLT=true must set NeedsSudo=true")
	}
}

func writeTestAppPlist(t *testing.T, appPath, bundleID, shortVer, feedURL string) {
	t.Helper()
	feedEntry := ""
	if feedURL != "" {
		feedEntry = "\t<key>SUFeedURL</key>\n\t<string>" + feedURL + "</string>\n"
	}
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>` + bundleID + `</string>
	<key>CFBundleShortVersionString</key>
	<string>` + shortVer + `</string>
` + feedEntry + `</dict>
</plist>
`
	mkFile(t, filepath.Join(appPath, "Contents", "Info.plist"), xml, 0o644)
}

func TestAppsAuditSetappAndJetBrainsToolboxGuards(t *testing.T) {
	home := isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)

	// Seed a Brew7 catalog where CleanShot X and IntelliJ IDEA Test would otherwise match
	// Tier 3 Homebrew adoption & outdated version checks if NOT short-circuited!
	seedTempBrew7Catalog(t, home, []map[string]any{
		{
			"token":     "cleanshot",
			"version":   "9.9.9",
			"artifacts": []map[string]any{{"app": []string{"CleanShot X.app"}}},
		},
		{
			"token":     "intellij-idea",
			"version":   "2026.9.0",
			"artifacts": []map[string]any{{"app": []string{"IntelliJ IDEA Test.app"}}},
		},
	})

	setappCleanShot := filepath.Join(home, "Applications", "Setapp", "CleanShot X.app")
	writeTestAppPlist(t, setappCleanShot, "pl.maketheweb.cleanshotx", "4.0.0", "https://updates.getcleanshot.com/appcast.xml")

	setappClient := filepath.Join(home, "Applications", "SetappClientTest.app")
	writeTestAppPlist(t, setappClient, "com.setapp.DesktopClient", "3.0.0", "")

	// Verified JetBrains Toolbox apps dir + Toolbox-managed IDE in ~/Applications/.
	mkDir(t, filepath.Join(home, "Library", "Application Support", "JetBrains", "Toolbox", "apps"))
	jbToolboxApp := filepath.Join(home, "Applications", "IntelliJ IDEA Test.app")
	writeTestAppPlist(t, jbToolboxApp, "com.jetbrains.intellij", "2024.1.0", "")

	apps := ScanUnmanagedApps(context.Background(), emptyRunner(), cfg, nil, false)
	byPath := make(map[string]state.UnmanagedApp, len(apps))
	for _, a := range apps {
		byPath[a.Path] = a
	}

	cs, ok := byPath[setappCleanShot]
	if !ok {
		t.Fatalf("Setapp CleanShot X not found in ScanUnmanagedApps results")
	}
	if cs.UpdateSource != "setapp" || cs.HomebrewCask != "" || cs.Latest != "" || cs.Outdated {
		t.Errorf("Setapp app must short-circuit before Tiers 1-3, got %+v", cs)
	}

	sc, ok := byPath[setappClient]
	if !ok || sc.UpdateSource != "setapp" || sc.HomebrewCask != "" {
		t.Errorf("com.setapp.* bundle must short-circuit as setapp, got ok=%v app=%+v", ok, sc)
	}

	jb, ok := byPath[jbToolboxApp]
	if !ok {
		t.Fatalf("JetBrains Toolbox app not found in ScanUnmanagedApps results")
	}
	if jb.UpdateSource != "jetbrains" || jb.HomebrewCask != "" || jb.Latest != "" || jb.Outdated {
		t.Errorf("JetBrains Toolbox app in ~/Applications must short-circuit before Tiers 1-3, got %+v", jb)
	}

	// Standalone /Applications/IntelliJ IDEA.app MUST NOT be falsely treated as Toolbox-managed!
	if isJetBrainsToolboxApp("/Applications/IntelliJ IDEA.app", "com.jetbrains.intellij", home, true) {
		t.Fatal("standalone /Applications/IntelliJ IDEA.app must NOT be flagged as JetBrains Toolbox-managed")
	}
	if isJetBrainsToolboxApp(jbToolboxApp, "com.jetbrains.intellij", home, false) {
		t.Fatal("JetBrains app must NOT be flagged as Toolbox-managed when Toolbox is not installed")
	}
	if !isJetBrainsToolboxApp(jbToolboxApp, "com.jetbrains.intellij", home, true) {
		t.Fatal("JetBrains app under ~/Applications with Toolbox installed must be flagged as Toolbox-managed")
	}
	if !isSetappApp("/Applications/Setapp/CleanShot X.app", "pl.maketheweb.cleanshotx") {
		t.Fatal("app under /Applications/Setapp/ must be flagged as Setapp-managed")
	}
}

func TestClaudeCodeThreeWayPrecedence(t *testing.T) {
	t.Run("brew-nil-native-binary", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		cfg := testIsolatedConfig(t)
		nativeBin := filepath.Join(home, ".local", "bin", "claude")
		mkExec(t, nativeBin)

		spy := &ecoMockRunner{}
		active, _ := BuildStepsForMode(context.Background(), cfg, spy, nil, false)
		if spy.callCount() != 0 {
			t.Fatalf("BuildStepsForMode with brew=nil forked %d times", spy.callCount())
		}
		st := findStepByID(t, active, "claude-code")

		dryR := fnRunner("claude", nativeBin, func(spec runner.CmdSpec) runner.Result {
			return runner.Result{Output: "2.0.1 (Claude Code)\n", Stdout: "2.0.1 (Claude Code)\n"}
		})
		drySR := execStep(t, st, dryR, true)
		if drySR.Status != state.StatusOK || !strings.Contains(drySR.Summary, "2.0.1 (dry-run)") {
			t.Fatalf("native claude dry-run failed: status=%s summary=%q", drySR.Status, drySR.Summary)
		}

		updated := false
		liveR := fnRunner("claude", nativeBin, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) == 1 && spec.Args[0] == "update" {
				updated = true
				return runner.Result{Output: "Updated to 2.0.2\n"}
			}
			if updated {
				return runner.Result{Output: "2.0.2 (Claude Code)\n", Stdout: "2.0.2 (Claude Code)\n"}
			}
			return runner.Result{Output: "2.0.1 (Claude Code)\n", Stdout: "2.0.1 (Claude Code)\n"}
		})
		liveSR := execStep(t, st, liveR, false)
		if liveSR.Status != state.StatusOK || len(liveSR.Changes) != 1 || liveSR.Changes[0].Display != "2.0.1 -> 2.0.2" {
			t.Fatalf("native claude live update failed: status=%s changes=%+v summary=%q", liveSR.Status, liveSR.Changes, liveSR.Summary)
		}
		specs := liveR.recordedSpecs()
		if len(specs) != 3 || specs[1].Name != nativeBin || !reflect.DeepEqual(specs[1].Args, []string{"update"}) || !specs[1].DisableStall {
			t.Fatalf("native claude must invoke %s update with DisableStall, got %+v", nativeBin, specs)
		}
	})

	t.Run("brew-cask-over-brew-npm-over-native", func(t *testing.T) {
		home := isolateEcosystemEnv(t)
		brewPrefix := filepath.Join(home, "brew")
		brewNPM := filepath.Join(brewPrefix, "bin", "npm")
		brewClaude := filepath.Join(brewPrefix, "bin", "claude")
		nativeBin := filepath.Join(home, ".local", "bin", "claude")
		caskDir := filepath.Join(brewPrefix, "Caskroom", "claude-code")
		mkExec(t, brewNPM)
		mkExec(t, brewClaude)
		mkExec(t, nativeBin)
		mkDir(t, caskDir)
		brew := &BrewEnv{Bin: filepath.Join(brewPrefix, "bin", "brew"), Prefix: brewPrefix, NPM: brewNPM, Node: "/fake/node", Claude: brewClaude}

		// 1. All 3 present -> Brew Cask wins!
		caskR := fnRunner("claude", nativeBin, func(spec runner.CmdSpec) runner.Result {
			if spec.Name == brewClaude && reflect.DeepEqual(spec.Args, []string{"--version"}) {
				return runner.Result{Output: "2.1.0 (Claude Code)\n", Stdout: "2.1.0 (Claude Code)\n"}
			}
			t.Errorf("Brew Cask precedence must not invoke %s %v", spec.Name, spec.Args)
			return runner.Result{ExitCode: 1}
		})
		sr1 := execStep(t, claudeStep(brew), caskR, false)
		if sr1.Status != state.StatusOK || !strings.Contains(sr1.Summary, "Homebrew cask") {
			t.Fatalf("expected Brew Cask precedence, got status=%s summary=%q", sr1.Status, sr1.Summary)
		}

		// 2. Remove Caskroom -> Brew npm beats Native!
		if err := os.RemoveAll(caskDir); err != nil {
			t.Fatal(err)
		}
		npmInstalled := false
		npmR := fnRunner("claude", nativeBin, func(spec runner.CmdSpec) runner.Result {
			if spec.Name == nativeBin {
				t.Errorf("Brew npm precedence must not invoke native binary %s %v", spec.Name, spec.Args)
			}
			switch {
			case spec.Name == brewClaude && reflect.DeepEqual(spec.Args, []string{"--version"}):
				if npmInstalled {
					return runner.Result{Output: "2.2.0 (Claude Code)\n", Stdout: "2.2.0 (Claude Code)\n"}
				}
				return runner.Result{Output: "2.1.0 (Claude Code)\n", Stdout: "2.1.0 (Claude Code)\n"}
			case spec.Name == brewNPM && len(spec.Args) >= 1 && spec.Args[0] == "view":
				if !spec.SeparateStreams {
					t.Error("npm view must separate version output from diagnostics")
				}
				return runner.Result{Output: "2.2.0\n", Stdout: "2.2.0\n"}
			case spec.Name == brewNPM && len(spec.Args) >= 1 && spec.Args[0] == "install":
				npmInstalled = true
				return runner.Result{}
			default:
				return runner.Result{}
			}
		})
		sr2 := execStep(t, claudeStep(brew), npmR, false)
		if sr2.Status != state.StatusOK || !npmInstalled || len(sr2.Changes) != 1 || sr2.Changes[0].Display != "2.1.0 -> 2.2.0" {
			t.Fatalf("expected Brew npm precedence, got status=%s installed=%v changes=%+v", sr2.Status, npmInstalled, sr2.Changes)
		}

		// 3. Remove brew.Claude -> Native binary runs!
		if err := os.Remove(brewClaude); err != nil {
			t.Fatal(err)
		}
		nativeRan := false
		natR := fnRunner("claude", nativeBin, func(spec runner.CmdSpec) runner.Result {
			if spec.Name == nativeBin && reflect.DeepEqual(spec.Args, []string{"update"}) {
				nativeRan = true
				return runner.Result{}
			}
			if spec.Name == nativeBin && reflect.DeepEqual(spec.Args, []string{"--version"}) {
				if nativeRan {
					return runner.Result{Output: "2.3.0 (Claude Code)\n", Stdout: "2.3.0 (Claude Code)\n"}
				}
				return runner.Result{Output: "2.2.0 (Claude Code)\n", Stdout: "2.2.0 (Claude Code)\n"}
			}
			t.Errorf("Native fallback must not invoke %s %v", spec.Name, spec.Args)
			return runner.Result{ExitCode: 1}
		})
		sr3 := execStep(t, claudeStep(brew), natR, false)
		if sr3.Status != state.StatusOK || !nativeRan || len(sr3.Changes) != 1 || sr3.Changes[0].Display != "2.2.0 -> 2.3.0" {
			t.Fatalf("expected native fallback, got status=%s ran=%v changes=%+v", sr3.Status, nativeRan, sr3.Changes)
		}
	})
}

func TestBrewCleanupSingleCallSafeCaskCleanup(t *testing.T) {
	home := isolateEcosystemEnv(t)
	tmp := t.TempDir()
	prefix := filepath.Join(tmp, "brew")

	// Seed catalog with known casks so unknown/unlisted Caskroom dirs are safely excluded.
	seedTempBrew7Catalog(t, home, []map[string]any{
		{"token": "raycast", "version": "1.80.0"},
		{"token": "iterm2", "version": "3.5.0"},
		{"token": "docker", "version": "4.38.0"},
		{"token": "gh", "version": "2.60.0"},
		{"token": "firefox", "version": "133.0"},
	})

	for _, f := range []string{"gh", "jq"} {
		mkDir(t, filepath.Join(prefix, "Cellar", f, "1.0.0"))
	}
	for _, c := range []string{"raycast", "iterm2", "docker", "gh", "firefox", "unlisted-cask"} {
		mkDir(t, filepath.Join(prefix, "Caskroom", c, "1.0.0"))
	}

	st := state.NewStore(filepath.Join(tmp, "state"), filepath.Join(tmp, "logs"), 10, 10)
	if err := st.SaveRollback(&state.RollbackRecord{
		ID:        "rb-gh",
		Timestamp: time.Now(),
		Kind:      "formula",
		Name:      "gh",
		OldVer:    "2.59.0",
		NewVer:    "2.60.0",
		Status:    "active",
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateDaemonState(func(ds *state.DaemonState) {
		ds.StagedCasks["docker"] = state.StagedCask{Token: "docker", NewVer: "4.39.0", StagedAt: time.Now()}
	}); err != nil {
		t.Fatal(err)
	}

	shared := engine.NewSharedState()
	shared.MarkDeferred("cask", "iterm2")

	cfg := testIsolatedConfig(t)
	cfg.Schedule.RollbackRetentionDays = 7
	brew := &BrewEnv{Bin: "/fake/brew", Prefix: prefix}
	mockR := fnRunner("", "", func(runner.CmdSpec) runner.Result {
		return runner.Result{Output: "Pruned 3 files, freed approximately 42.5MB\n"}
	})

	rec := engine.Execute(context.Background(), engine.Options{
		Steps:  []*engine.Step{brewCleanupStep(brew)},
		Store:  st,
		Shared: shared,
		Config: cfg,
		Runner: mockR,
	})
	if rec.Steps[0].Status != state.StatusOK {
		t.Fatalf("brew-cleanup failed: %+v", rec.Steps[0])
	}
	specs := mockR.recordedSpecs()
	if len(specs) != 1 {
		t.Fatalf("expected exactly 1 brew cleanup call, got %d: %+v", len(specs), specs)
	}
	args := specs[0].Args
	if len(args) < 4 || args[0] != "cleanup" || args[1] != "--prune=7" || args[2] != "--" {
		t.Fatalf("expected cleanup --prune=7 -- <tokens...>, got %v", args)
	}
	gotTargets := make(map[string]bool, len(args)-3)
	for _, tok := range args[3:] {
		gotTargets[tok] = true
	}
	for _, want := range []string{"jq", "raycast", "firefox"} {
		if !gotTargets[want] {
			t.Errorf("expected unprotected target %q in single brew cleanup call, got %v", want, args[3:])
		}
	}
	for _, forbidden := range []string{"gh", "iterm2", "docker", "unlisted-cask"} {
		if gotTargets[forbidden] {
			t.Errorf("forbidden protected/deferred/staged/unlisted token %q leaked into brew cleanup: %v", forbidden, args[3:])
		}
	}
}
