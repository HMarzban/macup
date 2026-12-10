package providers

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

var (
	reNodeVersion = regexp.MustCompile(`^v\d+\.\d+\.\d+(?:-[A-Za-z0-9.]+)?$`)
	reSafeSlug    = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	reBrewToken   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._+/-]*$`)
)

// IsValidNodeVersion validates a Node.js version tag (e.g. "v22.13.1") before passing to nvm.
func IsValidNodeVersion(v string) bool {
	return reNodeVersion.MatchString(strings.TrimSpace(v))
}

// IsValidSlug validates owner/repo/channel identifiers from Electron app-update.yml.
func IsValidSlug(s string) bool {
	s = strings.TrimSpace(s)
	return s != "" && s != "." && s != ".." && !strings.Contains(s, "..") && reSafeSlug.MatchString(s)
}

// IsValidBrewToken rejects leading-dash flags, traversal segments, and whitespace in Homebrew tokens.
func IsValidBrewToken(tok string) bool {
	tok = strings.TrimSpace(tok)
	if !reBrewToken.MatchString(tok) || strings.Contains(tok, "..") {
		return false
	}
	return true
}

// IsValidGoModulePath strictly validates Go module/package import paths read from binary buildinfo.
func IsValidGoModulePath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "-") || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return false
	}
	segs := strings.Split(p, "/")
	if len(segs) == 0 || !strings.Contains(segs[0], ".") {
		return false
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for _, r := range seg {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
				r == '.' || r == '_' || r == '-' || r == '~') {
				return false
			}
		}
	}
	return true
}

// MatchGoPrivatePatterns implements Go's module.MatchPrefixPatterns semantics across
// comma-separated GOPRIVATE / GONOPROXY / GONOSUMDB globs (where '*' matches within a path segment).
func MatchGoPrivatePatterns(modPath string, lists ...string) bool {
	modParts := strings.Split(modPath, "/")
	for _, rawList := range lists {
		for _, pat := range strings.Split(rawList, ",") {
			pat = strings.TrimSpace(pat)
			if pat == "" {
				continue
			}
			if pat == "*" {
				return true
			}
			pat = strings.TrimRight(pat, "/")
			if pat == "" {
				continue
			}
			patParts := strings.Split(pat, "/")
			if len(modParts) < len(patParts) {
				continue
			}
			prefix := strings.Join(modParts[:len(patParts)], "/")
			if ok, _ := path.Match(pat, prefix); ok {
				return true
			}
		}
	}
	return false
}

// ValidatePublicHTTPSURL enforces HTTPS-only public hosts (no credentials, no localhost/.local/.internal,
// and no private/loopback/link-local literal IPs) for untrusted Sparkle/Electron feed & download URLs.
func ValidatePublicHTTPSURL(raw string) (*url.URL, error) {
	return runner.ValidateExternalURL(raw, false)
}

// newSafeExternalHTTPClient returns an HTTP client for untrusted Sparkle/Electron feeds
// with DNS-validated DialContext (blocking SSRF & DNS rebinding), corporate proxy and CA
// support, and HTTPS-only redirect validation.
func newSafeExternalHTTPClient(timeout time.Duration, followRedirects bool) *http.Client {
	return runner.NewProxyAwareHTTPClient(runner.ProxySafeClientOptions{
		Timeout:             timeout,
		AllowLoopbackTarget: false,
		FollowRedirects:     followRedirects,
		MaxRedirects:        3,
	})
}

// readBoundedHTTPBody enforces two-layer wire + decompressed size caps (blocking gzip header
// FNAME/FCOMMENT OOM and concatenated empty-member CPU bombs via gz.Multistream(false)).
// Callers using gzip must explicitly set `req.Header.Set("Accept-Encoding", "gzip")` so Go's
// http.Transport does not auto-wrap resp.Body before maxWireBytes is applied.
func readBoundedHTTPBody(resp *http.Response, maxWireBytes, maxDecodedBytes int64, allowTruncate bool) ([]byte, bool, error) {
	if resp == nil || resp.Body == nil {
		return nil, false, fmt.Errorf("empty http response")
	}
	wire := io.LimitReader(resp.Body, maxWireBytes+1)
	var reader io.Reader = wire
	var gz *gzip.Reader
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("Content-Encoding")), "gzip") {
		var err error
		gz, err = gzip.NewReader(wire)
		if err != nil {
			return nil, false, err
		}
		gz.Multistream(false)
		defer gz.Close()
		reader = gz
	}
	data, err := io.ReadAll(io.LimitReader(reader, maxDecodedBytes+1))
	if err != nil {
		return nil, false, err
	}
	truncated := int64(len(data)) > maxDecodedBytes
	if truncated {
		if !allowTruncate {
			return nil, true, fmt.Errorf("response exceeds %d byte cap", maxDecodedBytes)
		}
		data = data[:maxDecodedBytes]
	}
	return data, truncated, nil
}
