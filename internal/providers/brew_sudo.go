package providers

import (
	"context"
	"os"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/engine"
)

// primeSudoForCasks asks for admin access as soon as the plan shows a cask that
// needs it: nobody is prompted on a run that does not, and the prompt does not
// wait behind the formula upgrades. Casks that will be deferred do not count.
func primeSudoForCasks(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, casks []brewPkg, cat *Brew7Catalog) {
	s := sc.Sudo
	if len(casks) == 0 || sc.SafeMode || sc.DryRun || s == nil || (!s.IsTTY() && !s.InTUIMode()) {
		return
	}
	if sc.Config.BrewSudoReset {
		return // Homebrew resets the ticket per command; each cask asks for itself.
	}
	upgradable := casks
	if sc.Config.DeferRunningApps {
		running := automate.DetectRunningApps(ctx, sc.Runner)
		upgradable = nil
		for _, c := range casks {
			if findRunningAppForCask(cat, brew, c.Name, running) == "" {
				upgradable = append(upgradable, c)
			}
		}
	}
	if len(resolveSudoCasks(ctx, sc.Runner, brew.Bin, upgradable, cat)) == 0 {
		return
	}
	if s.RefreshIfNeeded(ctx, os.Stderr) {
		s.StartKeepalive(ctx)
	}
}

// sudoRefused asks for the password a cask needs and reports that the user said
// no. With nowhere to ask, the cask is attempted and reports that itself.
func sudoRefused(ctx context.Context, sc *engine.StepContext) bool {
	if sc.Sudo == nil || !(sc.Sudo.IsTTY() || sc.Sudo.InTUIMode()) {
		return false
	}
	return !sc.Sudo.RefreshIfNeeded(ctx, os.Stdout) && sc.Sudo.Declined() && ctx.Err() == nil
}
