package providers

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/state"
)

func (tr *brewUpgradeTracker) hold(name, why string) {
	if tr == nil {
		return
	}
	if tr.holdReasons == nil {
		tr.holdReasons = make(map[string]string)
	}
	tr.holdReasons[name] = why
}

// heldBrewFormulae names every outdated formula that this run must not change.
func heldBrewFormulae(out *BrewOutdatedJSON, selected []brewPkg, tr *brewUpgradeTracker) map[string]string {
	upgrading := make(map[string]bool, len(selected))
	for _, f := range selected {
		upgrading[f.Name] = IsValidBrewToken(f.Name)
	}
	held := make(map[string]string)
	for _, f := range out.Formulae {
		switch {
		case upgrading[f.Name]:
		case f.Pinned:
			held[f.Name] = "pinned"
		default:
			held[f.Name] = fallbackStr(tr.holdReasons[f.Name], "deferred")
		}
	}
	return held
}

// heldSkips asks Homebrew which of the formulae an automatic run would upgrade
// it has to skip, because upgrading them would also change one it leaves alone.
func heldSkips(ctx context.Context, items []ClassifiedBrewItem, upgrades func(ClassifiedBrewItem) bool, query automate.FormulaPlanFunc) map[string]automate.DroppedTarget {
	var targets []automate.FormulaTarget
	held := make(map[string]string)
	for _, f := range items {
		switch {
		case f.SkipReason == BrewSkipPinned:
			held[f.Name] = "pinned"
		case f.SkipReason == BrewSkipNone && upgrades(f) && IsValidBrewToken(f.Name):
			targets = append(targets, automate.FormulaTarget{Name: f.Name, OldVer: f.OldVer, NewVer: f.NewVer})
		case f.Policy.Assessment.SafeForAuto:
			held[f.Name] = "deferred"
		default:
			held[f.Name] = fallbackStr(f.Policy.Assessment.Reason, "deferred")
		}
	}
	skips := make(map[string]automate.DroppedTarget)
	for _, d := range automate.PlanHeld(ctx, targets, held, query) {
		skips[d.Name] = d
	}
	return skips
}

// recordBrewImpacts records what a check learned about each outdated package,
// including the ones automatic runs skip for a held dependency.
func recordBrewImpacts(ctx context.Context, sc *engine.StepContext, brew *BrewEnv, cls BrewClassification, ds *state.DaemonState) {
	skips := heldSkips(ctx, cls.Formulae, func(f ClassifiedBrewItem) bool {
		return f.Policy.Assessment.SafeForAuto && !f.Snoozed && !failedHealthCheck(ds, f.Name, f.NewVer)
	}, automate.BrewDryRunPlan(sc.Runner, brew.Bin, sc.NeutralWorkDir(), brewFormulaUpgradeEnv(sc)))
	for _, group := range [][]ClassifiedBrewItem{cls.Formulae, cls.Casks} {
		for _, item := range group {
			if item.SkipReason != BrewSkipNone {
				continue
			}
			assessment := item.Policy.Assessment
			if item.Kind == "formula" && len(skips[item.Name].Blockers) > 0 {
				assessment.Tags = append(slices.Clone(assessment.Tags), state.TagHeldDependency)
			}
			sc.RecordBrewImpact(item.Kind, item.Name, assessment, item.DependentsCnt)
		}
	}
}

func pinnedOutdated(out *BrewOutdatedJSON) (n int) {
	for _, f := range out.Formulae {
		if f.Pinned {
			n++
		}
	}
	for _, c := range out.Casks {
		if c.Pinned {
			n++
		}
	}
	return n
}

// notePinned says why a pinned formula was left alone. A pin macup made is a
// warning once it holds back a release other than the one that failed.
func notePinned(sc *engine.StepContext, f ClassifiedBrewItem) {
	note := fmt.Sprintf("Skipping pinned formula %s (%s)", f.Name, f.PinnedVersion)
	pin, ok := automate.RollbackPinFor(sc.Store, f.Name, f.PinnedVersion)
	if !ok {
		sc.Note(note)
		return
	}
	alert := pin.Alert()
	sc.AddFix(alert.Fix)
	if f.Current == pin.Failed {
		sc.Note(note + "; an automatic rollback pinned it, release it with: " + alert.Fix)
		return
	}
	sc.Warn(fmt.Sprintf("%s %s is held back: %s; run: %s", f.Name, f.Current, alert.Message, alert.Fix))
}

func brewDaemonState(sc *engine.StepContext) *state.DaemonState {
	if sc.DaemonState != nil || sc.Store == nil {
		return sc.DaemonState
	}
	ds, err := sc.Store.LoadDaemonState()
	if err != nil {
		sc.Warn("Couldn't read quarantined versions: " + err.Error())
		return nil
	}
	return ds
}

// failedHealthCheck reports whether this exact version installed and then failed verification.
func failedHealthCheck(ds *state.DaemonState, name, version string) bool {
	key := state.RuleKey("formula", name)
	return ds != nil && ds.Quarantine[key].HealthCheck && ds.IsQuarantined(key, version)
}

// reconcileBrew verifies upgrades an earlier run could not finish checking.
func reconcileBrew(ctx context.Context, sc *engine.StepContext, brew *BrewEnv) {
	if sc.Store == nil {
		return
	}
	for _, r := range newBrewTxManager(sc, brew, LoadBrew7Catalog()).Reconcile(ctx) {
		if r.RolledBack {
			sc.Shared.RecordRolledBack(r.Name)
		}
		if r.Problem {
			sc.AddFailedPackage(state.FailedPackage{Kind: r.Kind, Name: r.Name, OldVer: r.OldVer, NewVer: r.NewVer, Reason: r.Message})
			sc.Warn(r.Message)
			sc.AddFix(r.Fix)
		} else {
			sc.Note(r.Message)
		}
	}
}

// reportUnsettledCasks is what a check says about apps an earlier upgrade left
// damaged or unverified. A check holds the run lock, so every record is a leftover.
func reportUnsettledCasks(sc *engine.StepContext, brew *BrewEnv) {
	for _, a := range automate.UnsettledCasks(sc.Store, brew.Prefix, false) {
		sc.Warn(a.Name + ": " + a.Message + "; run: " + a.Fix)
		sc.AddFix(a.Fix)
	}
}

// noteQuarantineRetry says so when a run the user started retries a version
// that automatic runs no longer attempt.
func noteQuarantineRetry(sc *engine.StepContext, ds *state.DaemonState, kind, name, version string) {
	if sc.SafeMode || sc.DryRun || ds == nil || !ds.IsQuarantined(state.RuleKey(kind, name), version) {
		return
	}
	sc.Note(fmt.Sprintf("Retrying quarantined %s %s: it failed before, and automatic runs skip it", name, version))
}

// pruneExpiredRollbacks keeps the retention promise for people who never
// install the background agent.
func pruneExpiredRollbacks(sc *engine.StepContext) {
	if sc.Store == nil {
		return
	}
	if _, err := sc.Store.PruneRollbacks(time.Now(), false); err != nil {
		sc.Warn("Couldn't remove expired rollback snapshots: " + err.Error())
	}
}
