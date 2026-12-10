package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestFeedClientReadOnlyZeroWritesAndLifecycle(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("If-None-Match") == `"etag-1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"etag-1"`)
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(gzipPayload(t, []byte(`{"version":"2.0.0"}`)))
	}))
	defer srv.Close()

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
		HTTPClient: srv.Client(),
	})
	defer roClient.CloseIdleConnections()

	resRO, err := roClient.FetchCached(context.Background(), CachedFetchRequest{
		URL:             srv.URL,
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
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return now },
	})
	defer rwClient.CloseIdleConnections()

	req := CachedFetchRequest{
		URL:             srv.URL,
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
	if fi, err := os.Stat(filepath.Join(rwDir, "cache", "item.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 cache file, err=%v mode=%v", err, fi.Mode().Perm())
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
	now = now.Add(24 * time.Hour)
	reqOffline := req
	reqOffline.Offline = true
	r4, err := rwClient.FetchCached(context.Background(), reqOffline)
	if err != nil || !r4.Stale {
		t.Fatalf("expected stale cache offline fallback, got res=%+v err=%v", r4, err)
	}
	now = now.Add(72 * time.Hour)
	if _, err := rwClient.FetchCached(context.Background(), reqOffline); err == nil {
		t.Fatal("expected cache miss after StaleTTL expiry")
	}
}
