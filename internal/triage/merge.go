package triage

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// MergeOpts describes how one writer's scan combines with the cached status.
type MergeOpts struct {
	Rules       *state.RuleSet
	Now         time.Time
	Resolved    []state.Change // changes a live run made; always removed
	Disabled    []string       // sources turned off in config
	FullRun     bool           // every registered step was selected
	Unbuilt     []string       // sources whose step exists but this run left out
	Unreachable []string       // sources whose tool is installed, which a full run may not find
	KeepHistory bool           // keep the "while you were away" notes
}

type mergeChoice uint8

const (
	takeNone mergeChoice = iota
	takeFresh
	takePrev
	takeBoth // fresh sightings update the cache; nothing is dropped
)

// Merge is the single way a new scan becomes the cached status. A source that
// completed replaces its own entries. Every other source keeps what it had,
// with its age, so a partial, failed or interrupted run never reads as clean.
func Merge(prev, fresh *state.PendingStatus, opts MergeOpts) *state.PendingStatus {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	// A status built without source data is taken as it is.
	if len(fresh.Sources) == 0 {
		return fresh
	}
	prev = withSources(prev, opts.Rules, opts.Now)
	old := prev
	if old == nil {
		old = &state.PendingStatus{}
	}

	sources := make(map[string]state.SourceStatus)
	choice := make(map[string]mergeChoice)
	names := slices.Collect(maps.Keys(old.Sources))
	names = slices.AppendSeq(names, maps.Keys(fresh.Sources))
	for _, e := range slices.Concat(old.Entries, fresh.Entries) {
		names = append(names, e.Source)
	}
	for _, name := range names {
		if _, done := choice[name]; done {
			continue
		}
		was, hadPrev := old.Sources[name]
		now, scanned := fresh.Sources[name]
		switch {
		case slices.Contains(opts.Disabled, name):
			choice[name] = takeNone
			sources[name] = state.SourceStatus{State: state.SourceNotChecked, Reason: "turned off in config"}
		case hadPrev && !was.CheckedAt.IsZero() && fresh.CheckedAt.Before(was.CheckedAt):
			choice[name] = takePrev // another writer already saved a newer scan
			sources[name] = was
		case !scanned && securityOff(name, fresh.Sources):
			choice[name] = takeFresh // only what this run itself reported
		case scanned && now.State == state.SourceOK:
			choice[name] = takeFresh
			sources[name] = now
		case !scanned && opts.FullRun && stepGone(name, fresh.Sources) && !slices.Contains(opts.Unbuilt, name) &&
			!slices.Contains(opts.Unreachable, name):
			choice[name] = takeNone // no step reports it: removed, or its tool is gone
		default:
			choice[name] = takeBoth
			switch {
			case !hadPrev && !scanned:
				continue
			case !hadPrev:
				was = now
			case scanned && now.State == state.SourceFailed:
				was.State, was.Reason, was.Unconfirmed = now.State, now.Reason, now.Unconfirmed
				if len(now.Unconfirmed) > 0 { // the lookup did run, so its coverage is current
					was.Skipped, was.Uncovered, was.CheckedAt = now.Skipped, now.Uncovered, fresh.CheckedAt
				}
			case scanned && now.State == state.SourceNotChecked && opts.FullRun &&
				(was.Reason == notStarted || was.Reason == "interrupted"):
				// A later full run reached the step and had nothing to check, such
				// as a stopped container engine, so the old stop says nothing now.
				was.State, was.Reason = state.SourceNotChecked, ""
			case !scanned && opts.FullRun && was.State != state.SourceNotChecked:
				if why := notFound(name, fresh.Sources, opts.Unreachable); why != "" {
					was.State, was.Reason, was.Unconfirmed = state.SourceFailed, why, nil
				}
			}
			sources[name] = was
		}
	}

	key := func(e state.PendingEntry) string {
		return e.Source + "|" + e.Kind + "|" + NormalizeFormulaKey(e.Name)
	}
	var entries []state.PendingEntry
	seen := make(map[string]bool)
	for _, e := range fresh.Entries {
		if c := choice[e.Source]; c == takeFresh || c == takeBoth {
			entries = append(entries, e)
			seen[key(e)] = true
		}
	}
	for _, e := range old.Entries {
		if c := choice[e.Source]; c == takePrev || (c == takeBoth && !seen[key(e)]) {
			entries = append(entries, e)
		}
	}
	return finishMerge(old, fresh, prev, sources, entries, opts)
}

// MarkScanAborted records that a scan was cut short, so nothing it reported as
// complete may replace cached findings.
func MarkScanAborted(p *state.PendingStatus, reason string) {
	if p == nil {
		return
	}
	for name, s := range p.Sources {
		if s.State == state.SourceOK {
			p.Sources[name] = state.SourceStatus{State: state.SourceFailed, Reason: reason}
		}
	}
	p.Incomplete = true
}

// finishMerge applies what is true across sources and rebuilds the summary.
func finishMerge(old, fresh, prev *state.PendingStatus, sources map[string]state.SourceStatus, entries []state.PendingEntry, opts MergeOpts) *state.PendingStatus {
	carryFailures(entries, old.Entries)
	carrySecurityFlags(entries, old.Entries, sources)
	entries = dedupeFormulae(entries)

	prefetched := fresh.PrefetchedCount
	if s := fresh.Sources[state.SourceHomebrew]; s.State != state.SourceOK {
		prefetched = max(prefetched, old.PrefetchedCount)
	}
	entries = slices.DeleteFunc(entries, func(e state.PendingEntry) bool {
		if !resolvedBy(e, opts.Resolved) {
			return false
		}
		if e.Cached && prefetched > 0 {
			prefetched--
		}
		return true
	})

	for name, s := range sources {
		if knownSource(name) || s.State == state.SourceFailed ||
			slices.ContainsFunc(entries, func(e state.PendingEntry) bool { return e.Source == name }) {
			continue
		}
		delete(sources, name)
	}

	merged := *fresh
	merged.Entries, merged.Sources = entries, sources
	merged.Mode = fallback(fresh.Mode, old.Mode)
	merged.SecurityChecksEnabled = fresh.SecurityChecksEnabled
	merged.Incomplete, merged.CheckedAt = mergedFreshness(sources, fresh.CheckedAt, old.CheckedAt, opts.Disabled)
	mergeHistory(&merged, old, fresh, opts)
	// The legacy lists are rebuilt from the entries; leave none for the
	// old-cache reader to turn into phantom rows.
	merged.OutdatedFormulae, merged.OutdatedCasks, merged.MajorBumps, merged.DeferredRunning = nil, nil, nil, nil
	merged.TotalPending, merged.SparkleUpdates, merged.MASUpdates, merged.MacOSUpdates, merged.CLTUpdates, merged.DeprecatedCount = 0, 0, 0, 0, 0, 0
	merged.Security = nil
	if len(entries) > 0 {
		merged.Security = fresh.Security
		if s := sources[state.SourceMacOSSecurity]; s.State != state.SourceOK && old.Security != nil {
			merged.Security = old.Security
		}
	}
	mergeUnverified(&merged, old, fresh, sources[state.SourceHomebrewSecurity])

	out := FromPending(&merged, opts.Rules, opts.Now).ToPendingStatus(PendingOpts{
		Mode: merged.Mode, CheckedAt: merged.CheckedAt, Prev: &merged, PreserveAutonomous: true,
	})
	out.CheckedAt = merged.CheckedAt
	out.SkippedReason, out.LastGuardAt = fresh.SkippedReason, fresh.LastGuardAt
	out.PrefetchedCount = max(out.PrefetchedCount, prefetched)
	out.DeprecatedCount = max(out.DeprecatedCount, fresh.DeprecatedCount)
	if fresh.Sources[state.SourceHomebrewDeprecated].State != state.SourceOK && fresh.DeprecatedCount == 0 {
		out.DeprecatedCount = max(out.DeprecatedCount, old.DeprecatedCount)
	}
	if prev == nil && out.CheckedAt.IsZero() {
		out.Incomplete = true
	}
	return out
}

// securityOff reports a run that completed a listing without any security
// lookup, which only happens with advisory checks turned off.
func securityOff(name string, scanned map[string]state.SourceStatus) bool {
	switch name {
	case state.SourceHomebrewSecurity:
		return scanned[state.SourceHomebrew].State == state.SourceOK
	case state.SourceMacOSSecurity:
		return scanned[state.SourceMacOS].State == state.SourceOK
	default:
		return false
	}
}

// stepGone reports a source that a full run has no step for. The App Store step
// is only built while mas is installed. Homebrew can be out of reach without
// being gone (a mistyped brew_bin, a short PATH), so what it reported stays.
func stepGone(name string, scanned map[string]state.SourceStatus) bool {
	switch name {
	case state.SourceMAS:
		return true
	case state.SourceHomebrew, state.SourceHomebrewSecurity:
		return false
	case state.SourceHomebrewDeprecated, "brew-npm":
		// Only a Homebrew that answered can tell that these are gone.
		return scanned[state.SourceHomebrew].State == state.SourceOK
	}
	return !knownSource(name)
}

// notFound says why a full run has no step for a tool that may still be there.
func notFound(name string, scanned map[string]state.SourceStatus, unreachable []string) string {
	_, brew := scanned[state.SourceHomebrew]
	switch {
	case !brew && (name == state.SourceHomebrew || name == state.SourceHomebrewSecurity):
		return "Homebrew was not found"
	case slices.Contains(unreachable, name):
		return "it is installed but was not found"
	}
	return ""
}

func knownSource(name string) bool {
	return name == state.SourceMAS || slices.Contains(state.CoreSources, name)
}

// mergedFreshness dates the status by its oldest core source.
func mergedFreshness(sources map[string]state.SourceStatus, scanAt, prevAt time.Time, disabled []string) (incomplete bool, checkedAt time.Time) {
	for _, s := range sources {
		incomplete = incomplete || s.State == state.SourceFailed
	}
	tracked := false
	for _, name := range state.CoreSources {
		s, ok := sources[name]
		if !ok || slices.Contains(disabled, name) {
			continue
		}
		tracked = true
		if s.CheckedAt.IsZero() {
			incomplete = true
			continue
		}
		if checkedAt.IsZero() || s.CheckedAt.Before(checkedAt) {
			checkedAt = s.CheckedAt
		}
	}
	switch {
	case !tracked:
		checkedAt = scanAt
	case checkedAt.IsZero():
		checkedAt = prevAt
	}
	return incomplete, checkedAt
}

func carryFailures(entries, old []state.PendingEntry) {
	for i := range entries {
		e := &entries[i]
		if e.Failed || e.Name == "" {
			continue
		}
		for _, o := range old {
			if o.Failed && o.Kind == e.Kind && o.Version == e.Version && NormalizeFormulaKey(o.Name) == NormalizeFormulaKey(e.Name) {
				e.Failed, e.FailReason, e.Reason = true, o.FailReason, o.Reason
				break
			}
		}
	}
}

// carrySecurityFlags keeps known advisories on entries whose lookup did not run.
func carrySecurityFlags(entries, old []state.PendingEntry, sources map[string]state.SourceStatus) {
	stale := func(name string) bool {
		s, ok := sources[name]
		return ok && s.State != state.SourceOK && s.Reason != "turned off in config"
	}
	brew, mac := stale(state.SourceHomebrewSecurity), stale(state.SourceMacOSSecurity)
	for i := range entries {
		e := &entries[i]
		if !(e.Kind == KindFormula && brew) && !(e.Kind == KindMacOS && mac) {
			continue
		}
		for _, o := range old {
			if o.Kind != e.Kind || NormalizeFormulaKey(o.Name) != NormalizeFormulaKey(e.Name) || !(o.HighCVE || o.HasKEV) {
				continue
			}
			addSecurityFlags(e, o)
		}
	}
}

func addSecurityFlags(e *state.PendingEntry, from state.PendingEntry) {
	if !from.HighCVE && !from.HasKEV {
		return
	}
	e.HighCVE = e.HighCVE || from.HighCVE
	e.HasKEV = e.HasKEV || from.HasKEV
	e.KEVCount = max(e.KEVCount, from.KEVCount)
	e.CVECount = max(e.CVECount, from.CVECount)
	e.KEVDigest = fallback(e.KEVDigest, from.KEVDigest)
	e.Critical = e.Critical || from.Critical
	if from.Critical {
		e.Reason = from.Reason
	}
}

// dedupeFormulae folds a security-only row into the listed row for the same formula.
func dedupeFormulae(entries []state.PendingEntry) []state.PendingEntry {
	listed := make(map[string]int)
	for i, e := range entries {
		if e.Kind == KindFormula && e.Name != "" && e.Source != state.SourceHomebrewSecurity {
			listed[NormalizeFormulaKey(e.Name)] = i
		}
	}
	drop := make([]bool, len(entries))
	for i, e := range entries {
		if j, ok := listed[NormalizeFormulaKey(e.Name)]; ok && e.Kind == KindFormula && e.Source == state.SourceHomebrewSecurity {
			addSecurityFlags(&entries[j], e)
			drop[i] = true
		}
	}
	out := entries[:0]
	for i, e := range entries {
		if !drop[i] {
			out = append(out, e)
		}
	}
	return out
}

// resolvedBy reports that a live run installed this entry's update or newer.
func resolvedBy(e state.PendingEntry, changes []state.Change) bool {
	for _, c := range changes {
		kind := ""
		switch c.Group {
		case "Formulae":
			kind = KindFormula
		case "Casks", "Greedy casks":
			kind = KindCask
		case "App Store":
			kind = KindMAS
		case "macOS CLT":
			if e.Kind == KindCLT {
				return true
			}
		}
		if kind != e.Kind || NormalizeFormulaKey(c.Name) == "" || NormalizeFormulaKey(c.Name) != NormalizeFormulaKey(e.Name) {
			continue
		}
		if cmp, ok := state.CompareNumericVersion(e.Version, c.New); !ok || cmp <= 0 {
			return true
		}
	}
	return false
}

func mergeHistory(merged, old, fresh *state.PendingStatus, opts MergeOpts) {
	if opts.KeepHistory {
		applied := slices.Clone(fresh.AutoAppliedRecent)
		for _, c := range old.AutoAppliedRecent {
			if !slices.ContainsFunc(applied, func(a state.Change) bool {
				return a.Group == c.Group && a.Name == c.Name && a.New == c.New
			}) {
				applied = append(applied, c)
			}
		}
		merged.AutoAppliedRecent = applied
		if merged.LastAutonomousAt.IsZero() {
			merged.LastAutonomousAt = old.LastAutonomousAt
		}
		if merged.StagedReady == nil {
			merged.StagedReady = old.StagedReady
		}
		kept := old.LastRollbackNote
		if rollbackSettled(kept, opts.Resolved) {
			kept = ""
		}
		merged.LastRollbackNote = fallback(fresh.LastRollbackNote, kept)
	}
	merged.StagedReady = slices.DeleteFunc(slices.Clone(merged.StagedReady), func(tok string) bool {
		return slices.ContainsFunc(opts.Resolved, func(c state.Change) bool {
			return (c.Group == "Casks" || c.Group == "Greedy casks") && NormalizeFormulaKey(c.Name) == NormalizeFormulaKey(tok)
		})
	})
}

// rollbackSettled reports that every package a rollback note names has since
// installed.
func rollbackSettled(note string, installed []state.Change) bool {
	names, _, ok := strings.Cut(note, " rolled back")
	if !ok {
		names, _, ok = strings.Cut(note, " restored to ")
	}
	if !ok {
		return false
	}
	for _, name := range strings.Split(names, ", ") {
		if !slices.ContainsFunc(installed, func(c state.Change) bool {
			return NormalizeFormulaKey(c.Name) == NormalizeFormulaKey(name)
		}) {
			return false
		}
	}
	return true
}

// withSources upgrades a cache written before entries carried their source.
func withSources(p *state.PendingStatus, rules *state.RuleSet, now time.Time) *state.PendingStatus {
	if p == nil || len(p.Sources) > 0 || p.CheckedAt.IsZero() {
		return p
	}
	out := FromPending(p, rules, now).ToPendingStatus(PendingOpts{Mode: p.Mode, CheckedAt: p.CheckedAt, Prev: p, PreserveAutonomous: true})
	out.SkippedReason, out.LastGuardAt = p.SkippedReason, p.LastGuardAt
	out.PrefetchedCount, out.DeprecatedCount = p.PrefetchedCount, p.DeprecatedCount
	out.Incomplete = p.Incomplete

	status := state.SourceStatus{State: state.SourceOK, CheckedAt: p.CheckedAt}
	if p.Incomplete {
		status.State, status.Reason = state.SourceFailed, "the last check did not complete"
	}
	out.Sources = make(map[string]state.SourceStatus)
	for _, name := range state.CoreSources {
		security := name == state.SourceHomebrewSecurity || name == state.SourceMacOSSecurity
		if !security || p.SecurityChecksEnabled {
			out.Sources[name] = status
		}
	}
	for _, e := range out.Entries {
		out.Sources[e.Source] = status
	}
	return out
}
