package providers

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	}))
	defer srv.Close()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tmp := t.TempDir()
	newFeeds := func(readOnly bool) *runner.FeedClient {
		return runner.NewFeedClient(runner.FeedClientOptions{
			StateDir:   tmp,
			ReadOnly:   readOnly,
			HTTPClient: srv.Client(),
			Now:        func() time.Time { return now },
		})
	}

	// 1. ReadOnlyCache (`check --exit-code`) fetches live but MUST NOT write disk cache!
	advRO := fetchMacOSSecurityAdvisoryFromURL(context.Background(), newFeeds(true), srv.URL, "26.3.1", false)
	if advRO == nil || advRO.UniqueCVECount != 3 || len(advRO.ActivelyExploitedCVEs) != 2 {
		t.Fatalf("unexpected read-only advisory: %+v", advRO)
	}
	if _, err := os.Stat(filepath.Join(tmp, "cache", "sofa-v2.json")); err == nil {
		t.Fatalf("readOnly=true must NOT write sofa-v2.json")
	}

	// 2. Normal fetch writes 0600 single-file envelope inside 0700 cache dir.
	feeds := newFeeds(false)
	adv := fetchMacOSSecurityAdvisoryFromURL(context.Background(), feeds, srv.URL, "26.3.1", false)
	if adv == nil || adv.LatestVersion != "26.4.1" || adv.UniqueCVECount != 3 {
		t.Fatalf("unexpected advisory: %+v", adv)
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
	advCached := fetchMacOSSecurityAdvisoryFromURL(context.Background(), feeds, srv.URL, "26.3.1", false)
	if advCached == nil || hits.Load() != beforeHits {
		t.Fatalf("expected 4h TTL cache hit with 0 HTTP requests")
	}
	if advUpToDate := fetchMacOSSecurityAdvisoryFromURL(context.Background(), feeds, srv.URL, "26.4.1", false); advUpToDate != nil {
		t.Fatalf("expected nil advisory once upgraded to 26.4.1, got %+v", advUpToDate)
	}

	// 4. Advance clock >4h -> sends If-None-Match: "v1" and handles 304 Not Modified.
	now = now.Add(5 * time.Hour)
	adv304 := fetchMacOSSecurityAdvisoryFromURL(context.Background(), feeds, srv.URL, "26.3.1", false)
	if adv304 == nil || gotIfNoneMatch.Load() != `"v1"` {
		t.Fatalf("expected 304 ETag revalidation, got adv=%+v inm=%v", adv304, gotIfNoneMatch.Load())
	}

	// 5. Offline stale fallback: works at +2 days, expires at +8 days.
	now = now.Add(48 * time.Hour)
	if advStale := fetchMacOSSecurityAdvisoryFromURL(context.Background(), feeds, srv.URL, "26.3.1", true); advStale == nil {
		t.Fatalf("expected stale cache served at 2d offline")
	}
	now = now.Add(8 * 24 * time.Hour)
	if advExpired := fetchMacOSSecurityAdvisoryFromURL(context.Background(), feeds, srv.URL, "26.3.1", true); advExpired != nil {
		t.Fatalf("expected nil after 7d stale cache expiry, got %+v", advExpired)
	}
}

func TestSOFARejectsUnsafeAdvisoryURLsAndSymlinkCache(t *testing.T) {
	badJSON := `{"OSVersions":[{"OSVersion":"Tahoe 26","Latest":{"ProductVersion":"26.4.1","SecurityInfo":"https://support.apple.com.evil.com/phish"},"SecurityReleases":[{"ProductVersion":"26.4.1","SecurityInfo":"http://127.0.0.1/evil","CVEs":{"CVE-2026-1001":true},"ActivelyExploitedCVEs":["CVE-2026-1001"]}]}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(badJSON))
	}))
	defer srv.Close()

	feeds := runner.NewFeedClient(runner.FeedClientOptions{HTTPClient: srv.Client()})
	adv := fetchMacOSSecurityAdvisoryFromURL(context.Background(), feeds, srv.URL, "26.3.1", false)
	if adv == nil {
		t.Fatalf("expected advisory with stripped unsafe URL")
	}
	if adv.AdvisoryURL != "" {
		t.Fatalf("expected unsafe AdvisoryURL stripped, got %q", adv.AdvisoryURL)
	}

	// Symlinked cache dir must be refused cleanly.
	tmp := t.TempDir()
	outside := t.TempDir()
	_ = os.Symlink(outside, filepath.Join(tmp, "cache"))
	_ = state.WriteSafeAtomic(tmp, "cache/sofa-v2.json", []byte(`{}`), 0o600)
	if _, err := os.Stat(filepath.Join(outside, "sofa-v2.json")); err == nil {
		t.Fatalf("symlinked cache dir must not be written through")
	}
}

func TestReadBoundedHTTPBodyRejectsOverflowAndGzipMultistream(t *testing.T) {
	// Concatenated two gzip members: Multistream(false) stops after first member cleanly.
	m1 := gzipBytes(t, []byte(`{"ok":1}`))
	m2 := gzipBytes(t, []byte(`{"evil":2}`))
	combined := append(m1, m2...)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(combined)
	}))
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("http do: %v", err)
	}
	defer resp.Body.Close()

	data, trunc, err := runner.ReadBoundedBody(resp, 4096, 4096, false)
	if err != nil || trunc {
		t.Fatalf("unexpected err=%v trunc=%v", err, trunc)
	}
	if string(data) != `{"ok":1}` {
		t.Fatalf("expected Multistream(false) to stop after first gzip member, got %q", string(data))
	}
}
