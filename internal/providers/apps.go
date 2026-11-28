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
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// ScanUnmanagedApps inspects /Applications and ~/Applications, filters out
// Homebrew Cask, Mac App Store, and Apple system apps, checks local Homebrew
// cask adoption candidates, and concurrently queries Sparkle SUFeedURL appcasts.
func ScanUnmanagedApps(ctx context.Context, r runner.Runner, cfg *config.Config, brew *BrewEnv, checkSparkle bool) []state.UnmanagedApp {
	home, _ := os.UserHomeDir()
	dirs := []string{"/Applications", filepath.Join(home, "Applications")}

	brewApps := installedBrewCaskApps(brew)
	caskCatalog := loadHomebrewCaskAppMap()

	var candidates []string
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			if cfg.IsIgnored(cfg.IgnoreApps, e.Name()) {
				continue
			}
			// Skip Homebrew-managed casks.
			if brewApps[strings.ToLower(e.Name())] {
				continue
			}
			full := filepath.Join(d, e.Name())
			// Skip Mac App Store apps (presence of _MASReceipt/receipt is authoritative).
			if _, err := os.Stat(filepath.Join(full, "Contents", "_MASReceipt", "receipt")); err == nil {
				continue
			}
			candidates = append(candidates, full)
		}
	}
	sort.Strings(candidates)

	apps := make([]state.UnmanagedApp, 0, len(candidates))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	client := &http.Client{Timeout: time.Duration(cfg.SparkleTimeoutS) * time.Second}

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
			meta := readPlistMeta(ctx, r, plistPath)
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
			u := state.UnmanagedApp{
				Name:         strings.TrimSuffix(base, ".app"),
				Path:         p,
				BundleID:     meta.BundleID,
				Version:      fallbackStr(meta.ShortVersion, meta.BuildVersion),
				HasSparkle:   hasSparkle,
				FeedURL:      meta.SUFeedURL,
				HomebrewCask: caskCatalog[strings.ToLower(base)],
			}

			if checkSparkle && meta.SUFeedURL != "" && u.Version != "" {
				if latest, ok := fetchSparkleLatest(ctx, client, meta.SUFeedURL); ok && latest != "" {
					u.Latest = latest
					if CompareSemver(u.Version, latest) < 0 {
						u.Outdated = true
					}
				}
			}

			mu.Lock()
			apps = append(apps, u)
			mu.Unlock()
		}(appPath)
	}
	wg.Wait()

	sort.Slice(apps, func(i, j int) bool {
		if apps[i].Outdated != apps[j].Outdated {
			return apps[i].Outdated
		}
		return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name)
	})
	return apps
}

type plistMeta struct {
	BundleID     string
	ShortVersion string
	BuildVersion string
	SUFeedURL    string
}

func readPlistMeta(ctx context.Context, r runner.Runner, path string) plistMeta {
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "plutil",
		Args:    []string{"-convert", "json", "-o", "-", path},
		Timeout: 5 * time.Second,
	})
	if res.ExitCode != 0 {
		return plistMeta{}
	}
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(res.Output), &raw); err != nil {
		return plistMeta{}
	}
	str := func(k string) string {
		if v, ok := raw[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	return plistMeta{
		BundleID:     str("CFBundleIdentifier"),
		ShortVersion: str("CFBundleShortVersionString"),
		BuildVersion: str("CFBundleVersion"),
		SUFeedURL:    str("SUFeedURL"),
	}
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

// loadHomebrewCaskAppMap maps lowercased "foo.app" -> canonical cask token
// (e.g. "iterm.app" -> "iterm2") offline via the cached Homebrew catalog.
func loadHomebrewCaskAppMap() map[string]string {
	out := make(map[string]string)
	cat := LoadBrew7Catalog()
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
		// Check optional target override in entry[2].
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
	Enclosure    sparkleEnclosure `xml:"enclosure"`
}

type sparkleEnclosure struct {
	URL          string `xml:"url,attr"`
	ShortVersion string `xml:"shortVersionString,attr"`
	Version      string `xml:"version,attr"`
}

// ParseSparkleFeed extracts the highest non-prerelease version from a Sparkle XML appcast.
func ParseSparkleFeed(xmlData []byte) string {
	var rss sparkleRSS
	if err := xml.Unmarshal(xmlData, &rss); err != nil {
		return ""
	}
	best := ""
	for _, item := range rss.Channel.Items {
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
		if v == "" {
			continue
		}
		low := strings.ToLower(v)
		isPre := false
		for _, tag := range []string{"beta", "alpha", "rc", "nightly", "daily", "dev", "canary", "snapshot", "preview"} {
			if strings.Contains(low, tag) {
				isPre = true
				break
			}
		}
		if isPre {
			continue
		}
		if best == "" || CompareSemver(best, v) < 0 {
			best = v
		}
	}
	return best
}

func fetchSparkleLatest(ctx context.Context, client *http.Client, feedURL string) (string, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("User-Agent", "macup/"+config.Version+" Sparkle")
	resp, err := client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return "", false
	}
	v := ParseSparkleFeed(body)
	return v, v != ""
}

func appsAuditStep(brew *BrewEnv) *engine.Step {
	return &engine.Step{
		ID:        "apps-audit",
		Name:      "Unmanaged /Applications & Sparkle check",
		ShortName: "Apps audit",
		Lane:      state.LaneSystem,
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if !sc.Config.AuditUnmanagedApps {
				sc.Note("Skipped (audit_unmanaged_apps = false)")
				sc.SetHeadline("skipped")
				return
			}
			sc.SetActivity("scanning /Applications & checking Sparkle feeds…")
			apps := ScanUnmanagedApps(ctx, sc.Runner, sc.Config, brew, sc.Config.CheckSparkleUpdates)
			sc.Shared.SetUnmanagedApps(apps)

			outdated := 0
			adoptable := 0
			for _, a := range apps {
				if a.HomebrewCask != "" {
					adoptable++
				}
				if a.Outdated {
					outdated++
					sc.Logf("   outdated app: %s %s -> %s", a.Name, a.Version, a.Latest)
					sc.AddSparkleUpdate(state.SparkleUpdate{
						AppName:      a.Name,
						BundleID:     a.BundleID,
						Current:      a.Version,
						Latest:       a.Latest,
						FeedURL:      a.FeedURL,
						HomebrewCask: a.HomebrewCask,
					})
				}
			}

			if outdated > 0 {
				sc.Warn(fmt.Sprintf("%s outside Brew/MAS have updates available", plural(outdated, "app", "apps")))
				if adoptable > 0 {
					sc.AddFix("macup adopt")
				}
				sc.AddFix("macup audit")
				sc.SetHeadline(fmt.Sprintf("%d outdated (%d unmanaged, %d adoptable)", outdated, len(apps), adoptable))
			} else {
				sc.OK(fmt.Sprintf("%d unmanaged apps scanned (%d adoptable via Homebrew)", len(apps), adoptable))
				if adoptable > 0 {
					sc.AddDetail(fmt.Sprintf("%d unmanaged apps have Homebrew casks — run 'macup adopt' to let macup update them automatically", adoptable))
				}
				sc.SetHeadline(fmt.Sprintf("%d unmanaged · %d adoptable", len(apps), adoptable))
			}
		},
	}
}
