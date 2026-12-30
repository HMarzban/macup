package automate

import (
	"context"
	"path/filepath"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// signatureAnswer is what one codesign or Gatekeeper call established. A
// timeout, an interrupt or a tool that would not run establishes nothing.
type signatureAnswer int

const (
	signatureUnknown signatureAnswer = iota
	signatureAccepted
	signatureRefused
)

func (tm *TxManager) askSignature(ctx context.Context, tool string, args []string, refusals ...int) signatureAnswer {
	res := tm.Runner.Run(ctx, runner.CmdSpec{Name: tool, Args: args, Timeout: 25 * time.Second})
	if ctx.Err() != nil || res.TimedOut || res.Stalled {
		return signatureUnknown
	}
	if res.ExitCode == 0 && res.Err == nil {
		return signatureAccepted
	}
	for _, code := range refusals {
		if res.ExitCode == code {
			return signatureRefused
		}
	}
	return signatureUnknown
}

func (tm *TxManager) codesignAnswer(ctx context.Context, app string) signatureAnswer {
	return tm.askSignature(ctx, "/usr/bin/codesign", []string{"--verify", "--", app}, 1, 3)
}

func (tm *TxManager) gatekeeperAnswer(ctx context.Context, app string) signatureAnswer {
	return tm.askSignature(ctx, "/usr/sbin/spctl", []string{"--assess", "--type", "execute", "--", app}, 3)
}

// worseThanCopy says why app cannot be shown to be at least as good as the copy
// saved before its upgrade, "" when it can. A check the copy fails too is not
// held against the app. worse reports that the copy passes a check the app is
// refused by, rather than that a check gave no answer.
func (tm *TxManager) worseThanCopy(ctx context.Context, app, saved string) (why string, worse bool) {
	name := filepath.Base(app)
	// codesign fails for a path that is not there, so a missing copy says nothing.
	savedSignature := func() signatureAnswer {
		if !IsAppBundleIntact(saved) {
			return signatureUnknown
		}
		return tm.codesignAnswer(ctx, saved)
	}
	if sign := tm.codesignAnswer(ctx, app); sign != signatureAccepted {
		switch copySign := savedSignature(); {
		case copySign == signatureRefused:
			return "", false // Gatekeeper accepts neither
		case sign == signatureRefused && copySign == signatureAccepted:
			return name + " fails codesign verification, which its saved copy passes", true
		default:
			return "codesign gave no answer to compare " + name + " with its saved copy", false
		}
	}
	gate := tm.gatekeeperAnswer(ctx, app)
	if gate == signatureAccepted {
		return "", false
	}
	copyGate := savedSignature()
	if copyGate == signatureAccepted {
		copyGate = tm.gatekeeperAnswer(ctx, saved)
	}
	switch {
	case copyGate == signatureRefused:
		return "", false
	case gate == signatureRefused && copyGate == signatureAccepted:
		return "Gatekeeper rejects " + name + ", which accepts its saved copy", true
	default:
		return "Gatekeeper gave no answer to compare " + name + " with its saved copy", false
	}
}
