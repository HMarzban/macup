package providers

import (
	"context"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
)

// warnUntrustedTaps marks the check incomplete when installed packages come from
// a tap Homebrew does not trust: `brew outdated` leaves them out without saying so.
func warnUntrustedTaps(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) {
	res := sc.Runner.Run(ctx, runner.CmdSpec{
		Name:    brew.Bin,
		Args:    []string{"doctor", "check_untrusted_taps"},
		Env:     []string{"SUDO_ASKPASS=/usr/bin/false", "HOMEBREW_NO_COLOR=1"},
		Timeout: 30 * time.Second,
	})
	// Homebrew suggests `brew trust` only when something installed is affected.
	if !strings.Contains(res.Output, "taps are not trusted") {
		return
	}
	var fixes []string
	for _, line := range strings.Split(res.Output, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "brew trust ") {
			fixes = append(fixes, line)
		}
	}
	if len(fixes) == 0 {
		return
	}
	sc.MarkIncomplete()
	sc.Warn("Updates for packages from untrusted Homebrew taps are not listed or installed")
	for _, fix := range fixes {
		sc.AddFix(fix)
	}
}
