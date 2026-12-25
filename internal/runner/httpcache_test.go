package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func gzipPayload(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadBoundedBodyUncompressedWireCapAndEncodingChecks(t *testing.T) {
	t.Parallel()

	// 1. Uncompressed payload > maxWireBytes when maxWireBytes < maxDecodedBytes MUST fail closed (not silently truncate!).
	payload := strings.Repeat("A", 2048)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(payload)),
	}
	if _, trunc, err := ReadBoundedBody(resp, 512, 4096, false); err == nil || !trunc {
		t.Fatalf("expected wire-cap rejection for uncompressed overflow, got trunc=%v err=%v", trunc, err)
	}

	// 2. With allowTruncate=true, clamps cleanly to min(maxWireBytes, maxDecodedBytes) and sets truncated=true.
	resp2 := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(payload)),
	}
	data, trunc, err := ReadBoundedBody(resp2, 512, 4096, true)
	if err != nil || !trunc || len(data) != 512 {
		t.Fatalf("expected 512-byte truncated body, got len=%d trunc=%v err=%v", len(data), trunc, err)
	}

	// 3. Unknown Content-Encoding rejected fail-closed.
	respBR := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Encoding": []string{"br"}},
		Body:       io.NopCloser(strings.NewReader("brotli")),
	}
	if _, _, err := ReadBoundedBody(respBR, 1024, 1024, false); err == nil {
		t.Fatal("expected unsupported Content-Encoding: br to fail closed")
	}

	// 4. Gzip decoded-cap bomb rejected when decompressed > maxDecodedBytes.
	big := bytes.Repeat([]byte("Z"), 64*1024)
	respGZ := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Encoding": []string{"gzip"}},
		Body:       io.NopCloser(bytes.NewReader(gzipPayload(t, big))),
	}
	if _, trunc, err := ReadBoundedBody(respGZ, 4096, 1024, false); err == nil || !trunc {
		t.Fatalf("expected gzip decoded-cap rejection, got trunc=%v err=%v", trunc, err)
	}
}

func TestReadBoundedBodyGzipWireCapAndCorruptStreams(t *testing.T) {
	t.Parallel()

	// Build a deterministic incompressible payload so its compressed gzip wire size
	// reliably exceeds maxWireBytes while its decoded size stays below maxDecodedBytes.
	raw := make([]byte, 8192)
	var x uint32 = 0x12345678
	for i := range raw {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		raw[i] = byte(x)
	}
	gzWire := gzipPayload(t, raw)
	if len(gzWire) <= 1024 {
		t.Fatalf("test fixture compressed too small: %d bytes", len(gzWire))
	}

	// 1. Gzip exceeding maxWireBytes with allowTruncate=false -> trunc=true and size cap error.
	respFail := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Encoding": []string{"gzip"}},
		Body:       io.NopCloser(bytes.NewReader(gzWire)),
	}
	data, trunc, err := ReadBoundedBody(respFail, 512, 64*1024, false)
	if data != nil || !trunc || err == nil || !strings.Contains(err.Error(), "exceeds size cap") {
		t.Fatalf("gzip wire-cap allowTruncate=false: got len=%d trunc=%v err=%v", len(data), trunc, err)
	}

	// 2. Gzip exceeding maxWireBytes with allowTruncate=true -> trunc=true, decoded prefix, nil error.
	respAllow := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Encoding": []string{"gzip"}},
		Body:       io.NopCloser(bytes.NewReader(gzWire)),
	}
	prefix, trunc, err := ReadBoundedBody(respAllow, 1024, 64*1024, true)
	if err != nil || !trunc || len(prefix) == 0 || !bytes.Equal(prefix, raw[:len(prefix)]) {
		t.Fatalf("gzip wire-cap allowTruncate=true: got len=%d trunc=%v err=%v", len(prefix), trunc, err)
	}

	// 2b. Gzip exceeding maxWireBytes with allowTruncate=true clamps to maxDecodedBytes if needed.
	respClamp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Encoding": []string{"gzip"}},
		Body:       io.NopCloser(bytes.NewReader(gzWire)),
	}
	clamped, trunc, err := ReadBoundedBody(respClamp, 1024, 128, true)
	if err != nil || !trunc || len(clamped) != 128 || !bytes.Equal(clamped, raw[:128]) {
		t.Fatalf("gzip wire-cap clamp allowTruncate=true: got len=%d trunc=%v err=%v", len(clamped), trunc, err)
	}

	// 3. Giant gzip header (FCOMMENT > maxWireBytes) -> trunc=true and size cap error.
	var hdrBuf bytes.Buffer
	gzHdr := gzip.NewWriter(&hdrBuf)
	gzHdr.Comment = strings.Repeat("C", 4096)
	if _, err := gzHdr.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := gzHdr.Close(); err != nil {
		t.Fatal(err)
	}
	for _, allow := range []bool{false, true} {
		respHdr := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Encoding": []string{"gzip"}},
			Body:       io.NopCloser(bytes.NewReader(hdrBuf.Bytes())),
		}
		if d, tr, herr := ReadBoundedBody(respHdr, 256, 64*1024, allow); d != nil || !tr || herr == nil || !strings.Contains(herr.Error(), "exceeds size cap") {
			t.Fatalf("giant gzip header (allow=%v): got len=%d trunc=%v err=%v", allow, len(d), tr, herr)
		}
	}

	// 4. Genuine corrupt/truncated gzip under wire cap (wire.N > 0) -> trunc=false and error.
	shortTruncated := gzWire[:200]
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"truncated_under_cap", shortTruncated},
		{"bad_header_under_cap", []byte("not-a-gzip-stream")},
		{"corrupt_deflate_under_cap", append(append([]byte(nil), gzWire[:12]...), 0xff, 0xff, 0xff, 0xff)},
	} {
		for _, allow := range []bool{false, true} {
			respBad := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Encoding": []string{"gzip"}},
				Body:       io.NopCloser(bytes.NewReader(tc.body)),
			}
			if d, tr, berr := ReadBoundedBody(respBad, 4096, 64*1024, allow); d != nil || tr || berr == nil {
				t.Fatalf("%s (allow=%v): expected (nil, false, err), got len=%d trunc=%v err=%v", tc.name, allow, len(d), tr, berr)
			}
		}
	}
}

type feedTransport func(*http.Request) (*http.Response, error)

func (f feedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFeedClientReadOnlyZeroWritesAndLifecycle(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	const feedURL = "https://feeds.example.com/test.json"
	payload := gzipPayload(t, []byte(`{"version":"2.0.0"}`))
	client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
		hits.Add(1)
		if r.URL.String() != feedURL || r.Header.Get("Accept-Encoding") != "gzip" || r.Header.Get("User-Agent") != "macup/test" {
			t.Fatalf("unexpected feed request: %v %v", r.URL, r.Header)
		}
		if r.Header.Get("If-None-Match") == `"etag-1"` {
			return &http.Response{StatusCode: http.StatusNotModified, Body: http.NoBody}, nil
		}
		h := make(http.Header)
		h.Set("ETag", `"etag-1"`)
		h.Set("Content-Encoding", "gzip")
		return &http.Response{StatusCode: http.StatusOK, Header: h, Body: io.NopCloser(bytes.NewReader(payload))}, nil
	})}

	// 1. ReadOnly on a chmod 0500 read-only directory MUST succeed with zero MkdirAll/write/lock calls.
	roDir := t.TempDir()
	if err := os.Chmod(roDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })

	roClient := NewFeedClient(FeedClientOptions{
		StateDir:   roDir,
		ReadOnly:   true,
		UserAgent:  "macup/test",
		HTTPClient: client,
	})
	defer roClient.CloseIdleConnections()

	resRO, err := roClient.FetchCached(context.Background(), CachedFetchRequest{
		URL:             feedURL,
		RelCachePath:    "cache/test.json",
		FreshTTL:        time.Hour,
		StaleTTL:        24 * time.Hour,
		MaxWireBytes:    64 * 1024,
		MaxDecodedBytes: 64 * 1024,
	})
	if err != nil || string(resRO.Body) != `{"version":"2.0.0"}` {
		t.Fatalf("ReadOnly FetchCached failed on 0500 dir: res=%+v err=%v", resRO, err)
	}
	if _, err := os.Stat(filepath.Join(roDir, "cache")); !os.IsNotExist(err) {
		t.Fatalf("ReadOnly client must not create cache dir")
	}

	// 2. Writable lifecycle: 200 -> 0600 cache -> fresh TTL (0 hits) -> 304 ETag -> offline stale fallback.
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rwDir := t.TempDir()
	rwClient := NewFeedClient(FeedClientOptions{
		StateDir:   rwDir,
		UserAgent:  "macup/test",
		HTTPClient: client,
		Now:        func() time.Time { return now },
	})
	defer rwClient.CloseIdleConnections()

	req := CachedFetchRequest{
		URL:             feedURL,
		RelCachePath:    "cache/item.json",
		FreshTTL:        time.Hour,
		StaleTTL:        48 * time.Hour,
		MaxWireBytes:    64 * 1024,
		MaxDecodedBytes: 64 * 1024,
	}
	hitsBefore := hits.Load()
	r1, err := rwClient.FetchCached(context.Background(), req)
	if err != nil || r1.FromCache || hits.Load() != hitsBefore+1 {
		t.Fatalf("initial fetch unexpected: res=%+v err=%v hits=%d", r1, err, hits.Load())
	}
	if fi, err := os.Stat(filepath.Join(rwDir, "cache", "item.json")); err != nil {
		t.Fatal(err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 cache file, mode=%v", fi.Mode().Perm())
	}

	// Fresh TTL hit -> 0 extra HTTP calls.
	r2, err := rwClient.FetchCached(context.Background(), req)
	if err != nil || !r2.FromCache || hits.Load() != hitsBefore+1 {
		t.Fatalf("expected TTL cache hit, got res=%+v err=%v hits=%d", r2, err, hits.Load())
	}

	// Expire FreshTTL -> 304 ETag revalidation.
	now = now.Add(2 * time.Hour)
	r3, err := rwClient.FetchCached(context.Background(), req)
	if err != nil || !r3.FromCache || r3.StatusCode != http.StatusNotModified || hits.Load() != hitsBefore+2 {
		t.Fatalf("expected 304 ETag hit, got res=%+v err=%v hits=%d", r3, err, hits.Load())
	}

	// Offline stale fallback within StaleTTL, then miss after expiry.
	now = now.Add(req.StaleTTL)
	reqOffline := req
	reqOffline.Offline = true
	r4, err := rwClient.FetchCached(context.Background(), reqOffline)
	if err != nil || !r4.Stale {
		t.Fatalf("expected stale cache offline fallback, got res=%+v err=%v", r4, err)
	}
	now = now.Add(time.Nanosecond)
	if _, err := rwClient.FetchCached(context.Background(), reqOffline); err == nil {
		t.Fatal("expected cache miss after StaleTTL expiry")
	}
}

func TestFeedClientRejectsInvalidCachedBodiesBeforeRevalidation(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct{ name, body string }{
		{"invalid", "null"},
		{"oversized", "valid but too long"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			env := cachedFeedEnvelope{SchemaVersion: 1, CheckedAt: now, FetchedAt: now, ETag: `"bad"`, Body: []byte(tt.body)}
			data, err := json.Marshal(env)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "item.json"), data, 0o600); err != nil {
				t.Fatal(err)
			}
			httpClient := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("If-None-Match") != "" {
					t.Fatal("invalid cache must not supply validators")
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("valid"))}, nil
			})}
			feeds := NewFeedClient(FeedClientOptions{StateDir: root, HTTPClient: httpClient, Now: func() time.Time { return now }})
			req := CachedFetchRequest{
				URL: "https://feeds.example.com/test", RelCachePath: "item.json",
				FreshTTL: time.Hour, StaleTTL: time.Hour * 24, Offline: true,
				MaxDecodedBytes: 5, Validate: func(body []byte) bool { return strings.HasPrefix(string(body), "valid") },
			}
			if _, err := feeds.FetchCached(t.Context(), req); err == nil {
				t.Fatal("returned invalid cache while offline")
			}
			req.Offline = false
			if got, err := feeds.FetchCached(t.Context(), req); err != nil || got.FromCache || string(got.Body) != "valid" {
				t.Fatalf("replacement: %+v %v", got, err)
			}
		})
	}
}
