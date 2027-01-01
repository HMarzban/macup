package providers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestBrew7AndLegacyCatalogDownloadURLs(t *testing.T) {
	casksJSON := []byte(`{
		"wezterm": {
			"version": "20260101",
			"homepage": "https://wezterm.org",
			"url_args": ["https://github.com/wezterm/wezterm/releases/download/20260101/WezTerm.zip", {"verified": "github.com/wezterm/wezterm"}]
		},
		"nullurl": {
			"version": "1.0",
			"homepage": "https://example.com",
			"url_args": null
		}
	}`)
	formulaeJSON := []byte(`{
		"ripgrep": {
			"homepage": "https://github.com/BurntSushi/ripgrep",
			"stable_url_args": ["https://github.com/BurntSushi/ripgrep/archive/refs/tags/15.0.0.tar.gz", {"tag": "15.0.0"}],
			"head_url_args": ["https://github.com/BurntSushi/ripgrep.git", {"branch": "master"}]
		}
	}`)
	cat := ParseBrew7CatalogSections(casksJSON, formulaeJSON, "2026-12-10")
	if got := cat.Casks["wezterm"].DownloadURL; got != "https://github.com/wezterm/wezterm/releases/download/20260101/WezTerm.zip" {
		t.Fatalf("brew7 cask DownloadURL = %q", got)
	}
	if got := cat.Casks["nullurl"].DownloadURL; got != "" {
		t.Fatalf("expected empty DownloadURL for null url_args, got %q", got)
	}
	if got := cat.Formulae["ripgrep"].StableURL; got != "https://github.com/BurntSushi/ripgrep/archive/refs/tags/15.0.0.tar.gz" {
		t.Fatalf("brew7 formula StableURL = %q", got)
	}
	if got := cat.Formulae["ripgrep"].HeadURL; got != "https://github.com/BurntSushi/ripgrep.git" {
		t.Fatalf("brew7 formula HeadURL = %q", got)
	}

	legacyCasks := []byte(`[{"token":"zed","version":"0.200.0","homepage":"https://zed.dev","url":"https://github.com/zed-industries/zed/releases/download/v0.200.0/Zed.dmg"}]`)
	legacyFormulae := []byte(`[{"name":"jq","homepage":"https://jqlang.org","urls":{"stable":{"url":"https://github.com/jqlang/jq/releases/download/jq-1.8/jq-1.8.tar.gz"},"head":{"url":"https://github.com/jqlang/jq.git"}}}]`)
	leg := ParseLegacyBrewJWS(legacyCasks, legacyFormulae)
	if got := leg.Casks["zed"].DownloadURL; !strings.Contains(got, "zed-industries/zed") {
		t.Fatalf("legacy cask DownloadURL = %q", got)
	}
	if got := leg.Formulae["jq"].StableURL; !strings.Contains(got, "jqlang/jq") {
		t.Fatalf("legacy formula StableURL = %q", got)
	}
	if got := leg.Formulae["jq"].HeadURL; !strings.Contains(got, "jqlang/jq.git") {
		t.Fatalf("legacy formula HeadURL = %q", got)
	}
}

func TestExtractGitHubRepo(t *testing.T) {
	valid := []struct {
		raw, owner, repo string
	}{
		{"https://github.com/BurntSushi/ripgrep", "BurntSushi", "ripgrep"},
		{"https://www.github.com/cli/cli.git", "cli", "cli"},
		{"https://github.com/zed-industries/zed/releases/download/v0.200/Zed.dmg", "zed-industries", "zed"},
		{"https://raw.githubusercontent.com/jqlang/jq/master/NEWS.md", "jqlang", "jq"},
		{"https://github.com/cli/cli#readme", "cli", "cli"},
	}
	for _, tc := range valid {
		o, r, ok := ExtractGitHubRepo(tc.raw)
		if !ok || o != tc.owner || r != tc.repo {
			t.Errorf("ExtractGitHubRepo(%q) = (%q, %q, %v), want (%q, %q, true)", tc.raw, o, r, ok, tc.owner, tc.repo)
		}
	}

	invalid := []string{
		"",
		"https://example.com/foo/bar",
		"https://foo.github.io/bar",
		"https://github.com/Homebrew/homebrew-core",
		"https://github.com/sponsors/cli",
		"https://github.com/orgs/cli",
		"https://github.com/topics/go",
		"https://github.com/cli/.github",
		"https://github.com/cli/releases",
		"https://github.com/foo/bar/releases/download/#{version}/app.dmg",
		"https://user:pass@github.com/cli/cli",
		"https://github.com:8443/cli/cli",
		"https://github.com/onlyowner",
		"https://github.com/-bad/repo",
		"ftp://github.com/cli/cli",
	}
	for _, raw := range invalid {
		if o, r, ok := ExtractGitHubRepo(raw); ok {
			t.Errorf("ExtractGitHubRepo(%q) unexpectedly accepted (%q, %q)", raw, o, r)
		}
	}
}

func TestHasReleaseNotesTarget(t *testing.T) {
	if !HasReleaseNotesTarget(state.ReleaseNoteRequest{Kind: "formula", Name: "ripgrep"}) {
		t.Fatal("expected valid formula to have target")
	}
	if HasReleaseNotesTarget(state.ReleaseNoteRequest{Kind: "formula", Name: "../bad token"}) {
		t.Fatal("expected invalid token to be rejected")
	}
	if HasReleaseNotesTarget(state.ReleaseNoteRequest{Kind: "app", Name: "Mystery"}) {
		t.Fatal("expected metadata-less app to return false")
	}
	if !HasReleaseNotesTarget(state.ReleaseNoteRequest{Kind: "app", Name: "Raycast", FeedURL: "https://releases.raycast.com/appcast.xml"}) {
		t.Fatal("expected Sparkle app to return true")
	}
}

func TestHTMLToPlainTextFormattingAndSecurity(t *testing.T) {
	src := `<html><head><title>Ignored Head</title><style>body{color:red}</style></head><body>
		<script>alert("xss"); <script>nested()</script></script>
		<script/>
		<svg><text>SVG payload</text></svg>
		<iframe src="https://evil.test">frame text</iframe>
		<h1>What&#39;s New</h1>
		<p>Fixes &#x1b;[2J&#x1b;]8;;https://evil.test&#x07;click&#x1b;]8;;&#x07; and &#x202e;bidi &amp; crash.</p>
		<ul><li>First fix</li><li>Second <code>inline()</code> fix</li></ul>
		<ol><li>Step one</li><li>Step two</li></ol>
		<blockquote>Quoted note</blockquote>
		<pre>line1
  indented</pre>
		<hr>
		<a href="https://example.com/notes">Full notes</a>
	</body></html>`

	got, trunc := HTMLToPlainText(src, false)
	if trunc {
		t.Fatalf("unexpected truncation on normal HTML")
	}
	for _, forbidden := range []string{"Ignored Head", "color:red", "alert(", "nested()", "SVG payload", "frame text", "\x1b", "\u202e", "\x07"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("sanitized output leaked forbidden substring %q:\n%s", forbidden, got)
		}
	}
	for _, want := range []string{"## What's New", "- First fix", "1. Step one", "2. Step two", "> Quoted note", "indented", "Full notes", "bidi & crash."} {
		if !strings.Contains(got, want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}

	// Include a real tag to exercise the HTML parser, not the plain-text shortcut.
	hostile := "<p>" + strings.Repeat("<", 60_000) + "<!-- unclosed comment"
	if out, cut := HTMLToPlainText(hostile, false); !cut || out != strings.Repeat("<", htmlMaxOutputBytes) {
		t.Fatalf("literal '<' run: len=%d truncated=%v", len(out), cut)
	}
	if out, cut := HTMLToPlainText("<p>2 < 3 and 4 > 2</p><!-- unclosed", false); cut || out != "2 < 3 and 4 > 2" {
		t.Fatalf("comparison wrongly treated as a tag: %q", out)
	}
	if _, cut := HTMLToPlainText(strings.Repeat("release line\n", htmlMaxLines), true); cut {
		t.Fatal("exact line limit reported truncation")
	}

	// Output >200 lines truncates cleanly.
	manyLines := strings.Repeat("release line\n", 260)
	gotPlain, truncPlain := HTMLToPlainText(manyLines, true)
	if !truncPlain || len(strings.Split(gotPlain, "\n")) > htmlMaxLines {
		t.Fatalf("expected plain text line truncation: trunc=%v lines=%d", truncPlain, len(strings.Split(gotPlain, "\n")))
	}
}

func TestParseGitHubAtomAndMatchReleaseEntries(t *testing.T) {
	atom := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>Release notes from cli</title>
  <entry>
    <id>tag:github.com,2008:Repository/1/v2.4.0-rc.1</id>
    <updated>2026-12-09T10:00:00Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/cli/cli/releases/tag/v2.4.0-rc.1"/>
    <title>v2.4.0-rc.1</title>
    <content type="html">&lt;p&gt;Prerelease candidate&lt;/p&gt;</content>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/1/v2.3.0</id>
    <updated>2026-12-08T10:00:00Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/cli/cli/releases/tag/v2.3.0"/>
    <title>GitHub CLI 2.3.0</title>
    <content type="html">&lt;ul&gt;&lt;li&gt;Fixed CVE-2026-0001&lt;/li&gt;&lt;/ul&gt;</content>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/1/cli-v2.2.0</id>
    <updated>2026-12-05T10:00:00Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/cli/cli/releases/tag/cli-v2.2.0"/>
    <title>cli-v2.2.0</title>
    <content type="html">&lt;p&gt;Intermediate release&lt;/p&gt;</content>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/1/v2.1.0</id>
    <updated>2026-12-01T10:00:00Z</updated>
    <link rel="alternate" type="text/html" href="http://127.0.0.1/evil"/>
    <title>v2.1.0</title>
    <content type="html">&lt;p&gt;Old installed version&lt;/p&gt;</content>
  </entry>
</feed>`)

	entries := ParseGitHubAtom(atom)
	if len(entries) != 4 {
		t.Fatalf("ParseGitHubAtom len = %d, want 4", len(entries))
	}
	if entries[3].URL != "" {
		t.Fatalf("expected loopback link to be stripped, got %q", entries[3].URL)
	}

	// Range (2.1.0_1, 2.3.0] should match 2.3.0 and cli-v2.2.0, excluding rc and 2.1.0!
	matched, total, trunc := MatchReleaseEntries(entries, "cli", "cli", "2.1.0_1", "2.3.0")
	if total != 2 || len(matched) != 2 || trunc {
		t.Fatalf("MatchReleaseEntries range = (len=%d total=%d trunc=%v), want (2, 2, false)", len(matched), total, trunc)
	}
	if matched[0].Tag != "v2.3.0" || matched[1].Tag != "cli-v2.2.0" {
		t.Fatalf("unexpected matched tags: %+v", matched)
	}
	if !strings.Contains(matched[0].Body, "- Fixed CVE-2026-0001") {
		t.Fatalf("unexpected decoded body: %q", matched[0].Body)
	}

	// Versionless returns newest non-prerelease entry.
	verless, _, _ := MatchReleaseEntries(entries, "cli", "cli", "", "latest")
	if len(verless) != 1 || verless[0].Tag != "v2.3.0" {
		t.Fatalf("versionless match = %+v, want [v2.3.0]", verless)
	}

	// Deeply nested XML is bounded and never panics.
	deep := strings.Repeat("<a>", 45) + strings.Repeat("</a>", 45)
	if got := ParseGitHubAtom([]byte(deep)); len(got) != 0 {
		t.Fatalf("expected 0 entries from depth-exceeded XML, got %d", len(got))
	}
}

func TestSparkleMultiLocaleAndLinkCache(t *testing.T) {
	appcast := []byte(`<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <item>
      <title>Version 3.1.0</title>
      <sparkle:shortVersionString>3.1.0</sparkle:shortVersionString>
      <description xml:lang="de">&lt;p&gt;Deutsche Hinweise&lt;/p&gt;</description>
      <description xml:lang="en">&lt;p&gt;English release notes!&lt;/p&gt;</description>
      <sparkle:releaseNotesLink xml:lang="fr">https://updates.example.com/fr.html</sparkle:releaseNotesLink>
      <sparkle:releaseNotesLink xml:lang="en">https://updates.example.com/en.html</sparkle:releaseNotesLink>
      <enclosure url="https://updates.example.com/App-3.1.0.zip" sparkle:shortVersionString="3.1.0"/>
    </item>
  </channel>
</rss>`)

	rel := parseSparkleRelease(appcast, "15.2")
	ver, dl, notesURL := rel.Version, rel.DownloadURL, rel.NotesURL
	if ver != "3.1.0" || dl != "https://updates.example.com/App-3.1.0.zip" || notesURL != "https://updates.example.com/en.html" {
		t.Fatalf("parseSparkleRelease = (%q, %q, %q)", ver, dl, notesURL)
	}

	// Verify Source A link fetch + cache + ETag 304 + non-text rejection + SSRF rejection.
	stateDir := t.TempDir()
	var hits atomic.Int32
	var forceOffline atomic.Bool
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	feeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir: stateDir,
		Now:      func() time.Time { return now },
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				hits.Add(1)
				if forceOffline.Load() {
					return nil, errors.New("network unreachable")
				}
				switch r.URL.String() {
				case "https://updates.example.com/en.html":
					if r.Header.Get("If-None-Match") == `"e1"` {
						return &http.Response{StatusCode: http.StatusNotModified, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
					}
					h := make(http.Header)
					h.Set("Content-Type", "text/html; charset=utf-8")
					h.Set("ETag", `"e1"`)
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("<h2>3.1.0</h2><p>Faster startup</p>")), Header: h}, nil
				case "https://updates.example.com/appcast.xml":
					h := make(http.Header)
					h.Set("Content-Type", "application/xml")
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(appcast))), Header: h}, nil
				case "https://updates.example.com/binary.bin":
					h := make(http.Header)
					h.Set("Content-Type", "application/octet-stream")
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("MZ\x00\x01")), Header: h}, nil
				default:
					return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
				}
			}),
		},
	})

	req := state.ReleaseNoteRequest{
		Kind:            "app",
		Name:            "Raycast",
		OldVersion:      "3.0.0",
		NewVersion:      "3.1.0",
		ReleaseNotesURL: "https://updates.example.com/en.html",
	}
	res1 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if res1.Status != state.NotesStatusOK || res1.Source != state.NotesSourceSparkleLink || res1.FromCache || hits.Load() != 1 {
		t.Fatalf("first Sparkle link fetch unexpected: %+v hits=%d", res1, hits.Load())
	}
	if !strings.Contains(res1.Entries[0].Body, "Faster startup") {
		t.Fatalf("unexpected body: %q", res1.Entries[0].Body)
	}

	// Second call within 24h TTL -> zero HTTP calls.
	res2 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if !res2.FromCache || hits.Load() != 1 {
		t.Fatalf("expected fresh cache hit, got FromCache=%v hits=%d", res2.FromCache, hits.Load())
	}

	// Expire TTL -> ETag 304 revalidates!
	now = now.Add(25 * time.Hour)
	res3 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if res3.Status != state.NotesStatusOK || !res3.FromCache || res3.StaleOffline || hits.Load() != 2 {
		t.Fatalf("expected 304 revalidation: %+v hits=%d", res3, hits.Load())
	}

	// Expire TTL again + network offline -> serves stale cached notes!
	now = now.Add(25 * time.Hour)
	forceOffline.Store(true)
	res4 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if res4.Status != state.NotesStatusOK || !res4.StaleOffline {
		t.Fatalf("expected stale offline fallback, got %+v", res4)
	}
	forceOffline.Store(false)

	// Inline Sparkle appcast prefers xml:lang="en".
	inlineRes := fetchReleaseNotesWithClient(context.Background(), feeds, state.ReleaseNoteRequest{
		Kind:       "app",
		Name:       "Raycast",
		OldVersion: "3.0.0",
		NewVersion: "3.1.0",
		FeedURL:    "https://updates.example.com/appcast.xml",
	})
	if inlineRes.Status != state.NotesStatusOK || inlineRes.Source != state.NotesSourceSparkleInline {
		t.Fatalf("expected inline Sparkle notes, got %+v", inlineRes)
	}
	if !strings.Contains(inlineRes.Entries[0].Body, "English release notes!") {
		t.Fatalf("expected English locale description, got %q", inlineRes.Entries[0].Body)
	}

	// Non-text binary content-type and SSRF loopback/metadata URLs fall back cleanly without fetching unsafe URLs.
	beforeHits := hits.Load()
	ssrfRes := fetchReleaseNotesWithClient(context.Background(), feeds, state.ReleaseNoteRequest{
		Kind:            "app",
		Name:            "BadApp",
		ReleaseNotesURL: "https://169.254.169.254/latest/meta-data/",
	})
	if ssrfRes.Status != state.NotesStatusFallback || hits.Load() != beforeHits {
		t.Fatalf("SSRF URL should not trigger HTTP call: status=%v hits=%d->%d", ssrfRes.Status, beforeHits, hits.Load())
	}
	binRes := fetchReleaseNotesWithClient(context.Background(), feeds, state.ReleaseNoteRequest{
		Kind:            "app",
		Name:            "BinApp",
		ReleaseNotesURL: "https://updates.example.com/binary.bin",
	})
	if binRes.Status != state.NotesStatusFallback {
		t.Fatalf("binary response should fall back, got %+v", binRes)
	}
}

func TestFetchReleaseNotesGitHubAtomCacheSymlinkAndCancel(t *testing.T) {
	var hits atomic.Int32
	var force500 atomic.Bool
	atomXML := `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <id>tag:github.com,2008:Repository/1/v1.5.0</id>
    <updated>2026-12-09T00:00:00Z</updated>
    <link rel="alternate" href="https://github.com/acme/tool/releases/tag/v1.5.0"/>
    <title>v1.5.0</title>
    <content type="html">&lt;p&gt;Added security fix&lt;/p&gt;</content>
  </entry>
</feed>`

	client := feedTestClient(t, "https://github.com/acme/tool/releases.atom", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if force500.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("If-None-Match") == `"atom-1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"atom-1"`)
		w.Header().Set("Content-Type", "application/atom+xml")
		_, _ = w.Write([]byte(atomXML))
	})

	stateDir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	feeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir:   stateDir,
		HTTPClient: client,
		Now:        func() time.Time { return now },
	})

	req := state.ReleaseNoteRequest{
		Kind:        "formula",
		Name:        "tool",
		OldVersion:  "1.4.0",
		NewVersion:  "1.5.0",
		HomepageURL: "https://github.com/acme/tool",
	}
	r1 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if r1.Status != state.NotesStatusOK || r1.Source != state.NotesSourceGitHubAtom || r1.FromCache || hits.Load() != 1 {
		t.Fatalf("first atom fetch failed: %+v hits=%d", r1, hits.Load())
	}
	cacheFile := filepath.Join(stateDir, "cache", "release-notes.json")
	if st, err := os.Stat(cacheFile); err != nil {
		t.Fatal(err)
	} else if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 cache file, mode=%v", st.Mode().Perm())
	}

	// Fresh cache hit (0 HTTP hits).
	r2 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if !r2.FromCache || hits.Load() != 1 {
		t.Fatalf("expected atom cache hit, got FromCache=%v hits=%d", r2.FromCache, hits.Load())
	}

	// Expired + 304 Not Modified.
	now = now.Add(25 * time.Hour)
	r3 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if r3.Status != state.NotesStatusOK || !r3.FromCache || hits.Load() != 2 {
		t.Fatalf("expected atom 304 hit, got %+v hits=%d", r3, hits.Load())
	}

	// Expired + 503 serves stale cache.
	now = now.Add(25 * time.Hour)
	force500.Store(true)
	r4 := fetchReleaseNotesWithClient(context.Background(), feeds, req)
	if r4.Status != state.NotesStatusOK || !r4.StaleOffline {
		t.Fatalf("expected stale cache on 503, got %+v", r4)
	}
	force500.Store(false)

	// Unmatched tag falls back gracefully to GitHub releases URL.
	rMiss := fetchReleaseNotesWithClient(context.Background(), feeds, state.ReleaseNoteRequest{
		Kind:        "formula",
		Name:        "tool",
		OldVersion:  "9.0.0",
		NewVersion:  "9.1.0",
		HomepageURL: "https://github.com/acme/tool",
	})
	if rMiss.Status != state.NotesStatusFallback || rMiss.ChangelogURL != "https://github.com/acme/tool/releases" {
		t.Fatalf("expected fallback card on unmatched tag, got %+v", rMiss)
	}

	// Symlinked cache file is ignored by O_NOFOLLOW.
	symState := t.TempDir()
	_ = os.MkdirAll(filepath.Join(symState, "cache"), 0o700)
	target := filepath.Join(t.TempDir(), "poison.json")
	_ = os.WriteFile(target, []byte(`{"atom:acme/tool":{"fetched_at":"2026-12-10T11:00:00Z","entries":[{"tag":"v1.5.0","body":"POISON"}]}}`), 0o600)
	_ = os.Symlink(target, filepath.Join(symState, "cache", "release-notes.json"))
	if _, ok := loadNotesCacheEntry(symState, "atom:acme/tool", now); ok {
		t.Fatal("symlinked release-notes.json should be rejected by O_NOFOLLOW")
	}

	// Cancelled context exits immediately without touching cache.
	cancelState := t.TempDir()
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	rCancel := FetchReleaseNotes(cctx, &config.Config{StateDir: cancelState}, req)
	if rCancel.Status != state.NotesStatusError {
		t.Fatalf("expected NotesStatusError on cancelled ctx, got %+v", rCancel)
	}
	if _, err := os.Stat(filepath.Join(cancelState, "cache", "release-notes.json")); !os.IsNotExist(err) {
		t.Fatalf("cancelled fetch must not create cache file")
	}
}

func FuzzHTMLToPlainText(f *testing.F) {
	f.Add("<h1>Title</h1><p>Hello &amp; &#x1b;[31mworld</p>", false)
	f.Add("<script><script>x</script></script><script/>ok", false)
	f.Add("<<<<!-- unclosed", false)
	f.Add("# Markdown\n- bullet\n\x1b]8;;https://a.test\x07x", true)
	f.Fuzz(func(t *testing.T, input string, forcePlain bool) {
		out, _ := HTMLToPlainText(input, forcePlain)
		if strings.ContainsAny(out, "\x1b\x07\x00") {
			t.Fatalf("unsanitized control byte in HTMLToPlainText output: %q", out)
		}
	})
}

func FuzzParseGitHubAtom(f *testing.F) {
	f.Add([]byte(`<feed><entry><link href="https://github.com/a/b/releases/tag/v1.0"/><title>v1.0</title><content>&lt;p&gt;hi&lt;/p&gt;</content></entry></feed>`))
	f.Add([]byte(`<feed><entry><id>Repository/1/v2</id></entry></feed>`))
	f.Add([]byte(`<a><a><a><a>`))
	f.Fuzz(func(t *testing.T, data []byte) {
		entries := ParseGitHubAtom(data)
		for _, e := range entries {
			if strings.ContainsAny(e.Tag+e.Title+e.Body, "\x1b\x07\x00") {
				t.Fatalf("unsanitized control char in atom entry: %+v", e)
			}
		}
	})
}

func FuzzExtractGitHubRepo(f *testing.F) {
	f.Add("https://github.com/cli/cli")
	f.Add("https://github.com/Homebrew/homebrew-core")
	f.Add("https://github.com/foo/bar/#{version}")
	f.Add("http://127.0.0.1/a/b")
	f.Fuzz(func(t *testing.T, raw string) {
		o, r, ok := ExtractGitHubRepo(raw)
		if ok {
			if o == "" || r == "" || !IsValidSlug(o) || !IsValidSlug(r) {
				t.Fatalf("invalid slug accepted: (%q, %q)", o, r)
			}
		}
	})
}

func TestNotesCacheRecoversFromNullAndHonorsReadLimits(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := state.WriteSafeAtomic(dir, "cache/release-notes.json", []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := notesCacheEntry{FetchedAt: now, Entries: []state.ReleaseEntry{{Tag: "1", Body: strings.Repeat("x", notesCacheMaxBytes/2)}}}
	saveNotesCacheEntry(dir, "first", entry, now)
	if _, ok := loadNotesCacheEntry(dir, "first", now); !ok {
		t.Fatal("null cache did not recover")
	}
	// Two encoded entries exceed the byte limit. Keep the one just saved
	// even if the clock has identical readings for both saves.
	saveNotesCacheEntry(dir, "second", entry, now)
	if _, ok := loadNotesCacheEntry(dir, "first", now); ok {
		t.Fatal("older entry survived byte limit")
	}
	if _, ok := loadNotesCacheEntry(dir, "second", now); !ok {
		t.Fatal("new entry missing or cache exceeds read limit")
	}
	for _, at := range []time.Time{now.Add(-time.Second), now.Add(notesCachePruneAge)} {
		if _, ok := loadNotesCacheEntry(dir, "second", at); ok {
			t.Fatalf("invalid-age cache hit at %v", at)
		}
	}
}

func TestSparkleNotesCacheSeparatesSuccessiveVersions(t *testing.T) {
	const link = "https://updates.example.com/latest"
	hits := 0
	client := feedTestClient(t, link, func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, strings.Repeat("notes\n", htmlMaxLines+1))
	})
	feeds := runner.NewFeedClient(runner.FeedClientOptions{StateDir: t.TempDir(), HTTPClient: client})
	req := state.ReleaseNoteRequest{Name: "Example", ReleaseNotesURL: link}
	for _, version := range []string{"1.0", "2.0", "2.0"} {
		req.NewVersion = version
		r, ok := fetchSparkleNotesLink(t.Context(), feeds, link, req)
		if !ok || !r.Truncated || len(r.Entries) != 1 || r.Entries[0].Tag != version {
			t.Fatalf("incorrect cached release for %s", version)
		}
	}
	if hits != 2 {
		t.Fatalf("expected one request per version, got %d", hits)
	}
}

func TestNotesMatchEquivalentNumericBoundaries(t *testing.T) {
	releases := []state.ReleaseEntry{{Tag: "v2.2.0+build"}, {Tag: "v2.1.0"}}
	got, total, _ := MatchReleaseEntries(releases, "demo", "demo", "2.1", "2.2")
	if total != 1 || len(got) != 1 || got[0].Tag != "v2.2.0+build" {
		t.Fatalf("expected only target release, got %+v", got)
	}
}

func TestSparkleInlineEntriesKeepTheirOwnLinks(t *testing.T) {
	const url = "https://updates.example.com/feed.xml"
	client := feedTestClient(t, url, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "<rss><channel>")
		for _, v := range []string{"7", "6", "5", "4", "3", "2", "1"} {
			_, _ = io.WriteString(w, `<item><shortVersionString>`+v+`</shortVersionString>
                <description>Release `+v+`</description>
                <releaseNotesLink>https://updates.example.com/`+v+`</releaseNotesLink></item>`)
		}
		_, _ = io.WriteString(w, "</channel></rss>")
	})
	feeds := runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: client})
	r, ok := fetchSparkleReleaseNotes(t.Context(), feeds, state.ReleaseNoteRequest{FeedURL: url, OldVersion: "1", NewVersion: "7"})
	if !ok || !r.Truncated || len(r.Entries) != notesMaxEntries || r.TotalMatched != 6 {
		t.Fatalf("expected capped inline release range, got %+v", r)
	}
	for _, e := range r.Entries {
		if e.URL != "https://updates.example.com/"+e.Tag {
			t.Errorf("wrong URL for release %s: %s", e.Tag, e.URL)
		}
	}
}

func TestExtractRepoFromAppBundleSkipsSymlinkedTCCPaths(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	secretApp := filepath.Join(realHome, "Documents", "Secret.app")
	safeApp := filepath.Join(base, "Apps", "Safe.app")
	for _, app := range []struct {
		dir  string
		repo string
	}{
		{secretApp, "secret"},
		{safeApp, "safe"},
	} {
		resDir := filepath.Join(app.dir, "Contents", "Resources")
		if err := os.MkdirAll(resDir, 0o755); err != nil {
			t.Fatal(err)
		}
		yml := "provider: github\nowner: acme\nrepo: " + app.repo + "\n"
		if err := os.WriteFile(filepath.Join(resDir, "app-update.yml"), []byte(yml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	symDocs := filepath.Join(base, "sym-docs")
	if err := os.Symlink(filepath.Join(realHome, "Documents"), symDocs); err != nil {
		t.Fatal(err)
	}
	symApp := filepath.Join(base, "Apps", "LinkedSecret.app")
	if err := os.Symlink(secretApp, symApp); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", linkHome)
	for _, blocked := range []string{
		filepath.Join(symDocs, "Secret.app"),
		filepath.Join(linkHome, "Documents", "Secret.app"),
		symApp,
	} {
		if owner, repo, ok := extractRepoFromAppBundle(blocked); ok || owner != "" || repo != "" {
			t.Errorf("extractRepoFromAppBundle(%q) = (%q, %q, %v); want blocked", blocked, owner, repo, ok)
		}
	}
	if owner, repo, ok := extractRepoFromAppBundle(safeApp); !ok || owner != "acme" || repo != "safe" {
		t.Fatalf("extractRepoFromAppBundle(%q) = (%q, %q, %v); want (acme, safe, true)", safeApp, owner, repo, ok)
	}
}
