package providers

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
)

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
