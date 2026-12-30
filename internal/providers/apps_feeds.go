package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const feedCacheTTL = 60 * time.Minute

// FeedCacheEntry persists conditional HTTP validators and parsed latest version metadata
// for Sparkle appcasts and Electron update manifests.
type FeedCacheEntry struct {
	ETag            string    `json:"etag,omitempty"`
	LastModified    string    `json:"last_modified,omitempty"`
	Latest          string    `json:"latest,omitempty"`
	Build           string    `json:"build,omitempty"`
	DownloadURL     string    `json:"download_url,omitempty"`
	ReleaseNotesURL string    `json:"release_notes_url,omitempty"`
	CheckedAt       time.Time `json:"checked_at"`
}

// FeedCache manages ~/.local/share/macup/cache/feeds.json safely across concurrent goroutines
// (load-once / save-once across 8 concurrent app-audit workers, root-confined safe I/O).
type FeedCache struct {
	mu       sync.Mutex
	path     string
	readOnly bool
	entries  map[string]FeedCacheEntry
	dirty    bool
}

// LoadFeedCache reads feeds.json safely via state.ReadSafeFile (returning an empty cache if absent).
func LoadFeedCache(cachePath string) *FeedCache {
	fc := &FeedCache{
		path:    cachePath,
		entries: make(map[string]FeedCacheEntry),
	}
	if cachePath == "" {
		return fc
	}
	data, err := state.ReadSafeFile(filepath.Dir(cachePath), filepath.Base(cachePath), 4*1024*1024)
	if err != nil {
		return fc
	}
	var parsed map[string]FeedCacheEntry
	if json.Unmarshal(data, &parsed) == nil && parsed != nil {
		fc.entries = parsed
	}
	return fc
}

// GetFresh returns a cached entry if it is newer than ttl.
func (fc *FeedCache) GetFresh(rawURL string, now time.Time, ttl time.Duration) (FeedCacheEntry, bool) {
	if fc == nil {
		return FeedCacheEntry{}, false
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	e, ok := fc.entries[rawURL]
	if !ok || e.CheckedAt.IsZero() || e.Latest == "" {
		return FeedCacheEntry{}, false
	}
	if age := now.Sub(e.CheckedAt); age < 0 || age > ttl {
		return FeedCacheEntry{}, false
	}
	return e, true
}

// Get returns any stored entry for conditional ETag / Last-Modified headers.
func (fc *FeedCache) Get(rawURL string) (FeedCacheEntry, bool) {
	if fc == nil {
		return FeedCacheEntry{}, false
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	e, ok := fc.entries[rawURL]
	return e, ok
}

// Put stores an updated entry and marks the cache dirty.
func (fc *FeedCache) Put(rawURL string, e FeedCacheEntry) {
	if fc == nil || rawURL == "" {
		return
	}
	fc.mu.Lock()
	fc.entries[rawURL] = e
	fc.dirty = true
	fc.mu.Unlock()
}

// Save atomically persists feeds.json via state.WriteSafeAtomic (0600), pruning entries older than 30 days.
func (fc *FeedCache) Save() error {
	if fc == nil || fc.readOnly || fc.path == "" {
		return nil
	}
	fc.mu.Lock()
	if !fc.dirty {
		fc.mu.Unlock()
		return nil
	}
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	clean := make(map[string]FeedCacheEntry, len(fc.entries))
	for k, v := range fc.entries {
		if !v.CheckedAt.IsZero() && v.CheckedAt.After(cutoff) {
			clean[k] = v
		}
	}
	fc.dirty = false
	fc.mu.Unlock()

	data, err := json.MarshalIndent(clean, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return state.WriteSafeAtomic(filepath.Dir(fc.path), filepath.Base(fc.path), data, 0o600)
}

func feedCachePathForConfig(cfg *config.Config) string {
	if cfg == nil || strings.TrimSpace(cfg.StateDir) == "" {
		return ""
	}
	return filepath.Join(cfg.StateDir, "cache", "feeds.json")
}

// feedRelease is the newest usable release an update feed offers. Build is
// Sparkle's sparkle:version, comparable with CFBundleVersion.
type feedRelease struct {
	Version, Build, DownloadURL, NotesURL string
}

func (e FeedCacheEntry) release() feedRelease {
	return feedRelease{Version: e.Latest, Build: e.Build, DownloadURL: e.DownloadURL, NotesURL: e.ReleaseNotesURL}
}

func fetchCachedFeedMeta(
	ctx context.Context,
	feeds *runner.FeedClient,
	fc *FeedCache,
	rawURL string,
	maxWireBytes, maxDecodedBytes int64,
	parse func(body []byte) feedRelease,
) (rel feedRelease, ok, failed bool) {
	now := feeds.Now()
	if e, fresh := fc.GetFresh(rawURL, now, feedCacheTTL); fresh {
		return e.release(), true, false
	}

	req := runner.BoundedGetRequest{
		URL:             rawURL,
		MaxWireBytes:    maxWireBytes,
		MaxDecodedBytes: maxDecodedBytes,
	}
	prev, hasPrev := fc.Get(rawURL)
	if hasPrev {
		req.IfNoneMatch = prev.ETag
		req.IfModifiedSince = prev.LastModified
	}

	// A failed lookup keeps the last known release; CheckedAt stays old so the
	// next run asks again.
	stale := func() (feedRelease, bool, bool) {
		return prev.release(), hasPrev && prev.Latest != "", true
	}
	resp, err := feeds.GetBounded(ctx, req)
	if err != nil {
		return stale()
	}
	if resp.NotModified && hasPrev && prev.Latest != "" {
		prev.CheckedAt = now
		fc.Put(rawURL, prev)
		return prev.release(), true, false
	}
	if len(resp.Body) == 0 {
		return stale()
	}
	rel = parse(resp.Body)
	if rel.Version == "" {
		return stale()
	}
	fc.Put(rawURL, FeedCacheEntry{
		ETag:            resp.ETag,
		LastModified:    resp.LastModified,
		Latest:          rel.Version,
		Build:           rel.Build,
		DownloadURL:     rel.DownloadURL,
		ReleaseNotesURL: rel.NotesURL,
		CheckedAt:       now,
	})
	return rel, true, false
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
	feeds *runner.FeedClient,
	noRedirectClient *http.Client,
	fc *FeedCache,
	eu electronUpdateConfig,
	allowPrerelease bool,
) (latest, downloadURL string, ok, failed bool) {
	ua := "macup/" + config.Version
	if eu.Provider == "github" {
		if !IsValidSlug(eu.Owner) || !IsValidSlug(eu.Repo) {
			return "", "", false, false
		}
		relURL := fmt.Sprintf("https://github.com/%s/%s/releases/latest", eu.Owner, eu.Repo)
		now := feeds.Now()
		if e, fresh := fc.GetFresh(relURL, now, feedCacheTTL); fresh {
			return e.Latest, e.DownloadURL, true, false
		}
		stale := func() (string, string, bool, bool) {
			e, had := fc.Get(relURL)
			return e.Latest, e.DownloadURL, had && e.Latest != "", true
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, relURL, nil)
		if err != nil {
			return "", "", false, false
		}
		req.Header.Set("User-Agent", ua)
		resp, err := noRedirectClient.Do(req)
		if err != nil {
			return stale()
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			return stale()
		}
		loc := strings.TrimSpace(resp.Header.Get("Location"))
		tag := extractGitHubTagFromLocation(loc)
		if tag == "" || (!allowPrerelease && isPrereleaseVersion(tag)) {
			return "", "", false, false
		}
		safeLoc := ""
		if parsedLoc, lerr := state.ValidateExternalURL(loc, false); lerr == nil && strings.EqualFold(parsedLoc.Hostname(), "github.com") {
			safeLoc = parsedLoc.String()
		}
		ver := releaseTagVersion(tag, eu.Repo)
		if ver == "" {
			return "", "", false, false
		}
		fc.Put(relURL, FeedCacheEntry{Latest: ver, DownloadURL: safeLoc, CheckedAt: now})
		return ver, safeLoc, true, false
	}

	if eu.Provider == "generic" {
		parsedBase, verr := state.ValidateExternalURL(eu.URL, false)
		if verr != nil {
			return "", "", false, false
		}
		fileName := "latest-mac.yml"
		if eu.Channel != "" && eu.Channel != "latest" {
			if !IsValidSlug(eu.Channel) {
				return "", "", false, false
			}
			fileName = eu.Channel + "-mac.yml"
		}
		ymlURL := strings.TrimRight(parsedBase.String(), "/") + "/" + fileName
		rel, ok, failed := fetchCachedFeedMeta(ctx, feeds, fc, ymlURL, 256*1024, 256*1024, func(body []byte) feedRelease {
			v := ParseElectronLatestMacYML(string(body))
			if v == "" || (!allowPrerelease && isPrereleaseVersion(v)) {
				return feedRelease{}
			}
			return feedRelease{Version: v, DownloadURL: ymlURL}
		})
		return rel.Version, rel.DownloadURL, ok, failed
	}
	return "", "", false, false
}

func extractGitHubTagFromLocation(loc string) string {
	idx := strings.Index(loc, "/releases/tag/")
	if idx < 0 {
		return ""
	}
	tag := loc[idx+len("/releases/tag/"):]
	if q := strings.IndexAny(tag, "?#"); q >= 0 {
		tag = tag[:q]
	}
	return strings.TrimSpace(strings.TrimSuffix(tag, "/"))
}

// releaseTagVersion reads the version out of a release tag such as
// "desktop-v2.1.0" or "@acme/app@2.1.0". "" means the tag names no version of
// this app, so the app was not checked.
func releaseTagVersion(tag, repo string) string {
	if dec, err := url.PathUnescape(tag); err == nil {
		tag = dec
	}
	if _, name, scoped := strings.Cut(tag, "/"); scoped && strings.HasPrefix(tag, "@") {
		tag = name
	}
	ver := normalizeReleaseTag(tag, repo, repo)
	if _, ok := parseVerNums(ver); !ok {
		return ""
	}
	return ver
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
	MaxSysVer        string
	Channel          string // empty for the default, stable channel
	ForeignOnly      bool   // every enclosure is for another operating system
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

// runsOn reports whether the item supports macosVer; an unknown version matches.
func (it sparkleParsedItem) runsOn(macosVer string) bool {
	if macosVer == "" {
		return true
	}
	if it.MinSysVer != "" && CompareSemver(macosVer, it.MinSysVer) < 0 {
		return false
	}
	return it.MaxSysVer == "" || CompareSemver(macosVer, it.MaxSysVer) <= 0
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

func applySparkleEnclosureAttrs(cur *sparkleParsedItem, attrs []xml.Attr, maxFieldBytes int) {
	for _, a := range attrs {
		if strings.EqualFold(a.Name.Local, "os") && !strings.EqualFold(a.Value, "macos") && !strings.EqualFold(a.Value, "osx") {
			cur.ForeignOnly = cur.EnclosureURL == ""
			return
		}
	}
	cur.ForeignOnly = false
	for _, a := range attrs {
		if len(a.Value) > maxFieldBytes {
			continue
		}
		switch strings.ToLower(a.Name.Local) {
		case "url":
			cur.EnclosureURL = a.Value
		case "shortversionstring":
			cur.EnclosureShort = a.Value
		case "version":
			cur.EnclosureVersion = a.Value
		}
	}
}

func sparkleLangAttr(attrs []xml.Attr) string {
	for _, a := range attrs {
		if strings.ToLower(a.Name.Local) == "lang" {
			return a.Value
		}
	}
	return ""
}

// parseSparkleItemsBounded streams Sparkle RSS XML with strict depth/token/byte
// bounds. Every item is read: many feeds append, so the newest comes last.
func parseSparkleItemsBounded(xmlData []byte) []sparkleParsedItem {
	const (
		maxDepth      = 32
		maxTokens     = 2_000_000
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
				cur = &sparkleParsedItem{}
				itemDepth = depth
				continue
			}
			if cur == nil || depth != itemDepth+1 {
				continue
			}
			if local == "enclosure" {
				applySparkleEnclosureAttrs(cur, t.Attr, maxFieldBytes)
				continue
			}
			switch local {
			case "title", "link", "pubdate", "shortversionstring", "version", "minimumsystemversion", "maximumsystemversion", "channel", "releasenoteslink":
				inField, fieldCap = local, maxFieldBytes
				fieldLang = sparkleLangAttr(t.Attr)
				fieldBuf.Reset()
			case "description":
				inField, fieldCap = local, maxDescBytes
				fieldLang = sparkleLangAttr(t.Attr)
				fieldBuf.Reset()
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
				case "maximumsystemversion":
					cur.MaxSysVer = val
				case "channel":
					cur.Channel = val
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

// newerThan orders releases the way Sparkle does: by build number when both
// have one.
func (r feedRelease) newerThan(o feedRelease) bool {
	if r.Build != "" && o.Build != "" {
		return CompareSemver(r.Build, o.Build) > 0
	}
	return CompareSemver(r.Version, o.Version) > 0
}

func parseSparkleRelease(xmlData []byte, macosVer string) feedRelease {
	var best feedRelease
	for _, item := range parseSparkleItemsBounded(xmlData) {
		if item.Channel != "" || item.ForeignOnly || !item.runsOn(macosVer) {
			continue
		}
		v := item.resolvedVersion()
		if v == "" || isPrereleaseVersion(v) {
			continue
		}
		rel := feedRelease{Version: v, Build: strings.TrimSpace(fallbackStr(item.EnclosureVersion, item.Version))}
		if best.Version != "" && !rel.newerThan(best) {
			continue
		}
		if safeDL, ok := state.ValidatePublicHTTPSURL(item.EnclosureURL); ok {
			rel.DownloadURL = safeDL
		}
		if cand := pickPreferredSparkleText(item.NotesLinks); cand != "" {
			if safeNotes, ok := state.ValidatePublicHTTPSURL(cand); ok {
				rel.NotesURL = safeNotes
			}
		}
		best = rel
	}
	return best
}

func parseSparkleFeedMeta(xmlData []byte, macosVer string) (version, downloadURL, releaseNotesURL string) {
	rel := parseSparkleRelease(xmlData, macosVer)
	return rel.Version, rel.DownloadURL, rel.NotesURL
}

// Appcasts with full release history and inline notes run to several MiB.
const (
	sparkleMaxWireBytes = 8 << 20
	sparkleMaxBytes     = 16 << 20
)

func fetchSparkleLatestCached(ctx context.Context, feeds *runner.FeedClient, fc *FeedCache, feedURL, macosVer string) (feedRelease, bool, bool) {
	return fetchCachedFeedMeta(ctx, feeds, fc, feedURL, sparkleMaxWireBytes, sparkleMaxBytes, func(body []byte) feedRelease {
		return parseSparkleRelease(body, macosVer)
	})
}

// sparkleUpdate compares an installed app with a release as Sparkle would and
// returns the version to show.
func sparkleUpdate(installed, installedBuild string, rel feedRelease) (latest string, outdated bool) {
	if rel.Build == "" || installedBuild == "" {
		return rel.Version, CompareSemver(installed, rel.Version) < 0
	}
	if CompareSemver(installedBuild, rel.Build) >= 0 {
		return installed, false
	}
	if rel.Version == rel.Build || CompareSemver(rel.Version, installed) == 0 {
		return fmt.Sprintf("%s (%s)", installed, rel.Build), true
	}
	return rel.Version, true
}
