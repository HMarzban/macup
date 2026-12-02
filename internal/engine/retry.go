package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// TransientKind classifies why a command failure is eligible for automatic retry.
type TransientKind uint8

const (
	TransientNone TransientKind = iota
	TransientNetwork
	TransientLock
)

// retryBackoff is the base backoff duration before the first retry (scalable in tests).
var retryBackoff = 2 * time.Second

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

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func hasHTTPStatus(low, code string) bool {
	return containsAny(low, "http/2 "+code, "http/1.1 "+code, "http "+code, "returned error: "+code)
}

func hasAnyHTTPStatus(low string, codes ...string) bool {
	for _, c := range codes {
		if hasHTTPStatus(low, c) {
			return true
		}
	}
	return false
}

func hasHardDenyError(low string) bool {
	return hasAnyHTTPStatus(low, "401", "403", "404", "407", "511") || containsAny(low, hardDenyPatterns...)
}

func hasLockError(low string) bool { return containsAny(low, lockErrorPatterns...) }

func isLocalEndpointLine(line string) bool {
	return containsAny(line, "127.0.0.1", "localhost", "[::1]", "::1", ".sock", "dial unix", "unix socket")
}

// hasRemoteConnectionRefused matches connection refusals to remote endpoints while
// rejecting local loopback/Unix-socket daemon refusals.
func hasRemoteConnectionRefused(low string) bool {
	lines := strings.Split(low, "\n")
	for i, line := range lines {
		if !containsAny(line, "connection refused", "econnrefused", "os error 61", "curl: (7)", "failed to connect to") ||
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
	if hasHardDenyError(low) {
		return TransientNone
	}
	if hasLockError(low) {
		return TransientLock
	}
	if timedOut ||
		hasAnyHTTPStatus(low, "429", "502", "503", "504") ||
		containsAny(low, networkErrorPatterns...) ||
		(strings.Contains(low, "nsurlerrordomain") && containsAny(low, transientNSURLErrorCodes...)) ||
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
	if hasLockError(low) {
		return "brew lock"
	}
	if containsAny(low, "captive portal", "511 network authentication") {
		return "captive portal"
	}
	for _, st := range []struct{ code, extra string }{
		{"429", "429 too many requests"},
		{"502", "502 bad gateway"},
		{"503", "503 service unavailable"},
		{"504", "504 gateway timeout"},
	} {
		if hasHTTPStatus(low, st.code) || strings.Contains(low, st.extra) || (st.code == "429" && strings.Contains(low, "status 429")) {
			return "HTTP " + st.code
		}
	}
	switch {
	case containsAny(low, "tls handshake timeout", "curl: (35)", "ssleoferror", "eof occurred in violation of protocol"):
		return "TLS handshake"
	case containsAny(low, "connection reset", "econnreset", "os error 54", "curl: (56)", "curl: (55)", "socket hang up"):
		return "connection reset"
	case containsAny(low, "could not resolve", "couldn't resolve", "no such host", "nodename nor servname",
		"temporary failure in name resolution", "eai_again", "enotfound", "gaierror",
		"unknownhostexception", "curl: (6)", "dns error:", "dns lookup failed") ||
		(strings.Contains(low, "nsurlerrordomain") && strings.Contains(low, "-1003")):
		return "DNS lookup"
	case containsAny(low, "unexpected eof", "early eof", "remote end hung up", "curl: (18)", "curl: (52)",
		"incompleteread", "remotedisconnected", "unexpected end of file from server"):
		return "unexpected EOF"
	case hasRemoteConnectionRefused(low):
		return "connection refused"
	case timedOut || stalled || containsAny(low, "timed out", "i/o timeout", "etimedout", "os error 60",
		"curl: (28)", "deadline exceeded", "readtimeouterror", "connecttimeouterror",
		"sockettimeoutexception", "net::opentimeout", "net::readtimeout") ||
		(strings.Contains(low, "nsurlerrordomain") && strings.Contains(low, "-1001")):
		return "timed out"
	default:
		return "network drop"
	}
}

func (sc *StepContext) computeRetryWait(attempt int, kind TransientKind) time.Duration {
	if retryBackoff <= 0 {
		return 0
	}
	scale := 3.0
	if kind == TransientLock {
		scale = 1.5
		if attempt <= 1 {
			scale = 0.75
		}
	} else if attempt <= 1 {
		scale = 1.0
	}
	jitterFn := sc.RetryJitter
	if jitterFn == nil {
		jitterFn = rand.Float64
	}
	return time.Duration(float64(retryBackoff) * scale * (0.75 + 0.50*min(max(jitterFn(), 0), 1)))
}

func (sc *StepContext) waitGate(ctx context.Context, probeOnMiss bool, nextAttempt, maxAttempts int, cause string) GateOutcome {
	if sc.NetworkGate == nil {
		return GateRouteUp
	}
	return sc.NetworkGate.wait(ctx, probeOnMiss, func() {
		sc.emitRetryActivity("offline — waiting for network…", true, nextAttempt, maxAttempts, 0, cause)
	})
}

func networkAbortResult(captive bool) runner.Result {
	if captive {
		return runner.Result{ExitCode: 1, Output: "captive portal detected; sign in to network and retry"}
	}
	return runner.Result{ExitCode: 1, Output: "network offline (route unavailable)"}
}

// RunSpecWithRetry executes spec with adaptive retries, jittered backoff, shared
// NetworkGate coordination, safe stall/timeout guardrails, and partial stdout merging.
func (sc *StepContext) RunSpecWithRetry(
	ctx context.Context,
	spec runner.CmdSpec,
	onRetry func(attempt, maxAttempts int, kind TransientKind, wait time.Duration, cause string),
) runner.Result {
	if spec.AttachTTY || filepath.Base(spec.Name) == "sudo" {
		return sc.RunCmd(ctx, spec)
	}

	retryDisabled := sc.Config != nil && !sc.Config.AutoRetryTransient
	maxAttempts := 3
	if retryDisabled || sc.DryRun {
		maxAttempts = 1
	} else if sc.SafeMode {
		maxAttempts = 2
	}

	if sc.Shared != nil {
		if aborted, captive := sc.Shared.NetworkAborted(); aborted {
			sc.MarkNetworkError()
			return networkAbortResult(captive)
		}
	}

	if !retryDisabled && sc.NetworkGate != nil {
		switch sc.waitGate(ctx, false, 0, 0, "network drop") {
		case GateCaptivePortal:
			sc.MarkNetworkError()
			return networkAbortResult(true)
		case GateStillOffline:
			sc.MarkNetworkError()
			return networkAbortResult(false)
		case GateCancelled:
			return runner.Result{ExitCode: 1, Err: ctx.Err()}
		}
	}

	var priorOutputs []string
	stallRetries := 0

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		res := sc.RunCmd(ctx, spec)
		if res.ExitCode == 0 {
			sc.setNetErr(false)
			if len(priorOutputs) > 0 {
				if strings.TrimSpace(res.Output) != "" {
					priorOutputs = append(priorOutputs, res.Output)
				}
				res.Output = strings.Join(priorOutputs, "\n")
			}
			return res
		}
		if ctx.Err() != nil {
			return res
		}
		if hasHardDenyError(strings.ToLower(res.Output)) {
			sc.setNetErr(false)
			return res
		}

		outputKind := ClassifyTransientError(res.Output, false)
		cause := ConciseNetCause(res.Output, res.TimedOut, res.Stalled)
		kind := outputKind
		needGateConfirm := false

		switch {
		case res.Stalled:
			// Max 1 stall retry, only with network output or confirmed route drop.
			if stallRetries >= 1 {
				if outputKind == TransientNetwork {
					sc.MarkNetworkError()
				}
				return res
			}
			if outputKind != TransientNetwork {
				needGateConfirm = true
			}
			stallRetries++
		case res.TimedOut && outputKind == TransientNone:
			if spec.Timeout >= 60*time.Second {
				needGateConfirm = true
			} else {
				kind = TransientNetwork
			}
		}

		if needGateConfirm {
			if retryDisabled || attempt >= maxAttempts || sc.NetworkGate == nil {
				sc.setNetErr(false)
				return res
			}
		} else if kind == TransientNone {
			sc.setNetErr(false)
			return res
		} else if attempt >= maxAttempts {
			sc.setNetErr(kind == TransientNetwork)
			return res
		}

		nextAttempt := attempt + 1
		gateOutcome := GateRouteUp
		if (needGateConfirm || kind == TransientNetwork) && sc.NetworkGate != nil {
			gateOutcome = sc.waitGate(ctx, true, nextAttempt, maxAttempts, cause)
			switch gateOutcome {
			case GateRouteUp:
				if needGateConfirm {
					sc.setNetErr(false)
					return res
				}
			case GateCancelled:
				return res
			case GateCaptivePortal:
				sc.MarkNetworkError()
				sc.Log("   captive portal detected; aborting retries")
				sc.emitRetryActivity("captive portal detected", false, attempt, maxAttempts, 0, "captive portal")
				return res
			case GateStillOffline:
				sc.MarkNetworkError()
				sc.Log("   network still offline; aborting retries")
				return res
			case GateRecovered:
				kind = TransientNetwork
			}
		}

		var wait time.Duration
		if gateOutcome != GateRecovered {
			wait = sc.computeRetryWait(attempt, kind)
			if wait > 0 {
				if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
					if kind == TransientNetwork {
						sc.MarkNetworkError()
					}
					return res
				}
			}
		}

		if trimmed := strings.TrimRight(res.Output, "\r\n"); strings.TrimSpace(trimmed) != "" {
			priorOutputs = append(priorOutputs, trimmed)
		}
		sc.mu.Lock()
		if sc.rec != nil {
			sc.rec.Retries++
		}
		sc.mu.Unlock()

		if gateOutcome == GateRecovered {
			sc.Logf("   network reconnected; retrying %d/%d (%s)...", nextAttempt, maxAttempts, cause)
			sc.emitRetryActivity(fmt.Sprintf("retrying %d/%d after reconnect (%s)…", nextAttempt, maxAttempts, cause), false, nextAttempt, maxAttempts, 0, cause)
		} else {
			waitStr := wait.String()
			if wait >= time.Second {
				waitStr = wait.Round(100 * time.Millisecond).String()
			}
			sc.Logf("   %s detected; retrying %d/%d in %s...", cause, nextAttempt, maxAttempts, waitStr)
			waitSec := 0
			act := fmt.Sprintf("retry %d/%d (%s)…", nextAttempt, maxAttempts, cause)
			if wait >= 100*time.Millisecond {
				waitSec = max(int((wait+500*time.Millisecond)/time.Second), 1)
				act = fmt.Sprintf("retry %d/%d in %ds (%s)…", nextAttempt, maxAttempts, waitSec, cause)
			}
			sc.emitRetryActivity(act, false, nextAttempt, maxAttempts, waitSec, cause)
		}
		if onRetry != nil {
			onRetry(nextAttempt, maxAttempts, kind, wait, cause)
		}
		if wait > 0 {
			sleepFn := sc.RetrySleep
			if sleepFn == nil {
				sleepFn = sleepWithContext
			}
			if err := sleepFn(ctx, wait); err != nil {
				return res
			}
		}
	}
	return runner.Result{ExitCode: 1}
}

// RunCmdSmart runs a command and automatically retries transient network, HTTP 5xx/429,
// and Homebrew lock failures with jittered backoff and shared NetworkGate coordination.
func (sc *StepContext) RunCmdSmart(ctx context.Context, spec runner.CmdSpec) runner.Result {
	return sc.RunSpecWithRetry(ctx, spec, nil)
}

type transientFailureCtxKey struct{}

// WithTransientFailure tags ctx so rollback hooks skip quarantine strikes on transient network drops.
func WithTransientFailure(ctx context.Context) context.Context {
	return context.WithValue(ctx, transientFailureCtxKey{}, true)
}

// IsTransientFailure reports whether ctx was tagged via WithTransientFailure.
func IsTransientFailure(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(transientFailureCtxKey{}).(bool)
	return v
}
