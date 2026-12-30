package automate

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// heldNoticeMaxAge stops an alert that cannot be delivered from being retried forever.
const heldNoticeMaxAge = 72 * time.Hour

// holdNotice keeps an alert that cannot be shown now.
func holdNotice(store *state.Store, now time.Time, rolledBack, failures []string) error {
	return updateNotice(store, func(n *state.HeldNotice) {
		if n.Since.IsZero() {
			n.Since = now
		}
		n.RolledBack = appendNew(n.RolledBack, rolledBack)
		n.Failures = appendNew(n.Failures, failures)
	})
}

// noteApplied remembers staged app updates for the daily summary. announced
// means an alert sent this tick already mentioned them.
func noteApplied(store *state.Store, now time.Time, applied []state.Change, announced bool) error {
	return updateNotice(store, func(n *state.HeldNotice) {
		if announced {
			n.Applied, n.SummaryAt = nil, now
			return
		}
		for _, c := range applied {
			n.Applied = appendNew(n.Applied, []string{c.Name + " " + c.New})
		}
	})
}

// updateNotice edits the notice under the daemon's run lock. An unreadable file
// holds only undelivered banners, so it is started afresh.
func updateNotice(store *state.Store, edit func(*state.HeldNotice)) error {
	n, err := store.LoadHeldNotice()
	if err != nil || n == nil {
		n = &state.HeldNotice{}
	}
	edit(n)
	return store.SaveHeldNotice(n)
}

func appendNew(have, add []string) []string {
	for _, v := range add {
		if !slices.Contains(have, v) {
			have = append(have, v)
		}
	}
	return have
}

// flushNotices shows what is waiting once quiet hours are over. It runs on every
// tick, including the ones with no scan due. summary is false while the tick
// may still install more.
func flushNotices(ctx context.Context, deps TickDeps, cfg *config.Config, ds *state.DaemonState, rules *state.RuleSet, pending *state.PendingStatus, now time.Time, summary bool) (sent bool) {
	n, err := deps.Store.LoadHeldNotice()
	if err != nil || n == nil || InQuietHours(now, cfg.Schedule.QuietStart, cfg.Schedule.QuietEnd) {
		return false
	}
	changed := false
	if !n.Since.IsZero() {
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
			RolledBack:      n.RolledBack,
			Failures:        n.Failures,
		})
		if nd.Send {
			sent = sendTickNotification(ctx, deps, ds, nd, now)
		}
		if !nd.Send || sent || now.Sub(n.Since) >= heldNoticeMaxAge {
			n.Since, n.RolledBack, n.Failures = time.Time{}, nil, nil
			changed = true
		}
	}
	if summary && len(n.Applied) > 0 {
		every := 24 * time.Hour
		switch config.NormalizeNotifyPolicy(cfg.Schedule.NotifyPolicy) {
		case "off", "critical":
			n.Applied, changed = nil, true
		case "weekly":
			every = 7 * 24 * time.Hour
		}
		if len(n.Applied) > 0 && (n.SummaryAt.IsZero() || now.Sub(n.SummaryAt) >= every) {
			if deliverNotification(ctx, deps, appliedSummary(n.Applied)) {
				n.Applied, n.SummaryAt = nil, now
				changed, sent = true, true
			}
		}
	}
	if changed {
		if err := deps.Store.SaveHeldNotice(n); err != nil && deps.Log != nil {
			_, _ = fmt.Fprintln(deps.Log, "macup daemon: cannot update the held alert")
		}
	}
	return sent
}

func appliedSummary(applied []string) NotifyDecision {
	body := strings.Join(applied[:min(len(applied), 3)], ", ")
	if more := len(applied) - 3; more > 0 {
		body += fmt.Sprintf(" + %d more", more)
	}
	return NotifyDecision{
		Title:    "macup · Apps updated",
		Subtitle: fmt.Sprintf("%d %s updated in the background", len(applied), pluralWord(len(applied), "app", "apps")),
		Body:     body,
		DeepLink: "macup://report",
	}
}
