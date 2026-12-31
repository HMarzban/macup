package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// isIgnoredAppName matches IgnoreApps entries both with and without a ".app" suffix.
func isIgnoredAppName(cfg *config.Config, base string) bool {
	if cfg == nil {
		return false
	}
	return cfg.IsIgnored(cfg.IgnoreApps, base) || cfg.IsIgnored(cfg.IgnoreApps, strings.TrimSuffix(base, ".app"))
}

// scanAppBundlesDepth2 walks dirs up to depth 2 (descending strictly 1 level into non-symlink,
// non-.app subdirectories such as /Applications/Setapp/ or /Applications/Utilities/).
func scanAppBundlesDepth2(dirs []string, fn func(full, base string)) {
	home := userHomeDir()
	hasHome := filepath.IsAbs(home)
	for _, d := range dirs {
		if hasHome && automate.IsProtectedUserPath(d, home) {
			continue
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			full := filepath.Join(d, name)
			if strings.HasSuffix(name, ".app") {
				if e.Type()&os.ModeSymlink != 0 && hasHome && automate.IsProtectedUserPath(full, home) {
					continue
				}
				fn(full, name)
				continue
			}
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			subEntries, serr := os.ReadDir(full)
			if serr != nil {
				continue
			}
			for _, se := range subEntries {
				if strings.HasPrefix(se.Name(), ".") || !strings.HasSuffix(se.Name(), ".app") {
					continue
				}
				subFull := filepath.Join(full, se.Name())
				if se.Type()&os.ModeSymlink != 0 && hasHome && automate.IsProtectedUserPath(subFull, home) {
					continue
				}
				fn(subFull, se.Name())
			}
		}
	}
}

// ScanUnmanagedApps inspects /Applications and ~/Applications in pure Go (zero plutil forks),
// filters out Homebrew Cask, Mac App Store, and Apple system apps, matches Homebrew adoption
// candidates by .app name or Bundle ID, and runs the 4-tier update audit:
//  1. Sparkle SUFeedURL appcast (with FeedCache ETag + minimumSystemVersion filter)
//  2. Electron app-update.yml (zero-quota GitHub redirect / generic latest-mac.yml ETag)
//  3. Zero-network Brew7 JWS offline cask catalog version comparison
//  4. Classification-only tagging (Squirrel, Setapp, JetBrains Toolbox, none)
func ScanUnmanagedApps(ctx context.Context, r runner.Runner, cfg *config.Config, brew *BrewEnv, checkSparkle bool) []state.UnmanagedApp {
	return scanUnmanagedAppsWithFeeds(ctx, r, cfg, brew, checkSparkle, nil)
}

// isWebShortcut reports the .app launchers Google Drive and Chromium browsers
// make for web pages ("Google Docs"). There is no app in them to update.
func isWebShortcut(bundleID string) bool {
	if strings.HasPrefix(bundleID, "com.google.drivefs.shortcuts.") {
		return true
	}
	for _, browser := range []string{"com.google.Chrome.", "com.microsoft.edgemac.", "com.brave.Browser.", "com.vivaldi.Vivaldi.", "org.chromium.Chromium."} {
		if rest, ok := strings.CutPrefix(bundleID, browser); ok && strings.Contains("."+rest, ".app.") {
			return true
		}
	}
	return false
}

// appNeedsAdmin reports a bundle only root can change.
var appNeedsAdmin = automate.IsMDMOrRootOwnedApp

func scanUnmanagedAppsWithFeeds(ctx context.Context, r runner.Runner, cfg *config.Config, brew *BrewEnv, checkSparkle bool, feeds *runner.FeedClient) []state.UnmanagedApp {
	readOnlyCache := feeds != nil && feeds.ReadOnly()
	dirs := []string{"/Applications"}
	home := userHomeDir()
	if filepath.IsAbs(home) {
		userApps := filepath.Join(home, "Applications")
		if !automate.IsProtectedUserPath(userApps, home) {
			dirs = append(dirs, userApps)
		}
	} else {
		home = ""
	}
	toolboxInstalled := hasJetBrainsToolboxInstalled(home)

	brewApps := installedBrewCaskApps(brew)
	cat := LoadBrew7Catalog()
	caskIdx := buildHomebrewCaskIndex(cat)

	var candidates []string
	scanAppBundlesDepth2(dirs, func(full, base string) {
		if isIgnoredAppName(cfg, base) {
			return
		}
		if brewApps[strings.ToLower(base)] {
			return
		}
		// Skip Mac App Store apps (presence of _MASReceipt/receipt is authoritative).
		if _, err := os.Stat(filepath.Join(full, "Contents", "_MASReceipt", "receipt")); err == nil {
			return
		}
		candidates = append(candidates, full)
	})
	sort.Strings(candidates)

	apps := make([]state.UnmanagedApp, 0, len(candidates))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	var (
		noRedirectClient *http.Client
		feedCache        *FeedCache
		macosVer         string
	)
	if checkSparkle {
		timeoutS := 6
		if cfg != nil && cfg.SparkleTimeoutS >= 2 {
			timeoutS = cfg.SparkleTimeoutS
		}
		timeoutD := time.Duration(timeoutS) * time.Second
		if feeds == nil {
			feeds = runner.NewFeedClient(runner.FeedClientOptions{
				StateDir:  resolveStateDir(nil, cfg),
				ReadOnly:  readOnlyCache,
				UserAgent: "macup/" + config.Version,
				Timeout:   timeoutD,
			})
			defer feeds.CloseIdleConnections()
		}
		noRedirectClient = newSafeExternalHTTPClient(timeoutD, false)
		defer noRedirectClient.CloseIdleConnections()
		feedCache = LoadFeedCache(feedCachePathForConfig(cfg))
		feedCache.readOnly = readOnlyCache
		macosVer = currentMacOSVersion(ctx, r)
	}

	for _, appPath := range candidates {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			plistPath := filepath.Join(p, "Contents", "Info.plist")
			meta := readPlistMeta(ctx, plistPath)
			// Skip Apple first-party apps (Safari, Xcode, etc.) and web shortcuts.
			if strings.HasPrefix(meta.BundleID, "com.apple.") || isWebShortcut(meta.BundleID) {
				return
			}
			base := filepath.Base(p)
			hasSparkle := meta.SUFeedURL != ""
			if !hasSparkle {
				if _, err := os.Stat(filepath.Join(p, "Contents", "Frameworks", "Sparkle.framework")); err == nil {
					hasSparkle = true
				}
			}

			caskToken := caskIdx.match(base, meta.BundleID)

			needsAdmin := appNeedsAdmin(p)
			rosettaOnly := runtime.GOARCH == "arm64" && IsAppBundleRosettaOnly(p)
			arm64Avail := false
			if rosettaOnly && caskToken != "" && cat != nil {
				if cmeta, ok := cat.Casks[caskToken]; ok && !cmeta.CaveatsRosetta {
					arm64Avail = true
				}
			}

			u := state.UnmanagedApp{
				Name:               strings.TrimSuffix(base, ".app"),
				Path:               p,
				BundleID:           meta.BundleID,
				Version:            fallbackStr(meta.ShortVersion, meta.BuildVersion),
				HasSparkle:         hasSparkle,
				FeedURL:            meta.SUFeedURL,
				HomebrewCask:       caskToken,
				NeedsAdmin:         needsAdmin,
				RosettaOnly:        rosettaOnly,
				ARM64CaskAvailable: arm64Avail,
			}

			// Guard DRM-bound Setapp bundles and verified JetBrains Toolbox installs
			// BEFORE Tiers 1-3 so they are never hijacked for Homebrew adoption.
			var guardedSource string
			switch {
			case isSetappApp(p, meta.BundleID):
				guardedSource = "setapp"
			case isJetBrainsToolboxApp(p, meta.BundleID, home, toolboxInstalled):
				guardedSource = "jetbrains"
			}
			if guardedSource != "" {
				u.UpdateSource = guardedSource
				u.HomebrewCask = ""
				u.ARM64CaskAvailable = false
				mu.Lock()
				apps = append(apps, u)
				mu.Unlock()
				return
			}

			populateUnmanagedAppLatest(ctx, feeds, noRedirectClient, feedCache, cat, p, macosVer, caskToken, checkSparkle, meta, hasSparkle, &u)
			// Checked like any other app, but taking it over would need root.
			if needsAdmin {
				u.HomebrewCask = ""
				u.ARM64CaskAvailable = false
			}

			mu.Lock()
			apps = append(apps, u)
			mu.Unlock()
		}(appPath)
	}
	wg.Wait()
	if !readOnlyCache {
		_ = feedCache.Save()
	}

	sort.Slice(apps, func(i, j int) bool {
		if apps[i].Outdated != apps[j].Outdated {
			return apps[i].Outdated
		}
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	return apps
}

func populateUnmanagedAppLatest(
	ctx context.Context,
	feeds *runner.FeedClient,
	noRedirectClient *http.Client,
	feedCache *FeedCache,
	cat *Brew7Catalog,
	appPath, macosVer, caskToken string,
	checkSparkle bool,
	meta plistMeta,
	hasSparkle bool,
	u *state.UnmanagedApp,
) {
	if u.Version != "" {
		// Tier 1: Sparkle appcast (HTTPS-only SSRF-guarded, ETag cached + minimumSystemVersion).
		if checkSparkle && meta.SUFeedURL != "" {
			if parsedFeed, err := state.ValidateExternalURL(meta.SUFeedURL, false); err == nil {
				rel, ok, failed := fetchSparkleLatestCached(ctx, feeds, feedCache, parsedFeed.String(), macosVer)
				u.CheckFailed = failed
				if ok {
					u.Latest, u.Outdated = sparkleUpdate(u.Version, meta.BuildVersion, rel)
					u.DownloadURL = rel.DownloadURL
					u.ReleaseNotesURL = rel.NotesURL
					u.UpdateSource = "sparkle"
					return
				}
			}
		}

		// Tier 2: Electron app-update.yml (zero-quota GitHub redirect or generic ETag YAML).
		if checkSparkle {
			if eu, ok := readElectronUpdateConfig(filepath.Join(appPath, "Contents", "Resources", "app-update.yml")); ok {
				allowPre := isPrereleaseVersion(u.Version) || strings.Contains(strings.ToLower(u.Name), "beta")
				latest, dlURL, ok, failed := fetchElectronLatest(ctx, feeds, noRedirectClient, feedCache, eu, allowPre)
				u.CheckFailed = u.CheckFailed || failed
				if ok && latest != "" {
					u.Latest = latest
					u.DownloadURL = dlURL
					u.UpdateSource = "electron"
					u.Outdated = CompareSemver(u.Version, latest) < 0 && !isVersionPlusBuild(latest, u.Version, meta.BuildVersion)
					return
				}
			}
		}

		// Tier 3: Zero-network Brew7 JWS offline cask catalog version check.
		if caskToken != "" && cat != nil {
			if cmeta, ok := cat.Casks[caskToken]; ok && cmeta.Version != "" && !strings.EqualFold(cmeta.Version, "latest") {
				candVer := stripBuildSuffix(cmeta.Version)
				if isSafeCatalogVersionCompare(u.Version, candVer) {
					u.Latest = candVer
					u.UpdateSource = "brew-catalog"
					u.Outdated = CompareSemver(u.Version, candVer) < 0 && !isVersionPlusBuild(candVer, u.Version, meta.BuildVersion)
					return
				}
			}
		}
	}

	// Tier 4: Classification-only tagging.
	if u.UpdateSource == "" {
		u.UpdateSource = classifyAppUpdateSource(appPath, meta.BundleID, hasSparkle)
	}
}

type plistMeta struct {
	BundleID      string
	ShortVersion  string
	BuildVersion  string
	SUFeedURL     string
	Executable    string
	MinSystemVers string
}

// readPlistMeta parses Info.plist in pure Go via internal/plist (0 forks for bplist00 & XML;
// single-file plutil fallback ONLY on unrecognized OpenStep ASCII plists).
func readPlistMeta(ctx context.Context, path string) plistMeta {
	raw, ok := plist.ParseFileWithFallback(
		ctx, path,
		"CFBundleIdentifier",
		"CFBundleShortVersionString",
		"CFBundleVersion",
		"SUFeedURL",
		"CFBundleExecutable",
		"LSMinimumSystemVersion",
	)
	if !ok {
		return plistMeta{}
	}
	return plistMeta{
		BundleID:      plist.String(raw, "CFBundleIdentifier"),
		ShortVersion:  plist.String(raw, "CFBundleShortVersionString"),
		BuildVersion:  plist.String(raw, "CFBundleVersion"),
		SUFeedURL:     plist.String(raw, "SUFeedURL"),
		Executable:    plist.String(raw, "CFBundleExecutable"),
		MinSystemVers: plist.String(raw, "LSMinimumSystemVersion"),
	}
}

func isSetappApp(appPath, bundleID string) bool {
	lowPath := strings.ToLower(filepath.ToSlash(appPath))
	lowID := strings.ToLower(strings.TrimSpace(bundleID))
	return strings.Contains(lowPath, "/setapp/") || strings.HasPrefix(lowID, "com.setapp.")
}

func hasJetBrainsToolboxInstalled(home string) bool {
	if home != "" {
		if st, err := os.Stat(filepath.Join(home, "Library", "Application Support", "JetBrains", "Toolbox", "apps")); err == nil && st.IsDir() {
			return true
		}
	}
	st, err := os.Stat("/Applications/JetBrains Toolbox.app")
	return err == nil && st.IsDir()
}

func isJetBrainsToolboxApp(appPath, bundleID, home string, toolboxInstalled bool) bool {
	if !toolboxInstalled || home == "" {
		return false
	}
	lowID := strings.ToLower(strings.TrimSpace(bundleID))
	// Toolbox also manages Android Studio, which carries Google's bundle ID.
	if !strings.HasPrefix(lowID, "com.jetbrains.") && !strings.HasPrefix(lowID, "com.google.android.studio") {
		return false
	}
	cleanPath := strings.ToLower(filepath.Clean(appPath))
	userAppsPrefix := strings.ToLower(filepath.Clean(filepath.Join(home, "Applications"))) + string(filepath.Separator)
	toolboxAppsPrefix := strings.ToLower(filepath.Clean(filepath.Join(home, "Library", "Application Support", "JetBrains", "Toolbox", "apps"))) + string(filepath.Separator)
	return strings.HasPrefix(cleanPath, userAppsPrefix) || strings.HasPrefix(cleanPath, toolboxAppsPrefix)
}

func classifyAppUpdateSource(appPath, bundleID string, hasSparkle bool) string {
	lowID := strings.ToLower(bundleID)
	switch {
	case strings.HasPrefix(lowID, "com.jetbrains."):
		return "jetbrains"
	case hasSparkle:
		return "sparkle"
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "Frameworks", "Squirrel.framework")); err == nil {
		return "squirrel"
	}
	return "untracked"
}

// isVersionPlusBuild reports that latest is just version with build appended,
// so both name the installed release. Versions shorter than three parts are
// left alone: their next part may be a real patch number.
func isVersionPlusBuild(latest, version, build string) bool {
	return build != "" && len(splitVersionNums(version)) >= 3 && CompareSemver(latest, version+"."+build) == 0
}

// isSafeCatalogVersionCompare guards offline Brew7 cask version comparisons against
// format mismatches (e.g. build integers or SemVer vs CalVer discrepancies).
func isSafeCatalogVersionCompare(localVer, caskVer string) bool {
	if !isMultiPartVersion(localVer) || !isMultiPartVersion(caskVer) {
		return false
	}
	lp := splitVersionNums(localVer)
	cp := splitVersionNums(caskVer)
	if len(lp) < 2 || len(cp) < 2 {
		return false
	}
	localCal := lp[0] >= 2000 && lp[0] <= 2100
	caskCal := cp[0] >= 2000 && cp[0] <= 2100
	if localCal != caskCal {
		return false
	}
	// Reject absurd divergence where an app's Info.plist reports CFBundleVersion (e.g. 1.0)
	// while Homebrew tracks an unrelated marketing year/build.
	if !localCal && lp[0] == 1 && lp[1] == 0 && cp[0] >= 10 {
		return false
	}
	return true
}

func isMultiPartVersion(v string) bool {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if v == "" || !strings.ContainsRune(v, '.') {
		return false
	}
	return v[0] >= '0' && v[0] <= '9'
}

// currentMacOSVersion reads SystemVersion.plist in pure Go (<0.2ms, zero sw_vers fork).
func currentMacOSVersion(_ context.Context, _ runner.Runner) string {
	m, ok := plist.ParseFile("/System/Library/CoreServices/SystemVersion.plist", "ProductVersion")
	if !ok {
		return ""
	}
	return plist.String(m, "ProductVersion")
}

// installedBrewCaskApps scans Homebrew's Caskroom metadata to find every .app
// currently managed by a Homebrew cask (fast local read, zero brew invocation!).
func installedBrewCaskApps(brew *BrewEnv) map[string]bool {
	out := make(map[string]bool)
	if brew == nil {
		return out
	}
	casks, err := os.ReadDir(filepath.Join(brew.Prefix, "Caskroom"))
	if err != nil {
		return out
	}
	for _, c := range casks {
		if !c.IsDir() {
			continue
		}
		for _, app := range installedCaskAppsByToken(brew, c.Name()) {
			out[strings.ToLower(app)] = true
		}
	}
	return out
}

func extractAppsFromCaskJSON(data []byte) []string {
	var parsed struct {
		Artifacts []map[string]any `json:"artifacts"`
	}
	if json.Unmarshal(data, &parsed) != nil {
		return nil
	}
	return extractAppNamesFromArtifacts(parsed.Artifacts)
}

func extractAppNamesFromArtifacts(artifacts []map[string]any) []string {
	var apps []string
	for _, obj := range artifacts {
		v, ok := obj["app"]
		if !ok {
			continue
		}
		arr, ok := v.([]any)
		if !ok {
			continue
		}
		for _, item := range arr {
			switch t := item.(type) {
			case string:
				if strings.HasSuffix(t, ".app") {
					apps = append(apps, filepath.Base(t))
				}
			case map[string]any:
				if target, ok := t["target"].(string); ok && strings.HasSuffix(target, ".app") {
					apps = append(apps, filepath.Base(target))
				}
			}
		}
	}
	return apps
}

func extractAppsFromCaskRB(src string) []string {
	var apps []string
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "app ") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "app "))
		if idx := strings.Index(rest, "target:"); idx >= 0 {
			if tgt := extractQuoted(rest[idx+len("target:"):]); strings.HasSuffix(tgt, ".app") {
				apps = append(apps, filepath.Base(tgt))
				continue
			}
		}
		if q := extractQuoted(rest); strings.HasSuffix(q, ".app") {
			apps = append(apps, filepath.Base(q))
		}
	}
	return apps
}

func extractQuoted(s string) string {
	for _, q := range []byte{'"', '\''} {
		if i := strings.IndexByte(s, q); i >= 0 {
			if j := strings.IndexByte(s[i+1:], q); j >= 0 {
				return s[i+1 : i+1+j]
			}
		}
	}
	return ""
}

func loadHomebrewCaskMapsFrom(cat *Brew7Catalog) (byApp, byBundle map[string]string) {
	byApp = make(map[string]string)
	byBundle = make(map[string]string)
	if cat == nil {
		return byApp, byBundle
	}
	putBest := func(dst map[string]string, key, token string, isVariant bool) {
		existing, exists := dst[key]
		if !exists {
			dst[key] = token
			return
		}
		existingVariant := isCaskVariant(existing)
		if !isVariant && existingVariant {
			dst[key] = token
			return
		}
		if isVariant == existingVariant && (len(token) < len(existing) || (len(token) == len(existing) && token < existing)) {
			dst[key] = token
		}
	}
	for token, meta := range cat.Casks {
		if meta.Disabled {
			continue
		}
		isVariant := isCaskVariant(token)
		for _, app := range meta.AppNames {
			putBest(byApp, strings.ToLower(app), token, isVariant)
		}
		// Only index Bundle IDs for casks that declare at least one `.app` artifact;
		// `.pkg`-only casks cannot be adopted via `brew install --cask --adopt` and would
		// run a root `.pkg` installer live over an open app.
		if len(meta.AppNames) > 0 {
			for _, bid := range meta.EffectiveBundleIDs() {
				putBest(byBundle, strings.ToLower(bid), token, isVariant)
			}
		}
	}
	return byApp, byBundle
}

func isCaskVariant(token string) bool {
	return strings.Contains(token, "@") ||
		strings.HasSuffix(token, "-beta") ||
		strings.HasSuffix(token, "-nightly") ||
		strings.HasSuffix(token, "-dev") ||
		strings.HasSuffix(token, "-canary") ||
		strings.HasSuffix(token, "-ea")
}

// extractAppNamesFromRawArtifacts parses Homebrew 7 raw_artifacts like [":app", ["iTerm.app"]]
// or [":app", ["Src.app"], {":target": "Dest.app"}].
func extractAppNamesFromRawArtifacts(raw [][]any) []string {
	var apps []string
	for _, entry := range raw {
		if len(entry) < 2 {
			continue
		}
		kind, ok := entry[0].(string)
		if !ok || (kind != ":app" && kind != "app") {
			continue
		}
		if len(entry) >= 3 {
			if opts, ok := entry[2].(map[string]any); ok {
				if tgt, ok := opts[":target"].(string); ok && strings.HasSuffix(tgt, ".app") {
					apps = append(apps, filepath.Base(tgt))
					continue
				}
				if tgt, ok := opts["target"].(string); ok && strings.HasSuffix(tgt, ".app") {
					apps = append(apps, filepath.Base(tgt))
					continue
				}
			}
		}
		switch v := entry[1].(type) {
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && strings.HasSuffix(s, ".app") {
					apps = append(apps, filepath.Base(s))
				}
			}
		case string:
			if strings.HasSuffix(v, ".app") {
				apps = append(apps, filepath.Base(v))
			}
		}
	}
	return apps
}

func appsAuditStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:                     "apps-audit",
		Name:                   "Unmanaged /Applications & Sparkle check",
		ShortName:              "Apps audit",
		Lane:                   state.LaneSystem,
		Autonomy:               engine.AutonomySafe,
		WaitForAnyOutdatedCask: true,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.AuditUnmanagedApps {
				sc.CheckedEmpty()
				sc.Note("Skipped (audit_unmanaged_apps = false)")
				sc.SetHeadline("skipped")
				return
			}

			aborted, captive := sc.NetworkAborted()
			checkSparkle := sc.Config.CheckSparkleUpdates && !aborted

			var apps []state.UnmanagedApp
			reusedPlan := false
			if sc.Plan != nil && sc.Plan.IsAppsFresh(time.Now(), CurrentPlanFingerprint(sc.Config, brew), 60*time.Minute) {
				apps = append([]state.UnmanagedApp(nil), sc.Plan.UnmanagedApps...)
				reusedPlan = true
				sc.Logf("   reused fresh prefetch apps audit (%s)", plural(len(apps), "unmanaged app", "unmanaged apps"))
			} else {
				if checkSparkle {
					sc.SetActivity("scanning /Applications & checking app feeds…")
				} else {
					sc.SetActivity("scanning /Applications…")
				}
				apps = scanUnmanagedAppsWithFeeds(ctx, sc.Runner, sc.Config, brew, checkSparkle, sc.Feeds)
			}
			sc.Shared.SetUnmanagedApps(apps)
			skippedRemote := aborted && sc.Config.CheckSparkleUpdates && !reusedPlan
			if skippedRemote {
				// Without the feeds, a known app update would read as current.
				sc.SetScan(state.SourceStatus{State: state.SourceFailed, Reason: "offline: app update feeds were not checked"})
				sc.Note("Skipped remote Sparkle/Electron feed checks (" + offlineReason(captive) + ")")
			}

			outdated := 0
			adoptable := 0
			unchecked := 0
			for _, a := range apps {
				if a.MDMManaged {
					continue
				}
				if a.CheckFailed {
					unchecked++
				}
				if a.HomebrewCask != "" {
					adoptable++
				}
				if a.Outdated {
					outdated++
					sc.Logf("   outdated app (%s): %s %s -> %s", fallbackStr(a.UpdateSource, "sparkle"), a.Name, a.Version, a.Latest)
					sc.AddSparkleUpdate(state.SparkleUpdate{
						AppName:         a.Name,
						AppPath:         a.Path,
						BundleID:        a.BundleID,
						Current:         a.Version,
						Latest:          a.Latest,
						FeedURL:         a.FeedURL,
						DownloadURL:     a.DownloadURL,
						ReleaseNotesURL: a.ReleaseNotesURL,
						HomebrewCask:    a.HomebrewCask,
					})
				}
			}

			if unchecked > 0 {
				sc.Note(plural(unchecked, "app update feed", "app update feeds") + " could not be checked; showing the last known results")
			}

			suffix := ""
			if reusedPlan {
				suffix = " (cached)"
			} else if skippedRemote {
				suffix = " (offline)"
			}
			if outdated > 0 {
				sc.AddPendingUpdates(outdated)
				sc.Warn(plural(outdated, "app outside Brew/MAS has", "apps outside Brew/MAS have") + " updates available")
				if adoptable > 0 {
					sc.AddFix("macup adopt")
				}
				sc.AddFix("macup audit")
				sc.SetHeadline(fmt.Sprintf("%d outdated (%d unmanaged, %d adoptable)%s", outdated, len(apps), adoptable, suffix))
			} else {
				sc.OK(fmt.Sprintf("%s scanned (%d adoptable via Homebrew)", plural(len(apps), "unmanaged app", "unmanaged apps"), adoptable))
				if adoptable > 0 {
					sc.AddDetail(plural(adoptable, "unmanaged app has a Homebrew cask", "unmanaged apps have Homebrew casks") + " — run 'macup adopt' to let macup update them automatically")
				}
				sc.SetHeadline(fmt.Sprintf("%d unmanaged · %d adoptable%s", len(apps), adoptable, suffix))
			}
		},
	}
}
