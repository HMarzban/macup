package automate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const weeklyHygieneInterval = 7 * 24 * time.Hour

// ShouldRunScan evaluates the 15m launchd fast-tick against ScheduleConfig and DaemonState
// in pure Go (<1ms, 0 subprocesses) to decide whether a full discovery/apply pass is due.
func ShouldRunScan(now time.Time, sc config.ScheduleConfig, ds *state.DaemonState, force bool) (due bool, nextRun time.Time, reason string) {
	if now.IsZero() {
		now = time.Now()
	}
	mode := config.NormalizeScheduleMode(sc.Mode)
	if mode == "off" && !force {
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

	if sc.Hour >= 0 && sc.Hour <= 23 {
		min := sc.Minute
		if min < 0 || min > 59 {
			min = 0
		}
		todaySlot := time.Date(now.Year(), now.Month(), now.Day(), sc.Hour, min, 0, 0, now.Location())
		lastScan := time.Time{}
		if ds != nil {
			lastScan = ds.LastScanAt
		}
		if !now.Before(todaySlot) && lastScan.Before(todaySlot) {
			return true, todaySlot.Add(24 * time.Hour), "daily slot due"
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
		min := sc.Minute
		if min < 0 || min > 59 {
			min = 0
		}
		todaySlot := time.Date(now.Year(), now.Month(), now.Day(), sc.Hour, min, 0, 0, now.Location())
		lastScan := time.Time{}
		if ds != nil {
			lastScan = ds.LastScanAt
		}
		if now.Before(todaySlot) {
			next = todaySlot
		} else if lastScan.Before(todaySlot) {
			next = now
		} else {
			next = todaySlot.Add(24 * time.Hour)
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

// SyncStagedFromDeferred registers eligible pure-.app running casks from a scan into DaemonState.StagedCasks.
func SyncStagedFromDeferred(ds *state.DaemonState, deferred []state.DeferredCask, now time.Time) {
	if ds == nil {
		return
	}
	if ds.StagedCasks == nil {
		ds.StagedCasks = make(map[string]state.StagedCask)
	}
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
}

// UpdateStagedCasks evaluates app-quit hysteresis for all staged pure-.app casks.
// An app must remain continuously closed for `graceMin` minutes (default 5m), or be closed while
// `screenLocked == true`, before it becomes ready for silent APFS CoW apply.
func UpdateStagedCasks(now time.Time, ds *state.DaemonState, runningApps map[string]bool, graceMin int, screenLocked bool) []state.StagedCask {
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
		appKey := strings.ToLower(sc.AppName)
		if !strings.HasSuffix(appKey, ".app") {
			appKey += ".app"
		}
		if runningApps[appKey] {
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
	if now.IsZero() {
		now = time.Now()
	}
	if !isSafePathComponent(sc.Token) || !isSafePathComponent(sc.AppName) || !strings.HasSuffix(strings.ToLower(sc.AppName), ".app") {
		if ds != nil {
			delete(ds.StagedCasks, sc.Token)
		}
		return false, false, fmt.Errorf("invalid staged cask %q / %q", sc.Token, sc.AppName)
	}
	if ds != nil && ds.IsQuarantined(state.RuleKey("cask", sc.Token), sc.NewVer) {
		delete(ds.StagedCasks, sc.Token)
		return false, false, fmt.Errorf("cask %s %s is quarantined", sc.Token, sc.NewVer)
	}
	var appPath string
	if appDir == "" {
		appDir, appPath = ResolveInstalledCaskPath(brewPrefix, sc.Token, sc.AppName, "")
	} else {
		appPath = filepath.Join(appDir, sc.AppName)
	}
	if store == nil {
		return false, false, fmt.Errorf("state store is required")
	}
	// Check APFS CoW eligibility BEFORE containment/codesign/ps subprocesses; structurally
	// ineligible, missing, or symlinked apps are evicted cleanly without quarantine strikes
	// or 15-minute wake loops.
	if ok, reason := IsCaskSafeForCoWBackup(appPath, store.RollbacksDir()); !ok {
		if ds != nil {
			delete(ds.StagedCasks, sc.Token)
		}
		return false, false, fmt.Errorf("cask %s %w: %s", sc.Token, ErrCoWUnavailable, reason)
	}
	if !isPathInsideDir(appPath, appDir) {
		if ds != nil {
			delete(ds.StagedCasks, sc.Token)
		}
		return false, false, fmt.Errorf("staged app path %q escapes %q", sc.AppName, appDir)
	}
	// Prevent silent downgrade if the app's own updater already updated the bundle on disk.
	if dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion"); ok {
		if state.IsOnDiskAtOrNewer(plist.String(dict, "CFBundleShortVersionString"), plist.String(dict, "CFBundleVersion"), sc.NewVer) {
			if ds != nil {
				delete(ds.StagedCasks, sc.Token)
			}
			return false, false, fmt.Errorf("cask %s already at %s on disk (>= %s); skipping to avoid downgrade", sc.Token, plist.String(dict, "CFBundleShortVersionString"), sc.NewVer)
		}
	}
	// Re-verify the app was not reopened mid-tick before replacing its bundle (closes TOCTOU window).
	if r != nil {
		ps := r.Run(ctx, runner.CmdSpec{Name: "/bin/ps", Args: []string{"-axo", "comm="}, Timeout: 3 * time.Second})
		if ps.ExitCode == 0 && ParseRunningAppNames(ps.Output)[strings.ToLower(sc.AppName)] {
			if ds != nil {
				if cur, ok := ds.StagedCasks[sc.Token]; ok {
					cur.ClosedSince = time.Time{}
					ds.StagedCasks[sc.Token] = cur
				}
			}
			return false, false, fmt.Errorf("cask %s reopened before apply — deferred", sc.Token)
		}
	}
	beforeSig := InspectAppSignature(ctx, r, appPath)

	rbRec, berr := BackupCaskCoW(ctx, r, store, brewPrefix, sc.Token, appPath, sc.OldVer, sc.NewVer, retentionDays, now)
	if berr != nil {
		if ds != nil {
			// Evict immediately so a failed post-preflight snapshot never loops on 15m fast ticks;
			// skip strikes on structural clonefile refusal, keep bounded strikes for other I/O errors.
			delete(ds.StagedCasks, sc.Token)
			if !errors.Is(berr, ErrCoWUnavailable) {
				ds.RecordStrike(state.RuleKey("cask", sc.Token), sc.NewVer, berr.Error(), false, now)
			}
		}
		return false, false, berr
	}
	if rbRec != nil {
		rbRec.TeamIDBefore = beforeSig.TeamID
		rbRec.BundleIDBefore = beforeSig.BundleID
	}

	res := r.Run(ctx, runner.CmdSpec{
		Name:    brewBin,
		Args:    []string{"upgrade", "--cask", "--greedy-auto-updates", "--", sc.Token},
		Env:     []string{"SUDO_ASKPASS=/usr/bin/false", "HOMEBREW_NO_INSTALL_CLEANUP=1"},
		Timeout: 180 * time.Second,
	})
	if res.ExitCode != 0 {
		failMsg := firstLineShort(res.Output)
		// If brew partially broke the app bundle, restore immediately from CoW backup.
		v := VerifyCaskWithIdentity(ctx, r, appPath, beforeSig)
		if v.HardFailure {
			rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
			rbErr := RollbackCask(rbCtx, r, store, brewPrefix, appDir, rbRec, true)
			rbCancel()
			if rbRec != nil {
				rbRec.TeamIDAfter = v.AfterSig.TeamID
				rbRec.BundleIDAfter = v.AfterSig.BundleID
				if rbErr != nil {
					rbRec.Status = "failed"
					rbRec.Error = v.FailureReason + "; rollback failed: " + rbErr.Error()
				} else {
					rbRec.Error = v.FailureReason
				}
				_ = store.SaveRollback(rbRec)
			}
			if ds != nil {
				ds.RecordStrike(state.RuleKey("cask", sc.Token), sc.NewVer, v.FailureReason, true, now)
				delete(ds.StagedCasks, sc.Token)
			}
			if rbErr != nil {
				return false, false, fmt.Errorf("cask %s upgrade failed (%s) and rollback failed (%v) — manual restore required", sc.Token, failMsg, rbErr)
			}
			return false, true, fmt.Errorf("cask %s upgrade failed and rolled back: %s", sc.Token, failMsg)
		}
		var qEntry state.QuarantineEntry
		if ds != nil {
			qEntry = ds.RecordStrike(state.RuleKey("cask", sc.Token), sc.NewVer, failMsg, false, now)
		}
		// Clean failure without app corruption: remove unused backup & prune staged entry on quarantine.
		if rbRec != nil {
			if rbRec.BackupPath != "" && isPathInsideDir(rbRec.BackupPath, store.RollbacksDir()) {
				_ = os.RemoveAll(rbRec.BackupPath)
			}
			_ = os.Remove(store.RollbackPath(rbRec.ID))
		}
		if ds != nil && qEntry.Quarantined {
			delete(ds.StagedCasks, sc.Token)
		}
		return false, false, fmt.Errorf("cask %s upgrade failed: %s", sc.Token, failMsg)
	}

	v := VerifyCaskWithIdentity(ctx, r, appPath, beforeSig)
	if v.HardFailure {
		rbCtx, rbCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
		rbErr := RollbackCask(rbCtx, r, store, brewPrefix, appDir, rbRec, true)
		rbCancel()
		if rbRec != nil {
			rbRec.TeamIDAfter = v.AfterSig.TeamID
			rbRec.BundleIDAfter = v.AfterSig.BundleID
			if rbErr != nil {
				rbRec.Status = "failed"
				rbRec.Error = v.FailureReason + "; rollback failed: " + rbErr.Error()
			} else {
				rbRec.Error = v.FailureReason
			}
			_ = store.SaveRollback(rbRec)
		}
		if ds != nil {
			ds.RecordStrike(state.RuleKey("cask", sc.Token), sc.NewVer, v.FailureReason, true, now)
			delete(ds.StagedCasks, sc.Token)
		}
		if rbErr != nil {
			return false, false, fmt.Errorf("cask %s failed health gate (%s) and rollback failed (%v) — manual restore required", sc.Token, v.FailureReason, rbErr)
		}
		return false, true, fmt.Errorf("cask %s failed health gate and rolled back: %s", sc.Token, v.FailureReason)
	}

	_ = MarkRollbackActive(store, rbRec)
	RefreshLaunchServices(ctx, r, appPath)
	if ds != nil {
		delete(ds.StagedCasks, sc.Token)
		ds.ClearQuarantine(state.RuleKey("cask", sc.Token))
	}
	_ = store.InvalidatePlan()
	return true, false, nil
}

// BuildGreetingLine generates the opt-in 1-line shell greeting (<= 90 chars) for `macup status --greeting`.
// Returns ("", "") when spotless or when nothing changed since ds.LastGreetingHash.
func BuildGreetingLine(p *state.PendingStatus, rules *state.RuleSet, ds *state.DaemonState, now time.Time, plain bool) (line string, hash string) {
	if p == nil || p.CheckedAt.IsZero() {
		return "", ""
	}
	items, _ := FilterUnsnoozedActionable(p, rules, now)
	var rolledBack []string
	if p.LastRollbackNote != "" {
		rolledBack = []string{p.LastRollbackNote}
	}
	autoN := len(p.AutoAppliedRecent)
	if len(items) == 0 && autoN == 0 && len(rolledBack) == 0 {
		return "", ""
	}

	hash = FingerprintActionable(items, rolledBack, nil)
	if autoN > 0 {
		hash += fmt.Sprintf("|auto:%d|%d", autoN, p.LastAutonomousAt.Unix())
	}
	if ds != nil && hash != "" && hash == ds.LastGreetingHash {
		return "", hash
	}

	sep := " · "
	if plain {
		sep = " - "
	}
	var parts []string
	if len(rolledBack) > 0 {
		parts = append(parts, "rollback: "+p.LastRollbackNote)
	}
	if autoN > 0 {
		parts = append(parts, fmt.Sprintf("auto-updated %d", autoN))
	}
	if len(items) > 0 {
		if p.PrefetchedCount > 0 {
			parts = append(parts, fmt.Sprintf("%d ready (%d cached)", len(items), p.PrefetchedCount))
		} else {
			parts = append(parts, fmt.Sprintf("%d need your call", len(items)))
		}
	}
	msg := state.SanitizeSingleLine("macup: " + strings.Join(parts, sep) + sep + "run macup")
	if plain {
		msg = toASCIIPlain(msg)
	}
	if runes := []rune(msg); len(runes) > 90 {
		msg = string(runes[:87]) + "..."
	}
	return msg, hash
}

func toASCIIPlain(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r >= 0x20 && r <= 0x7e {
			b.WriteRune(r)
		} else if r == '\t' || r == '\n' || r == '\r' {
			b.WriteByte(' ')
		}
	}
	return b.String()
}
