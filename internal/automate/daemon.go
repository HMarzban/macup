package automate

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

const weeklyHygieneInterval = 7 * 24 * time.Hour

// Daily schedules follow local wall time, including daylight-saving transitions.
func dailySlot(now time.Time, sc config.ScheduleConfig, ds *state.DaemonState) (time.Time, bool) {
	minute := sc.Minute
	if minute < 0 || minute > 59 {
		minute = 0
	}
	slot := time.Date(now.Year(), now.Month(), now.Day(), sc.Hour, minute, 0, 0, now.Location())
	return slot, ds != nil && !ds.LastScanAt.Before(slot)
}

// scanRequestTTL is how long a run-now request waits for a pass that could not
// start, for example while a guard says no.
const scanRequestTTL = time.Hour

// ShouldRunScan evaluates the 15m launchd fast-tick against ScheduleConfig and DaemonState
// in pure Go (<1ms, 0 subprocesses) to decide whether a full discovery/apply pass is due.
func ShouldRunScan(now time.Time, sc config.ScheduleConfig, ds *state.DaemonState, force bool) (due bool, nextRun time.Time, reason string) {
	if now.IsZero() {
		now = time.Now()
	}
	mode := config.NormalizeScheduleMode(sc.Mode)
	if mode == "off" {
		return false, time.Time{}, "mode is off"
	}
	if force {
		return true, now, "forced"
	}
	nextRun = NextScheduledRun(now, sc, ds)
	if ds != nil && !ds.NextEligibleAt.IsZero() && now.Before(ds.NextEligibleAt) {
		if ds.NextEligibleAt.After(nextRun) {
			nextRun = ds.NextEligibleAt
		}
		return false, nextRun, fmt.Sprintf("backoff until %s (%s)", ds.NextEligibleAt.Format("15:04"), ds.LastGuardReason)
	}
	if ds != nil && ds.ScanRequestedAt.After(ds.LastScanAt) && now.Sub(ds.ScanRequestedAt) < scanRequestTTL {
		return true, now, "requested by run-now"
	}

	if sc.Hour >= 0 && sc.Hour <= 23 {
		todaySlot, scanned := dailySlot(now, sc, ds)
		if !now.Before(todaySlot) && !scanned {
			return true, todaySlot.AddDate(0, 0, 1), "daily slot due"
		}
		return false, nextRun, "waiting for daily slot"
	}

	hrs := sc.IntervalHours
	if hrs < 1 {
		hrs = 6
	}
	interval := time.Duration(hrs) * time.Hour
	if ds == nil || ds.LastScanAt.IsZero() || now.Sub(ds.LastScanAt) >= interval {
		return true, now.Add(interval), "interval due"
	}
	return false, nextRun, "interval not elapsed"
}

// NextScheduledRun returns the next scheduled scan timestamp for status/autopilot display.
func NextScheduledRun(now time.Time, sc config.ScheduleConfig, ds *state.DaemonState) time.Time {
	if now.IsZero() {
		now = time.Now()
	}
	if config.NormalizeScheduleMode(sc.Mode) == "off" {
		return time.Time{}
	}
	var next time.Time
	if sc.Hour >= 0 && sc.Hour <= 23 {
		todaySlot, scanned := dailySlot(now, sc, ds)
		if now.Before(todaySlot) {
			next = todaySlot
		} else if !scanned {
			next = now
		} else {
			next = todaySlot.AddDate(0, 0, 1)
		}
	} else {
		hrs := sc.IntervalHours
		if hrs < 1 {
			hrs = 6
		}
		interval := time.Duration(hrs) * time.Hour
		if ds == nil || ds.LastScanAt.IsZero() {
			next = now
		} else {
			next = ds.LastScanAt.Add(interval)
			if next.Before(now) {
				next = now
			}
		}
	}
	if ds != nil && !ds.NextEligibleAt.IsZero() && ds.NextEligibleAt.After(next) {
		return ds.NextEligibleAt
	}
	return next
}

// ShouldRunWeeklyHygiene returns true at most once every 7 days during an idle window.
func ShouldRunWeeklyHygiene(now time.Time, ds *state.DaemonState, isIdle bool) bool {
	if !isIdle || ds == nil {
		return false
	}
	if ds.LastHygieneAt.IsZero() {
		return true
	}
	return now.Sub(ds.LastHygieneAt) >= weeklyHygieneInterval
}

// SyncStagedFromDeferred registers eligible pure-.app running casks from a scan into
// DaemonState.StagedCasks, respecting same-tick exclusions (e.g. freshly evicted casks)
// and optional APFS CoW eligibility checks. Returns human-readable reasons for any
// casks unstaged or rejected for CoW incompatibility.
func SyncStagedFromDeferred(
	ds *state.DaemonState,
	deferred []state.DeferredCask,
	now time.Time,
	isCoWEligible func(tok, appName string) (bool, string),
	excludeTokens map[string]bool,
) []string {
	if ds == nil {
		return nil
	}
	if ds.StagedCasks == nil {
		ds.StagedCasks = make(map[string]state.StagedCask)
	}
	var unstaged []string
	for _, dc := range deferred {
		if dc.EffectiveKind() != "cask" || !dc.SafeAutoApply || dc.NeedsSudo || !dc.Cached {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(dc.New), "latest") {
			continue
		}
		tok := strings.TrimSpace(dc.Cask)
		if !isSafePathComponent(tok) {
			continue
		}
		if excludeTokens != nil && (excludeTokens[tok] || excludeTokens[strings.ToLower(tok)]) {
			continue
		}
		if ds.IsQuarantined(state.RuleKey("cask", tok), dc.New) {
			continue
		}
		appName := strings.TrimSpace(dc.AppName)
		if appName != "" && !strings.HasSuffix(strings.ToLower(appName), ".app") {
			appName += ".app"
		}
		if !isSafePathComponent(appName) || !strings.HasSuffix(strings.ToLower(appName), ".app") {
			continue
		}
		if isCoWEligible != nil {
			if ok, reason := isCoWEligible(tok, appName); !ok {
				delete(ds.StagedCasks, tok)
				unstaged = append(unstaged, fmt.Sprintf("%s (%s)", tok, reason))
				continue
			}
		}
		existing, exists := ds.StagedCasks[tok]
		if exists && existing.NewVer == dc.New {
			// Preserve existing ClosedSince hysteresis timestamp.
			existing.SafeAuto = true
			ds.StagedCasks[tok] = existing
			continue
		}
		ds.StagedCasks[tok] = state.StagedCask{
			Token:     tok,
			AppName:   appName,
			BundleIDs: append([]string(nil), dc.BundleIDs...),
			OldVer:    dc.Old,
			NewVer:    dc.New,
			SafeAuto:  true,
			StagedAt:  now,
		}
	}
	// Also prune any previously-staged casks that are no longer CoW-eligible.
	if isCoWEligible != nil && len(ds.StagedCasks) > 0 {
		for tok, sc := range ds.StagedCasks {
			if ok, reason := isCoWEligible(tok, sc.AppName); !ok {
				delete(ds.StagedCasks, tok)
				unstaged = append(unstaged, fmt.Sprintf("%s (%s)", tok, reason))
			}
		}
	}
	return unstaged
}

// UpdateStagedCasks evaluates app-quit hysteresis for all staged pure-.app casks.
// An app must remain continuously closed for `graceMin` minutes (default 5m), or be closed while
// `screenLocked == true`, before it becomes ready for silent APFS CoW apply.
func UpdateStagedCasks(now time.Time, ds *state.DaemonState, runningApps RunningSet, graceMin int, screenLocked bool) []state.StagedCask {
	if ds == nil || len(ds.StagedCasks) == 0 {
		return nil
	}
	if graceMin < 0 {
		graceMin = 5
	}
	grace := time.Duration(graceMin) * time.Minute

	tokens := make([]string, 0, len(ds.StagedCasks))
	for tok := range ds.StagedCasks {
		tokens = append(tokens, tok)
	}
	sort.Strings(tokens)

	var ready []state.StagedCask
	for _, tok := range tokens {
		sc := ds.StagedCasks[tok]
		if !sc.SafeAuto || !isSafePathComponent(tok) || !isSafePathComponent(sc.AppName) {
			delete(ds.StagedCasks, tok)
			continue
		}
		if ds.IsQuarantined(state.RuleKey("cask", tok), sc.NewVer) {
			delete(ds.StagedCasks, tok)
			continue
		}
		if runningApps.IsRunning(sc.AppName) {
			// App reopened -> reset hysteresis timer.
			sc.ClosedSince = time.Time{}
			ds.StagedCasks[tok] = sc
			continue
		}
		if sc.ClosedSince.IsZero() {
			sc.ClosedSince = now
			ds.StagedCasks[tok] = sc
		}
		if screenLocked || grace == 0 || now.Sub(sc.ClosedSince) >= grace {
			ready = append(ready, sc)
		}
	}
	return ready
}

// ApplyStagedCask upgrades a ready pure-.app cask from local Homebrew cache with APFS CoW
// backup, post-apply verification, automatic rollback on hard gate failure, and 3-strike quarantine.
func ApplyStagedCask(
	ctx context.Context,
	r runner.Runner,
	store *state.Store,
	brewPrefix, brewBin, appDir string,
	sc state.StagedCask,
	retentionDays int,
	ds *state.DaemonState,
	now time.Time,
) (applied bool, rolledBack bool, err error) {
	return ApplyStagedCaskWithGreedy(ctx, r, store, brewPrefix, brewBin, appDir, sc, retentionDays, "auto-updates", ds, now)
}

// ApplyStagedCaskWithGreedy upgrades a staged pure-.app cask via TxManager.UpgradeCask,
// honoring cfg.GreedyCasks cleanly.
func ApplyStagedCaskWithGreedy(
	ctx context.Context,
	r runner.Runner,
	store *state.Store,
	brewPrefix, brewBin, appDir string,
	sc state.StagedCask,
	retentionDays int,
	greedyCasks string,
	ds *state.DaemonState,
	now time.Time,
) (applied bool, rolledBack bool, err error) {
	if now.IsZero() {
		now = time.Now()
	}
	if !isSafePathComponent(sc.Token) || !isSafePathComponent(sc.AppName) || !strings.HasSuffix(strings.ToLower(sc.AppName), ".app") {
		if ds != nil {
			delete(ds.StagedCasks, sc.Token)
		}
		return false, false, fmt.Errorf("invalid staged cask %q / %q", sc.Token, sc.AppName)
	}
	tm := &TxManager{
		Store:         store,
		Runner:        r,
		BrewPrefix:    brewPrefix,
		BrewBin:       brewBin,
		RetentionDays: retentionDays,
		DaemonState:   ds,
		GreedyCasks:   greedyCasks,
		Now:           func() time.Time { return now },
	}
	res := tm.UpgradeCask(ctx, CaskUpgradeReq{
		Token:                     sc.Token,
		AppName:                   sc.AppName,
		AppDir:                    appDir,
		OldVer:                    sc.OldVer,
		NewVer:                    sc.NewVer,
		RequireCoWBackup:          true,
		CheckOnDiskVersion:        true,
		CheckRunningBeforeUpgrade: true,
		EvictStaged:               true,
	})
	return res.Upgraded, res.RolledBack, res.Err
}

// BuildGreetingLine generates the opt-in 1-line shell greeting (<= 90 chars) for `macup status --greeting`.
// Returns ("", "") when spotless or when nothing changed since ds.LastGreetingHash.
func BuildGreetingLine(p *state.PendingStatus, rules *state.RuleSet, ds *state.DaemonState, now time.Time, plain bool, warning ...string) (line string, hash string) {
	warn := ""
	if len(warning) > 0 {
		warn = warning[0]
	}
	if p == nil || (p.CheckedAt.IsZero() && warn == "" && len(p.Alerts) == 0) {
		return "", ""
	}
	proj := triage.FromPending(p, rules, now)
	proj.ApplyQuarantine(ds)
	items, _ := ActionableFromProjection(proj)
	failed := proj.Breakdown().Failed
	var rolledBack []string
	if p.LastRollbackNote != "" {
		rolledBack = []string{p.LastRollbackNote}
	}
	autoN := len(p.AutoAppliedRecent)
	if len(items) == 0 && autoN == 0 && len(rolledBack) == 0 && warn == "" && len(p.Alerts) == 0 {
		return "", ""
	}

	hash = FingerprintActionable(items, rolledBack, failed)
	for _, a := range p.Alerts {
		hash += "|" + a.Line()
	}
	if autoN > 0 {
		hash += fmt.Sprintf("|auto:%d|%d", autoN, p.LastAutonomousAt.Unix())
	}
	if warn != "" {
		// Say it once per check, not once per new shell.
		hash += fmt.Sprintf("|%s|%d", warn, p.CheckedAt.Unix())
	}
	if ds != nil && hash != "" && hash == ds.LastGreetingHash {
		return "", hash
	}

	sep := " · "
	if plain {
		sep = " - "
	}
	// Something broken is the whole message: the repair command must not be cut off.
	for _, a := range p.Alerts {
		if !a.Critical {
			continue
		}
		line = "macup: " + a.Name + " needs attention" + sep + "run " + a.Fix
		if len([]rune(line)) > 90 {
			line = "macup: repair needed" + sep + "run " + a.Fix
		}
		return state.SanitizeSingleLine(line), hash
	}
	var parts []string
	var long []int // free-text parts, shortened first when the line is too long
	command := "run macup"
	if len(p.Alerts) > 0 {
		long = append(long, len(parts))
		parts = append(parts, "check "+p.Alerts[0].Name)
		command = "run macup status"
	}
	if len(rolledBack) > 0 {
		long = append(long, len(parts))
		parts = append(parts, "rollback: "+p.LastRollbackNote)
	}
	if autoN > 0 {
		parts = append(parts, fmt.Sprintf("auto-updated %d", autoN))
	}
	if len(failed) > 0 {
		long = append(long, len(parts))
		parts = append(parts, "failed: "+strings.Join(shortNames(failed), ", "))
	}
	if ready := len(items) - len(failed); ready > 0 {
		switch cached := min(p.PrefetchedCount, ready); {
		case cached > 0:
			parts = append(parts, fmt.Sprintf("%d ready (%d cached)", ready, cached))
		case ready == 1:
			parts = append(parts, "1 needs your call")
		default:
			parts = append(parts, fmt.Sprintf("%d need your call", ready))
		}
	}
	if warn != "" {
		if len(parts) == 0 && len(p.Alerts) == 0 {
			command = "run macup check"
		}
		long = append(long, len(parts))
		parts = append(parts, warn)
	}
	clean := func(text string) string {
		text = state.SanitizeSingleLine(text)
		if plain {
			text = toASCIIPlain(text)
		}
		return text
	}
	for i := range parts {
		parts[i] = clean(parts[i])
	}
	render := func() string {
		return "macup: " + strings.Join(parts, sep) + sep + command
	}
	// The count and the command are the point of the line, so notes give way.
	const limit, least = 90, 16
	for _, i := range long {
		over := len([]rune(render())) - limit
		if r := []rune(parts[i]); over > 0 && len(r) > least+3 {
			parts[i] = strings.TrimRight(string(r[:max(len(r)-over-3, least)]), " ") + "..."
		}
	}
	msg := render()
	if runes := []rune(msg); len(runes) > limit {
		msg = string(runes[:limit-3]) + "..."
	}
	return msg, hash
}

// shortNames drops the version and tap from "tap/name 1.2" labels.
func shortNames(labels []string) []string {
	out := make([]string, len(labels))
	for i, label := range labels {
		name, _, _ := strings.Cut(label, " ")
		out[i] = name[strings.LastIndexByte(name, '/')+1:]
	}
	return out
}

func toASCIIPlain(s string) string {
	return state.ToASCIIPlain(s)
}
