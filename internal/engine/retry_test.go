package engine

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func constRunner(res runner.Result) *stubRunner {
	return &stubRunner{fn: func(int, runner.CmdSpec) runner.Result { return res }}
}

func newRetrySC(r runner.Runner, id string) (*StepContext, *state.StepRecord) {
	rec := &state.StepRecord{ID: id, ShortName: id}
	return &StepContext{
		Config:      config.Default(),
		Runner:      r,
		rec:         rec,
		RetryJitter: func() float64 { return 0.5 },
		RetrySleep:  func(context.Context, time.Duration) error { return nil },
	}, rec
}

func newOnlineGate(t *testing.T) *NetworkGate {
	t.Helper()
	g := NewNetworkGate(context.Background(), NetworkGateConfig{
		Probe: func(context.Context) (bool, string) { return true, "online" },
	})
	t.Cleanup(g.Close)
	return g
}

func newRecoveringGate(t *testing.T) *NetworkGate {
	t.Helper()
	probeN := 0
	g := NewNetworkGate(context.Background(), NetworkGateConfig{
		Probe:            func(context.Context) (bool, string) { probeN++; return probeN >= 2, "route" },
		PollInterval:     time.Millisecond,
		MaxWait:          time.Second,
		ReleaseJitterMax: -1,
		Sleep:            func(context.Context, time.Duration) error { return nil },
	})
	t.Cleanup(g.Close)
	return g
}

func TestClassifyTransientErrorMatrix(t *testing.T) {
	networkCases := []struct {
		name, out, cause string
	}{
		{"curl_6_dns", "curl: (6) Could not resolve host: ghcr.io", "DNS lookup"},
		{"curl_7_remote", "curl: (7) Failed to connect to raw.githubusercontent.com port 443: Connection refused", "connection refused"},
		{"curl_18_partial", "curl: (18) transfer closed with 412345 bytes remaining to read", "unexpected EOF"},
		{"curl_28_timeout", "curl: (28) Operation timed out after 30001 milliseconds", "timed out"},
		{"curl_35_tls", "curl: (35) LibreSSL SSL_connect: SSL_ERROR_SYSCALL", "TLS handshake"},
		{"curl_52_empty", "curl: (52) Empty reply from server", "unexpected EOF"},
		{"curl_55_send", "curl: (55) Send failure: Broken pipe", "connection reset"},
		{"curl_56_recv", "curl: (56) Recv failure: Connection reset by peer", "connection reset"},
		{"curl_92_h2", "curl: (92) HTTP/2 stream 1 was not closed cleanly: INTERNAL_ERROR", "network drop"},
		{"git_early_eof", "fatal: early EOF\nfatal: index-pack failed", "unexpected EOF"},
		{"git_hung_up", "fatal: the remote end hung up unexpectedly", "unexpected EOF"},
		{"go_io_timeout", "Get https://proxy.golang.org/...: dial tcp 142.250.72.17:443: i/o timeout", "timed out"},
		{"go_tls_timeout", "net/http: TLS handshake timeout", "TLS handshake"},
		{"go_remote_refused", "dial tcp 140.82.121.4:443: connect: connection refused", "connection refused"},
		{"npm_eai_again", "npm ERR! errno EAI_AGAIN\nnpm ERR! request to https://registry.npmjs.org/foo failed", "DNS lookup"},
		{"npm_econnreset", "npm ERR! code ECONNRESET\nnpm ERR! socket hang up", "connection reset"},
		{"pnpm_fetch", "ERR_PNPM_META_FETCH_FAIL GET https://registry.npmjs.org/vitest: fetch failed", "network drop"},
		{"bun_enotfound", "error: ENOTFOUND registry.npmjs.org", "DNS lookup"},
		{"rust_darwin_50", "error sending request for url (https://static.rust-lang.org): os error 50", "network drop"},
		{"rust_darwin_51", "network unreachable (os error 51)", "network drop"},
		{"rust_darwin_54", "connection reset by peer (os error 54)", "connection reset"},
		{"rust_darwin_60", "operation timed out (os error 60)", "timed out"},
		{"rust_darwin_64", "host is down (os error 64)", "network drop"},
		{"rust_darwin_65", "no route to host (os error 65)", "network drop"},
		{"uv_spurious", "warning: spurious network error (3 tries remaining): error sending request for url", "network drop"},
		{"python_max_retries", "HTTPSConnectionPool(host='pypi.org', port=443): Max retries exceeded with url", "network drop"},
		{"python_read_timeout", "urllib3.exceptions.ReadTimeoutError: Read timed out", "timed out"},
		{"python_remote_disc", "http.client.RemoteDisconnected: Remote end closed connection without response", "unexpected EOF"},
		{"python_ssl_eof", "ssl.SSLEOFError: EOF occurred in violation of protocol", "TLS handshake"},
		{"ruby_open_timeout", "Net::OpenTimeout: execution expired", "timed out"},
		{"ruby_econnreset", "Errno::ECONNRESET: Connection reset by peer", "connection reset"},
		{"java_unknown_host", "java.net.UnknownHostException: repo1.maven.org", "DNS lookup"},
		{"java_socket_timeout", "java.net.SocketTimeoutException: Read timed out", "timed out"},
		{"macos_nsurl_1001", "Error Domain=NSURLErrorDomain Code=-1001 \"The request timed out.\"", "timed out"},
		{"macos_nsurl_1003", "Error Domain=NSURLErrorDomain Code=-1003 \"A server with the specified hostname could not be found.\"", "DNS lookup"},
		{"macos_nsurl_1004", "Error Domain=NSURLErrorDomain Code=-1004 \"Could not connect to the server.\"", "network drop"},
		{"macos_nsurl_1005", "Error Domain=NSURLErrorDomain Code=-1005 \"The network connection was lost.\"", "network drop"},
		{"macos_nsurl_1009", "Error Domain=NSURLErrorDomain Code=-1009 \"The Internet connection appears to be offline.\"", "network drop"},
		{"macos_nsurl_1020", "Error Domain=NSURLErrorDomain Code=-1020 \"A data connection is not currently allowed.\"", "network drop"},
		{"http_429", "curl: (22) The requested URL returned error: 429 Too Many Requests", "HTTP 429"},
		{"http_502", "HTTP/2 502 Bad Gateway", "HTTP 502"},
		{"http_503", "HTTP/1.1 503 Service Unavailable", "HTTP 503"},
		{"http_504", "The requested URL returned error: 504 Gateway Timeout", "HTTP 504"},
	}

	for _, tc := range networkCases {
		t.Run("net_"+tc.name, func(t *testing.T) {
			if got := state.ClassifyTransientError(tc.out, false); got != state.TransientNetwork {
				t.Errorf("ClassifyTransientError(%q) = %v, want TransientNetwork", tc.out, got)
			}
			if !state.IsNetworkError(tc.out, false) || state.IsLockError(tc.out) || !state.IsTransientError(tc.out, false) {
				t.Errorf("predicate mismatch for %q", tc.out)
			}
			if cause := state.ConciseNetCause(tc.out, false, false); cause != tc.cause {
				t.Errorf("ConciseNetCause(%q) = %q, want %q", tc.out, cause, tc.cause)
			}
		})
	}

	for _, out := range []string{
		"Error: Another active Homebrew process is already using git.",
		"Error: another brew process is running",
		"Error: A lock has already been acquired on /opt/homebrew/var/homebrew/locks",
		"Error: Blocking lock held by PID 1234",
		"Error: Homebrew process is already running",
	} {
		if got := state.ClassifyTransientError(out, false); got != state.TransientLock {
			t.Errorf("ClassifyTransientError(%q) = %v, want TransientLock", out, got)
		}
		if !state.IsLockError(out) || state.IsNetworkError(out, false) || !state.IsTransientError(out, false) {
			t.Errorf("lock predicate mismatch for %q", out)
		}
		if cause := state.ConciseNetCause(out, false, false); cause != "brew lock" {
			t.Errorf("ConciseNetCause(%q) = %q, want brew lock", out, cause)
		}
	}

	hardDenyCases := []struct{ name, out string }{
		{"http_401", "HTTP/2 401 Unauthorized"},
		{"bad_creds", "remote: Bad credentials"},
		{"http_403", "curl: (22) The requested URL returned error: 403 Forbidden"},
		{"http_407_proxy_auth", "curl: (56) Received HTTP code 407 from proxy after CONNECT: 407 Proxy Authentication Required"},
		{"http_407_h11", "HTTP/1.1 407 Proxy Authentication Required"},
		{"http_404", "curl: (22) The requested URL returned error: 404 Not Found"},
		{"http_410", "410 Gone: package removed"},
		{"http_511_captive", "HTTP/1.1 511 Network Authentication Required"},
		{"cloudflare", "HTTP/2 403 cf-mitigated: challenge"},
		{"cf_attention", "Attention Required! | Cloudflare"},
		{"github_rate_limit", "API rate limit exceeded for user"},
		{"ssh_pubkey", "git@github.com: Permission denied (publickey)."},
		{"auth_failed", "fatal: Authentication failed for 'https://github.com/org/repo'"},
		{"mas_not_signed_in", "Error: Account is not signed in (ASDErrorDomain Code=509)"},
		{"pkg_install_err", "PKInstallErrorDomain Code=112"},
		{"sha256_mismatch", "Error: SHA256 mismatch\nExpected: abc\nActual: def"},
		{"checksum_mismatch", "checksum does not match expected SHA256"},
		{"team_id_mismatch", "team-id! signing identity changed"},
		{"curl_60_cert", "curl: (60) SSL certificate problem: unable to get local issuer certificate"},
		{"x509_unknown_auth", "x509: certificate signed by unknown authority"},
		{"self_signed", "Error: self-signed certificate in certificate chain"},
		{"expired_cert", "certificate has expired"},
		{"cert_verify_failed", "SSL: CERTIFICATE_VERIFY_FAILED certificate verify failed"},
		{"tls_first_record", "tls: first record does not look like a TLS handshake"},
		{"enospc", "write /tmp/pkg: no space left on device (ENOSPC)"},
		{"disk_full", "Error: disk full"},
		{"readonly_fs", "mkdir /opt: read-only file system"},
		{"no_formula", "Error: No available formula with the name 'foo'"},
		{"no_cask", "Error: No cask with this name: 'bar'"},
		{"build_from_source", "Error: failed to build from source"},
		{"syntax_error", "Syntax error near unexpected token"},
		{"cmd_not_found", "zsh: command not found: foo"},
		{"deny_beats_transient", "curl: (56) connection reset\nHTTP/1.1 407 Proxy Authentication Required"},
		{"bare_timeout_flag", "error: invalid value for --timeout=abc"},
		{"bare_tls_handshake_non_timeout", "TLS handshake error: unsupported cipher suite"},
		{"local_127_refused", "dial tcp 127.0.0.1:8080: connect: connection refused"},
		{"local_localhost_curl7", "curl: (7) Failed to connect to localhost port 8000: Connection refused"},
		{"local_ipv6_refused", "dial tcp [::1]:9000: connect: connection refused"},
		{"local_unix_sock", "Cannot connect to Docker daemon: dial unix /var/run/docker.sock: connect: connection refused"},
		{"local_econnrefused", "Error: connect ECONNREFUSED 127.0.0.1:5432"},
		{"local_two_line_refused", "Connecting to localhost:3000\nConnection refused"},
		{"macos_nsurl_1202_tls", "Error Domain=NSURLErrorDomain Code=-1202 \"The certificate for this server is invalid.\""},
	}

	for _, tc := range hardDenyCases {
		t.Run("deny_"+tc.name, func(t *testing.T) {
			if got := state.ClassifyTransientError(tc.out, false); got != state.TransientNone {
				t.Errorf("ClassifyTransientError(%q, false) = %v, want TransientNone", tc.out, got)
			}
			if state.HasHardDenyError(tc.out) {
				if got := state.ClassifyTransientError(tc.out, true); got != state.TransientNone {
					t.Errorf("ClassifyTransientError(%q, true) = %v, want TransientNone", tc.out, got)
				}
			}
		})
	}
}

func TestRunSpecWithRetryModesAndBackoff(t *testing.T) {
	t.Run("interactive_3_attempts_backoff_jitter_and_events", func(t *testing.T) {
		var waits []time.Duration
		var events []Event
		var mu sync.Mutex
		r := &stubRunner{fn: func(call int, _ runner.CmdSpec) runner.Result {
			if call < 3 {
				return runner.Result{ExitCode: 1, Output: "curl: (56) Recv failure: Connection reset by peer"}
			}
			return runner.Result{ExitCode: 0, Output: "done"}
		}}
		sc, rec := newRetrySC(r, "rust")
		sc.RetrySleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
		sc.emit = func(ev Event) { mu.Lock(); events = append(events, ev); mu.Unlock() }

		var callbackAttempts []int
		res := sc.RunSpecWithRetry(context.Background(), runner.CmdSpec{Name: "rustup"}, func(attempt, maxAttempts int, kind state.TransientKind, _ time.Duration, cause string) {
			callbackAttempts = append(callbackAttempts, attempt)
			if maxAttempts != 3 || kind != state.TransientNetwork || cause != "connection reset" {
				t.Errorf("unexpected onRetry args: attempt=%d max=%d kind=%v cause=%q", attempt, maxAttempts, kind, cause)
			}
		})
		if res.ExitCode != 0 || r.calls != 3 {
			t.Fatalf("got exit=%d calls=%d, want exit=0 calls=3", res.ExitCode, r.calls)
		}
		if rec.Retries != 2 {
			t.Errorf("StepRecord.Retries = %d, want 2", rec.Retries)
		}
		if len(waits) != 2 || waits[0] != 2*time.Second || waits[1] != 6*time.Second {
			t.Errorf("waits = %v, want [2s 6s]", waits)
		}
		if len(callbackAttempts) != 2 || callbackAttempts[0] != 2 || callbackAttempts[1] != 3 {
			t.Errorf("callbackAttempts = %v, want [2 3]", callbackAttempts)
		}

		var retryEvs []Event
		for _, ev := range events {
			if ev.Kind == EventStepActivity && ev.RetryAttempt > 0 {
				retryEvs = append(retryEvs, ev)
			}
		}
		if len(retryEvs) != 2 {
			t.Fatalf("expected 2 structured retry activity events, got %d", len(retryEvs))
		}
		if retryEvs[0].RetryAttempt != 2 || retryEvs[0].RetryMax != 3 || retryEvs[0].RetryWaitSec != 2 || retryEvs[0].RetryCause != "connection reset" {
			t.Errorf("unexpected retry event 0: %+v", retryEvs[0])
		}
		if retryEvs[1].RetryAttempt != 3 || retryEvs[1].RetryMax != 3 || retryEvs[1].RetryWaitSec != 6 {
			t.Errorf("unexpected retry event 1: %+v", retryEvs[1])
		}
	})

	t.Run("safemode_2_attempts_dryrun_1_disabled_1", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			safe, dry   bool
			autoRetry   bool
			wantCalls   int
			wantRetries int
		}{
			{"SafeMode", true, false, true, 2, 1},
			{"DryRun", false, true, true, 1, 0},
			{"AutoRetryTransient=false", false, false, false, 1, 0},
		} {
			r := constRunner(runner.Result{ExitCode: 1, Output: "HTTP 503 Service Unavailable"})
			sc, rec := newRetrySC(r, "test")
			sc.SafeMode, sc.DryRun, sc.Config.AutoRetryTransient = tc.safe, tc.dry, tc.autoRetry
			sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "uv"})
			if r.calls != tc.wantCalls || rec.Retries != tc.wantRetries {
				t.Errorf("%s got calls=%d retries=%d, want %d / %d", tc.name, r.calls, rec.Retries, tc.wantCalls, tc.wantRetries)
			}
		}
	})

	t.Run("lock_retry_never_uses_gate_or_tags_network", func(t *testing.T) {
		probeCalls := 0
		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe:   func(context.Context) (bool, string) { probeCalls++; return false, "offline" },
			MaxWait: 10 * time.Second,
		})
		defer gate.Close()

		var waits []time.Duration
		r := constRunner(runner.Result{ExitCode: 1, Output: "Error: Another brew process is already running"})
		sc, rec := newRetrySC(r, "brew-update")
		sc.NetworkGate = gate
		sc.RetrySleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }

		sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "brew"})
		sc.Warn("brew update locked")

		if probeCalls != 0 {
			t.Errorf("lock retry must NEVER call NetworkGate.Probe; got %d calls", probeCalls)
		}
		if len(waits) != 2 || waits[0] != 1500*time.Millisecond || waits[1] != 3*time.Second {
			t.Errorf("lock waits = %v, want [1.5s 3s]", waits)
		}
		if len(rec.Problems) != 1 || rec.Problems[0].Category != "" {
			t.Errorf("lock failure must not set Problem.Category='network': %+v", rec.Problems)
		}
	})
}

func TestRunSpecGuardrailsPartialMergeAndProblemCategory(t *testing.T) {
	t.Run("refuses_tty_and_sudo", func(t *testing.T) {
		for _, spec := range []runner.CmdSpec{
			{Name: "brew", AttachTTY: true},
			{Name: "sudo", Args: []string{"softwareupdate", "-i", "-a"}},
			{Name: "/usr/bin/sudo", Args: []string{"port", "selfupdate"}},
		} {
			r := constRunner(runner.Result{ExitCode: 1, Output: "HTTP 503 Service Unavailable"})
			sc, _ := newRetrySC(r, "sys")
			sc.RunCmdSmart(context.Background(), spec)
			if r.calls != 1 {
				t.Errorf("spec %+v retried (%d calls), want 1", spec, r.calls)
			}
		}
	})

	t.Run("long_timeout_guard", func(t *testing.T) {
		rUp := constRunner(runner.Result{ExitCode: 124, TimedOut: true, Output: "Compiling llvm v19.1.0..."})
		scUp, _ := newRetrySC(rUp, "cargo")
		scUp.NetworkGate = newOnlineGate(t)
		scUp.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "cargo", Timeout: 120 * time.Second})
		if rUp.calls != 1 {
			t.Errorf("long compile timeout while online retried (%d calls), want 1", rUp.calls)
		}

		extraSleeps := 0
		rDown := &stubRunner{fn: func(call int, _ runner.CmdSpec) runner.Result {
			if call == 1 {
				return runner.Result{ExitCode: 124, TimedOut: true, Output: "Compiling..."}
			}
			return runner.Result{ExitCode: 0, Output: "ok"}
		}}
		scDown, _ := newRetrySC(rDown, "cargo")
		scDown.NetworkGate = newRecoveringGate(t)
		scDown.RetrySleep = func(context.Context, time.Duration) error { extraSleeps++; return nil }
		res := scDown.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "cargo", Timeout: 120 * time.Second})
		if res.ExitCode != 0 || rDown.calls != 2 || extraSleeps != 0 {
			t.Errorf("recovered long timeout got exit=%d calls=%d extraSleeps=%d, want 0/2/0", res.ExitCode, rDown.calls, extraSleeps)
		}
	})

	t.Run("stalled_safe_guard_max_one_retry", func(t *testing.T) {
		rLocal := constRunner(runner.Result{ExitCode: 124, TimedOut: true, Stalled: true, Output: "Waiting for stdin..."})
		scLocal, _ := newRetrySC(rLocal, "stall-local")
		scLocal.NetworkGate = newOnlineGate(t)
		scLocal.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "tool"})
		if rLocal.calls != 1 {
			t.Errorf("local stall while online got %d calls, want 1", rLocal.calls)
		}

		rNet := constRunner(runner.Result{ExitCode: 124, TimedOut: true, Stalled: true, Output: "curl: (56) connection reset"})
		scNet, rec := newRetrySC(rNet, "stall-net")
		scNet.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "tool"})
		scNet.Warn("tool stalled")
		if rNet.calls != 2 || rec.Retries != 1 {
			t.Errorf("network stall got calls=%d retries=%d, want 2 / 1", rNet.calls, rec.Retries)
		}
		if len(rec.Problems) != 1 || rec.Problems[0].Category != "network" {
			t.Errorf("expected network problem category after stalled network failure, got %+v", rec.Problems)
		}

		var sawWaiting bool
		rOff := &stubRunner{fn: func(call int, _ runner.CmdSpec) runner.Result {
			if call == 1 {
				return runner.Result{ExitCode: 124, TimedOut: true, Stalled: true, Output: "downloading..."}
			}
			return runner.Result{ExitCode: 0, Output: "ok"}
		}}
		scOff, _ := newRetrySC(rOff, "stall-off")
		scOff.NetworkGate = newRecoveringGate(t)
		scOff.emit = func(ev Event) {
			if ev.Kind == EventStepActivity && ev.NetWaiting {
				sawWaiting = true
			}
		}
		resOff := scOff.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "tool"})
		if resOff.ExitCode != 0 || rOff.calls != 2 || !sawWaiting {
			t.Errorf("offline stall recovery got exit=%d calls=%d sawWaiting=%v, want 0/2/true", resOff.ExitCode, rOff.calls, sawWaiting)
		}
	})

	t.Run("jitter_bounds_and_captive_pre_check_zero_calls", func(t *testing.T) {
		scLow := &StepContext{RetryJitter: func() float64 { return 0.0 }}
		scHigh := &StepContext{RetryJitter: func() float64 { return 1.0 }}
		for _, tc := range []struct {
			sc      *StepContext
			attempt int
			want    time.Duration
		}{
			{scLow, 1, 1500 * time.Millisecond},
			{scHigh, 1, 2500 * time.Millisecond},
			{scLow, 2, 4500 * time.Millisecond},
			{scHigh, 2, 7500 * time.Millisecond},
		} {
			if got := tc.sc.computeRetryWait(tc.attempt, state.TransientNetwork); got != tc.want {
				t.Errorf("attempt %d wait = %v, want %v", tc.attempt, got, tc.want)
			}
		}

		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe:        func(context.Context) (bool, string) { return true, "online" },
			CheckCaptive: func(context.Context) (bool, string) { return true, "hotel login" },
		})
		defer gate.Close()
		if o := gate.WaitIfOffline(context.Background()); o != GateCaptivePortal {
			t.Fatalf("expected captive trip, got %v", o)
		}
		r := &stubRunner{}
		sc, rec := newRetrySC(r, "pre-cap")
		sc.NetworkGate = gate
		res := sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "uv"})
		sc.Fail("uv failed")
		if res.ExitCode == 0 || r.calls != 0 {
			t.Errorf("expected 0 subprocess calls when captive already tripped; exit=%d calls=%d", res.ExitCode, r.calls)
		}
		if len(rec.Problems) != 1 || rec.Problems[0].Category != "network" {
			t.Errorf("expected network problem category on captive pre-check abort: %+v", rec.Problems)
		}
	})

	t.Run("preserves_partial_stdout_on_retry_recovery", func(t *testing.T) {
		r := &stubRunner{fn: func(call int, _ runner.CmdSpec) runner.Result {
			if call == 1 {
				return runner.Result{ExitCode: 1, Output: "Updated ruff v0.8.0 -> v0.8.1\nerror: connection reset by peer\n"}
			}
			return runner.Result{ExitCode: 0, Output: "Updated mypy v1.13.0 -> v1.14.0\n"}
		}}
		sc, _ := newRetrySC(r, "uv-tools")
		res := sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "uv", Args: []string{"tool", "upgrade", "--all"}})
		if res.ExitCode != 0 {
			t.Fatalf("expected success on retry, got exit=%d", res.ExitCode)
		}
		if !strings.Contains(res.Output, "Updated ruff v0.8.0 -> v0.8.1") || !strings.Contains(res.Output, "Updated mypy v1.13.0 -> v1.14.0") {
			t.Errorf("merged stdout lost earlier upgrades: %q", res.Output)
		}
	})

	t.Run("problem_category_auto_tagging_and_hard_deny_exclusion", func(t *testing.T) {
		r := constRunner(runner.Result{ExitCode: 1, Output: "curl: (56) connection reset"})
		sc, rec := newRetrySC(r, "uv")
		sc.SafeMode = true
		sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "uv"})
		sc.Warn("uv tool upgrade failed (exit 1)")
		sc.Warn("local config warning")
		sc.MarkNetworkError()
		sc.Fail("download failed: HTTP 403 Forbidden")
		sc.Fail("dial tcp 140.82.121.4:443: i/o timeout")
		sc.MarkNetworkError()
		sc.OK("recovered")
		sc.Warn("post-ok generic note")

		wantCats := []string{"network", "", "", "network", ""}
		if len(rec.Problems) != len(wantCats) {
			t.Fatalf("expected %d problems, got %d: %+v", len(wantCats), len(rec.Problems), rec.Problems)
		}
		for i, want := range wantCats {
			if rec.Problems[i].Category != want {
				t.Errorf("problem[%d] (%q) Category = %q, want %q", i, rec.Problems[i].Message, rec.Problems[i].Category, want)
			}
		}
	})

	t.Run("ctx_deadline_skips_sleep", func(t *testing.T) {
		slept := false
		r := constRunner(runner.Result{ExitCode: 1, Output: "HTTP 503 Service Unavailable"})
		sc, _ := newRetrySC(r, "deadline")
		sc.RetrySleep = func(context.Context, time.Duration) error { slept = true; return nil }
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		sc.RunCmdSmart(ctx, runner.CmdSpec{Name: "uv"})
		if slept || r.calls != 1 {
			t.Errorf("expected deadline guard to skip sleep/retry; slept=%v calls=%d", slept, r.calls)
		}
	})

	t.Run("silent_installer_exemptions", func(t *testing.T) {
		for _, sp := range []runner.CmdSpec{
			{Name: "uv", Args: []string{"tool", "upgrade", "--all"}},
			{Name: "/opt/homebrew/bin/pipx", Args: []string{"upgrade-all"}},
			{Name: "bun", Args: []string{"upgrade"}},
			{Name: "npm", Args: []string{"update", "-g"}},
			{Name: "pnpm", Args: []string{"update", "-g"}},
			{Name: "yarn", Args: []string{"global", "upgrade"}},
			{Name: "code", Args: []string{"--update-extensions"}},
			{Name: "cursor", Args: []string{"--update-extensions"}},
			{Name: "windsurf", Args: []string{"--update-extensions"}},
			{Name: "codium", Args: []string{"--update-extensions"}},
			{Name: "git", Args: []string{"-C", "/tmp/repo", "pull", "-q"}},
			{Name: "brew", Args: []string{"update"}},
		} {
			if !isSilentInstallerCmd(sp) {
				t.Errorf("expected %s %v to be exempt from StallTimeout", sp.Name, sp.Args)
			}
		}
		for _, sp := range []runner.CmdSpec{
			{Name: "git", Args: []string{"status"}},
			{Name: "brew", Args: []string{"--version"}},
			{Name: "curl", Args: []string{"-fsSL", "https://example.com"}},
		} {
			if isSilentInstallerCmd(sp) {
				t.Errorf("expected %s %v NOT to be silent-installer exempt", sp.Name, sp.Args)
			}
		}
	})
}

func TestStepContextNetworkAborted(t *testing.T) {
	t.Run("nil_and_healthy", func(t *testing.T) {
		var nilSC *StepContext
		if ab, captive := nilSC.NetworkAborted(); ab || captive {
			t.Errorf("nil StepContext.NetworkAborted() = (%v, %v), want (false, false)", ab, captive)
		}

		sc := &StepContext{
			Shared:      NewSharedState(),
			NetworkGate: newOnlineGate(t),
		}
		if ab, captive := sc.NetworkAborted(); ab || captive {
			t.Errorf("healthy StepContext.NetworkAborted() = (%v, %v), want (false, false)", ab, captive)
		}
	})

	t.Run("preseeded_shared_offline_and_captive", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			captive bool
		}{
			{"offline", false},
			{"captive", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				shared := NewSharedState()
				shared.SetNetworkAborted(tc.captive)
				sc := &StepContext{
					Shared:      shared,
					NetworkGate: newOnlineGate(t),
				}
				ab, gotCap := sc.NetworkAborted()
				if !ab || gotCap != tc.captive {
					t.Errorf("NetworkAborted() = (%v, %v), want (true, %v)", ab, gotCap, tc.captive)
				}
			})
		}
	})

	t.Run("live_tripped_gate_offline", func(t *testing.T) {
		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe:   func(context.Context) (bool, string) { return false, "no route" },
			MaxWait: 0,
		})
		defer gate.Close()
		if o := gate.WaitIfOffline(context.Background()); o != GateStillOffline {
			t.Fatalf("expected GateStillOffline, got %v", o)
		}
		sc := &StepContext{
			Shared:      NewSharedState(),
			NetworkGate: gate,
		}
		if ab, gotCap := sc.NetworkAborted(); !ab || gotCap {
			t.Errorf("offline gate NetworkAborted() = (%v, %v), want (true, false)", ab, gotCap)
		}
	})

	t.Run("live_tripped_gate_captive", func(t *testing.T) {
		gate := NewNetworkGate(context.Background(), NetworkGateConfig{
			Probe:        func(context.Context) (bool, string) { return true, "online" },
			CheckCaptive: func(context.Context) (bool, string) { return true, "hotel login" },
		})
		defer gate.Close()
		if o := gate.WaitIfOffline(context.Background()); o != GateCaptivePortal {
			t.Fatalf("expected GateCaptivePortal, got %v", o)
		}
		sc := &StepContext{
			Shared:      NewSharedState(),
			NetworkGate: gate,
		}
		if ab, gotCap := sc.NetworkAborted(); !ab || !gotCap {
			t.Errorf("captive gate NetworkAborted() = (%v, %v), want (true, true)", ab, gotCap)
		}
	})
}

func TestRunSpecWithRetrySharedNetworkAbortedFastFail(t *testing.T) {
	for _, tc := range []struct {
		name        string
		captive     bool
		dryRun      bool
		autoRetry   bool
		wantSubstr  string
		recordAsErr bool
	}{
		{"offline_dry_run", false, true, true, "network offline", false},
		{"offline_retry_disabled", false, false, false, "network offline", true},
		{"captive_portal", true, false, true, "captive portal detected", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &stubRunner{}
			sc, rec := newRetrySC(r, "macos-updates")
			sc.Shared = NewSharedState()
			sc.Shared.SetNetworkAborted(tc.captive)
			sc.DryRun = tc.dryRun
			sc.Config.AutoRetryTransient = tc.autoRetry

			res := sc.RunCmdSmart(context.Background(), runner.CmdSpec{
				Name: "/usr/sbin/softwareupdate",
				Args: []string{"-l"},
			})
			if res.ExitCode != 1 {
				t.Errorf("ExitCode = %d, want 1", res.ExitCode)
			}
			if !strings.Contains(res.Output, tc.wantSubstr) {
				t.Errorf("Output = %q, want substring %q", res.Output, tc.wantSubstr)
			}
			if r.calls != 0 {
				t.Errorf("runner invoked %d time(s), want 0", r.calls)
			}

			if tc.recordAsErr {
				sc.Fail("command aborted")
			} else {
				sc.Warn("command aborted")
			}
			if len(rec.Problems) != 1 || rec.Problems[0].Category != "network" {
				t.Errorf("expected Problem.Category == %q, got %+v", "network", rec.Problems)
			}
		})
	}
}

// Offline, the retry of `brew update` can find the lock the first attempt left.
// The step must still report why the update failed.
func TestRetryThatFindsTheUpdateLockKeepsTheOriginalError(t *testing.T) {
	const offline = "fatal: unable to access 'https://github.com/Homebrew/brew/': Could not resolve host: github.com"
	r := &stubRunner{fn: func(call int, _ runner.CmdSpec) runner.Result {
		if call == 1 {
			return runner.Result{ExitCode: 1, Output: offline}
		}
		return runner.Result{ExitCode: 1, Output: "lockf: 200: already locked\nError: Another `brew update` process is already running."}
	}}
	sc, rec := newRetrySC(r, "brew-update")
	sc.RetrySleep = func(context.Context, time.Duration) error { return nil }
	res := sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "brew", Args: []string{"update"}})
	if res.ExitCode == 0 || res.Output != offline {
		t.Fatalf("exit %d, output %q", res.ExitCode, res.Output)
	}
	sc.Warn("brew update reported errors")
	if rec.Problems[0].Category != "network" {
		t.Errorf("the network cause was lost: %+v", rec.Problems[0])
	}
}
