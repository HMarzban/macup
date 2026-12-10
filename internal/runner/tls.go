package runner

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const maxCorpCABytes = 4 << 20 // 4 MiB cap on corporate CA bundle files

type authorizedProxyKey struct{}
type resolvedProxyURLKey struct{}

// ProxySafeClientOptions configures NewProxyAwareHTTPClient.
type ProxySafeClientOptions struct {
	Timeout             time.Duration
	AllowLoopbackTarget bool
	FollowRedirects     bool
	MaxRedirects        int
}

// TLSConfigWithCorpCA returns a TLS 1.2+ config seeded with the macOS system cert pool
// plus any corporate CA PEM bundle referenced by SSL_CERT_FILE (working around Go on
// Darwin ignoring SSL_CERT_FILE by default).
func TLSConfigWithCorpCA() *tls.Config {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	appendCorpCA(pool, strings.TrimSpace(os.Getenv("SSL_CERT_FILE")))
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
	}
}

func appendCorpCA(pool *x509.CertPool, certFile string) {
	if certFile == "" || !filepath.IsAbs(certFile) {
		return
	}
	f, err := os.OpenFile(certFile, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > maxCorpCABytes {
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCorpCABytes+1))
	if err != nil || len(data) > maxCorpCABytes {
		return
	}
	pool.AppendCertsFromPEM(data)
}

func isLoopbackHostName(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// IsPublicIP reports whether ip is a globally routable public unicast IP address.
// It rejects loopback, private RFC1918/ULA, link-local, multicast, unspecified,
// CGNAT (100.64.0.0/10), 0.0.0.0/8, 192.0.0.0/24, 198.18.0.0/15, reserved 240.0.0.0/4,
// and IPv4-mapped IPv6 addresses resolving to any non-public IPv4 range.
func IsPublicIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	if addr.Is4() {
		v4 := addr.As4()
		switch {
		case v4[0] == 0: // 0.0.0.0/8 ("this" network)
			return false
		case v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127: // 100.64.0.0/10 (RFC 6598 CGNAT)
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // 192.0.0.0/24 (IETF protocol assignments)
			return false
		case v4[0] == 198 && (v4[1] == 18 || v4[1] == 19): // 198.18.0.0/15 (benchmarking)
			return false
		case v4[0] >= 240: // 240.0.0.0/4 (reserved / broadcast)
			return false
		}
		return true
	}
	v6 := addr.As16()
	// 64:ff9b::/96 (RFC 6052 NAT64) and 64:ff9b:1::/48 (RFC 8215 local-use NAT64)
	if v6[0] == 0x00 && v6[1] == 0x64 && v6[2] == 0xff && v6[3] == 0x9b {
		if (v6[4] == 0 && v6[5] == 0 && v6[6] == 0 && v6[7] == 0 && v6[8] == 0 && v6[9] == 0 && v6[10] == 0 && v6[11] == 0) ||
			(v6[4] == 0 && v6[5] == 0x01) {
			return false
		}
	}
	// 2001:db8::/32 (RFC 3849 documentation)
	if v6[0] == 0x20 && v6[1] == 0x01 && v6[2] == 0x0d && v6[3] == 0xb8 {
		return false
	}
	return true
}

// isMetadataOrNonRoutableIP rejects link-local/cloud metadata (169.254.0.0/16, fe80::/10),
// unspecified (0.0.0.0/8, ::), broadcast, and multicast addresses even when using a corporate proxy.
func isMetadataOrNonRoutableIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() && !addr.IsLoopback() {
		return true
	}
	return addr.Is4() && addr.As4()[0] == 0
}

// ValidateExternalURL enforces HTTPS-only external targets (optionally permitting HTTP/HTTPS
// loopback targets when allowLoopback is true), rejecting credentials, internal hostnames,
// and non-public literal IP addresses.
func ValidateExternalURL(rawURL string, allowLoopback bool) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("empty URL")
	}
	for _, r := range rawURL {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return nil, fmt.Errorf("control character or space in URL")
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.User != nil {
		return nil, fmt.Errorf("userinfo not allowed in URL")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, fmt.Errorf("missing host in URL")
	}
	if strings.Contains(host, "%") {
		return nil, fmt.Errorf("zone-scoped host not allowed")
	}
	isLoopbackHost := isLoopbackHostName(host)
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && allowLoopback && isLoopbackHost) {
		return nil, fmt.Errorf("URL must use https:// (got %q)", u.Scheme)
	}
	if host == "localhost" {
		if !allowLoopback {
			return nil, fmt.Errorf("internal hostname %q rejected", host)
		}
		return u, nil
	}
	if strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, fmt.Errorf("internal hostname %q rejected", host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if allowLoopback && addr.IsLoopback() {
			return u, nil
		}
		if !IsPublicIP(addr.AsSlice()) {
			return nil, fmt.Errorf("non-public IP %q rejected", host)
		}
	}
	return u, nil
}

// ParseProxyEnvForURL resolves the proxy URL for target dynamically from process
// environment variables (HTTPS_PROXY/HTTP_PROXY/ALL_PROXY/NO_PROXY) on every call.
func ParseProxyEnvForURL(target *url.URL) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	if noProxy := getEnvFirst("NO_PROXY", "no_proxy"); noProxy != "" && matchesNoProxy(target, noProxy) {
		return nil, nil
	}
	var rawProxy string
	switch strings.ToLower(target.Scheme) {
	case "https":
		rawProxy = getEnvFirst("HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy")
	case "http":
		rawProxy = getEnvFirst("HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy")
	default:
		rawProxy = getEnvFirst("ALL_PROXY", "all_proxy")
	}
	if rawProxy == "" {
		return nil, nil
	}
	u, err := url.Parse(rawProxy)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URL: %s", RedactSecrets(err.Error()))
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
	if strings.TrimSpace(u.Hostname()) == "" {
		return nil, fmt.Errorf("invalid proxy URL: missing host")
	}
	return u, nil
}

func getEnvFirst(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func matchesNoProxy(target *url.URL, noProxy string) bool {
	targetHost := strings.ToLower(strings.TrimSuffix(target.Hostname(), "."))
	if targetHost == "" {
		return false
	}
	targetPort := target.Port()
	if targetPort == "" {
		if strings.EqualFold(target.Scheme, "https") {
			targetPort = "443"
		} else {
			targetPort = "80"
		}
	}
	targetAddr, targetErr := netip.ParseAddr(targetHost)
	targetIsIP := targetErr == nil
	if targetIsIP {
		targetAddr = targetAddr.Unmap()
	}

	for _, entry := range strings.Split(noProxy, ",") {
		p := strings.TrimSpace(entry)
		if p == "" {
			continue
		}
		if p == "*" {
			return true
		}
		if strings.Contains(p, "/") {
			if prefix, err := netip.ParsePrefix(p); err == nil && targetIsIP && prefix.Contains(targetAddr) {
				return true
			}
			continue
		}
		if pHost, pPort, err := net.SplitHostPort(p); err == nil {
			if pPort != "" && pPort != targetPort {
				continue
			}
			p = pHost
		}
		p = strings.TrimPrefix(strings.TrimSuffix(p, "]"), "[")
		p = strings.ToLower(strings.TrimSuffix(p, "."))
		if p == "" {
			continue
		}
		if addr, err := netip.ParseAddr(p); err == nil {
			if targetIsIP && addr.Unmap() == targetAddr {
				return true
			}
			continue
		}
		p = strings.TrimPrefix(p, "*")
		bare := strings.TrimPrefix(p, ".")
		if bare != "" && (targetHost == bare || strings.HasSuffix(targetHost, "."+bare)) {
			return true
		}
	}
	return false
}

func canonicalProxyAddr(u *url.URL) string {
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}

type proxyAwareRoundTripper struct {
	base          *http.Transport
	allowLoopback bool
}

func (rt *proxyAwareRoundTripper) CloseIdleConnections() {
	if rt != nil && rt.base != nil {
		rt.base.CloseIdleConnections()
	}
}

func (rt *proxyAwareRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, fmt.Errorf("nil request or URL")
	}
	if _, err := ValidateExternalURL(req.URL.String(), rt.allowLoopback); err != nil {
		return nil, err
	}
	proxyURL, err := ParseProxyEnvForURL(req.URL)
	if err != nil {
		return nil, err
	}

	ctx := context.WithValue(req.Context(), resolvedProxyURLKey{}, proxyURL)
	if proxyURL == nil {
		ctx = context.WithValue(ctx, authorizedProxyKey{}, "")
		return rt.base.RoundTrip(req.Clone(ctx))
	}
	host := req.URL.Hostname()
	if _, parseErr := netip.ParseAddr(host); parseErr != nil {
		dnsCtx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		ips, lookupErr := net.DefaultResolver.LookupIPAddr(dnsCtx, host)
		cancel()
		if lookupErr == nil {
			for _, ip := range ips {
				if isMetadataOrNonRoutableIP(ip.IP) || (!rt.allowLoopback && ip.IP.IsLoopback()) {
					return nil, fmt.Errorf("blocked unsafe destination IP %s for %s", ip.IP, host)
				}
			}
		}
	}
	ctx = context.WithValue(ctx, authorizedProxyKey{}, canonicalProxyAddr(proxyURL))
	return rt.base.RoundTrip(req.Clone(ctx))
}

// NewProxyAwareHTTPClient builds an SSRF-hardened, corporate-CA and corporate-proxy
// aware HTTP client using only standard library primitives.
func NewProxyAwareHTTPClient(opts ProxySafeClientOptions) *http.Client {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	dialTimeout := timeout
	if dialTimeout > 10*time.Second {
		dialTimeout = 10 * time.Second
	}
	dialer := &net.Dialer{Timeout: dialTimeout, KeepAlive: 15 * time.Second}

	tr := &http.Transport{
		TLSClientConfig:       TLSConfigWithCorpCA(),
		TLSHandshakeTimeout:   dialTimeout,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
		Proxy: func(r *http.Request) (*url.URL, error) {
			if p, ok := r.Context().Value(resolvedProxyURLKey{}).(*url.URL); ok {
				return p, nil
			}
			return ParseProxyEnvForURL(r.URL)
		},
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("DNS lookup failed for %s", host)
			}
			allowedProxy, _ := ctx.Value(authorizedProxyKey{}).(string)
			validIPs := make([]net.IP, 0, len(ips))
			if allowedProxy != "" && strings.EqualFold(addr, allowedProxy) {
				for _, ip := range ips {
					if isMetadataOrNonRoutableIP(ip.IP) {
						return nil, fmt.Errorf("blocked unsafe proxy IP %s for %s", ip.IP, host)
					}
					validIPs = append(validIPs, ip.IP)
				}
			} else {
				for _, ip := range ips {
					if opts.AllowLoopbackTarget && ip.IP.IsLoopback() {
						validIPs = append(validIPs, ip.IP)
						continue
					}
					if !IsPublicIP(ip.IP) {
						return nil, fmt.Errorf("blocked non-public destination IP %s for %s", ip.IP, host)
					}
					validIPs = append(validIPs, ip.IP)
				}
			}
			var lastErr error
			for _, ip := range validIPs {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
				if ctx.Err() != nil {
					break
				}
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, fmt.Errorf("blocked non-public destination IP for %s", host)
		},
	}

	checkRedirect := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if opts.FollowRedirects {
		maxRedir := opts.MaxRedirects
		if maxRedir <= 0 {
			maxRedir = 5
		}
		checkRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedir {
				return fmt.Errorf("stopped after %d redirects", maxRedir)
			}
			if _, err := ValidateExternalURL(req.URL.String(), opts.AllowLoopbackTarget); err != nil {
				return fmt.Errorf("blocked redirect: %w", err)
			}
			return nil
		}
	}

	return &http.Client{
		Timeout: timeout,
		Transport: &proxyAwareRoundTripper{
			base:          tr,
			allowLoopback: opts.AllowLoopbackTarget,
		},
		CheckRedirect: checkRedirect,
	}
}
