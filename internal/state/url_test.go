package state

import (
	"net"
	"strings"
	"testing"
)

func TestValidateExternalURLBlocksAllBypassVectors(t *testing.T) {
	t.Parallel()
	blocked := []string{
		"",
		"http://example.com/feed.xml",
		"file:///etc/passwd",
		"https://user:pass@example.com/",
		"https://evil.com\\@github.com/",
		"https://example.com:0/feed",
		"https://example.com:99999/feed",
		// Legacy inet_aton numeric, octal, hex, and shorthand IPv4 bypasses
		"https://2130706433/",
		"https://0x7f000001/",
		"https://0177.0.0.1/",
		"https://127.1/",
		"https://0xa9fea9fe/",
		"https://169.254.43518/",
		"https://0/",
		// Non-ASCII / UTS#46 fullwidth & ideographic-dot bypasses
		"https://１２７.０.０.１/",
		"https://ｌｏｃａｌｈｏｓｔ/",
		"https://localhost。/",
		"https://foo。local/",
		// Multiple trailing dots & leading dots
		"https://localhost../",
		"https://127.0.0.1../",
		"https://foo.local../",
		"https://.example.com/",
		// Dotless internal hostnames
		"https://metadata/",
		"https://intranet/",
		// Internal suffixes
		"https://localhost/",
		"https://a.localhost/",
		"https://printer.local/",
		"https://corp.internal/",
		"https://router.home.arpa/",
		// Zone-scoped IPv6
		"https://[fe80::1%25en0]/",
		"https://[::1%25lo0]/",
		// Special-purpose IPv4 & IPv6 ranges
		"https://[::ffff:0:127.0.0.1]/",
		"https://[::127.0.0.1]/",
		"https://[2002:7f00:0001::1]/",
		"https://[2001::1]/",
		"https://[2001:2::1]/",
		"https://[100::1]/",
		"https://[64:ff9b::1]/",
		"https://[64:ff9b:1::1]/",
		"https://[2001:db8::1]/",
		"https://192.0.2.1/",
		"https://198.51.100.1/",
		"https://203.0.113.1/",
		"https://100.64.0.1/",
		"https://169.254.169.254/latest/meta-data/",
		// Control, C1, Bidi, and oversized (>4096)
		"https://example.com/\u202eevil",
		"https://example.com/\u0085evil",
		"https://example.com/" + strings.Repeat("a", 4100),
	}
	for _, raw := range blocked {
		if u, err := ValidateExternalURL(raw, false); err == nil {
			t.Errorf("ValidateExternalURL(%q, false) succeeded (%v), want error", raw, u)
		}
		if _, ok := ValidatePublicHTTPSURL(raw); ok {
			t.Errorf("ValidatePublicHTTPSURL(%q) returned ok=true, want false", raw)
		}
	}

	// Legitimate public URLs (including custom port, 3000-byte signed CDN URL, single trailing dot, public IP).
	allowed := []string{
		"https://updates.example.com/appcast.xml",
		"https://updates.example.com./appcast.xml",
		"https://ntfy.example.com:8443/topic",
		"https://1.1.1.1/dns-query",
		"https://cdn.example.com/pkg.zip?sig=" + strings.Repeat("a", 3000),
	}
	for _, raw := range allowed {
		if _, err := ValidateExternalURL(raw, false); err != nil {
			t.Errorf("ValidateExternalURL(%q, false) failed unexpectedly: %v", raw, err)
		}
	}

	// allowLoopback=true permits explicit http/https loopback & localhost only, still blocking metadata/non-public IPs.
	for _, loopOK := range []string{"http://127.0.0.1:8080/hook", "http://localhost:9000/test", "https://[::1]:8443/"} {
		if _, err := ValidateExternalURL(loopOK, true); err != nil {
			t.Errorf("ValidateExternalURL(%q, true) failed: %v", loopOK, err)
		}
	}
	for _, loopBad := range []string{"http://169.254.169.254/", "http://example.com/", "https://2130706433/", "https://metadata/"} {
		if _, err := ValidateExternalURL(loopBad, true); err == nil {
			t.Errorf("ValidateExternalURL(%q, true) must stay blocked", loopBad)
		}
	}

	// Direct IsPublicIP verification on special-purpose IPv6/IPv4 ranges.
	if !IsPublicIP(net.ParseIP("1.1.1.1")) || !IsPublicIP(net.ParseIP("2606:4700:4700::1111")) {
		t.Fatal("expected public Cloudflare IPs to pass IsPublicIP")
	}
	for _, nonPub := range []string{"::ffff:0:127.0.0.1", "::127.0.0.1", "2002:7f00:0001::1", "2001::1", "100::1", "192.0.2.1", "198.51.100.1", "203.0.113.1"} {
		if IsPublicIP(net.ParseIP(nonPub)) {
			t.Errorf("IsPublicIP(%q) = true, want false", nonPub)
		}
	}
}

func FuzzValidateExternalURL(f *testing.F) {
	seeds := []string{
		"https://updates.example.com/appcast.xml",
		"https://2130706433/",
		"https://0x7f000001/",
		"https://localhost../",
		"https://[fe80::1%25en0]/",
		"https://[::ffff:0:127.0.0.1]/",
		"https://１２７.０.０.１/",
		"http://127.0.0.1:8080/",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := ValidateExternalURL(raw, false)
		if err != nil {
			return
		}
		if !strings.EqualFold(u.Scheme, "https") {
			t.Fatalf("accepted non-https scheme %q from %q", u.Scheme, raw)
		}
		if u.User != nil {
			t.Fatalf("accepted userinfo from %q", raw)
		}
		host := u.Hostname()
		if host == "" || strings.Contains(host, "%") || strings.Contains(host, "..") {
			t.Fatalf("accepted unsafe host %q from %q", host, raw)
		}
		for _, r := range host {
			if r < 0x21 || r > 0x7e {
				t.Fatalf("accepted non-ASCII host %q from %q", host, raw)
			}
		}
	})
}
