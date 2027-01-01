package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// BrewSkipReason explains why an outdated Homebrew item is excluded before upgrade/prefetch.
type BrewSkipReason string

const (
	BrewSkipNone             BrewSkipReason = ""
	BrewSkipPinned           BrewSkipReason = "pinned"
	BrewSkipIgnored          BrewSkipReason = "ignored"
	BrewSkipMinMacOS         BrewSkipReason = "min_macos"
	BrewSkipBundleIDMismatch BrewSkipReason = "bundle_id_mismatch"
	BrewSkipOnDiskNewer      BrewSkipReason = "on_disk_newer"
)

// BrewClassifyInput bundles the immutable inputs to ClassifyBrewOutdated so --explain,
// prefetch, and brew-upgrade evaluate identical rules and on-disk bundle checks.
type BrewClassifyInput struct {
	Outdated       *BrewOutdatedJSON
	Config         *config.Config
	Brew           *BrewEnv
	Catalog        *Brew7Catalog
	Graph          *CellarGraph
	Running        automate.RunningSet
	Rules          *state.RuleSet
	Daemon         *state.DaemonState
	CurMacOS       string
	NonGreedyCasks map[string]bool
	Now            time.Time
}

// ClassifiedBrewItem captures the single-source-of-truth classification of one outdated
// Homebrew formula or cask shared by --explain, prefetch, and brew-upgrade.
type ClassifiedBrewItem struct {
	Kind          string // "formula" | "cask"
	Name          string
	Installed     []string
	Current       string
	OldVer        string
	NewVer        string
	PinnedVersion string
	AppName       string // primary .app name (e.g. "Cursor.app")
	BundlePath    string
	RunningApp    string // non-empty when running
	Greedy        bool
	OnDiskVersion string
	MinMacOS      string
	SkipReason    BrewSkipReason
	SkipDetail    string
	Snoozed       bool
	MajorBump     bool
	RootOwned     bool
	FormulaMeta   Brew7FormulaMeta
	CaskMeta      Brew7CaskMeta
	HasCaskMeta   bool
	DependentsCnt int
	Policy        automate.PolicyDecision
}

// BrewClassification is the ordered deterministic output of ClassifyBrewOutdated.
type BrewClassification struct {
	Formulae []ClassifiedBrewItem
	Casks    []ClassifiedBrewItem
}

// LookupCaskFunc returns a TxManager-compatible cask metadata lookup closure backed by
// Brew7Catalog and installed Caskroom fallback discovery.
func LookupCaskFunc(cat *Brew7Catalog, brew *BrewEnv) func(string) (automate.CaskMeta, bool) {
	return func(tok string) (automate.CaskMeta, bool) {
		if meta, ok := caskMeta(cat, tok); ok {
			return automate.CaskMeta{
				AppName:        FirstCaskAppName(cat, brew, tok),
				AppNames:       meta.AppNames,
				Version:        meta.Version,
				NeedsSudo:      meta.NeedsSudo,
				PureAppSafe:    meta.PureAppSafe,
				AutoUpdates:    meta.AutoUpdates,
				KnownBundleIDs: meta.KnownBundleIDs,
				QuitBundleIDs:  meta.QuitBundleIDs,
			}, true
		}
		if brew != nil {
			if app := FirstCaskAppName(cat, brew, tok); app != "" {
				return automate.CaskMeta{AppName: app, AppNames: []string{app}, PureAppSafe: true}, true
			}
		}
		return automate.CaskMeta{}, false
	}
}

// ClassifyBrewOutdated is the single deterministic classifier for outdated Homebrew
// formulae and casks, shared across `macup daemon/autopilot --explain`, `RunPrefetchPlan`,
// and `brew-upgrade` so all three enforce identical MinMacOS, BundleIDMismatch, MDM,
// on-disk self-update, snooze, greedy, and Autopilot policy decisions.
func ClassifyBrewOutdated(in BrewClassifyInput) BrewClassification {
	var out BrewClassification
	if in.Outdated == nil {
		return out
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	var sched config.ScheduleConfig
	greedyMode := "auto-updates"
	if in.Config != nil {
		sched = in.Config.Schedule
		greedyMode = config.NormalizeGreedyCasks(in.Config.GreedyCasks)
	}

	out.Formulae = make([]ClassifiedBrewItem, 0, len(in.Outdated.Formulae))
	for _, f := range in.Outdated.Formulae {
		out.Formulae = append(out.Formulae, classifyOutdatedFormula(in, sched, now, f))
	}

	out.Casks = make([]ClassifiedBrewItem, 0, len(in.Outdated.Casks))
	for _, c := range in.Outdated.Casks {
		out.Casks = append(out.Casks, classifyOutdatedCask(in, sched, greedyMode, now, c))
	}
	return out
}

func classifyOutdatedFormula(in BrewClassifyInput, sched config.ScheduleConfig, now time.Time, f BrewOutdatedFormula) ClassifiedBrewItem {
	oldV, newV, _ := FormatBrewVersionBump(f.InstalledVersions, f.CurrentVersion)
	item := ClassifiedBrewItem{
		Kind:          "formula",
		Name:          f.Name,
		Installed:     f.InstalledVersions,
		Current:       f.CurrentVersion,
		OldVer:        oldV,
		NewVer:        newV,
		PinnedVersion: f.PinnedVersion,
		MajorBump:     state.IsMajorBump(oldV, newV),
	}
	if in.Catalog != nil {
		if fm, ok := in.Catalog.Formulae[f.Name]; ok {
			item.FormulaMeta = fm
		}
	}
	if in.Graph != nil {
		item.DependentsCnt = in.Graph.DependentsCount(f.Name)
	}
	if f.Pinned {
		item.SkipReason = BrewSkipPinned
		item.SkipDetail = fmt.Sprintf("pinned at %s", f.PinnedVersion)
		return item
	}
	item.Snoozed = in.Rules != nil && in.Rules.IsSnoozed(state.RuleKey("formula", f.Name), newV, now)
	item.Policy = automate.EvaluatePolicy(automate.PolicyInput{
		Name:            f.Name,
		Kind:            "formula",
		OldVer:          oldV,
		NewVer:          newV,
		Deprecated:      item.FormulaMeta.Deprecated,
		Disabled:        item.FormulaMeta.Disabled,
		DependentsCount: item.DependentsCnt,
		Replacement:     item.FormulaMeta.Replacement,
		Schedule:        sched,
		Rules:           in.Rules,
		Daemon:          in.Daemon,
		Now:             now,
	})
	return item
}

func deferCaskPolicy(name, oldV, newV string, tier state.RiskTier, tag state.RiskTag, reason string) automate.PolicyDecision {
	return automate.PolicyDecision{
		Name:   name,
		Kind:   "cask",
		OldVer: oldV,
		NewVer: newV,
		Action: automate.ActionDefer,
		Assessment: state.RiskAssessment{
			Tier:        tier,
			SafeForAuto: false,
			Tags:        []state.RiskTag{tag},
			Reason:      reason,
		},
		Explanation: reason,
	}
}

func classifyOutdatedCask(in BrewClassifyInput, sched config.ScheduleConfig, greedyMode string, now time.Time, c BrewOutdatedCask) ClassifiedBrewItem {
	oldV, newV, _ := FormatBrewVersionBump(c.InstalledVersions, c.CurrentVersion)
	meta, hasMeta := caskMeta(in.Catalog, c.Name)
	appName := FirstCaskAppName(in.Catalog, in.Brew, c.Name)
	runningApp := findRunningAppForCask(in.Catalog, in.Brew, c.Name, in.Running)
	if runningApp != "" {
		appName = runningApp
	}
	bundlePath := ""
	if appName != "" {
		bundlePath = resolveInstalledCaskBundlePath(in.Brew, c.Name, appName)
	}

	item := ClassifiedBrewItem{
		Kind:        "cask",
		Name:        c.Name,
		Installed:   c.InstalledVersions,
		Current:     c.CurrentVersion,
		OldVer:      oldV,
		NewVer:      newV,
		AppName:     appName,
		BundlePath:  bundlePath,
		RunningApp:  runningApp,
		MajorBump:   state.IsMajorBump(oldV, newV),
		CaskMeta:    meta,
		HasCaskMeta: hasMeta,
	}

	if c.Pinned {
		item.SkipReason = BrewSkipPinned
		item.PinnedVersion = c.PinnedVersion
		item.SkipDetail = "pinned"
		return item
	}

	if in.Config != nil && in.Config.IsIgnored(in.Config.IgnoreCasks, c.Name) {
		item.SkipReason = BrewSkipIgnored
		item.SkipDetail = "ignored by config"
		return item
	}

	// 1. Zero-network depends_on :macos guard.
	if hasMeta && meta.MinMacOS != "" && !MacOSVersionSatisfies(in.CurMacOS, meta.MinMacOS) {
		item.SkipReason = BrewSkipMinMacOS
		item.MinMacOS = "macOS " + meta.MinMacOS + "+"
		item.SkipDetail = fmt.Sprintf("requires macOS %s+ (this Mac runs macOS %s)", meta.MinMacOS, in.CurMacOS)
		item.Policy = deferCaskPolicy(c.Name, oldV, newV, state.RiskMedium, state.TagMinMacOS, item.SkipDetail)
		return item
	}

	// 2. Installed .app CFBundleIdentifier identity guard (prevents cross-vendor clobber).
	if appName != "" {
		if idErr := ValidateCaskBundleIdentity(in.Catalog, c.Name, bundlePath); idErr != nil {
			item.SkipReason = BrewSkipBundleIDMismatch
			item.SkipDetail = idErr.Error()
			item.Policy = deferCaskPolicy(c.Name, oldV, newV, state.RiskHigh, state.TagBundleIDMismatch, item.SkipDetail)
			return item
		}
	}

	// 3. Self-updating app on-disk version guard (prevents silent downgrades).
	if meta.AutoUpdates && appName != "" && newV != "" {
		if onDisk, skip := isOnDiskCaskAtOrNewer(bundlePath, newV); skip {
			item.SkipReason = BrewSkipOnDiskNewer
			item.OnDiskVersion = onDisk
			item.SkipDetail = fmt.Sprintf("on-disk %s already >= Homebrew %s (self-updated in-app)", onDisk, newV)
			return item
		}
	}

	// 4. Root-owned bundle guard.
	item.RootOwned = !meta.NeedsSudo && appName != "" && appNeedsAdmin(bundlePath)
	item.Snoozed = in.Rules != nil && in.Rules.IsSnoozed(state.RuleKey("cask", c.Name), newV, now)

	// 5. Greedy flag resolution.
	if greedyMode == "all" {
		item.Greedy = true
	} else if greedyMode != "none" {
		if hasMeta {
			item.Greedy = meta.AutoUpdates
		} else if in.Catalog == nil {
			item.Greedy = !in.NonGreedyCasks[c.Name]
		}
	}

	item.Policy = automate.EvaluatePolicy(automate.PolicyInput{
		Name:        c.Name,
		Kind:        "cask",
		OldVer:      oldV,
		NewVer:      newV,
		NeedsSudo:   meta.NeedsSudo || item.RootOwned,
		RunningApp:  runningApp != "",
		PureAppSafe: meta.PureAppSafe && !item.RootOwned,
		Deprecated:  meta.Deprecated,
		Disabled:    meta.Disabled,
		Replacement: meta.Replacement,
		Schedule:    sched,
		Rules:       in.Rules,
		Daemon:      in.Daemon,
		Now:         now,
	})
	if item.RootOwned {
		item.Policy.Assessment.Tags = append(append([]state.RiskTag(nil), item.Policy.Assessment.Tags...), state.TagRootOwned)
		item.Policy.Explanation = rootOwnedReason
		item.Policy.Assessment.Reason = item.Policy.Explanation
		item.Policy.Assessment.SafeForAuto = false
		if item.Policy.Action == automate.ActionAutoApply {
			item.Policy.Action = automate.ActionDefer
		}
	}
	return item
}

// ExplainBrewPolicy evaluates every outdated Homebrew formula & cask through
// ClassifyBrewOutdated without mutating the system (used by `daemon/autopilot --explain`).
func ExplainBrewPolicy(
	ctx context.Context,
	cfg *config.Config,
	store *state.Store,
	r runner.Runner,
	brew *BrewEnv,
	rules *state.RuleSet,
	ds *state.DaemonState,
	now time.Time,
) ([]automate.PolicyDecision, error) {
	if brew == nil {
		return nil, nil
	}
	var out *BrewOutdatedJSON
	if store != nil {
		if plan, err := store.LoadPlan(); err == nil && plan != nil && len(plan.BrewOutdated) > 0 &&
			plan.IsBrewFresh(now, CurrentPlanFingerprint(cfg, brew), 30*time.Minute) {
			var cached BrewOutdatedJSON
			if json.Unmarshal(plan.BrewOutdated, &cached) == nil {
				out = &cached
			}
		}
	}
	if out == nil {
		greedy := "auto-updates"
		if cfg != nil {
			greedy = cfg.GreedyCasks
		}
		parsed, err := queryBrewOutdated(ctx, r, brew.Bin, greedy)
		if err != nil {
			return nil, err
		}
		out = parsed
	}

	cat := LoadBrew7Catalog()
	graph := LoadCellarGraph(brew.Prefix)
	running := automate.DetectRunningApps(ctx, r)
	curMacOS := currentMacOSVersion(ctx, r)

	cls := ClassifyBrewOutdated(BrewClassifyInput{
		Outdated: out,
		Config:   cfg,
		Brew:     brew,
		Catalog:  cat,
		Graph:    graph,
		Running:  running,
		Rules:    rules,
		Daemon:   ds,
		CurMacOS: curMacOS,
		Now:      now,
	})

	skips := heldSkips(ctx, cls.Formulae,
		func(f ClassifiedBrewItem) bool { return f.Policy.Action == automate.ActionAutoApply },
		automate.BrewDryRunPlan(r, brew.Bin, "", []string{"SUDO_ASKPASS=/usr/bin/false"}))

	decisions := make([]automate.PolicyDecision, 0, len(cls.Formulae)+len(cls.Casks))
	for _, f := range cls.Formulae {
		if f.SkipReason == BrewSkipPinned {
			// Pins are the user's choice, except one an old rollback left behind.
			if pin, ok := automate.RollbackPinFor(store, f.Name, f.PinnedVersion); ok {
				held := f.Policy
				held.Name, held.Kind, held.OldVer, held.NewVer = f.Name, "formula", f.OldVer, f.NewVer
				held.Action, held.Assessment.SafeForAuto = automate.ActionDefer, false
				held.Explanation = "run " + pin.Alert().Fix + ": pinned by an automatic rollback"
				decisions = append(decisions, held)
			}
			continue
		}
		decision := f.Policy
		if skip, ok := skips[f.Name]; ok {
			decision.Action, decision.Assessment.SafeForAuto = automate.ActionDefer, false
			decision.Explanation = skip.Reason
		}
		decisions = append(decisions, decision)
	}
	for _, c := range cls.Casks {
		if c.SkipReason == BrewSkipPinned || c.SkipReason == BrewSkipIgnored || c.SkipReason == BrewSkipOnDiskNewer {
			continue
		}
		decisions = append(decisions, c.Policy)
	}
	return decisions, nil
}

// ValidateStagedCaskPolicy re-verifies a staged cask against fresh Homebrew 7 catalog
// metadata, policy rules, and installed .app Bundle ID right before silent daemon apply.
func ValidateStagedCaskPolicy(
	cfg *config.Config,
	brew *BrewEnv,
	cat *Brew7Catalog,
	sc state.StagedCask,
	rules *state.RuleSet,
	ds *state.DaemonState,
	now time.Time,
) (ok bool, reason string) {
	if cfg != nil && cfg.IsIgnored(cfg.IgnoreCasks, sc.Token) {
		return false, "ignored by config"
	}
	rk := state.RuleKey("cask", sc.Token)
	if rules != nil && (rules.IsSnoozed(rk, sc.NewVer, now) || rules.PolicyFor(rk) == state.PolicyManualOnly) {
		return false, "snoozed or manual-only rule"
	}
	if cat == nil {
		return true, ""
	}
	if meta, exists := cat.Casks[strings.ToLower(sc.Token)]; exists {
		var sched config.ScheduleConfig
		if cfg != nil {
			sched = cfg.Schedule
		}
		dec := automate.EvaluatePolicy(automate.PolicyInput{
			Name: sc.Token, Kind: "cask", OldVer: sc.OldVer, NewVer: meta.Version,
			NeedsSudo: meta.NeedsSudo, RunningApp: false, PureAppSafe: meta.PureAppSafe,
			Deprecated: meta.Deprecated, Disabled: meta.Disabled,
			Schedule: sched, Rules: rules, Daemon: ds, Now: now,
		})
		if dec.Action != automate.ActionAutoApply {
			return false, dec.Explanation
		}
	}
	brewPrefix := ""
	if brew != nil {
		brewPrefix = brew.Prefix
	}
	_, stagedPath := automate.ResolveInstalledCaskPath(brewPrefix, sc.Token, sc.AppName, "")
	if idErr := ValidateCaskBundleIdentity(cat, sc.Token, stagedPath); idErr != nil {
		return false, idErr.Error()
	}
	if stagedPath != "" && appNeedsAdmin(stagedPath) {
		return false, rootOwnedReason
	}
	return true, ""
}

const rootOwnedReason = "app is owned by root; update it with an administrator account"
