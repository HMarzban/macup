package runner

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// ReadBoundedBody enforces two-layer wire + decompressed size caps on an HTTP response body,
// blocking gzip header FNAME/FCOMMENT OOM, concatenated empty-member CPU bombs (Multistream(false)),
// uncompressed wire-cap silent truncation (when maxWireBytes < maxDecodedBytes), and unknown
// Content-Encoding values. Callers should set `Accept-Encoding: gzip` explicitly so http.Transport
// does not auto-decode before maxWireBytes is applied.
func ReadBoundedBody(resp *http.Response, maxWireBytes, maxDecodedBytes int64, allowTruncate bool) ([]byte, bool, error) {
	if resp == nil || resp.Body == nil {
		return nil, false, fmt.Errorf("empty http response")
	}
	if maxWireBytes <= 0 || maxDecodedBytes <= 0 {
		return nil, false, fmt.Errorf("invalid body byte limits")
	}

	ce := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	isGzip := false
	switch ce {
	case "", "identity":
	case "gzip":
		isGzip = true
	default:
		return nil, false, fmt.Errorf("unsupported Content-Encoding %q", ce)
	}

	wire := &io.LimitedReader{R: resp.Body, N: maxWireBytes + 1}
	var reader io.Reader = wire
	if isGzip {
		gz, err := gzip.NewReader(wire)
		if err != nil {
			if wire.N == 0 && errors.Is(err, io.ErrUnexpectedEOF) {
				return nil, true, fmt.Errorf("response exceeds size cap (wire=%d decoded=%d)", maxWireBytes, maxDecodedBytes)
			}
			return nil, false, err
		}
		gz.Multistream(false)
		defer gz.Close()
		reader = gz
	}

	data, err := io.ReadAll(io.LimitReader(reader, maxDecodedBytes+1))
	if err != nil {
		if isGzip && wire.N == 0 && errors.Is(err, io.ErrUnexpectedEOF) {
			if !allowTruncate {
				return nil, true, fmt.Errorf("response exceeds size cap (wire=%d decoded=%d)", maxWireBytes, maxDecodedBytes)
			}
			if int64(len(data)) > maxDecodedBytes {
				data = data[:maxDecodedBytes]
			}
			return data, true, nil
		}
		return nil, false, err
	}

	wireExceeded := wire.N == 0
	decodedExceeded := int64(len(data)) > maxDecodedBytes
	if wireExceeded || decodedExceeded {
		if !allowTruncate {
			return nil, true, fmt.Errorf("response exceeds size cap (wire=%d decoded=%d)", maxWireBytes, maxDecodedBytes)
		}
		limit := maxDecodedBytes
		if !isGzip && maxWireBytes < limit {
			limit = maxWireBytes
		}
		if int64(len(data)) > limit {
			data = data[:limit]
		}
		return data, true, nil
	}
	return data, false, nil
}

// FeedClientOptions configures a FeedClient instance.
type FeedClientOptions struct {
	StateDir   string // base directory containing "cache/..." files (empty disables disk cache)
	ReadOnly   bool   // true on `check --exit-code`: strictly zero MkdirAll/write/lock mutations
	UserAgent  string
	Timeout    time.Duration
	HTTPClient *http.Client // optional override (e.g. httptest server client)
	Now        func() time.Time
}

// FeedClient provides bounded conditional HTTP fetching and root-confined single-file ETag/TTL caching.
type FeedClient struct {
	stateDir   string
	readOnly   bool
	userAgent  string
	httpClient *http.Client
	nowFn      func() time.Time
}

// NewFeedClient constructs an SSRF-hardened FeedClient with explicit lifecycle cleanup.
func NewFeedClient(opts FeedClientOptions) *FeedClient {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = NewProxyAwareHTTPClient(ProxySafeClientOptions{
			Timeout:             timeout,
			AllowLoopbackTarget: false,
			FollowRedirects:     true,
			MaxRedirects:        3,
		})
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &FeedClient{
		stateDir:   strings.TrimSpace(opts.StateDir),
		readOnly:   opts.ReadOnly,
		userAgent:  strings.TrimSpace(opts.UserAgent),
		httpClient: hc,
		nowFn:      nowFn,
	}
}

// StateDir returns the configured base state directory (empty if disk caching is disabled).
func (c *FeedClient) StateDir() string {
	if c == nil {
		return ""
	}
	return c.stateDir
}

// ReadOnly reports whether disk writes are forbidden on this client.
func (c *FeedClient) ReadOnly() bool {
	return c == nil || c.readOnly
}

// Now returns the client's clock time.
func (c *FeedClient) Now() time.Time {
	if c == nil || c.nowFn == nil {
		return time.Now()
	}
	return c.nowFn()
}

// CloseIdleConnections releases idle keep-alive sockets on the underlying HTTP client.
func (c *FeedClient) CloseIdleConnections() {
	if c != nil && c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
}

// BoundedGetRequest configures FeedClient.GetBounded.
type BoundedGetRequest struct {
	URL             string
	Accept          string
	IfNoneMatch     string
	IfModifiedSince string
	MaxWireBytes    int64
	MaxDecodedBytes int64
	AllowTruncate   bool
	CheckContent    func(contentType string) error
}

// BoundedGetResponse holds the outcome of FeedClient.GetBounded.
type BoundedGetResponse struct {
	StatusCode   int
	NotModified  bool
	Body         []byte
	Truncated    bool
	ETag         string
	LastModified string
	ContentType  string
}

// GetBounded executes a bounded conditional GET with explicit `Accept-Encoding: gzip`.
func (c *FeedClient) GetBounded(ctx context.Context, req BoundedGetRequest) (BoundedGetResponse, error) {
	if c == nil || c.httpClient == nil {
		return BoundedGetResponse{}, fmt.Errorf("feed client is nil")
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		return BoundedGetResponse{}, err
	}
	if c.userAgent != "" {
		httpReq.Header.Set("User-Agent", c.userAgent)
	}
	httpReq.Header.Set("Accept-Encoding", "gzip")
	if req.Accept != "" {
		httpReq.Header.Set("Accept", req.Accept)
	}
	if req.IfNoneMatch != "" {
		httpReq.Header.Set("If-None-Match", req.IfNoneMatch)
	}
	if req.IfModifiedSince != "" {
		httpReq.Header.Set("If-Modified-Since", req.IfModifiedSince)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return BoundedGetResponse{}, err
	}
	defer resp.Body.Close()

	out := BoundedGetResponse{
		StatusCode:   resp.StatusCode,
		ETag:         strings.TrimSpace(resp.Header.Get("ETag")),
		LastModified: strings.TrimSpace(resp.Header.Get("Last-Modified")),
		ContentType:  strings.TrimSpace(resp.Header.Get("Content-Type")),
	}
	if resp.StatusCode == http.StatusNotModified {
		out.NotModified = true
		return out, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("http status %d", resp.StatusCode)
	}
	if req.CheckContent != nil {
		if cerr := req.CheckContent(out.ContentType); cerr != nil {
			return out, cerr
		}
	}
	maxWire := req.MaxWireBytes
	if maxWire <= 0 {
		maxWire = 1 << 20
	}
	maxDec := req.MaxDecodedBytes
	if maxDec <= 0 {
		maxDec = maxWire
	}
	body, trunc, rerr := ReadBoundedBody(resp, maxWire, maxDec, req.AllowTruncate)
	if rerr != nil {
		return out, rerr
	}
	out.Body = body
	out.Truncated = trunc
	return out, nil
}

// CachedFetchRequest configures FeedClient.FetchCached for single-file ETag/TTL JSON/blob envelopes.
type CachedFetchRequest struct {
	URL             string
	RelCachePath    string // relative to StateDir, e.g. "cache/sofa-v2.json"
	Accept          string
	FreshTTL        time.Duration
	StaleTTL        time.Duration
	Offline         bool
	MaxWireBytes    int64
	MaxDecodedBytes int64
	Validate        func(body []byte) bool // optional body validator before caching/returning
}

// CachedFetchResult holds the payload returned by FeedClient.FetchCached.
type CachedFetchResult struct {
	Body       []byte
	FromCache  bool
	Stale      bool
	StatusCode int
}

type cachedFeedEnvelope struct {
	SchemaVersion int       `json:"schema_version"`
	ETag          string    `json:"etag,omitempty"`
	LastModified  string    `json:"last_modified,omitempty"`
	CheckedAt     time.Time `json:"checked_at"`
	FetchedAt     time.Time `json:"fetched_at"`
	Body          []byte    `json:"body,omitempty"`
	// Feed retains compatibility with legacy sofa-v2.json cache envelopes.
	Feed json.RawMessage `json:"feed,omitempty"`
}

func (e *cachedFeedEnvelope) payload() []byte {
	if len(e.Body) > 0 {
		return e.Body
	}
	if len(e.Feed) > 0 {
		return e.Feed
	}
	return nil
}

// FetchCached fetches a single cached resource using lock-free os.Root reads, fresh TTL short-circuit,
// conditional ETag/Last-Modified 304 revalidation, stale fallback on network error, and strict ReadOnly
// short-circuiting before any MkdirAll or disk write.
func (c *FeedClient) FetchCached(ctx context.Context, req CachedFetchRequest) (CachedFetchResult, error) {
	if c == nil {
		return CachedFetchResult{}, fmt.Errorf("feed client is nil")
	}
	now := c.Now()
	maxDec := req.MaxDecodedBytes
	if maxDec <= 0 {
		maxDec = req.MaxWireBytes
	}
	if maxDec <= 0 {
		maxDec = 4 << 20
	}
	maxEnvelopeBytes := maxDec*2 + 64*1024 // accommodates base64 []byte envelope overhead

	var env cachedFeedEnvelope
	hasCache := false
	if c.stateDir != "" && req.RelCachePath != "" {
		if raw, err := state.ReadSafeFile(c.stateDir, req.RelCachePath, maxEnvelopeBytes); err == nil {
			if json.Unmarshal(raw, &env) == nil && env.SchemaVersion == 1 &&
				len(env.payload()) > 0 && int64(len(env.payload())) <= maxDec &&
				(req.Validate == nil || req.Validate(env.payload())) {
				hasCache = true
			}
		}
	}

	if hasCache && req.FreshTTL > 0 {
		if age := now.Sub(env.CheckedAt); age >= 0 && age < req.FreshTTL {
			return CachedFetchResult{Body: env.payload(), FromCache: true}, nil
		}
	}

	writeEnvelope := func(updated cachedFeedEnvelope) {
		// Short-circuit BEFORE any MkdirAll, lock, or disk write when ReadOnly or no StateDir.
		if c.readOnly || c.stateDir == "" || req.RelCachePath == "" {
			return
		}
		if out, err := json.Marshal(&updated); err == nil {
			_ = state.WriteSafeAtomic(c.stateDir, req.RelCachePath, out, 0o600)
		}
	}

	var fetchErr error
	if !req.Offline && ctx.Err() == nil {
		getReq := BoundedGetRequest{
			URL:             req.URL,
			Accept:          req.Accept,
			MaxWireBytes:    req.MaxWireBytes,
			MaxDecodedBytes: req.MaxDecodedBytes,
		}
		if hasCache {
			getReq.IfNoneMatch = env.ETag
			getReq.IfModifiedSince = env.LastModified
		}
		resp, err := c.GetBounded(ctx, getReq)
		if err == nil {
			if resp.NotModified && hasCache && (getReq.IfNoneMatch != "" || getReq.IfModifiedSince != "") {
				env.CheckedAt = now
				if resp.ETag != "" {
					env.ETag = resp.ETag
				}
				if resp.LastModified != "" {
					env.LastModified = resp.LastModified
				}
				writeEnvelope(env)
				return CachedFetchResult{Body: env.payload(), FromCache: true, StatusCode: http.StatusNotModified}, nil
			}
			if len(resp.Body) > 0 && (req.Validate == nil || req.Validate(resp.Body)) {
				newEnv := cachedFeedEnvelope{
					SchemaVersion: 1,
					ETag:          resp.ETag,
					LastModified:  resp.LastModified,
					CheckedAt:     now,
					FetchedAt:     now,
					Body:          resp.Body,
				}
				writeEnvelope(newEnv)
				return CachedFetchResult{Body: resp.Body, StatusCode: resp.StatusCode}, nil
			}
			fetchErr = fmt.Errorf("empty or invalid response payload")
		} else {
			fetchErr = err
		}
	}

	if hasCache && req.StaleTTL > 0 {
		// A 304 confirms the content is still current, even when the bytes are old.
		if age := now.Sub(env.CheckedAt); age >= 0 && age <= req.StaleTTL {
			return CachedFetchResult{Body: env.payload(), FromCache: true, Stale: true}, nil
		}
	}
	if fetchErr != nil {
		return CachedFetchResult{}, fetchErr
	}
	return CachedFetchResult{}, fmt.Errorf("cache miss while offline or cancelled")
}
