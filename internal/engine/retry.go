package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// TransientKind classifies why a command failure is eligible for automatic retry.
type TransientKind = state.TransientKind

const (
	TransientNone    = state.TransientNone
	TransientNetwork = state.TransientNetwork
	TransientLock    = state.TransientLock
)

// retryBackoff is the base backoff duration before the first retry (scalable in tests).
var retryBackoff = 2 * time.Second

func hasHardDenyError(low string) bool { return state.HasHardDenyError(low) }

// ClassifyTransientError classifies command failure output using a hard-deny-first
// taxonomy separating local Homebrew locks from transient network failures.
func ClassifyTransientError(output string, timedOut bool) TransientKind {
	return state.ClassifyTransientError(output, timedOut)
}

// IsNetworkError reports whether output/timeout represents a transient network failure.
func IsNetworkError(output string, timedOut bool) bool {
	return state.IsNetworkError(output, timedOut)
}

// IsLockError reports whether output represents transient local Homebrew lock contention.
func IsLockError(output string) bool { return state.IsLockError(output) }

// IsTransientError reports whether a command failure is safe and likely to recover on retry.
func IsTransientError(output string, timedOut bool) bool {
	return state.IsTransientError(output, timedOut)
}

// ConciseNetCause returns a short, pure-ASCII human label describing a transient failure.
func ConciseNetCause(output string, timedOut, stalled bool) string {
	return state.ConciseNetCause(output, timedOut, stalled)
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
