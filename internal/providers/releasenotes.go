package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

const (
	notesCacheTTL      = 24 * time.Hour
	notesCachePruneAge = 7 * 24 * time.Hour
	notesCacheMaxItems = 100
	notesCacheMaxBytes = 2 * 1024 * 1024
	notesMaxEntries    = 5
	notesAtomMaxWire   = 512 * 1024
	notesAtomMaxDec    = 1 * 1024 * 1024
	notesHTMLMaxWire   = 256 * 1024
	notesHTMLMaxDec    = 256 * 1024
	notesHTTPTimeout   = 8 * time.Second
)

var (
	notesClientFactory = func() *http.Client { return newSafeExternalHTTPClient(notesHTTPTimeout, true) }
	notesNowFunc       = time.Now
	notesGitHubBaseURL = "https://github.com"
	notesCacheMu       sync.Mutex
)

var githubReservedOwners = map[string]bool{
	"homebrew": true, "sponsors": true, "orgs": true, "topics": true,
	"collections": true, "explore": true, "marketplace": true, "features": true,
	"pricing": true, "enterprise": true, "about": true, "security": true,
	"settings": true, "notifications": true, "login": true, "signup": true,
	"apps": true, "users": true, "search": true, "trending": true,
	"events": true, "gist": true, "issues": true, "pulls": true,
	"codespaces": true, "discussions": true, "advisories": true,
}

var githubReservedRepos = map[string]bool{
	".github": true, "repositories": true, "packages": true,
	"stars": true, "followers": true, "following": true, "releases": true,
}

// HasReleaseNotesTarget is a pure O(1) in-memory check (zero filesystem or network I/O)
// used by the TUI footer to show `n notes` only when a release-note target is resolvable.
func HasReleaseNotesTarget(req state.ReleaseNoteRequest) bool {
	switch strings.ToLower(strings.TrimSpace(req.Kind)) {
	case "formula", "cask":
		return IsValidBrewToken(req.Name)
	case "app":
		return req.ReleaseNotesURL != "" || req.FeedURL != "" || req.DownloadURL != "" ||
			req.HomebrewCask != "" || req.HomepageURL != "" || req.AppPath != ""
	default:
		return req.HomepageURL != "" || req.ReleaseNotesURL != ""
	}
}

// ExtractGitHubRepo validates and extracts (owner, repo) from GitHub URLs,
// rejecting non-GitHub hosts, github.io pages, reserved orgs/paths, Ruby interpolations, and traversal.
func ExtractGitHubRepo(rawURL string) (owner, repo string, ok bool) {
	s := strings.TrimSpace(rawURL)
	if s == "" || strings.Contains(s, "#{") || strings.ContainsAny(s, "{} \t\r\n\\") {
		return "", "", false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil {
		return "", "", false
	}
	if !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http") {
		return "", "", false
	}
	if p := u.Port(); p != "" && p != "443" && p != "80" {
		return "", "", false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host != "github.com" && host != "www.github.com" && host != "raw.githubusercontent.com" {
		return "", "", false
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 2 {
		return "", "", false
	}
	owner = strings.TrimSpace(segs[0])
	repo = strings.TrimSuffix(strings.TrimSpace(segs[1]), ".git")
	if owner == "" || repo == "" || len(owner) > 100 || len(repo) > 100 {
		return "", "", false
	}
	if strings.HasPrefix(owner, "-") || strings.HasPrefix(owner, ".") || strings.HasPrefix(repo, "-") {
		return "", "", false
	}
	if !IsValidSlug(owner) || !IsValidSlug(repo) {
		return "", "", false
	}
	if githubReservedOwners[strings.ToLower(owner)] || githubReservedRepos[strings.ToLower(repo)] {
		return "", "", false
	}
	return owner, repo, true
}

func resolveReleaseGitHubRepo(req state.ReleaseNoteRequest, cat *Brew7Catalog) (owner, repo, homepage string) {
	tryURLs := func(urls ...string) (string, string, bool) {
		for _, raw := range urls {
			if o, r, ok := ExtractGitHubRepo(raw); ok {
				return o, r, true
			}
		}
		return "", "", false
	}
	safeHome := func(cands ...string) string {
		for _, c := range cands {
			if u, ok := state.ValidatePublicHTTPSURL(c); ok {
				return u
			}
		}
		return ""
	}
	short := normalizeBrewFormulaName(req.Name)

	switch strings.ToLower(strings.TrimSpace(req.Kind)) {
	case "formula":
		var meta Brew7FormulaMeta
		if cat != nil {
			if m, ok := cat.Formulae[req.Name]; ok {
				meta = m
			} else if m, ok := cat.Formulae[short]; ok {
				meta = m
			}
		}
		homepage = safeHome(meta.Homepage, req.HomepageURL)
		if o, r, ok := tryURLs(meta.StableURL, meta.Homepage, req.HomepageURL, meta.HeadURL); ok {
			return o, r, homepage
		}
	case "cask":
		var meta Brew7CaskMeta
		if cat != nil {
			if m, ok := cat.Casks[req.Name]; ok {
				meta = m
			} else if m, ok := cat.Casks[short]; ok {
				meta = m
			}
		}
		homepage = safeHome(meta.Homepage, req.HomepageURL)
		if o, r, ok := tryURLs(meta.DownloadURL, req.DownloadURL, meta.Homepage, req.HomepageURL); ok {
			return o, r, homepage
		}
		if o, r, ok := extractRepoFromAppBundle(req.AppPath); ok {
			return o, r, homepage
		}
	case "app":
		if o, r, ok := extractRepoFromAppBundle(req.AppPath); ok {
			homepage = safeHome(req.HomepageURL)
			return o, r, homepage
		}
		var caskDL, caskHome string
		if req.HomebrewCask != "" && cat != nil {
			if m, ok := cat.Casks[req.HomebrewCask]; ok {
				caskDL, caskHome = m.DownloadURL, m.Homepage
			}
		}
		homepage = safeHome(req.HomepageURL, caskHome)
		if o, r, ok := tryURLs(req.DownloadURL, req.FeedURL, caskDL, caskHome, req.HomepageURL); ok {
			return o, r, homepage
		}
	default:
		homepage = safeHome(req.HomepageURL)
		if o, r, ok := tryURLs(req.DownloadURL, req.HomepageURL); ok {
			return o, r, homepage
		}
	}
	return "", "", homepage
}

func extractRepoFromAppBundle(appPath string) (string, string, bool) {
	p := strings.TrimSpace(appPath)
	home, _ := os.UserHomeDir()
	if p == "" || !filepath.IsAbs(p) || !strings.HasSuffix(strings.ToLower(p), ".app") || automate.IsTCCProtectedPath(p, home) {
		return "", "", false
	}
	if st, err := os.Lstat(p); err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return "", "", false
	}
	eu, ok := readElectronUpdateConfig(filepath.Join(p, "Contents", "Resources", "app-update.yml"))
	if !ok || eu.Provider != "github" {
		return "", "", false
	}
	if !IsValidSlug(eu.Owner) || !IsValidSlug(eu.Repo) || githubReservedOwners[strings.ToLower(eu.Owner)] {
		return "", "", false
	}
	return eu.Owner, eu.Repo, true
}

// FetchReleaseNotes resolves on-demand pre-update release notes across Sparkle (Source A),
// GitHub releases.atom (Source B), and graceful HTTPS fallback (Source D).
func FetchReleaseNotes(ctx context.Context, cfg *config.Config, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
	if err := ctx.Err(); err != nil {
		return state.ReleaseNoteResult{Status: state.NotesStatusError, Err: err.Error()}
	}

	stateDir := resolveStateDir(nil, cfg)
	cat := LoadBrew7Catalog()
	client := notesClientFactory()
	defer client.CloseIdleConnections()

	// Source A: Sparkle release notes link or on-demand appcast inline description.
	sparkleOffline := false
	if req.ReleaseNotesURL != "" || req.FeedURL != "" {
		if res, ok := fetchSparkleReleaseNotes(ctx, client, stateDir, req); ok {
			if res.Status == state.NotesStatusOK {
				return res
			}
			if res.Status == state.NotesStatusOffline {
				sparkleOffline = true
			}
		}
		if ctx.Err() != nil {
			return state.ReleaseNoteResult{Status: state.NotesStatusError, Err: ctx.Err().Error()}
		}
	}

	// Source B: GitHub releases.atom (zero 60 req/hr REST API rate limit).
	owner, repo, homepage := resolveReleaseGitHubRepo(req, cat)
	if owner != "" && repo != "" {
		res := fetchGitHubAtomReleaseNotes(ctx, client, stateDir, owner, repo, req, homepage)
		if res.Status == state.NotesStatusOK || res.Status == state.NotesStatusOffline {
			return res
		}
		if ctx.Err() != nil {
			return state.ReleaseNoteResult{Status: state.NotesStatusError, Err: ctx.Err().Error()}
		}
		if homepage == "" {
			homepage = fmt.Sprintf("https://github.com/%s/%s/releases", owner, repo)
		}
	}

	// Source D: Graceful fallback link.
	changelogURL := ""
	for _, cand := range []string{
		func() string {
			if owner != "" && repo != "" {
				return fmt.Sprintf("https://github.com/%s/%s/releases", owner, repo)
			}
			return ""
		}(),
		req.ReleaseNotesURL,
		homepage,
	} {
		if safe, ok := state.ValidatePublicHTTPSURL(cand); ok {
			changelogURL = safe
			break
		}
	}
	if sparkleOffline {
		return state.ReleaseNoteResult{
			Status:         state.NotesStatusOffline,
			Source:         state.NotesSourceFallbackLink,
			SourceLabel:    "Sparkle Release Notes",
			Repo:           joinOwnerRepo(owner, repo),
			HomepageURL:    homepage,
			ChangelogURL:   changelogURL,
			FallbackReason: "Unable to reach release notes feed (offline or network timeout).",
		}
	}
	reason := "No structured changelog feed published for this package."
	if owner != "" && repo != "" {
		reason = fmt.Sprintf("No matching release tag found in %s/%s releases feed.", owner, repo)
	}
	return state.ReleaseNoteResult{
		Status:         state.NotesStatusFallback,
		Source:         state.NotesSourceFallbackLink,
		SourceLabel:    "Upstream Homepage",
		Repo:           joinOwnerRepo(owner, repo),
		HomepageURL:    homepage,
		ChangelogURL:   changelogURL,
		FallbackReason: reason,
	}
}

func joinOwnerRepo(owner, repo string) string {
	if owner == "" || repo == "" {
		return ""
	}
	return owner + "/" + repo
}

func fetchSparkleReleaseNotes(ctx context.Context, client *http.Client, stateDir string, req state.ReleaseNoteRequest) (state.ReleaseNoteResult, bool) {
	var offlineRes *state.ReleaseNoteResult
	if safeLink, ok := state.ValidatePublicHTTPSURL(req.ReleaseNotesURL); ok {
		if res, ok := fetchSparkleNotesLink(ctx, client, stateDir, safeLink, req); ok {
			if res.Status == state.NotesStatusOK {
				return res, true
			}
			if res.Status == state.NotesStatusOffline {
				r := res
				offlineRes = &r
			}
		}
	}
	safeFeed, ok := state.ValidatePublicHTTPSURL(req.FeedURL)
	if !ok {
		if offlineRes != nil {
			return *offlineRes, true
		}
		return state.ReleaseNoteResult{}, false
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, safeFeed, nil)
	if err != nil {
		if offlineRes != nil {
			return *offlineRes, true
		}
		return state.ReleaseNoteResult{}, false
	}
	httpReq.Header.Set("User-Agent", "macup/"+config.Version+" Sparkle")
	httpReq.Header.Set("Accept-Encoding", "gzip")
	resp, err := client.Do(httpReq)
	if err != nil {
		if ctx.Err() == nil {
			return state.ReleaseNoteResult{Status: state.NotesStatusOffline}, true
		}
		return state.ReleaseNoteResult{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return state.ReleaseNoteResult{}, false
	}
	body, _, rErr := readBoundedHTTPBody(resp, notesAtomMaxWire, notesAtomMaxDec, false)
	if rErr != nil {
		return state.ReleaseNoteResult{}, false
	}

	items := parseSparkleItemsBounded(body)
	var entries []state.ReleaseEntry
	var fallbackLink string
	for _, it := range items {
		ver := it.resolvedVersion()
		if ver == "" || (!isPrereleaseVersion(req.NewVersion) && isPrereleaseVersion(ver)) {
			continue
		}
		versionless := req.NewVersion == "" || strings.EqualFold(req.NewVersion, "latest")
		if !versionless {
			if req.OldVersion != "" {
				if CompareSemver(ver, req.OldVersion) <= 0 || CompareSemver(ver, req.NewVersion) > 0 {
					continue
				}
			} else if CompareSemver(ver, req.NewVersion) != 0 {
				continue
			}
		}
		if fallbackLink == "" {
			if link := pickPreferredSparkleText(it.NotesLinks); link != "" {
				if safe, ok := state.ValidatePublicHTTPSURL(link); ok {
					fallbackLink = safe
				}
			}
		}
		if desc := pickPreferredSparkleText(it.Descriptions); desc != "" {
			plain, _ := HTMLToPlainText(desc, false)
			if plain != "" {
				entries = append(entries, state.ReleaseEntry{
					Tag:   ver,
					Title: fallbackStr(state.SanitizeSingleLine(it.Title), ver),
					URL:   fallbackLink,
					Body:  plain,
				})
			}
		}
		if len(entries) >= notesMaxEntries {
			break
		}
	}
	if len(entries) > 0 {
		return state.ReleaseNoteResult{
			Status:       state.NotesStatusOK,
			Source:       state.NotesSourceSparkleInline,
			SourceLabel:  "Sparkle Appcast",
			Entries:      entries,
			TotalMatched: len(entries),
			ChangelogURL: fallbackStr(fallbackLink, safeFeed),
		}, true
	}
	if fallbackLink != "" {
		return fetchSparkleNotesLink(ctx, client, stateDir, fallbackLink, req)
	}
	return state.ReleaseNoteResult{}, false
}

func fetchSparkleNotesLink(ctx context.Context, client *http.Client, stateDir, safeURL string, req state.ReleaseNoteRequest) (state.ReleaseNoteResult, bool) {
	sum := sha256.Sum256([]byte(safeURL))
	cacheKey := "sparkle:" + hex.EncodeToString(sum[:8])
	now := notesNowFunc()

	cached, hasCached := loadNotesCacheEntry(stateDir, cacheKey)
	if hasCached && now.Sub(cached.FetchedAt) < notesCacheTTL && len(cached.Entries) > 0 {
		return state.ReleaseNoteResult{
			Status:       state.NotesStatusOK,
			Source:       state.NotesSourceSparkleLink,
			SourceLabel:  "Sparkle Release Notes",
			Entries:      cached.Entries,
			TotalMatched: len(cached.Entries),
			ChangelogURL: safeURL,
			FromCache:    true,
		}, true
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, safeURL, nil)
	if err != nil {
		return state.ReleaseNoteResult{}, false
	}
	httpReq.Header.Set("User-Agent", "macup/"+config.Version)
	httpReq.Header.Set("Accept-Encoding", "identity")
	if hasCached && cached.ETag != "" && len(cached.Entries) > 0 {
		httpReq.Header.Set("If-None-Match", cached.ETag)
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		if hasCached && len(cached.Entries) > 0 {
			return state.ReleaseNoteResult{
				Status:       state.NotesStatusOK,
				Source:       state.NotesSourceSparkleLink,
				SourceLabel:  "Sparkle Release Notes",
				Entries:      cached.Entries,
				TotalMatched: len(cached.Entries),
				ChangelogURL: safeURL,
				FromCache:    true,
				StaleOffline: true,
			}, true
		}
		if ctx.Err() == nil {
			return state.ReleaseNoteResult{Status: state.NotesStatusOffline}, true
		}
		return state.ReleaseNoteResult{}, false
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasCached && len(cached.Entries) > 0 {
		cached.FetchedAt = now
		if ctx.Err() == nil {
			saveNotesCacheEntry(stateDir, cacheKey, cached, now)
		}
		return state.ReleaseNoteResult{
			Status:       state.NotesStatusOK,
			Source:       state.NotesSourceSparkleLink,
			SourceLabel:  "Sparkle Release Notes",
			Entries:      cached.Entries,
			TotalMatched: len(cached.Entries),
			ChangelogURL: safeURL,
			FromCache:    true,
		}, true
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return state.ReleaseNoteResult{}, false
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if ct != "" && !strings.Contains(ct, "text/") && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		return state.ReleaseNoteResult{}, false
	}
	body, trunc, rErr := readBoundedHTTPBody(resp, notesHTMLMaxWire, notesHTMLMaxDec, true)
	if rErr != nil || len(body) == 0 {
		return state.ReleaseNoteResult{}, false
	}
	forcePlain := strings.Contains(ct, "text/plain") || strings.Contains(ct, "markdown")
	plain, textTrunc := HTMLToPlainText(string(body), forcePlain)
	if plain == "" {
		return state.ReleaseNoteResult{}, false
	}
	entries := []state.ReleaseEntry{{
		Tag:   fallbackStr(req.NewVersion, "latest"),
		Title: fallbackStr(req.DisplayName, req.Name),
		URL:   safeURL,
		Body:  plain,
	}}
	if ctx.Err() == nil {
		saveNotesCacheEntry(stateDir, cacheKey, notesCacheEntry{
			ETag:      strings.TrimSpace(resp.Header.Get("ETag")),
			FetchedAt: now,
			Entries:   entries,
		}, now)
	}
	return state.ReleaseNoteResult{
		Status:       state.NotesStatusOK,
		Source:       state.NotesSourceSparkleLink,
		SourceLabel:  "Sparkle Release Notes",
		Entries:      entries,
		TotalMatched: 1,
		Truncated:    trunc || textTrunc,
		ChangelogURL: safeURL,
	}, true
}

func fetchGitHubAtomReleaseNotes(
	ctx context.Context,
	client *http.Client,
	stateDir, owner, repo string,
	req state.ReleaseNoteRequest,
	homepage string,
) state.ReleaseNoteResult {
	atomURL := fmt.Sprintf("%s/%s/%s/releases.atom", strings.TrimRight(notesGitHubBaseURL, "/"), owner, repo)
	relPage := fmt.Sprintf("https://github.com/%s/%s/releases", owner, repo)
	cacheKey := "atom:" + strings.ToLower(owner+"/"+repo)
	now := notesNowFunc()

	cached, hasCached := loadNotesCacheEntry(stateDir, cacheKey)
	if hasCached && now.Sub(cached.FetchedAt) < notesCacheTTL && len(cached.Entries) > 0 {
		return buildAtomResult(owner, repo, cached.Entries, req, homepage, relPage, true, false)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, atomURL, nil)
	if err != nil {
		return state.ReleaseNoteResult{Status: state.NotesStatusFallback}
	}
	httpReq.Header.Set("User-Agent", "macup/"+config.Version)
	httpReq.Header.Set("Accept-Encoding", "gzip")
	if hasCached && cached.ETag != "" && len(cached.Entries) > 0 {
		httpReq.Header.Set("If-None-Match", cached.ETag)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		if hasCached && len(cached.Entries) > 0 {
			return buildAtomResult(owner, repo, cached.Entries, req, homepage, relPage, true, true)
		}
		if ctx.Err() != nil {
			return state.ReleaseNoteResult{Status: state.NotesStatusError, Err: ctx.Err().Error()}
		}
		return state.ReleaseNoteResult{
			Status:         state.NotesStatusOffline,
			Source:         state.NotesSourceFallbackLink,
			SourceLabel:    fmt.Sprintf("GitHub (%s/%s)", owner, repo),
			Repo:           owner + "/" + repo,
			HomepageURL:    homepage,
			ChangelogURL:   relPage,
			FallbackReason: "Unable to reach GitHub releases feed (offline or network timeout).",
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && hasCached && len(cached.Entries) > 0 {
		cached.FetchedAt = now
		if ctx.Err() == nil {
			saveNotesCacheEntry(stateDir, cacheKey, cached, now)
		}
		return buildAtomResult(owner, repo, cached.Entries, req, homepage, relPage, true, false)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if hasCached && len(cached.Entries) > 0 {
			return buildAtomResult(owner, repo, cached.Entries, req, homepage, relPage, true, true)
		}
		return state.ReleaseNoteResult{Status: state.NotesStatusFallback}
	}

	body, _, rErr := readBoundedHTTPBody(resp, notesAtomMaxWire, notesAtomMaxDec, false)
	if rErr != nil {
		return state.ReleaseNoteResult{Status: state.NotesStatusFallback}
	}
	allEntries := ParseGitHubAtom(body)
	if len(allEntries) == 0 {
		return state.ReleaseNoteResult{Status: state.NotesStatusFallback}
	}
	if ctx.Err() == nil {
		saveNotesCacheEntry(stateDir, cacheKey, notesCacheEntry{
			ETag:      strings.TrimSpace(resp.Header.Get("ETag")),
			FetchedAt: now,
			Entries:   allEntries,
		}, now)
	}
	return buildAtomResult(owner, repo, allEntries, req, homepage, relPage, false, false)
}

func buildAtomResult(
	owner, repo string,
	allEntries []state.ReleaseEntry,
	req state.ReleaseNoteRequest,
	homepage, relPage string,
	fromCache, staleOffline bool,
) state.ReleaseNoteResult {
	matched, total, trunc := MatchReleaseEntries(allEntries, req.Name, repo, req.OldVersion, req.NewVersion)
	if len(matched) == 0 {
		return state.ReleaseNoteResult{Status: state.NotesStatusFallback}
	}
	changelogURL := relPage
	if matched[0].URL != "" {
		changelogURL = matched[0].URL
	}
	return state.ReleaseNoteResult{
		Status:       state.NotesStatusOK,
		Source:       state.NotesSourceGitHubAtom,
		SourceLabel:  fmt.Sprintf("GitHub Releases (%s/%s)", owner, repo),
		Repo:         owner + "/" + repo,
		Entries:      matched,
		TotalMatched: total,
		Truncated:    trunc,
		HomepageURL:  homepage,
		ChangelogURL: changelogURL,
		FromCache:    fromCache,
		StaleOffline: staleOffline,
	}
}
