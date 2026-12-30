package automate

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// heldNoticeMaxAge stops an alert that cannot be delivered from being retried forever.
const heldNoticeMaxAge = 72 * time.Hour

// holdNotice keeps an alert that cannot be shown now.
func holdNotice(store *state.Store, now time.Time, rolledBack, failures []string) error {
	held, err := store.LoadHeldNotice()
	if err != nil || held == nil {
		held = &state.HeldNotice{Since: now}
	}
	held.RolledBack = appendNew(held.RolledBack, rolledBack)
	held.Failures = appendNew(held.Failures, failures)
	return store.SaveHeldNotice(held)
}

func appendNew(have, add []string) []string {
	for _, v := range add {
		if !slices.Contains(have, v) {
			have = append(have, v)
		}
	}
	return have
}

// flushHeldNotice shows a held alert once quiet hours are over. It runs on every
// tick, including the ones with no scan due.
func flushHeldNotice(ctx context.Context, deps TickDeps, cfg *config.Config, ds *state.DaemonState, rules *state.RuleSet, pending *state.PendingStatus, now time.Time) (sent bool) {
	held, err := deps.Store.LoadHeldNotice()
	if err != nil {
		_ = deps.Store.SaveHeldNotice(nil)
		return false
	}
	if held == nil || InQuietHours(now, cfg.Schedule.QuietStart, cfg.Schedule.QuietEnd) {
		return false
	}
	// Critical updates are read from the cache, so ones resolved overnight drop out.
	actionable, _ := ActionableFromProjection(triage.FromPending(pending, rules, now))
	nd := DecideNotification(NotifyInput{
		Policy:          cfg.Schedule.NotifyPolicy,
		QuietStart:      cfg.Schedule.QuietStart,
		QuietEnd:        cfg.Schedule.QuietEnd,
		Now:             now,
		LastHash:        ds.LastNotifyHash,
		LastNotifyAt:    ds.LastNotifyAt,
		ActionableItems: actionable,
		RolledBack:      held.RolledBack,
		Failures:        held.Failures,
	})
	if nd.Send {
		sent = sendTickNotification(ctx, deps, ds, nd, now)
		if !sent && now.Sub(held.Since) < heldNoticeMaxAge {
			return false
		}
	}
	if err := deps.Store.SaveHeldNotice(nil); err != nil && deps.Log != nil {
		_, _ = fmt.Fprintln(deps.Log, "macup daemon: cannot clear the held alert")
	}
	return sent
}
