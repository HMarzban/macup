package providers

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"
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

// isPublicIP rejects loopback, private RFC1918/ULA, link-local (169.254/16, fe80::/10),
// unspecified, multicast, and CGNAT/reserved addresses to prevent SSRF.
func isPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	// Reject RFC 6598 CGNAT (100.64.0.0/10) as well.
	if ip.Is4() {
		b := ip.As4()
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return false
		}
	}
	return true
}

// ValidatePublicHTTPSURL enforces HTTPS-only public hosts (no credentials, no localhost/.local/.internal,
// and no private/loopback/link-local literal IPs) for untrusted Sparkle/Electron feed & download URLs.
func ValidatePublicHTTPSURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty url")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return nil, fmt.Errorf("control char in url")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("non-https scheme %q", u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("userinfo not allowed")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return nil, fmt.Errorf("missing host")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, fmt.Errorf("internal hostname rejected")
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicIP(ip) {
			return nil, fmt.Errorf("non-public IP rejected")
		}
	}
	return u, nil
}

// newSafeExternalHTTPClient returns an HTTP client for untrusted Sparkle/Electron feeds
// with DNS-validated DialContext (blocking SSRF & DNS rebinding) and HTTPS-only redirect validation.
func newSafeExternalHTTPClient(timeout time.Duration, followRedirects bool) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 15 * time.Second}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("resolve %s: %w", host, err)
			}
			var chosen netip.Addr
			for _, ip := range ips {
				if !isPublicIP(ip) {
					return nil, fmt.Errorf("refusing connection to non-public IP %s", ip)
				}
				if !chosen.IsValid() {
					chosen = ip
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(chosen.String(), port))
		},
	}
	checkRedirect := func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if followRedirects {
		checkRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			if _, err := ValidatePublicHTTPSURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		}
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     tr,
		CheckRedirect: checkRedirect,
	}
}
