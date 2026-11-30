package providers

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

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
	for _, d := range dirs {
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
				fn(filepath.Join(full, se.Name()), se.Name())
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
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}

	brewApps := installedBrewCaskApps(brew)
	cat := LoadBrew7Catalog()
	caskByApp := loadHomebrewCaskAppMapFrom(cat)
	caskByBundle := loadHomebrewCaskBundleMapFrom(cat)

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

	timeoutS := 6
	if cfg != nil && cfg.SparkleTimeoutS >= 2 {
		timeoutS = cfg.SparkleTimeoutS
	}
	timeoutD := time.Duration(timeoutS) * time.Second
	client := newSafeExternalHTTPClient(timeoutD, true)
	noRedirectClient := newSafeExternalHTTPClient(timeoutD, false)
	feedCache := LoadFeedCache(feedCachePathForConfig(cfg))
	macosVer := currentMacOSVersion(ctx, r)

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
			// Skip Apple first-party apps (Safari, Xcode, etc.).
			if strings.HasPrefix(meta.BundleID, "com.apple.") {
				return
			}
			base := filepath.Base(p)
			hasSparkle := meta.SUFeedURL != ""
			if !hasSparkle {
				if _, err := os.Stat(filepath.Join(p, "Contents", "Frameworks", "Sparkle.framework")); err == nil {
					hasSparkle = true
				}
			}

			caskToken := caskByApp[strings.ToLower(base)]
			if caskToken == "" && meta.BundleID != "" {
				caskToken = caskByBundle[strings.ToLower(meta.BundleID)]
			}

			isMDM := IsMDMOrRootOwnedApp(p)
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
				MDMManaged:         isMDM,
				RosettaOnly:        rosettaOnly,
				ARM64CaskAvailable: arm64Avail,
			}

			if isMDM {
				// Corporate MDM / root-owned apps are read-only: never suggest Homebrew adoption or emit false alerts.
				u.UpdateSource = "mdm"
				u.HomebrewCask = ""
				u.ARM64CaskAvailable = false
				mu.Lock()
				apps = append(apps, u)
				mu.Unlock()
				return
			}

			// Tier 1: Sparkle appcast (HTTPS-only SSRF-guarded, ETag cached + minimumSystemVersion check + DownloadURL).
			if checkSparkle && meta.SUFeedURL != "" && u.Version != "" {
				if parsedFeed, verr := ValidatePublicHTTPSURL(meta.SUFeedURL); verr == nil {
					if latest, dlURL, ok := fetchSparkleLatestCached(ctx, client, feedCache, parsedFeed.String(), macosVer); ok && latest != "" {
						u.Latest = latest
						u.DownloadURL = dlURL
						u.UpdateSource = "sparkle"
						if CompareSemver(u.Version, latest) < 0 {
							u.Outdated = true
						}
					}
				}
			}

			// Tier 2: Electron app-update.yml (zero-quota GitHub redirect or generic ETag YAML).
			if checkSparkle && u.Latest == "" && u.Version != "" {
				if eu, ok := readElectronUpdateConfig(filepath.Join(p, "Contents", "Resources", "app-update.yml")); ok {
					allowPre := isPrereleaseVersion(u.Version) || strings.Contains(strings.ToLower(u.Name), "beta")
					if latest, dlURL, ok := fetchElectronLatest(ctx, client, noRedirectClient, feedCache, eu, allowPre); ok && latest != "" {
						u.Latest = latest
						u.DownloadURL = dlURL
						u.UpdateSource = "electron"
						if CompareSemver(u.Version, latest) < 0 {
							u.Outdated = true
						}
					}
				}
			}

			// Tier 3: Zero-network Brew7 JWS offline cask catalog version check.
			if u.Latest == "" && u.Version != "" && caskToken != "" && cat != nil {
				if cmeta, ok := cat.Casks[caskToken]; ok && cmeta.Version != "" && !strings.EqualFold(cmeta.Version, "latest") {
					candVer := stripBuildSuffix(cmeta.Version)
					if isSafeCatalogVersionCompare(u.Version, candVer) {
						u.Latest = candVer
						u.UpdateSource = "brew-catalog"
						if CompareSemver(u.Version, candVer) < 0 {
							u.Outdated = true
						}
					}
				}
			}

			// Tier 4: Classification-only tagging (zero fragile vendor scraping).
			if u.UpdateSource == "" {
				u.UpdateSource = classifyAppUpdateSource(p, meta.BundleID, hasSparkle)
			}

			mu.Lock()
			apps = append(apps, u)
			mu.Unlock()
		}(appPath)
	}
	wg.Wait()
	_ = feedCache.Save()

	sort.Slice(apps, func(i, j int) bool {
		if apps[i].Outdated != apps[j].Outdated {
			return apps[i].Outdated
		}
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	return apps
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

func classifyAppUpdateSource(appPath, bundleID string, hasSparkle bool) string {
	lowID := strings.ToLower(bundleID)
	lowPath := strings.ToLower(appPath)
	switch {
	case strings.Contains(lowPath, "/setapp/") || strings.HasPrefix(lowID, "com.setapp."):
		return "setapp"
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

func isPrereleaseVersion(v string) bool {
	low := strings.ToLower(v)
	for _, tag := range []string{"beta", "alpha", "rc", "nightly", "daily", "dev", "canary", "snapshot", "preview"} {
		if strings.Contains(low, tag) {
			return true
		}
	}
	return false
}

// Electron app-update.yml support (zero external YAML deps).
type electronUpdateConfig struct {
	Provider string
	Owner    string
	Repo     string
	URL      string
	Channel  string
}

func readElectronUpdateConfig(path string) (electronUpdateConfig, bool) {
	f, err := os.Open(path)
	if err != nil {
		return electronUpdateConfig{}, false
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > 256*1024 {
		return electronUpdateConfig{}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, 256*1024))
	if err != nil {
		return electronUpdateConfig{}, false
	}
	return ParseElectronUpdateYML(string(data))
}

// ParseElectronUpdateYML extracts provider, owner, repo, url, and channel from Electron's app-update.yml.
func ParseElectronUpdateYML(src string) (electronUpdateConfig, bool) {
	var cfg electronUpdateConfig
	for _, line := range strings.Split(src, "\n") {
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		k, v, ok := strings.Cut(trim, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "provider":
			cfg.Provider = strings.ToLower(v)
		case "owner":
			cfg.Owner = v
		case "repo":
			cfg.Repo = v
		case "url":
			cfg.URL = strings.TrimRight(v, "/")
		case "channel":
			cfg.Channel = v
		}
	}
	if cfg.Provider == "github" && cfg.Owner != "" && cfg.Repo != "" {
		return cfg, true
	}
	if cfg.Provider == "generic" && cfg.URL != "" {
		return cfg, true
	}
	return electronUpdateConfig{}, false
}

func fetchElectronLatest(
	ctx context.Context,
	client, noRedirectClient *http.Client,
	fc *FeedCache,
	eu electronUpdateConfig,
	allowPrerelease bool,
) (latest, downloadURL string, ok bool) {
	ua := "macup/" + config.Version
	if eu.Provider == "github" {
		if !IsValidSlug(eu.Owner) || !IsValidSlug(eu.Repo) {
			return "", "", false
		}
		relURL := fmt.Sprintf("https://github.com/%s/%s/releases/latest", eu.Owner, eu.Repo)
		now := time.Now()
		if e, fresh := fc.GetFresh(relURL, now, feedCacheTTL); fresh {
			return e.Latest, e.DownloadURL, true
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, relURL, nil)
		if err != nil {
			return "", "", false
		}
		req.Header.Set("User-Agent", ua)
		resp, err := noRedirectClient.Do(req)
		if err != nil {
			return "", "", false
		}
		_ = resp.Body.Close()
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		tag := extractGitHubTagFromLocation(loc)
		if tag == "" || (!allowPrerelease && isPrereleaseVersion(tag)) {
			return "", "", false
		}
		safeLoc := ""
		if parsedLoc, lerr := ValidatePublicHTTPSURL(loc); lerr == nil && strings.EqualFold(parsedLoc.Hostname(), "github.com") {
			safeLoc = parsedLoc.String()
		}
		ver := strings.TrimPrefix(tag, "v")
		fc.Put(relURL, FeedCacheEntry{Latest: ver, DownloadURL: safeLoc, CheckedAt: now})
		return ver, safeLoc, true
	}

	if eu.Provider == "generic" {
		parsedBase, verr := ValidatePublicHTTPSURL(eu.URL)
		if verr != nil {
			return "", "", false
		}
		fileName := "latest-mac.yml"
		if eu.Channel != "" && eu.Channel != "latest" {
			if !IsValidSlug(eu.Channel) {
				return "", "", false
			}
			fileName = eu.Channel + "-mac.yml"
		}
		ymlURL := strings.TrimRight(parsedBase.String(), "/") + "/" + fileName
		ver, dl, ok := fetchCachedURL(ctx, client, fc, ymlURL, ua, 256*1024, func(body []byte) (string, string) {
			v := ParseElectronLatestMacYML(string(body))
			if v == "" || (!allowPrerelease && isPrereleaseVersion(v)) {
				return "", ""
			}
			return v, ymlURL
		})
		return ver, dl, ok
	}
	return "", "", false
}

func extractGitHubTagFromLocation(loc string) string {
	idx := strings.Index(loc, "/releases/tag/")
	if idx < 0 {
		return ""
	}
	tag := loc[idx+len("/releases/tag/"):]
	if q := strings.IndexAny(tag, "?#/"); q >= 0 {
		tag = tag[:q]
	}
	return strings.TrimSpace(tag)
}

// ParseElectronLatestMacYML extracts the top-level `version:` field from electron-builder's latest-mac.yml.
func ParseElectronLatestMacYML(src string) string {
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		if k, v, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && strings.TrimSpace(k) == "version" {
			return strings.TrimPrefix(strings.Trim(strings.TrimSpace(v), `"'`), "v")
		}
	}
	return ""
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
		Artifacts []map[string]interface{} `json:"artifacts"`
	}
	if json.Unmarshal(data, &parsed) != nil {
		return nil
	}
	return extractAppNamesFromArtifacts(parsed.Artifacts)
}

func extractAppNamesFromArtifacts(artifacts []map[string]interface{}) []string {
	var apps []string
	for _, obj := range artifacts {
		v, ok := obj["app"]
		if !ok {
			continue
		}
		arr, ok := v.([]interface{})
		if !ok {
			continue
		}
		for _, item := range arr {
			switch t := item.(type) {
			case string:
				if strings.HasSuffix(t, ".app") {
					apps = append(apps, filepath.Base(t))
				}
			case map[string]interface{}:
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

func loadHomebrewCaskAppMapFrom(cat *Brew7Catalog) map[string]string {
	out := make(map[string]string)
	if cat == nil {
		return out
	}
	for token, meta := range cat.Casks {
		isVariant := isCaskVariant(token)
		for _, app := range meta.AppNames {
			key := strings.ToLower(app)
			existing, exists := out[key]
			if !exists {
				out[key] = token
			} else if !isVariant && (isCaskVariant(existing) || len(token) < len(existing)) {
				out[key] = token
			}
		}
	}
	return out
}

func loadHomebrewCaskBundleMapFrom(cat *Brew7Catalog) map[string]string {
	out := make(map[string]string)
	if cat == nil {
		return out
	}
	for token, meta := range cat.Casks {
		isVariant := isCaskVariant(token)
		for _, bid := range meta.QuitBundleIDs {
			key := strings.ToLower(bid)
			existing, exists := out[key]
			if !exists {
				out[key] = token
			} else if !isVariant && (isCaskVariant(existing) || len(token) < len(existing)) {
				out[key] = token
			}
		}
	}
	return out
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
func extractAppNamesFromRawArtifacts(raw [][]interface{}) []string {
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
			if opts, ok := entry[2].(map[string]interface{}); ok {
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
		case []interface{}:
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

// Sparkle RSS appcast XML structures.
type sparkleRSS struct {
	Channel struct {
		Items []sparkleItem `xml:"item"`
	} `xml:"channel"`
}

type sparkleItem struct {
	ShortVersion string           `xml:"shortVersionString"`
	Version      string           `xml:"version"`
	MinSysVer    string           `xml:"minimumSystemVersion"`
	Enclosure    sparkleEnclosure `xml:"enclosure"`
}

type sparkleEnclosure struct {
	URL          string `xml:"url,attr"`
	ShortVersion string `xml:"shortVersionString,attr"`
	Version      string `xml:"version,attr"`
}

// ParseSparkleFeed extracts the highest non-prerelease version from a Sparkle XML appcast.
func ParseSparkleFeed(xmlData []byte) string {
	ver, _ := ParseSparkleFeedDetails(xmlData, "")
	return ver
}

// ParseSparkleFeedDetails extracts the highest compatible non-prerelease version and enclosure download URL,
// honoring sparkle:minimumSystemVersion when macosVer is non-empty.
func ParseSparkleFeedDetails(xmlData []byte, macosVer string) (version, downloadURL string) {
	var rss sparkleRSS
	if err := xml.Unmarshal(xmlData, &rss); err != nil {
		return "", ""
	}
	for _, item := range rss.Channel.Items {
		if macosVer != "" && strings.TrimSpace(item.MinSysVer) != "" {
			if CompareSemver(macosVer, strings.TrimSpace(item.MinSysVer)) < 0 {
				continue
			}
		}
		v := strings.TrimSpace(item.Enclosure.ShortVersion)
		if v == "" {
			v = strings.TrimSpace(item.ShortVersion)
		}
		if v == "" {
			v = strings.TrimSpace(item.Enclosure.Version)
		}
		if v == "" {
			v = strings.TrimSpace(item.Version)
		}
		if v == "" || isPrereleaseVersion(v) {
			continue
		}
		if version == "" || CompareSemver(version, v) < 0 {
			version = v
			downloadURL = ""
			if parsedDL, dlErr := ValidatePublicHTTPSURL(item.Enclosure.URL); dlErr == nil {
				downloadURL = parsedDL.String()
			}
		}
	}
	return version, downloadURL
}

func fetchSparkleLatestCached(ctx context.Context, client *http.Client, fc *FeedCache, feedURL, macosVer string) (string, string, bool) {
	ua := "macup/" + config.Version + " Sparkle"
	return fetchCachedURL(ctx, client, fc, feedURL, ua, 2*1024*1024, func(body []byte) (string, string) {
		return ParseSparkleFeedDetails(body, macosVer)
	})
}

func appsAuditStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "apps-audit",
		Name:      "Unmanaged /Applications & Sparkle check",
		ShortName: "Apps audit",
		Lane:      state.LaneSystem,
		Autonomy:  engine.AutonomySafe,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.AuditUnmanagedApps {
				sc.Note("Skipped (audit_unmanaged_apps = false)")
				sc.SetHeadline("skipped")
				return
			}

			var apps []state.UnmanagedApp
			reusedPlan := false
			if sc.Plan != nil && sc.Plan.IsAppsFresh(time.Now(), CurrentPlanFingerprint(sc.Config, brew), 60*time.Minute) {
				apps = append([]state.UnmanagedApp(nil), sc.Plan.UnmanagedApps...)
				reusedPlan = true
				sc.Logf("   reused fresh prefetch apps audit (%d unmanaged apps)", len(apps))
			} else {
				sc.SetActivity("scanning /Applications & checking app feeds…")
				apps = ScanUnmanagedApps(ctx, sc.Runner, sc.Config, brew, sc.Config.CheckSparkleUpdates)
			}
			sc.Shared.SetUnmanagedApps(apps)

			outdated := 0
			adoptable := 0
			for _, a := range apps {
				if a.MDMManaged {
					continue
				}
				if a.HomebrewCask != "" {
					adoptable++
				}
				if a.Outdated {
					outdated++
					sc.Logf("   outdated app (%s): %s %s -> %s", fallbackStr(a.UpdateSource, "sparkle"), a.Name, a.Version, a.Latest)
					sc.AddSparkleUpdate(state.SparkleUpdate{
						AppName:      a.Name,
						BundleID:     a.BundleID,
						Current:      a.Version,
						Latest:       a.Latest,
						FeedURL:      a.FeedURL,
						DownloadURL:  a.DownloadURL,
						HomebrewCask: a.HomebrewCask,
					})
				}
			}

			suffix := ""
			if reusedPlan {
				suffix = " (cached)"
			}
			if outdated > 0 {
				sc.Warn(fmt.Sprintf("%s outside Brew/MAS have updates available", plural(outdated, "app", "apps")))
				if adoptable > 0 {
					sc.AddFix("macup adopt")
				}
				sc.AddFix("macup audit")
				sc.SetHeadline(fmt.Sprintf("%d outdated (%d unmanaged, %d adoptable)%s", outdated, len(apps), adoptable, suffix))
			} else {
				sc.OK(fmt.Sprintf("%d unmanaged apps scanned (%d adoptable via Homebrew)", len(apps), adoptable))
				if adoptable > 0 {
					sc.AddDetail(fmt.Sprintf("%d unmanaged apps have Homebrew casks — run 'macup adopt' to let macup update them automatically", adoptable))
				}
				sc.SetHeadline(fmt.Sprintf("%d unmanaged · %d adoptable%s", len(apps), adoptable, suffix))
			}
		},
	}
}
