package automate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const (
	interactiveNotifyMinSec = 15
	weeklyCooldown          = 7 * 24 * time.Hour
)

// ActionableItem represents one unsnoozed item that requires user attention.
type ActionableItem struct {
	Kind     string // formula | cask | app | macos | clt | deprecated
	Name     string
	Version  string
	Reason   string
	Critical bool // macOS updates, disabled/rollback alerts, major bumps
}

// NotifyInput supplies all signals needed to decide whether to emit a Notification Center alert.
type NotifyInput struct {
	Policy           string // actionable | critical | weekly | off
	QuietStart       string // 24h HH:MM
	QuietEnd         string // 24h HH:MM
	Now              time.Time
	LastHash         string
	LastNotifyAt     time.Time
	IsInteractive    bool
	RunDurationSec   int
	AutoAppliedCount int
	ActionableItems  []ActionableItem
	RolledBack       []string
	Failures         []string
}

// NotifyDecision is the pure, testable outcome of DecideNotification.
type NotifyDecision struct {
	Send   bool
	Title  string
	Body   string
	Hash   string
	Reason string
}

// InQuietHours reports whether now falls inside [startHHMM, endHHMM).
// Supports overnight wrap-around ranges such as "22:00" -> "08:00".
// When start == end or either value is invalid, quiet hours are disabled (returns false).
func InQuietHours(now time.Time, startHHMM, endHHMM string) bool {
	sMin, ok1 := parseMinutesOfDay(startHHMM)
	eMin, ok2 := parseMinutesOfDay(endHHMM)
	if !ok1 || !ok2 || sMin == eMin {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if sMin < eMin {
		return cur >= sMin && cur < eMin
	}
	// Overnight wrap (e.g. 22:00..08:00).
	return cur >= sMin || cur < eMin
}

func parseMinutesOfDay(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// FingerprintActionable computes a deterministic SHA-256 hex digest over sorted unsnoozed
// actionable items, rollbacks, and failures so unchanged pending sets never re-notify.
func FingerprintActionable(items []ActionableItem, rolledBack, failures []string) string {
	tokens := make([]string, 0, len(items)+len(rolledBack)+len(failures))
	for _, it := range items {
		tokens = append(tokens, strings.ToLower(strings.TrimSpace(it.Kind))+"|"+
			strings.ToLower(strings.TrimSpace(it.Name))+"|"+
			strings.TrimSpace(it.Version)+"|"+
			strings.ToLower(strings.TrimSpace(it.Reason)))
	}
	for _, rb := range rolledBack {
		tokens = append(tokens, "rollback|"+strings.ToLower(strings.TrimSpace(rb)))
	}
	for _, f := range failures {
		tokens = append(tokens, "failure|"+strings.ToLower(strings.TrimSpace(f)))
	}
	if len(tokens) == 0 {
		return ""
	}
	sort.Strings(tokens)
	sum := sha256.Sum256([]byte(strings.Join(tokens, "\n")))
	return hex.EncodeToString(sum[:])
}

// DecideNotification enforces policy tiers, quiet hours, fast interactive suppression,
// and SHA-256 deduplication over unsnoozed items.
func DecideNotification(in NotifyInput) NotifyDecision {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	policy := config.NormalizeNotifyPolicy(in.Policy)
	if policy == "off" {
		return NotifyDecision{Send: false, Reason: "policy off"}
	}
	if in.IsInteractive && in.RunDurationSec < interactiveNotifyMinSec {
		return NotifyDecision{Send: false, Reason: "interactive fast run"}
	}
	if !in.IsInteractive && InQuietHours(now, in.QuietStart, in.QuietEnd) {
		return NotifyDecision{Send: false, Reason: "quiet hours"}
	}

	hasCritical := len(in.RolledBack) > 0 || len(in.Failures) > 0
	criticalCount := len(in.RolledBack) + len(in.Failures)
	for _, it := range in.ActionableItems {
		if it.Critical {
			hasCritical = true
			criticalCount++
		}
	}

	switch policy {
	case "critical":
		if !hasCritical {
			return NotifyDecision{Send: false, Reason: "no critical items"}
		}
	case "weekly":
		if !in.LastNotifyAt.IsZero() && now.Sub(in.LastNotifyAt) < weeklyCooldown && len(in.RolledBack) == 0 {
			return NotifyDecision{Send: false, Reason: "weekly cooldown"}
		}
		if len(in.ActionableItems) == 0 && in.AutoAppliedCount == 0 && len(in.RolledBack) == 0 && len(in.Failures) == 0 {
			return NotifyDecision{Send: false, Reason: "nothing to report"}
		}
	default: // "actionable"
		if len(in.ActionableItems) == 0 && len(in.RolledBack) == 0 && len(in.Failures) == 0 {
			return NotifyDecision{Send: false, Reason: "no actionable items"}
		}
	}

	hash := FingerprintActionable(in.ActionableItems, in.RolledBack, in.Failures)
	if policy == "weekly" && hash == "" && in.AutoAppliedCount > 0 {
		hash = fmt.Sprintf("weekly-auto-%d-%s", in.AutoAppliedCount, now.Format("2006-W01"))
	}
	if !in.IsInteractive && hash != "" && hash == in.LastHash && policy != "weekly" {
		return NotifyDecision{Send: false, Hash: hash, Reason: "duplicate fingerprint"}
	}

	title := "macup Autopilot"
	if len(in.RolledBack) > 0 {
		title = "macup Rollback Alert"
	}

	var parts []string
	if len(in.RolledBack) > 0 {
		parts = append(parts, fmt.Sprintf("Rolled back %s", strings.Join(in.RolledBack, ", ")))
	}
	if in.AutoAppliedCount > 0 {
		parts = append(parts, fmt.Sprintf("Auto-updated %d", in.AutoAppliedCount))
	}
	if len(in.ActionableItems) > 0 {
		if policy == "critical" {
			parts = append(parts, fmt.Sprintf("%d critical need your call", criticalCount))
		} else {
			parts = append(parts, fmt.Sprintf("%d need your call", len(in.ActionableItems)))
		}
	} else if len(in.Failures) > 0 {
		parts = append(parts, fmt.Sprintf("%d failure(s)", len(in.Failures)))
	}
	body := strings.Join(parts, " - ")
	if body == "" {
		body = "Updates ready"
	}
	body += " (run macup)"

	return NotifyDecision{
		Send:   true,
		Title:  title,
		Body:   body,
		Hash:   hash,
		Reason: "send",
	}
}

// SendNotification delivers a macOS Notification Center banner synchronously (5s timeout)
// using safe argv passing so launchd never SIGKILLs a detached osascript child on daemon exit.
func SendNotification(ctx context.Context, r runner.Runner, title, body string) error {
	if r == nil || strings.TrimSpace(body) == "" {
		return nil
	}
	if _, err := r.LookPath("/usr/bin/osascript"); err != nil {
		if _, err2 := r.LookPath("osascript"); err2 != nil {
			return nil
		}
	}
	if strings.TrimSpace(title) == "" {
		title = "macup"
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name: "/usr/bin/osascript",
		Args: []string{
			"-e", "on run argv",
			"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
			"-e", "end run",
			"--", title, body,
		},
		Timeout: 5 * time.Second,
	})
	if res.ExitCode != 0 {
		return fmt.Errorf("osascript notification failed (exit %d)", res.ExitCode)
	}
	return nil
}

// FilterUnsnoozedActionable extracts unsnoozed actionable items from PendingStatus using rules.json.
// Shared across notifications, `macup status --prompt`, and `macup status --greeting` so all three
// agree on exact unsnoozed counts and SHA-256 fingerprints.
func FilterUnsnoozedActionable(p *state.PendingStatus, rules *state.RuleSet, now time.Time) (items []ActionableItem, snoozedCount int) {
	if p == nil {
		return nil, 0
	}
	majorSet := make(map[string]bool, len(p.MajorBumps))
	for _, m := range p.MajorBumps {
		majorSet[strings.ToLower(m)] = true
	}

	for _, f := range p.OutdatedFormulae {
		if rules != nil && rules.IsSnoozed(state.RuleKey("formula", f), "", now) {
			snoozedCount++
			continue
		}
		isMaj := majorSet[strings.ToLower(f)]
		reason := "outdated formula"
		if isMaj {
			reason = "major bump"
		}
		items = append(items, ActionableItem{
			Kind:     "formula",
			Name:     f,
			Reason:   reason,
			Critical: isMaj,
		})
	}
	for _, c := range p.OutdatedCasks {
		if rules != nil && rules.IsSnoozed(state.RuleKey("cask", c), "", now) {
			snoozedCount++
			continue
		}
		isMaj := majorSet[strings.ToLower(c)]
		reason := "outdated cask"
		if isMaj {
			reason = "major bump"
		}
		items = append(items, ActionableItem{
			Kind:     "cask",
			Name:     c,
			Reason:   reason,
			Critical: isMaj,
		})
	}
	for i := 0; i < p.SparkleUpdates; i++ {
		items = append(items, ActionableItem{
			Kind:   "app",
			Name:   fmt.Sprintf("app-%d", i+1),
			Reason: "unmanaged app update",
		})
	}
	if p.MacOSUpdates > 0 {
		items = append(items, ActionableItem{
			Kind:     "macos",
			Name:     "macOS",
			Version:  strconv.Itoa(p.MacOSUpdates),
			Reason:   "macOS update available",
			Critical: true,
		})
	}
	if p.CLTUpdates > 0 {
		items = append(items, ActionableItem{
			Kind:    "clt",
			Name:    "Command Line Tools",
			Version: strconv.Itoa(p.CLTUpdates),
			Reason:  "CLT update available",
		})
	}
	if p.DeprecatedCount > 0 {
		items = append(items, ActionableItem{
			Kind:    "deprecated",
			Name:    "homebrew",
			Version: strconv.Itoa(p.DeprecatedCount),
			Reason:  "deprecated package",
		})
	}
	return items, snoozedCount
}
