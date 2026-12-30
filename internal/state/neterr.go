package state

import "strings"

// TransientKind classifies why a command failure is eligible for automatic retry.
type TransientKind uint8

const (
	TransientNone TransientKind = iota
	TransientNetwork
	TransientLock
)

// hardDenyPatterns matches permanent auth, proxy-auth, captive-portal, integrity, TLS
// certificate, and local/build failures that must NEVER be retried automatically.
var hardDenyPatterns = []string{
	"401 unauthorized", "bad credentials", "403 forbidden", "proxy authentication required",
	"511 network authentication required", "cf-mitigated", "attention required! | cloudflare",
	"api rate limit exceeded", "404 not found", "410 gone",
	"permission denied (publickey)", "authentication failed", "not signed in",
	"asderrordomain", "pkinstallerrordomain",
	"sha256 mismatch", "checksum mismatch", "does not match expected sha256", "checksum does not match",
	"team-id!", "curl: (60)", "unknown authority", "self-signed certificate", "self signed certificate",
	"unable to get local issuer certificate", "unable to verify the first certificate",
	"certificate has expired", "certificate verify failed",
	"first record does not look like a tls handshake", "x509:",
	"no space left on device", "enospc", "disk full", "read-only file system",
	"no available formula", "no cask with this name", "failed to build from source",
	"syntax error", "parse error", "command not found",
}

// lockErrorPatterns matches local Homebrew lock contention (never tagged "network"
// and never routed through NetworkGate).
var lockErrorPatterns = []string{
	"another brew process", "another active homebrew process",
	"lock has already been acquired", "blocking lock", "homebrew process is already running",
	"has already locked",
}

// sudoRefusalPatterns match sudo stopping an install for want of a password.
var sudoRefusalPatterns = []string{
	"a password is required", "a terminal is required to read the password", "no askpass program specified",
	"no password was provided", "incorrect password attempt",
}

// IsSudoRefusal reports whether a command failed because sudo could not authenticate.
func IsSudoRefusal(output string) bool {
	return containsAnySub(strings.ToLower(output), sudoRefusalPatterns...)
}

// networkErrorPatterns matches transient network, DNS, TLS transport drop, HTTP 5xx/429,
// and ecosystem-specific connection errors (bare "timeout" and broad "tls handshake" excluded).
var networkErrorPatterns = []string{
	"timed out", "i/o timeout", "etimedout", "request timeout", "tls handshake timeout",
	"context deadline exceeded", "awaiting headers", "client.timeout exceeded",
	"socket hang up", "err_socket_timeout", "network timeout", "gateway timeout", "524 a timeout occurred",
	"econnreset", "econnaborted", "connection reset", "unexpected eof", "early eof",
	"remote end hung up unexpectedly", "connection closed by", "closed by remote host",
	"connection closed before message completed", "unexpected end of file from server",
	"err_stream_premature_close", "enetunreach", "ehostunreach", "ehostdown", "enetdown",
	"network is unreachable", "network is down", "no route to host", "host is down",
	"network unreachable", "network connection was lost",
	"internet connection appears to be offline", "not connected to the internet", "no active network route",
	"could not resolve host", "couldn't resolve host", "no such host", "nodename nor servname provided",
	"temporary failure", "name or service not known", "eai_again", "enotfound",
	"dns lookup failed", "dns error:", "failed to lookup address information", "getaddrinfo", "server misbehaving",
	"curl: (6)", "curl: (18)", "curl: (28)", "curl: (35)", "curl: (52)", "curl: (55)", "curl: (56)", "curl: (92)",
	"recv failure", "send failure", "rpc failed; curl",
	"stream was not closed cleanly", "http2: client connection lost", "http2: server sent goaway",
	"429 too many requests", "status 429", "500 internal server error",
	"502 bad gateway", "503 service unavailable", "504 gateway timeout",
	"fetch failed", "err_pnpm_fetch", "err_pnpm_meta_fetch_fail", "failed to open socket", "network error",
	"os error 50", "os error 51", "os error 52", "os error 53", "os error 54",
	"os error 60", "os error 64", "os error 65",
	"error sending request for url", "spurious network error", "could not download file from",
	"max retries exceeded with url", "newconnectionerror", "readtimeouterror", "connecttimeouterror",
	"remotedisconnected", "chunkedencodingerror", "incompleteread", "gaierror",
	"ssleoferror", "eof occurred in violation of protocol",
	"net::opentimeout", "net::readtimeout", "socketerror",
	"unknownhostexception", "sockettimeoutexception",
}

var transientNSURLErrorCodes = []string{"-1001", "-1003", "-1004", "-1005", "-1009", "-1020"}

func containsAnySub(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func hasHTTPStatusCode(low, code string) bool {
	return containsAnySub(low, "http/2 "+code, "http/1.1 "+code, "http "+code, "returned error: "+code)
}

func hasAnyHTTPStatusCode(low string, codes ...string) bool {
	for _, c := range codes {
		if hasHTTPStatusCode(low, c) {
			return true
		}
	}
	return false
}

// HasHardDenyError reports whether output matches a permanent non-retryable failure
// (auth, captive portal, checksum/TLS verify failure, disk full, missing package, or syntax error).
func HasHardDenyError(output string) bool {
	low := strings.ToLower(output)
	return hasAnyHTTPStatusCode(low, "401", "403", "404", "407", "511") || containsAnySub(low, hardDenyPatterns...)
}

func hasLockErrorLower(low string) bool { return containsAnySub(low, lockErrorPatterns...) }

func isLocalEndpointLine(line string) bool {
	return containsAnySub(line, "127.0.0.1", "localhost", "[::1]", "::1", ".sock", "dial unix", "unix socket")
}

// hasRemoteConnectionRefused matches connection refusals to remote endpoints while
// rejecting local loopback/Unix-socket daemon refusals.
func hasRemoteConnectionRefused(low string) bool {
	lines := strings.Split(low, "\n")
	for i, line := range lines {
		if !containsAnySub(line, "connection refused", "econnrefused", "os error 61", "curl: (7)", "failed to connect to") ||
			isLocalEndpointLine(line) {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if (trimmed == "connection refused" || trimmed == "econnrefused") && i > 0 && isLocalEndpointLine(lines[i-1]) {
			continue
		}
		return true
	}
	return false
}

// ClassifyTransientError classifies command failure output using a hard-deny-first
// taxonomy separating local Homebrew locks from transient network failures.
func ClassifyTransientError(output string, timedOut bool) TransientKind {
	low := strings.ToLower(output)
	if hasAnyHTTPStatusCode(low, "401", "403", "404", "407", "511") || containsAnySub(low, hardDenyPatterns...) {
		return TransientNone
	}
	if hasLockErrorLower(low) {
		return TransientLock
	}
	if timedOut ||
		hasAnyHTTPStatusCode(low, "429", "502", "503", "504") ||
		containsAnySub(low, networkErrorPatterns...) ||
		(strings.Contains(low, "nsurlerrordomain") && containsAnySub(low, transientNSURLErrorCodes...)) ||
		hasRemoteConnectionRefused(low) {
		return TransientNetwork
	}
	return TransientNone
}

// IsNetworkError reports whether output/timeout represents a transient network failure.
func IsNetworkError(output string, timedOut bool) bool {
	return ClassifyTransientError(output, timedOut) == TransientNetwork
}

// IsLockError reports whether output represents transient local Homebrew lock contention.
func IsLockError(output string) bool { return ClassifyTransientError(output, false) == TransientLock }

// IsTransientError reports whether a command failure is safe and likely to recover on retry.
func IsTransientError(output string, timedOut bool) bool {
	return ClassifyTransientError(output, timedOut) != TransientNone
}

// ConciseNetCause returns a short, pure-ASCII human label describing a transient failure.
func ConciseNetCause(output string, timedOut, stalled bool) string {
	low := strings.ToLower(output)
	if hasLockErrorLower(low) {
		return "brew lock"
	}
	if containsAnySub(low, "captive portal", "511 network authentication") {
		return "captive portal"
	}
	for _, st := range []struct{ code, extra string }{
		{"429", "429 too many requests"},
		{"502", "502 bad gateway"},
		{"503", "503 service unavailable"},
		{"504", "504 gateway timeout"},
	} {
		if hasHTTPStatusCode(low, st.code) || strings.Contains(low, st.extra) || (st.code == "429" && strings.Contains(low, "status 429")) {
			return "HTTP " + st.code
		}
	}
	switch {
	case containsAnySub(low, "tls handshake timeout", "curl: (35)", "ssleoferror", "eof occurred in violation of protocol"):
		return "TLS handshake"
	case containsAnySub(low, "connection reset", "econnreset", "os error 54", "curl: (56)", "curl: (55)", "socket hang up"):
		return "connection reset"
	case containsAnySub(low, "could not resolve", "couldn't resolve", "no such host", "nodename nor servname",
		"temporary failure in name resolution", "eai_again", "enotfound", "gaierror",
		"unknownhostexception", "curl: (6)", "dns error:", "dns lookup failed") ||
		(strings.Contains(low, "nsurlerrordomain") && strings.Contains(low, "-1003")):
		return "DNS lookup"
	case containsAnySub(low, "unexpected eof", "early eof", "remote end hung up", "curl: (18)", "curl: (52)",
		"incompleteread", "remotedisconnected", "unexpected end of file from server"):
		return "unexpected EOF"
	case hasRemoteConnectionRefused(low):
		return "connection refused"
	case timedOut || stalled || containsAnySub(low, "timed out", "i/o timeout", "etimedout", "os error 60",
		"curl: (28)", "deadline exceeded", "readtimeouterror", "connecttimeouterror",
		"sockettimeoutexception", "net::opentimeout", "net::readtimeout") ||
		(strings.Contains(low, "nsurlerrordomain") && strings.Contains(low, "-1001")):
		return "timed out"
	default:
		return "network drop"
	}
}
