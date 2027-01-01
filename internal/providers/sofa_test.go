package providers

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// feedTestClient exercises the HTTP client, headers and responses without
// opening a socket or relying on a test server's scheduling.
func feedTestClient(t *testing.T, wantURL string, h http.HandlerFunc) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.String() != wantURL || r.Header.Get("Accept-Encoding") != "gzip" {
			t.Fatalf("unexpected feed request: %s %s %v", r.Method, r.URL, r.Header)
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w.Result(), nil
	})}
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

const sampleSOFAv2JSON = `{
  "SchemaVersion": "2",
  "UpdateHash": "abc123",
  "OSVersions": [
    {
      "OSVersion": "Tahoe 26",
      "Latest": {
        "ProductVersion": "26.4.1",
        "Build": "26E100",
        "ReleaseDate": "2026-11-10T00:00:00Z",
        "SecurityInfo": "https://support.apple.com/en-us/149999",
        "Advisory": {
          "ID": "APPLE-SA-149999",
          "URL": "https://support.apple.com/en-us/149999",
          "Severity": "High"
        }
      },
      "SecurityReleases": [
        {
          "ProductVersion": "26.4.1",
          "Build": "26E100",
          "ReleaseDate": "2026-11-10T00:00:00Z",
          "SecurityInfo": "https://support.apple.com/en-us/149999",
          "CVEs": {"CVE-2026-1001": true, "CVE-2026-1002": true},
          "ActivelyExploitedCVEs": ["CVE-2026-1001"]
        },
        {
          "ProductVersion": "26.3.2",
          "Build": "26D200",
          "ReleaseDate": "2026-10-20T00:00:00Z",
          "SecurityInfo": "https://support.apple.com/en-us/149888",
          "CVEs": {"CVE-2026-1002": true, "CVE-2026-1003": true},
          "ActivelyExploitedCVEs": ["CVE-2026-1003"]
        },
        {
          "ProductVersion": "26.3.1",
          "Build": "26D100",
          "ReleaseDate": "2026-10-01T00:00:00Z",
          "SecurityInfo": "https://support.apple.com/en-us/149777",
          "CVEs": {"CVE-2026-0999": true},
          "ActivelyExploitedCVEs": ["CVE-2026-0999"]
        }
      ]
    },
    {
      "OSVersion": "Sequoia 15",
      "Latest": {"ProductVersion": "15.8.3"},
      "SecurityReleases": [
        {
          "ProductVersion": "15.8.3",
          "CVEs": {"CVE-2026-9999": true},
          "ActivelyExploitedCVEs": ["CVE-2026-9999"]
        }
      ]
    }
  ]
}`

func TestCompareMacOSVersionIncludingRSR(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"26", "26.0", 0},
		{"26.2 (a)", "26.2", 1},
		{"26.2 (b)", "26.2 (a)", 1},
		{"26.2.1", "26.2 (b)", 1},
		{"26.4.1", "26.3.1", 1},
		{"26.3.1", "26.4.1", -1},
	}
	for _, tc := range cases {
		got, ok := compareMacOSVersion(tc.a, tc.b)
		if !ok || got != tc.want {
			t.Errorf("compareMacOSVersion(%q, %q) = (%d, %v), want (%d, true)", tc.a, tc.b, got, ok, tc.want)
		}
	}
}

func TestSOFAFetchETag304TTLStaleAndReadOnly(t *testing.T) {
	var hits atomic.Int32
	var gotIfNoneMatch atomic.Value
	client := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if inm := r.Header.Get("If-None-Match"); inm != "" {
			gotIfNoneMatch.Store(inm)
			if inm == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(gzipBytes(t, []byte(sampleSOFAv2JSON)))
	})

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tmp := t.TempDir()
	newFeeds := func(readOnly bool) *runner.FeedClient {
		return runner.NewFeedClient(runner.FeedClientOptions{
			StateDir:   tmp,
			ReadOnly:   readOnly,
			HTTPClient: client,
			Now:        func() time.Time { return now },
		})
	}

	// 1. ReadOnlyCache (`check --exit-code`) fetches live but MUST NOT write disk cache!
	advRO, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), newFeeds(true), "26.3.1", false)
	if unavailable || advRO == nil || advRO.UniqueCVECount != 3 || len(advRO.ActivelyExploitedCVEs) != 2 {
		t.Fatalf("unexpected read-only advisory: %+v", advRO)
	}
	if advRO.ReleaseDate != "2026-11-10" {
		t.Fatalf("expected normalized ReleaseDate 2026-11-10, got %q", advRO.ReleaseDate)
	}
	if _, err := os.Stat(filepath.Join(tmp, "cache", "sofa-v2.json")); err == nil {
		t.Fatalf("readOnly=true must NOT write sofa-v2.json")
	}

	// 2. Normal fetch writes 0600 single-file envelope inside 0700 cache dir.
	feeds := newFeeds(false)
	adv, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), feeds, "26.3.1", false)
	if unavailable || adv == nil || adv.LatestVersion != "26.4.1" || adv.UniqueCVECount != 3 {
		t.Fatalf("unexpected advisory: %+v", adv)
	}
	if adv.ReleaseDate != "2026-11-10" {
		t.Fatalf("expected normalized ReleaseDate 2026-11-10, got %q", adv.ReleaseDate)
	}
	if strings.Join(adv.ActivelyExploitedCVEs, ",") != "CVE-2026-1001,CVE-2026-1003" {
		t.Fatalf("expected deduplicated sorted KEVs across >26.3.1, got %v", adv.ActivelyExploitedCVEs)
	}
	if adv.AdvisoryURL != "https://support.apple.com/en-us/149999" {
		t.Fatalf("unexpected AdvisoryURL: %q", adv.AdvisoryURL)
	}
	fi, err := os.Stat(filepath.Join(tmp, "cache", "sofa-v2.json"))
	if err != nil {
		t.Fatalf("expected sofa-v2.json written: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 perms on sofa-v2.json, got %04o", fi.Mode().Perm())
	}

	// 3. Within 4h TTL -> 0 HTTP requests, and upgrading macOS to 26.4.1 clears findings immediately!
	beforeHits := hits.Load()
	advCached, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), feeds, "26.3.1", false)
	if unavailable || advCached == nil || hits.Load() != beforeHits {
		t.Fatalf("expected 4h TTL cache hit with 0 HTTP requests")
	}
	if advUpToDate, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), feeds, "26.4.1", false); unavailable || advUpToDate != nil {
		t.Fatalf("expected nil advisory once upgraded to 26.4.1, got %+v", advUpToDate)
	}

	// 4. Advance clock >4h -> sends If-None-Match: "v1" and handles 304 Not Modified.
	now = now.Add(5 * time.Hour)
	adv304, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), feeds, "26.3.1", false)
	if unavailable || adv304 == nil || gotIfNoneMatch.Load() != `"v1"` {
		t.Fatalf("expected 304 ETag revalidation, got adv=%+v inm=%v", adv304, gotIfNoneMatch.Load())
	}

	// 5. Offline stale fallback: works at +2 days, expires at +8 days.
	now = now.Add(48 * time.Hour)
	if advStale, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), feeds, "26.3.1", true); !unavailable || advStale == nil {
		t.Fatalf("expected stale cache served at 2d offline")
	}
	now = now.Add(8 * 24 * time.Hour)
	if advExpired, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), feeds, "26.3.1", true); !unavailable || advExpired != nil {
		t.Fatalf("expected nil after 7d stale cache expiry, got %+v", advExpired)
	}
}

func TestSOFARejectsUnsafeAdvisoryURLsAndSymlinkCache(t *testing.T) {
	badJSON := `{"OSVersions":[{"OSVersion":"Tahoe 26","Latest":{"ProductVersion":"26.4.1","SecurityInfo":"https://support.apple.com.evil.com/phish"},"SecurityReleases":[{"ProductVersion":"26.4.1","SecurityInfo":"http://127.0.0.1/evil","CVEs":{"CVE-2026-1001":true},"ActivelyExploitedCVEs":["CVE-2026-1001"]}]}]}`
	client := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(badJSON))
	})

	feeds := runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: client})
	adv, unavailable, _ := checkMacOSSecurityAdvisory(context.Background(), feeds, "26.3.1", false)
	if unavailable || adv == nil {
		t.Fatalf("expected advisory with stripped unsafe URL")
	}
	if adv.AdvisoryURL != "" {
		t.Fatalf("expected unsafe AdvisoryURL stripped, got %q", adv.AdvisoryURL)
	}

	// Symlinked cache dir must be refused cleanly.
	tmp := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(tmp, "cache")); err != nil {
		t.Fatal(err)
	}
	feeds = runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: client, StateDir: tmp})
	if adv, unavailable, _ := checkMacOSSecurityAdvisory(t.Context(), feeds, "26.3.1", false); unavailable || adv == nil {
		t.Fatal("unwritable cache should still return live advisory")
	}
	if _, err := os.Stat(filepath.Join(outside, "sofa-v2.json")); !os.IsNotExist(err) {
		t.Fatalf("symlinked cache dir must not be written through")
	}
}

func TestReadBoundedHTTPBodyStopsAtFirstGzipMember(t *testing.T) {
	// Concatenated two gzip members: Multistream(false) stops after first member cleanly.
	m1 := gzipBytes(t, []byte(`{"ok":1}`))
	m2 := gzipBytes(t, []byte(`{"evil":2}`))
	combined := append(m1, m2...)

	resp := &http.Response{
		Header: http.Header{"Content-Encoding": []string{"gzip"}},
		Body:   io.NopCloser(bytes.NewReader(combined)),
	}
	data, trunc, err := runner.ReadBoundedBody(resp, 4096, 4096, false)
	if err != nil || trunc {
		t.Fatalf("unexpected err=%v trunc=%v", err, trunc)
	}
	if string(data) != `{"ok":1}` {
		t.Fatalf("expected Multistream(false) to stop after first gzip member, got %q", string(data))
	}
}

func TestSOFAIncompleteChecks(t *testing.T) {
	for _, tt := range []struct {
		name, version, body string
		status              int
	}{
		{"server error", "26.1", "", http.StatusServiceUnavailable},
		{"invalid JSON", "26.1", "{", http.StatusOK},
		{"unsupported train", "14.1", sampleSOFAv2JSON, http.StatusOK},
		{"missing releases", "26.1", `{"OSVersions":[{"Latest":{"ProductVersion":"26.4"}}]}`, http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			})
			feeds := runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: client})
			if adv, unavailable, _ := checkMacOSSecurityAdvisory(t.Context(), feeds, tt.version, false); adv != nil || !unavailable {
				t.Fatalf("expected unavailable, got %+v, unavailable=%v", adv, unavailable)
			}
		})
	}
}

func TestSOFAFlagsCappedKEVList(t *testing.T) {
	var ids []string
	for i := 0; i < 101; i++ {
		ids = append(ids, fmt.Sprintf("CVE-2026-%04d", i+1000))
	}
	train := &sofaOSVersion{
		Latest:           sofaRelease{ProductVersion: "26.4"},
		SecurityReleases: []sofaSecurityRelease{{ProductVersion: "26.4", ActivelyExploitedCVEs: ids}},
	}
	adv, incomplete := matchSOFATrain(train, "26.3")
	if !incomplete || adv == nil || len(adv.ActivelyExploitedCVEs) != 100 || adv.UniqueCVECount != 101 {
		t.Fatalf("expected incomplete capped advisory, got %+v, incomplete=%v", adv, incomplete)
	}
}

func TestSOFARejectsReleasesBeyondAdvertisedUpdate(t *testing.T) {
	for _, extra := range []string{"27.0", "26.5", "26.4 (a)"} {
		train := &sofaOSVersion{
			Latest: sofaRelease{ProductVersion: "26.4"},
			SecurityReleases: []sofaSecurityRelease{
				{ProductVersion: "26.4", CVEs: map[string]any{"CVE-2026-1010": true}},
				{ProductVersion: extra, ActivelyExploitedCVEs: []string{"CVE-2026-1234"}, SecurityInfo: "https://support.apple.com/en-us/123456"},
			},
		}
		got, incomplete := matchSOFATrain(train, "26.3")
		if !incomplete || got == nil || got.UniqueCVECount != 1 || len(got.ActivelyExploitedCVEs) != 0 || got.AdvisoryURL != "" {
			t.Errorf("release %q outside (26.3, 26.4] altered advisory: %+v, incomplete=%v", extra, got, incomplete)
		}
	}
}

func TestSOFAUsesCacheOnUnindexedTrain(t *testing.T) {
	var hits atomic.Int32
	client := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, sampleSOFAv2JSON)
	})

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tmp := t.TempDir()
	feeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir:   tmp,
		HTTPClient: client,
		Now:        func() time.Time { return now },
	})

	// EOL macOS 14 and beta macOS 27 are not indexed in sampleSOFAv2JSON, yet the
	// valid feed must still cache for 4h so repeat runs do not hammer the endpoint.
	for _, ver := range []string{"14.1", "14.1", "27.0"} {
		adv, unavailable, _ := checkMacOSSecurityAdvisory(t.Context(), feeds, ver, false)
		if adv != nil || !unavailable {
			t.Fatalf("version %s: got adv=%+v unavailable=%v, want nil, true", ver, adv, unavailable)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 HTTP fetch across unindexed train calls within 4h TTL, got %d", got)
	}

	// Empty OSVersions payload must still fail validation and avoid caching.
	var emptyHits atomic.Int32
	emptyClient := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, r *http.Request) {
		emptyHits.Add(1)
		_, _ = io.WriteString(w, `{"OSVersions":[]}`)
	})
	emptyFeeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir:   t.TempDir(),
		HTTPClient: emptyClient,
		Now:        func() time.Time { return now },
	})
	for range 2 {
		if adv, unavailable, _ := checkMacOSSecurityAdvisory(t.Context(), emptyFeeds, "14.1", false); adv != nil || !unavailable {
			t.Fatalf("empty feed: got adv=%+v unavailable=%v", adv, unavailable)
		}
	}
	if got := emptyHits.Load(); got != 2 {
		t.Fatalf("empty OSVersions feed should not cache, got %d HTTP fetches", got)
	}
}

func TestSOFAWireCapAllowsBetweenOneAndTwoMiB(t *testing.T) {
	if sofaMaxWireBytes != 2*1024*1024 || sofaMaxWireBytes > sofaMaxDecodedBytes {
		t.Fatalf("unexpected SOFA byte caps: wire=%d decoded=%d", sofaMaxWireBytes, sofaMaxDecodedBytes)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	// 1. Uncompressed 1.2 MiB valid SOFA JSON succeeds and caches cleanly within the 2 MiB wire cap.
	pad12 := strings.Repeat(" ", 1200*1024)
	body12 := sampleSOFAv2JSON + pad12
	var hits atomic.Int32
	client := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body12)
	})
	feeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir:   t.TempDir(),
		HTTPClient: client,
		Now:        func() time.Time { return now },
	})
	adv, unavailable, _ := checkMacOSSecurityAdvisory(t.Context(), feeds, "26.3.1", false)
	if unavailable || adv == nil || adv.UniqueCVECount != 3 {
		t.Fatalf("expected 1.2 MiB uncompressed SOFA feed to succeed, got adv=%+v unavailable=%v", adv, unavailable)
	}
	adv2, unavailable2, _ := checkMacOSSecurityAdvisory(t.Context(), feeds, "26.3.1", false)
	if unavailable2 || adv2 == nil || hits.Load() != 1 {
		t.Fatalf("expected cached read on 1.2 MiB SOFA feed, hits=%d adv=%+v unavailable=%v", hits.Load(), adv2, unavailable2)
	}

	// 2. Uncompressed >2 MiB payload must still be rejected by sofaMaxWireBytes.
	overBody := sampleSOFAv2JSON + strings.Repeat(" ", sofaMaxWireBytes+1024)
	overClient := feedTestClient(t, defaultSOFAFeedURL, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, overBody)
	})
	overFeeds := runner.NewFeedClient(runner.FeedClientOptions{
		StateDir:   t.TempDir(),
		HTTPClient: overClient,
		Now:        func() time.Time { return now },
	})
	if advOver, unavailOver, _ := checkMacOSSecurityAdvisory(t.Context(), overFeeds, "26.3.1", false); advOver != nil || !unavailOver {
		t.Fatalf("expected >2 MiB uncompressed SOFA feed rejected, got adv=%+v unavailable=%v", advOver, unavailOver)
	}
}
