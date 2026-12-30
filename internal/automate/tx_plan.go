package automate

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// FormulaPlanFunc reports every installed formula that upgrading names would change.
type FormulaPlanFunc func(ctx context.Context, names []string) ([]FormulaTarget, error)

// DroppedTarget is a requested upgrade that was not attempted.
type DroppedTarget struct {
	FormulaTarget
	Blockers []string // held formulae the upgrade needs to change
	Reason   string
}

// Homebrew's aligned "name  old -> new (size)" line; an unlinked keg has no old version.
var brewPlanLine = regexp.MustCompile(`^(\S+)\s+(\S+)(?:\s+->\s+(\S+))?(?:\s+\([^()]*\))?\s*$`)

var pinnedDependency = regexp.MustCompile("You must `brew unpin ([^`]+)` as installing")

type pinnedDependencyError struct{ names []string }

func (e *pinnedDependencyError) Error() string {
	return "it needs a newer version of a pinned formula; release it with: brew unpin " + strings.Join(e.names, " ")
}

// ParseBrewUpgradePlan reads the "Would upgrade" sections of `brew upgrade --dry-run`
// (requested, dependencies and dependents). New installs and pinned formulae are
// listed under other headings because they have no installed version to change.
func ParseBrewUpgradePlan(stdout string) []FormulaTarget {
	var out []FormulaTarget
	seen := make(map[string]int)
	upgrading, dependents := false, false
	for _, line := range strings.Split(stdout, "\n") {
		if title, ok := strings.CutPrefix(line, "==> "); ok {
			upgrading = strings.HasPrefix(title, "Would upgrade ")
			dependents = strings.Contains(title, " dependent")
			continue
		}
		m := brewPlanLine.FindStringSubmatch(line)
		if !upgrading || m == nil || RollbackFormulaToken(m[1]) == "" || !strings.ContainsAny(m[2]+m[3], "0123456789") {
			continue
		}
		t := FormulaTarget{Name: m[1], OldVer: m[2], NewVer: m[3]}
		if t.NewVer == "" {
			t.OldVer, t.NewVer = "", m[2]
		}
		if i, ok := seen[t.Name]; ok {
			out[i].Dependent = out[i].Dependent && dependents
		} else {
			t.Dependent = dependents
			seen[t.Name] = len(out)
			out = append(out, t)
		}
	}
	return out
}

// BrewDryRunPlan asks Homebrew itself what upgrading names would change.
func BrewDryRunPlan(r runner.Runner, brewBin, dir string, env []string) FormulaPlanFunc {
	return func(ctx context.Context, names []string) ([]FormulaTarget, error) {
		if r == nil || brewBin == "" {
			return nil, errors.New("Homebrew runner unavailable")
		}
		res := r.Run(ctx, runner.CmdSpec{
			Name:            brewBin,
			Args:            append([]string{"upgrade", "--formula", "--dry-run", "--"}, names...),
			Dir:             dir,
			Env:             append([]string{"SUDO_ASKPASS=/usr/bin/false", "HOMEBREW_NO_COLOR=1"}, env...),
			Timeout:         120 * time.Second,
			SeparateStreams: true,
		})
		if res.ExitCode != 0 || res.Err != nil || res.TimedOut || res.Stalled {
			// Homebrew refuses a plan that needs a newer pinned formula, and says which.
			if m := pinnedDependency.FindStringSubmatch(res.Stderr + res.Output); m != nil {
				return nil, &pinnedDependencyError{names: strings.Fields(m[1])}
			}
			return nil, fmt.Errorf("brew upgrade --dry-run failed (exit %d)", res.ExitCode)
		}
		return ParseBrewUpgradePlan(res.Stdout), nil
	}
}

func formulaKey(name string) string { return strings.ToLower(BrewShortToken(name)) }

func targetNames(targets []FormulaTarget) []string {
	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, t.Name)
	}
	return names
}

// planCovers guards against an output format this parser no longer understands:
// a plan that omits a requested formula cannot be trusted to list the others.
func planCovers(plan, targets []FormulaTarget) bool {
	in := make(map[string]bool, len(plan))
	for _, p := range plan {
		in[formulaKey(p.Name)] = true
	}
	for _, t := range targets {
		if !in[formulaKey(t.Name)] {
			return false
		}
	}
	return true
}

func planExtras(plan, targets []FormulaTarget) []FormulaTarget {
	named := make(map[string]bool, len(targets))
	for _, t := range targets {
		named[formulaKey(t.Name)] = true
	}
	var extras []FormulaTarget
	for _, p := range plan {
		if !named[formulaKey(p.Name)] {
			extras = append(extras, p)
		}
	}
	return extras
}

// withDependentDeps completes a plan with the dependencies of its dependents:
// Homebrew upgrades those too, but only lists them when the dependent is named.
func withDependentDeps(query FormulaPlanFunc) FormulaPlanFunc {
	type answer struct {
		plan []FormulaTarget
		err  error
	}
	asked := make(map[string]answer) // one dry run per dependent
	return func(ctx context.Context, names []string) ([]FormulaTarget, error) {
		plan, err := query(ctx, names)
		if err != nil {
			return plan, err
		}
		listed := make(map[string]bool, len(plan))
		for _, p := range plan {
			listed[formulaKey(p.Name)] = true
		}
		for _, dep := range plan {
			if !dep.Dependent || ctx.Err() != nil {
				continue
			}
			own, ok := asked[formulaKey(dep.Name)]
			if !ok {
				own.plan, own.err = query(ctx, []string{dep.Name})
				if own.err == nil && !planCovers(own.plan, []FormulaTarget{dep}) {
					own.err = fmt.Errorf("brew upgrade --dry-run did not list %s", dep.Name)
				}
				asked[formulaKey(dep.Name)] = own
			}
			if own.err != nil {
				err = own.err
				continue
			}
			for _, p := range own.plan {
				// Its dependents are not part of upgrading names.
				if !p.Dependent && !listed[formulaKey(p.Name)] {
					listed[formulaKey(p.Name)] = true
					plan = append(plan, p)
				}
			}
		}
		return plan, err
	}
}

// planFormulae drops every target whose Homebrew plan would change a held formula
// and returns the other formulae the remaining targets will change.
func (tm *TxManager) planFormulae(ctx context.Context, req FormulaUpgradeReq) (keep, extras []FormulaTarget, dropped []DroppedTarget) {
	held := make(map[string]string, len(req.Held))
	for name, why := range req.Held {
		label := name
		if why != "" {
			label += " (" + why + ")"
		}
		held[formulaKey(name)] = label
	}
	blockers := func(plan []FormulaTarget) (out []string) {
		for _, p := range plan {
			if label := held[formulaKey(p.Name)]; label != "" {
				out = append(out, label)
			}
		}
		return out
	}
	drop := func(t FormulaTarget, blocked []string, cause error) {
		reason := "skipped: could not confirm what Homebrew would change, and some packages are held"
		var pinned *pinnedDependencyError
		switch {
		case len(blocked) > 0:
			reason = "upgrading it would also change " + strings.Join(blocked, ", ")
		case errors.As(cause, &pinned):
			reason, blocked = "skipped: "+pinned.Error(), pinned.names
		}
		dropped = append(dropped, DroppedTarget{FormulaTarget: t, Blockers: blocked, Reason: reason})
	}
	if req.QueryPlan == nil {
		if len(held) == 0 {
			return req.Targets, nil, nil
		}
		for _, t := range req.Targets {
			drop(t, nil, nil)
		}
		return nil, nil, dropped
	}

	query := withDependentDeps(req.QueryPlan)
	plan, err := query(ctx, targetNames(req.Targets))
	if ctx.Err() != nil {
		return req.Targets, nil, nil // the upgrade path reports the cancellation
	}
	if err == nil && planCovers(plan, req.Targets) && len(blockers(plan)) == 0 {
		return req.Targets, planExtras(plan, req.Targets), nil
	}
	if len(held) == 0 {
		if err != nil && req.OnLog != nil {
			req.OnLog("could not list what else Homebrew would change: " + err.Error())
		}
		return req.Targets, planExtras(plan, req.Targets), nil
	}

	// Something conflicts: find out which targets are responsible.
	for _, t := range req.Targets {
		one := []FormulaTarget{t}
		p, perr := plan, err
		if len(req.Targets) > 1 {
			p, perr = query(ctx, []string{t.Name})
		}
		if ctx.Err() != nil {
			return req.Targets, nil, nil
		}
		switch blocked := blockers(p); {
		case perr != nil || !planCovers(p, one):
			drop(t, nil, perr)
		case len(blocked) > 0:
			drop(t, blocked, nil)
		default:
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		return nil, nil, dropped
	}
	plan, err = query(ctx, targetNames(keep))
	if ctx.Err() != nil {
		return keep, nil, dropped
	}
	if blocked := blockers(plan); err != nil || !planCovers(plan, keep) || len(blocked) > 0 {
		for _, t := range keep {
			drop(t, blocked, err)
		}
		return nil, nil, dropped
	}
	// A skipped target can still arrive as a dependency of a kept one. It is
	// then upgraded, recorded and verified with the extras, not skipped.
	extras = planExtras(plan, keep)
	dropped = slices.DeleteFunc(dropped, func(d DroppedTarget) bool {
		return slices.ContainsFunc(extras, func(e FormulaTarget) bool { return formulaKey(e.Name) == formulaKey(d.Name) })
	})
	return keep, extras, dropped
}

// PlanHeld reports which targets a run would skip because upgrading them would
// also change a held formula. It only asks Homebrew for plans.
func PlanHeld(ctx context.Context, targets []FormulaTarget, held map[string]string, query FormulaPlanFunc) []DroppedTarget {
	if len(targets) == 0 || len(held) == 0 {
		return nil
	}
	_, _, dropped := (&TxManager{}).planFormulae(ctx, FormulaUpgradeReq{Targets: targets, Held: held, QueryPlan: query})
	return dropped
}

// verifyExtraFormulae health-checks the formulae Homebrew changed without being named.
func (tm *TxManager) verifyExtraFormulae(ctx context.Context, extras []FormulaTarget, intents map[string]formulaIntent) []FormulaOutcome {
	var changed []FormulaTarget
	var out []FormulaOutcome
	for _, t := range extras {
		intent := intents[t.Name]
		old := t.OldVer
		if intent.record != nil {
			old = intent.record.OldVer
		}
		current := DetectCurrentFormulaVersion(tm.BrewPrefix, BrewShortToken(t.Name))
		switch {
		case current == "" || current == old:
			_ = tm.settleFailedFormula(intent, "Homebrew did not change "+t.Name)
		case ctx.Err() != nil:
			o := tm.unverifiedFormulaOutcome(t, intent, ctx.Err())
			o.Extra = true
			out = append(out, o)
		default:
			changed = append(changed, t)
		}
	}
	for _, o := range tm.verifyFormulaBatch(ctx, changed, intents) {
		o.Extra = true
		out = append(out, o)
	}
	return out
}

// StoredFormulaHolds lists the formulae macup already holds (snoozed, manual only,
// quarantined or a pending major bump), except the ones the user selected.
// Pinned formulae are left out: Homebrew itself never changes them.
func StoredFormulaHolds(store *state.Store, selected []string) map[string]string {
	held := make(map[string]string)
	if store == nil {
		return held
	}
	offered := make(map[string]string) // formula -> version now on offer
	if pending, err := store.LoadPending(); err == nil && pending != nil {
		for _, e := range pending.Entries {
			if e.Kind != "formula" {
				continue
			}
			offered[formulaKey(e.Name)] = e.Version
			if e.Major {
				held[formulaKey(e.Name)] = "major version bump"
			}
		}
	}
	if ds, err := store.LoadDaemonState(); err == nil && ds != nil {
		for key := range ds.Quarantine {
			if name, ok := strings.CutPrefix(key, "formula:"); ok && ds.IsQuarantined(key, offered[formulaKey(name)]) {
				held[formulaKey(name)] = "quarantined"
			}
		}
	}
	if rules, err := store.LoadRules(); err == nil && rules != nil {
		for key, rule := range rules.Snoozes {
			if name, ok := strings.CutPrefix(key, "formula:"); ok && rules.IsSnoozed(key, rule.IgnoreVersion, time.Now()) {
				held[formulaKey(name)] = "snoozed"
			}
		}
		for key, policy := range rules.Policies {
			if name, ok := strings.CutPrefix(key, "formula:"); ok && policy == state.PolicyManualOnly {
				held[formulaKey(name)] = "manual only"
			}
		}
	}
	for _, name := range selected {
		delete(held, formulaKey(name))
	}
	return held
}
