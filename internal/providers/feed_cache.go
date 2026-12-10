package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

const feedCacheTTL = 60 * time.Minute

// FeedCacheEntry persists conditional HTTP validators and parsed latest version metadata
// for Sparkle appcasts and Electron update manifests.
type FeedCacheEntry struct {
	ETag            string    `json:"etag,omitempty"`
	LastModified    string    `json:"last_modified,omitempty"`
	Latest          string    `json:"latest,omitempty"`
	DownloadURL     string    `json:"download_url,omitempty"`
	ReleaseNotesURL string    `json:"release_notes_url,omitempty"`
	CheckedAt       time.Time `json:"checked_at"`
}

// FeedCache manages ~/.local/share/macup/cache/feeds.json safely across concurrent goroutines.
type FeedCache struct {
	mu      sync.Mutex
	path    string
	entries map[string]FeedCacheEntry
	dirty   bool
}

// LoadFeedCache reads feeds.json from cachePath (returning an empty cache if absent).
func LoadFeedCache(cachePath string) *FeedCache {
	fc := &FeedCache{
		path:    cachePath,
		entries: make(map[string]FeedCacheEntry),
	}
	if cachePath == "" {
		return fc
	}
	data, err := os.ReadFile(cachePath)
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
func (fc *FeedCache) GetFresh(url string, now time.Time, ttl time.Duration) (FeedCacheEntry, bool) {
	if fc == nil {
		return FeedCacheEntry{}, false
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	e, ok := fc.entries[url]
	if !ok || e.CheckedAt.IsZero() || e.Latest == "" {
		return FeedCacheEntry{}, false
	}
	if age := now.Sub(e.CheckedAt); age < 0 || age > ttl {
		return FeedCacheEntry{}, false
	}
	return e, true
}

// Get returns any stored entry for conditional ETag / Last-Modified headers.
func (fc *FeedCache) Get(url string) (FeedCacheEntry, bool) {
	if fc == nil {
		return FeedCacheEntry{}, false
	}
	fc.mu.Lock()
	defer fc.mu.Unlock()
	e, ok := fc.entries[url]
	return e, ok
}

// Put stores an updated entry and marks the cache dirty.
func (fc *FeedCache) Put(url string, e FeedCacheEntry) {
	if fc == nil || url == "" {
		return
	}
	fc.mu.Lock()
	fc.entries[url] = e
	fc.dirty = true
	fc.mu.Unlock()
}

// Save atomically persists feeds.json if modified, pruning entries older than 30 days.
func (fc *FeedCache) Save() error {
	if fc == nil || fc.path == "" {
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
	return state.WriteAtomic(fc.path, data, 0o600)
}

func feedCachePathForConfig(cfg *config.Config) string {
	if cfg == nil || strings.TrimSpace(cfg.StateDir) == "" {
		return ""
	}
	return filepath.Join(cfg.StateDir, "cache", "feeds.json")
}

// fetchCachedURL fetches url using FeedCache TTL + conditional If-None-Match / If-Modified-Since.
// parse extracts (latestVersion, downloadURL) from a 200 OK body.
func fetchCachedURL(
	ctx context.Context,
	client *http.Client,
	fc *FeedCache,
	url, userAgent string,
	maxBytes int64,
	parse func(body []byte) (latest, downloadURL string),
) (latest, downloadURL string, ok bool) {
	ver, dl, _, ok := fetchCachedFeedMeta(ctx, client, fc, url, userAgent, maxBytes, func(body []byte) (string, string, string) {
		v, d := parse(body)
		return v, d, ""
	})
	return ver, dl, ok
}

func fetchCachedFeedMeta(
	ctx context.Context,
	client *http.Client,
	fc *FeedCache,
	url, userAgent string,
	maxBytes int64,
	parse func(body []byte) (latest, downloadURL, releaseNotesURL string),
) (latest, downloadURL, releaseNotesURL string, ok bool) {
	now := time.Now()
	if e, fresh := fc.GetFresh(url, now, feedCacheTTL); fresh {
		return e.Latest, e.DownloadURL, e.ReleaseNotesURL, true
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", "", false
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	prev, hasPrev := fc.Get(url)
	if hasPrev {
		if prev.ETag != "" {
			req.Header.Set("If-None-Match", prev.ETag)
		}
		if prev.LastModified != "" {
			req.Header.Set("If-Modified-Since", prev.LastModified)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", "", "", false
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasPrev && prev.Latest != "" {
		prev.CheckedAt = now
		fc.Put(url, prev)
		return prev.Latest, prev.DownloadURL, prev.ReleaseNotesURL, true
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil || len(body) == 0 {
		return "", "", "", false
	}
	ver, dl, notesURL := parse(body)
	if ver == "" {
		return "", "", "", false
	}
	fc.Put(url, FeedCacheEntry{
		ETag:            strings.TrimSpace(resp.Header.Get("ETag")),
		LastModified:    strings.TrimSpace(resp.Header.Get("Last-Modified")),
		Latest:          ver,
		DownloadURL:     dl,
		ReleaseNotesURL: notesURL,
		CheckedAt:       now,
	})
	return ver, dl, notesURL, true
}
