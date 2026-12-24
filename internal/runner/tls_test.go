package runner

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestTLSConfigWithCorpCA(t *testing.T) {
	const testHost = "corp-ca-verify.example.invalid"
	caPEM, leafTLSCert := generateTestCorpPKI(t, testHost)
	leafCert, err := x509.ParseCertificate(leafTLSCert.Certificate[0])
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}

	verifyLeaf := func(cfg *tls.Config) error {
		_, err := leafCert.Verify(x509.VerifyOptions{
			Roots:       cfg.RootCAs,
			DNSName:     testHost,
			CurrentTime: time.Now(),
		})
		return err
	}

	// 1. Baseline without SSL_CERT_FILE: MinVersion >= TLS 1.2, ephemeral test CA not trusted.
	t.Setenv("SSL_CERT_FILE", "")
	baseCfg := TLSConfigWithCorpCA()
	if baseCfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("TLS MinVersion = %#x, want >= TLS 1.2 (%#x)", baseCfg.MinVersion, tls.VersionTLS12)
	}
	if baseCfg.RootCAs == nil {
		t.Fatalf("expected non-nil RootCAs")
	}
	if err := verifyLeaf(baseCfg); err == nil {
		t.Fatalf("expected ephemeral test CA not to be trusted before SSL_CERT_FILE is set")
	}

	// 2. Valid PEM bundle referenced by SSL_CERT_FILE is loaded into RootCAs.
	tmp := t.TempDir()
	caFile := filepath.Join(tmp, "corp-ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", caFile)
	corpCfg := TLSConfigWithCorpCA()
	if corpCfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("corp TLS MinVersion = %#x, want >= TLS 1.2", corpCfg.MinVersion)
	}
	if err := verifyLeaf(corpCfg); err != nil {
		t.Fatalf("expected leaf cert signed by SSL_CERT_FILE CA to verify, got: %v", err)
	}

	// 3. Symlink SSL_CERT_FILE is rejected cleanly (never loaded, no panic).
	symPath := filepath.Join(tmp, "corp-ca-link.pem")
	if err := os.Symlink(caFile, symPath); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", symPath)
	symCfg := TLSConfigWithCorpCA()
	if err := verifyLeaf(symCfg); err == nil {
		t.Fatalf("expected symlink SSL_CERT_FILE to be rejected and not loaded")
	}

	// 4. Oversized (> 4 MiB) SSL_CERT_FILE is rejected cleanly without loading or panicking.
	bigPath := filepath.Join(tmp, "oversized-ca.pem")
	var bigBuf bytes.Buffer
	bigBuf.Write(caPEM)
	bigBuf.Write(bytes.Repeat([]byte("# padding\n"), (maxCorpCABytes/10)+100))
	if bigBuf.Len() <= maxCorpCABytes {
		t.Fatalf("expected oversized test buffer > %d bytes, got %d", maxCorpCABytes, bigBuf.Len())
	}
	if err := os.WriteFile(bigPath, bigBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", bigPath)
	bigCfg := TLSConfigWithCorpCA()
	if err := verifyLeaf(bigCfg); err == nil {
		t.Fatalf("expected oversized (>4 MiB) SSL_CERT_FILE to be rejected")
	}

	// 5. Unreadable, missing, relative, and directory paths fail cleanly without panicking.
	unreadPath := filepath.Join(tmp, "unreadable-ca.pem")
	if err := os.WriteFile(unreadPath, caPEM, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadPath, 0o600) })

	for _, badPath := range []string{
		unreadPath,
		filepath.Join(tmp, "does-not-exist.pem"),
		"relative/corp-ca.pem",
		tmp,
	} {
		t.Setenv("SSL_CERT_FILE", badPath)
		cfg := TLSConfigWithCorpCA()
		if cfg.MinVersion < tls.VersionTLS12 || cfg.RootCAs == nil {
			t.Fatalf("bad SSL_CERT_FILE %q returned invalid TLS config", badPath)
		}
		if badPath != unreadPath || os.Geteuid() != 0 {
			if err := verifyLeaf(cfg); err == nil {
				t.Fatalf("expected bad SSL_CERT_FILE %q not to load CA", badPath)
			}
		}
	}
}

func TestIsPublicIP(t *testing.T) {
	if state.IsPublicIP(nil) {
		t.Errorf("IsPublicIP(nil) = true, want false")
	}
	publicIPs := []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:4700:4700::1111"}
	for _, s := range publicIPs {
		if !state.IsPublicIP(net.ParseIP(s)) {
			t.Errorf("IsPublicIP(%q) = false, want true", s)
		}
	}
	blockedIPs := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "0.0.0.0", "0.1.2.3",
		"192.0.0.1", "198.18.0.1", "224.0.0.1", "255.255.255.255",
		"::1", "fc00::1", "fd12::1", "fe80::1", "ff02::1", "::",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254", "::ffff:100.64.1.1",
	}
	for _, s := range blockedIPs {
		if state.IsPublicIP(net.ParseIP(s)) {
			t.Errorf("IsPublicIP(%q) = true, want false", s)
		}
	}
}

func TestParseProxyEnvForURLDynamicAndNoProxy(t *testing.T) {
	mustURL := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", raw, err)
		}
		return u
	}

	clearProxyEnv(t)

	// Nil target and empty env return (nil, nil).
	if p, err := ParseProxyEnvForURL(nil); err != nil || p != nil {
		t.Fatalf("ParseProxyEnvForURL(nil) = (%v, %v), want (nil, nil)", p, err)
	}
	if p, err := ParseProxyEnvForURL(mustURL("https://formulae.brew.sh/api/formula.jws.json")); err != nil || p != nil {
		t.Fatalf("expected nil proxy with unset env, got (%v, %v)", p, err)
	}

	// Dynamic per-call env reading (proves no sync.Once cache staleness across t.Setenv calls).
	t.Setenv("HTTPS_PROXY", "http://proxy-one.corp.example:8080")
	p1, err := ParseProxyEnvForURL(mustURL("https://formulae.brew.sh/"))
	if err != nil || p1 == nil || p1.Host != "proxy-one.corp.example:8080" {
		t.Fatalf("first call = (%v, %v), want proxy-one.corp.example:8080", p1, err)
	}
	t.Setenv("HTTPS_PROXY", "http://proxy-two.corp.example:9090")
	p2, err := ParseProxyEnvForURL(mustURL("https://formulae.brew.sh/"))
	if err != nil || p2 == nil || p2.Host != "proxy-two.corp.example:9090" {
		t.Fatalf("second call after t.Setenv = (%v, %v), want proxy-two.corp.example:9090", p2, err)
	}

	// HTTP_PROXY applies to http:// URLs; ALL_PROXY fallback applies when scheme proxy unset.
	t.Setenv("HTTP_PROXY", "http://http-proxy.corp.example:3128")
	if p, err := ParseProxyEnvForURL(mustURL("http://example.com/")); err != nil || p == nil || p.Host != "http-proxy.corp.example:3128" {
		t.Fatalf("HTTP_PROXY lookup = (%v, %v), want http-proxy.corp.example:3128", p, err)
	}
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "socks5h://socks.corp.example:1080")
	if p, err := ParseProxyEnvForURL(mustURL("https://example.com/")); err != nil || p == nil || p.Scheme != "socks5h" || p.Host != "socks.corp.example:1080" {
		t.Fatalf("ALL_PROXY fallback = (%v, %v), want socks5h://socks.corp.example:1080", p, err)
	}

	// Comprehensive NO_PROXY matching: exact, .domain.com suffix, CIDR (v4/v6), bare IP, port-qualified, trailing dot.
	t.Setenv("HTTPS_PROXY", "http://proxy.corp.example:8080")
	t.Setenv("NO_PROXY", "exact.example.com, .corp.example, 10.0.0.0/8, 2001:db8::/32, 192.168.1.1, port-only.example.com:8443, default-https.example.com:443")

	for _, bypassed := range []string{
		"https://exact.example.com/v1",
		"https://EXACT.EXAMPLE.COM./v1",
		"https://corp.example/",
		"https://artifactory.corp.example/api",
		"https://10.42.1.5/",
		"https://192.168.1.1/",
		"https://[2001:db8::1]/",
		"https://port-only.example.com:8443/path",
		"https://default-https.example.com/implicit-443",
	} {
		if p, err := ParseProxyEnvForURL(mustURL(bypassed)); err != nil || p != nil {
			t.Errorf("expected NO_PROXY bypass for %q, got (%v, %v)", bypassed, p, err)
		}
	}

	for _, proxied := range []string{
		"https://notcorp.example/",
		"https://port-only.example.com/",
		"https://port-only.example.com:443/",
		"https://11.0.0.1/",
	} {
		if p, err := ParseProxyEnvForURL(mustURL(proxied)); err != nil || p == nil {
			t.Errorf("expected proxy for non-matching NO_PROXY target %q, got (%v, %v)", proxied, p, err)
		}
	}

	// Wildcard NO_PROXY=* bypasses every host.
	t.Setenv("NO_PROXY", "*")
	if p, err := ParseProxyEnvForURL(mustURL("https://api.github.com/")); err != nil || p != nil {
		t.Fatalf("expected NO_PROXY=* bypass, got (%v, %v)", p, err)
	}

	// Missing host and unsupported ftp:// proxy schemes return an error.
	t.Setenv("NO_PROXY", "")
	t.Setenv("HTTPS_PROXY", "http://:8080")
	if _, err := ParseProxyEnvForURL(mustURL("https://api.github.com/")); err == nil {
		t.Fatalf("expected error for proxy URL missing host")
	}
	t.Setenv("HTTPS_PROXY", "ftp://proxy.example.com:21")
	if _, err := ParseProxyEnvForURL(mustURL("https://api.github.com/")); err == nil {
		t.Fatalf("expected unsupported ftp:// proxy scheme to be rejected")
	}
}

func TestProxyAwareHTTPClientDirectAndProxiedSSRFRedirects(t *testing.T) {
	clearProxyEnv(t)

	// 1. Direct mode blocks private, CGNAT, loopback, link-local, metadata, cleartext, userinfo, and internal hosts.
	directClient := NewProxyAwareHTTPClient(ProxySafeClientOptions{Timeout: 3 * time.Second})
	for _, blocked := range []string{
		"https://127.0.0.1/",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.1/",
		"https://192.168.1.1/",
		"https://172.16.0.1/",
		"https://100.64.0.1/",
		"https://[::1]/",
		"https://[fe80::1]/",
		"https://[fc00::1]/",
		"http://example.com/",
		"https://user:pass@example.com/",
		"https://printer.local/",
		"https://service.internal/",
		"https://localhost/",
	} {
		if _, err := directClient.Get(blocked); err == nil {
			t.Errorf("direct mode must reject %q", blocked)
		}
	}

	// 2. Proxied mode: local loopback CONNECT proxy with ephemeral CA in SSL_CERT_FILE.
	const targetHost = "updates-test.example.invalid"
	caPEM, leafCert := generateTestCorpPKI(t, targetHost)
	caFile := filepath.Join(t.TempDir(), "corp-ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", caFile)

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		if r.Method != http.MethodConnect {
			http.Error(w, "CONNECT required", http.StatusMethodNotAllowed)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		if _, err := conn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
			return
		}
		tlsConn := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{leafCert}})
		defer tlsConn.Close()
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		req, err := http.ReadRequest(bufio.NewReader(tlsConn))
		if err != nil {
			return
		}
		_ = req.Body.Close()

		var respStr string
		switch req.URL.Path {
		case "/ok":
			respStr = "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"
		case "/redir-http":
			respStr = "HTTP/1.1 302 Found\r\nLocation: http://" + targetHost + "/plain\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
		case "/redir-metadata":
			respStr = "HTTP/1.1 302 Found\r\nLocation: https://169.254.169.254/latest/meta-data/\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
		case "/redir-local":
			respStr = "HTTP/1.1 302 Found\r\nLocation: https://nas.local/admin\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
		case "/redir-userinfo":
			respStr = "HTTP/1.1 302 Found\r\nLocation: https://admin:secret@" + targetHost + "/ok\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
		case "/redir-loop":
			respStr = "HTTP/1.1 302 Found\r\nLocation: https://" + targetHost + "/redir-loop\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
		default:
			respStr = "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
		}
		_, _ = tlsConn.Write([]byte(respStr))
	}))
	defer proxySrv.Close()

	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	proxyClient := NewProxyAwareHTTPClient(ProxySafeClientOptions{
		Timeout:         5 * time.Second,
		FollowRedirects: true,
		MaxRedirects:    2,
	})

	// Authorized loopback proxy succeeds for valid external HTTPS target.
	resp, err := proxyClient.Get("https://" + targetHost + "/ok")
	if err != nil {
		t.Fatalf("expected proxied HTTPS request to succeed, got: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("unexpected proxied response: status=%d body=%q", resp.StatusCode, string(body))
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("expected 1 proxy hit, got %d", proxyHits.Load())
	}

	// Forbidden target URLs MUST be blocked BEFORE contacting the proxy.
	for _, badTarget := range []string{
		"http://" + targetHost + "/ok",
		"https://user:pass@" + targetHost + "/ok",
		"https://printer.local/",
		"https://corp.internal/",
		"https://localhost/",
		"https://foo.localhost/",
		"https://169.254.169.254/",
		"https://127.0.0.1/",
		"https://10.0.0.1/",
		"https://[::1]/",
	} {
		if _, err := proxyClient.Get(badTarget); err == nil {
			t.Errorf("proxied mode must reject forbidden target %q", badTarget)
		}
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("forbidden targets must never contact proxy (hits=%d, want 1)", proxyHits.Load())
	}

	// NO_PROXY private IPs MUST also be blocked without contacting proxy.
	t.Setenv("NO_PROXY", "10.0.0.0/8,192.168.1.1")
	for _, priv := range []string{"https://10.0.0.5/", "https://192.168.1.1/"} {
		if _, err := proxyClient.Get(priv); err == nil {
			t.Errorf("expected NO_PROXY private target %q to be blocked", priv)
		}
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("NO_PROXY private targets must not contact proxy (hits=%d, want 1)", proxyHits.Load())
	}
	t.Setenv("NO_PROXY", "")

	// Redirects to forbidden schemes/hosts/IPs/userinfo MUST be blocked by CheckRedirect.
	for _, redirPath := range []string{"/redir-http", "/redir-metadata", "/redir-local", "/redir-userinfo"} {
		hitsBefore := proxyHits.Load()
		_, err := proxyClient.Get("https://" + targetHost + redirPath)
		if err == nil {
			t.Errorf("expected redirect from %s to be blocked", redirPath)
			continue
		}
		if !strings.Contains(err.Error(), "blocked redirect") {
			t.Errorf("expected 'blocked redirect' error for %s, got: %v", redirPath, err)
		}
		// Only the initial request hits the proxy; the forbidden redirect target is NEVER followed.
		if proxyHits.Load() != hitsBefore+1 {
			t.Errorf("redirect %s made unexpected extra proxy hits: before=%d after=%d", redirPath, hitsBefore, proxyHits.Load())
		}
	}

	// MaxRedirects cap stops redirect loops cleanly.
	if _, err := proxyClient.Get("https://" + targetHost + "/redir-loop"); err == nil || !strings.Contains(err.Error(), "stopped after 2 redirects") {
		t.Errorf("expected redirect loop to stop after 2 redirects, got: %v", err)
	}

	// 3. Proxy pointing at cloud metadata IP is rejected inside DialContext.
	t.Setenv("HTTPS_PROXY", "http://169.254.169.254:8080")
	if _, err := proxyClient.Get("https://" + targetHost + "/ok"); err == nil || !strings.Contains(err.Error(), "blocked unsafe proxy IP") {
		t.Errorf("expected metadata proxy IP to be blocked, got: %v", err)
	}
}

func TestProxyRoundTripRejectsPrivateDestinationAllowsRFC1918Proxy(t *testing.T) {
	clearProxyEnv(t)
	origLookup := lookupIPAddr
	t.Cleanup(func() { lookupIPAddr = origLookup })

	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		http.Error(w, "unexpected proxy contact", http.StatusInternalServerError)
	}))
	defer proxySrv.Close()

	t.Setenv("HTTPS_PROXY", proxySrv.URL)
	client := NewProxyAwareHTTPClient(ProxySafeClientOptions{Timeout: 3 * time.Second})

	blockedCases := []struct {
		name string
		ip   string
	}{
		{"rfc1918-10", "10.0.0.5"},
		{"rfc1918-172", "172.16.0.5"},
		{"rfc1918-192", "192.168.1.5"},
		{"cgnat", "100.64.0.5"},
		{"ipv6-ula", "fd12::1"},
		{"loopback", "127.0.0.1"},
	}
	for _, tc := range blockedCases {
		t.Run("block_"+tc.name, func(t *testing.T) {
			lookupIPAddr = func(_ context.Context, host string) ([]net.IPAddr, error) {
				if host == "rebind.example.invalid" {
					return []net.IPAddr{{IP: net.ParseIP(tc.ip)}}, nil
				}
				return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
			}
			_, err := client.Get("https://rebind.example.invalid/secret")
			if err == nil || !strings.Contains(err.Error(), "blocked unsafe destination IP") {
				t.Fatalf("destination %s (%s): expected blocked unsafe destination IP, got %v", tc.name, tc.ip, err)
			}
		})
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("blocked private/CGNAT/ULA destinations must never contact proxy (hits=%d)", proxyHits.Load())
	}

	// RFC1918 proxy servers must remain allowed through DialContext, while metadata proxy IPs stay blocked.
	rt, ok := client.Transport.(*proxyAwareRoundTripper)
	if !ok || rt.base == nil || rt.base.DialContext == nil {
		t.Fatalf("expected *proxyAwareRoundTripper with DialContext")
	}
	for _, proxyIP := range []string{"10.20.30.40", "172.16.2.3", "192.168.10.20"} {
		ctx, cancel := context.WithCancel(context.Background())
		ctx = context.WithValue(ctx, authorizedProxyKey{}, "corp-proxy.example.invalid:8080")
		lookupIPAddr = func(_ context.Context, host string) ([]net.IPAddr, error) {
			cancel()
			return []net.IPAddr{{IP: net.ParseIP(proxyIP)}}, nil
		}
		_, err := rt.base.DialContext(ctx, "tcp", "corp-proxy.example.invalid:8080")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("RFC1918 proxy %s should pass DialContext IP policy and hit canceled dial, got: %v", proxyIP, err)
		}
	}

	// Metadata proxy IP must still be blocked by DialContext before dialing (even with canceled dial ctx).
	ctx, cancel := context.WithCancel(context.Background())
	ctx = context.WithValue(ctx, authorizedProxyKey{}, "corp-proxy.example.invalid:8080")
	lookupIPAddr = func(_ context.Context, host string) ([]net.IPAddr, error) {
		cancel()
		return []net.IPAddr{{IP: net.ParseIP("169.254.169.254")}}, nil
	}
	if _, err := rt.base.DialContext(ctx, "tcp", "corp-proxy.example.invalid:8080"); err == nil || !strings.Contains(err.Error(), "blocked unsafe proxy IP") {
		t.Fatalf("metadata proxy IP must still be blocked before dial, got: %v", err)
	}
}

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
	}
}

func generateTestCorpPKI(t *testing.T, dnsName string) (caPEM []byte, leafCert tls.Certificate) {
	t.Helper()
	now := time.Now()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "macup-test-corp-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	leafCertPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	leafKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER})
	leafCert, err = tls.X509KeyPair(leafCertPEM, leafKeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return caPEM, leafCert
}
