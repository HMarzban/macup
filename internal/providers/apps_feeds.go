package providers

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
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
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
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

// Sparkle RSS appcast XML structures parsed via bounded manual dec.Token() streaming.
type sparkleLangText struct {
	Lang string
	Text string
}

type sparkleParsedItem struct {
	Title            string
	Link             string
	PubDate          string
	ShortVersion     string
	Version          string
	MinSysVer        string
	EnclosureURL     string
	EnclosureShort   string
	EnclosureVersion string
	Descriptions     []sparkleLangText
	NotesLinks       []sparkleLangText
}

func (it sparkleParsedItem) resolvedVersion() string {
	for _, cand := range []string{it.EnclosureShort, it.ShortVersion, it.EnclosureVersion, it.Version} {
		if v := strings.TrimSpace(cand); v != "" {
			return v
		}
	}
	return ""
}

func pickPreferredSparkleText(items []sparkleLangText) string {
	first := ""
	enMatch := ""
	for _, it := range items {
		t := strings.TrimSpace(it.Text)
		if t == "" {
			continue
		}
		if first == "" {
			first = t
		}
		lang := strings.ToLower(strings.TrimSpace(it.Lang))
		if lang == "" {
			return t
		}
		if enMatch == "" && (lang == "en" || strings.HasPrefix(lang, "en-") || strings.HasPrefix(lang, "en_")) {
			enMatch = t
		}
	}
	if enMatch != "" {
		return enMatch
	}
	return first
}

// parseSparkleItemsBounded streams Sparkle RSS XML with strict depth/token/item/byte bounds.
func parseSparkleItemsBounded(xmlData []byte) []sparkleParsedItem {
	const (
		maxDepth      = 32
		maxTokens     = 50_000
		maxItems      = 100
		maxLangs      = 16
		maxFieldBytes = 4 * 1024
		maxDescBytes  = 256 * 1024
	)
	dec := xml.NewDecoder(bytes.NewReader(xmlData))
	dec.Strict = true
	dec.Entity = xml.HTMLEntity

	var (
		items     []sparkleParsedItem
		cur       *sparkleParsedItem
		depth     int
		tokens    int
		inField   string
		fieldLang string
		fieldBuf  strings.Builder
		fieldCap  int
		itemDepth int
	)
	for {
		if tokens >= maxTokens {
			break
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		tokens++
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxDepth {
				return items
			}
			local := strings.ToLower(t.Name.Local)
			if cur == nil && local == "item" {
				if len(items) >= maxItems {
					return items
				}
				cur = &sparkleParsedItem{}
				itemDepth = depth
				continue
			}
			if cur == nil || depth != itemDepth+1 {
				continue
			}
			if local == "enclosure" {
				for _, a := range t.Attr {
					switch strings.ToLower(a.Name.Local) {
					case "url":
						if len(a.Value) <= maxFieldBytes {
							cur.EnclosureURL = a.Value
						}
					case "shortversionstring":
						if len(a.Value) <= maxFieldBytes {
							cur.EnclosureShort = a.Value
						}
					case "version":
						if len(a.Value) <= maxFieldBytes {
							cur.EnclosureVersion = a.Value
						}
					}
				}
				continue
			}
			switch local {
			case "title", "link", "pubdate", "shortversionstring", "version", "minimumsystemversion", "releasenoteslink":
				inField = local
				fieldCap = maxFieldBytes
				fieldLang = ""
				fieldBuf.Reset()
				for _, a := range t.Attr {
					if strings.ToLower(a.Name.Local) == "lang" {
						fieldLang = a.Value
					}
				}
			case "description":
				inField = local
				fieldCap = maxDescBytes
				fieldLang = ""
				fieldBuf.Reset()
				for _, a := range t.Attr {
					if strings.ToLower(a.Name.Local) == "lang" {
						fieldLang = a.Value
					}
				}
			}
		case xml.CharData:
			if cur != nil && inField != "" && fieldBuf.Len() < fieldCap {
				rem := fieldCap - fieldBuf.Len()
				if len(t) <= rem {
					_, _ = fieldBuf.Write(t)
				} else {
					_, _ = fieldBuf.Write(t[:rem])
				}
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			if cur != nil && inField == local && depth == itemDepth+1 {
				val := strings.TrimSpace(fieldBuf.String())
				switch inField {
				case "title":
					cur.Title = val
				case "link":
					cur.Link = val
				case "pubdate":
					cur.PubDate = val
				case "shortversionstring":
					cur.ShortVersion = val
				case "version":
					cur.Version = val
				case "minimumsystemversion":
					cur.MinSysVer = val
				case "description":
					if len(cur.Descriptions) < maxLangs && val != "" {
						cur.Descriptions = append(cur.Descriptions, sparkleLangText{Lang: fieldLang, Text: val})
					}
				case "releasenoteslink":
					if len(cur.NotesLinks) < maxLangs && val != "" {
						cur.NotesLinks = append(cur.NotesLinks, sparkleLangText{Lang: fieldLang, Text: val})
					}
				}
				inField = ""
				fieldBuf.Reset()
			}
			if cur != nil && local == "item" && depth == itemDepth {
				items = append(items, *cur)
				cur = nil
				itemDepth = 0
			}
			if depth > 0 {
				depth--
			}
		}
	}
	return items
}

// ParseSparkleFeed extracts the highest non-prerelease version from a Sparkle XML appcast.
func ParseSparkleFeed(xmlData []byte) string {
	ver, _ := ParseSparkleFeedDetails(xmlData, "")
	return ver
}

// ParseSparkleFeedDetails extracts the highest compatible non-prerelease version and enclosure download URL,
// honoring sparkle:minimumSystemVersion when macosVer is non-empty.
func ParseSparkleFeedDetails(xmlData []byte, macosVer string) (version, downloadURL string) {
	version, downloadURL, _ = parseSparkleFeedMeta(xmlData, macosVer)
	return version, downloadURL
}

func parseSparkleFeedMeta(xmlData []byte, macosVer string) (version, downloadURL, releaseNotesURL string) {
	for _, item := range parseSparkleItemsBounded(xmlData) {
		if macosVer != "" && strings.TrimSpace(item.MinSysVer) != "" {
			if CompareSemver(macosVer, strings.TrimSpace(item.MinSysVer)) < 0 {
				continue
			}
		}
		v := item.resolvedVersion()
		if v == "" || isPrereleaseVersion(v) {
			continue
		}
		if version == "" || CompareSemver(version, v) < 0 {
			version = v
			downloadURL = ""
			if safeDL, ok := state.ValidatePublicHTTPSURL(item.EnclosureURL); ok {
				downloadURL = safeDL
			}
			releaseNotesURL = ""
			if cand := pickPreferredSparkleText(item.NotesLinks); cand != "" {
				if safeNotes, ok := state.ValidatePublicHTTPSURL(cand); ok {
					releaseNotesURL = safeNotes
				}
			}
		}
	}
	return version, downloadURL, releaseNotesURL
}

func fetchSparkleLatestCached(ctx context.Context, client *http.Client, fc *FeedCache, feedURL, macosVer string) (string, string, string, bool) {
	ua := "macup/" + config.Version + " Sparkle"
	return fetchCachedFeedMeta(ctx, client, fc, feedURL, ua, 2*1024*1024, func(body []byte) (string, string, string) {
		return parseSparkleFeedMeta(body, macosVer)
	})
}
