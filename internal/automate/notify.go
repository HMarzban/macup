package automate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const weeklyCooldown = 7 * 24 * time.Hour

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
	AutoAppliedCount int
	ActionableItems  []ActionableItem
	RolledBack       []string
	Failures         []string
}

// NotifyDecision is the pure, testable outcome of DecideNotification.
type NotifyDecision struct {
	Send     bool
	Title    string
	Subtitle string
	Body     string
	DeepLink string
	Hash     string
	Reason   string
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

// DecideNotification enforces policy tiers, quiet hours, weekly cooldowns,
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
	if InQuietHours(now, in.QuietStart, in.QuietEnd) {
		return NotifyDecision{Send: false, Reason: "quiet hours"}
	}

	criticalUpdateCount := 0
	for _, it := range in.ActionableItems {
		if it.Critical {
			criticalUpdateCount++
		}
	}
	hasCritical := len(in.RolledBack) > 0 || len(in.Failures) > 0 || criticalUpdateCount > 0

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
		isoYear, isoWeek := now.ISOWeek()
		hash = fmt.Sprintf("weekly-auto-%d-%04d-W%02d", in.AutoAppliedCount, isoYear, isoWeek)
	}
	if hash != "" && hash == in.LastHash && policy != "weekly" {
		return NotifyDecision{Send: false, Hash: hash, Reason: "duplicate fingerprint"}
	}

	title, subtitle, body, deepLink := formatNotificationCopy(policy, in, criticalUpdateCount)

	return NotifyDecision{
		Send:     true,
		Title:    title,
		Subtitle: subtitle,
		Body:     body,
		DeepLink: deepLink,
		Hash:     hash,
		Reason:   "send",
	}
}

func formatNotificationCopy(policy string, in NotifyInput, criticalUpdateCount int) (title, subtitle, body, deepLink string) {
	title = "macup"
	deepLink = "macup://report"

	if len(in.RolledBack) > 0 {
		title = "macup · Rollback Alert"
		deepLink = "macup://rollback"
		if len(in.RolledBack) == 1 {
			subtitle = fmt.Sprintf("Restored %s automatically", in.RolledBack[0])
		} else {
			subtitle = fmt.Sprintf("Restored %d packages automatically", len(in.RolledBack))
		}
		if len(in.Failures) > 0 {
			subtitle += fmt.Sprintf(" · %d failed", len(in.Failures))
		}
		body = "Health check failed and version was quarantined · Click to inspect"
		return title, subtitle, body, deepLink
	}

	showUpdates := len(in.ActionableItems) > 0 && (policy != "critical" || criticalUpdateCount > 0)
	hasFailures := len(in.Failures) > 0

	var subParts []string
	if in.AutoAppliedCount > 0 {
		if policy == "weekly" && !showUpdates && !hasFailures {
			subParts = append(subParts, fmt.Sprintf("Weekly summary · %d auto-updated", in.AutoAppliedCount))
		} else {
			subParts = append(subParts, fmt.Sprintf("%d auto-updated", in.AutoAppliedCount))
		}
	}

	if showUpdates {
		deepLink = "macup://attention"
		if policy == "critical" {
			subParts = append(subParts, fmt.Sprintf("%d critical %s ready", criticalUpdateCount, pluralWord(criticalUpdateCount, "update", "updates")))
		} else if in.AutoAppliedCount > 0 {
			subParts = append(subParts, fmt.Sprintf("%d ready for review", len(in.ActionableItems)))
		} else {
			subParts = append(subParts, fmt.Sprintf("%d %s ready for review", len(in.ActionableItems), pluralWord(len(in.ActionableItems), "update", "updates")))
		}
	}

	if hasFailures {
		deepLink = "macup://attention"
		if showUpdates {
			subParts = append(subParts, fmt.Sprintf("%d failed", len(in.Failures)))
		} else {
			subParts = append(subParts, fmt.Sprintf("%d %s failed", len(in.Failures), pluralWord(len(in.Failures), "step", "steps")))
		}
	}

	subtitle = strings.Join(subParts, " · ")
	if subtitle == "" {
		subtitle = "Updates ready"
	}

	switch {
	case hasFailures && showUpdates:
		failPrev := formatFailuresPreview(in.Failures)
		updPrev := formatActionablePreview(in.ActionableItems, policy == "critical", 2)
		var parts []string
		if failPrev != "" {
			parts = append(parts, failPrev)
		}
		if updPrev != "" {
			parts = append(parts, updPrev)
		}
		if len(parts) > 0 {
			body = strings.Join(parts, " · ") + " · Click to inspect"
		} else {
			body = "Click to inspect failures and pending updates"
		}
	case hasFailures:
		if failPrev := formatFailuresPreview(in.Failures); failPrev != "" {
			body = failPrev + " · Click to inspect"
		} else {
			body = "Click to inspect failed steps"
		}
	case showUpdates:
		if preview := formatActionablePreview(in.ActionableItems, policy == "critical", 3); preview != "" {
			body = preview + " · Click to review"
		} else {
			body = "Click to review pending updates"
		}
	default:
		body = "All packages up to date · Click to view report"
	}

	return title, subtitle, body, deepLink
}

func formatFailuresPreview(failures []string) string {
	var clean []string
	for _, f := range failures {
		if s := strings.TrimSpace(f); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	if len(clean) > 1 {
		return fmt.Sprintf("%s + %d more", clean[0], len(clean)-1)
	}
	return clean[0]
}

func formatActionablePreview(items []ActionableItem, criticalOnly bool, maxNames int) string {
	ordered := make([]ActionableItem, 0, len(items))
	for _, it := range items {
		if criticalOnly && !it.Critical {
			continue
		}
		ordered = append(ordered, it)
	}
	if len(ordered) == 0 {
		return ""
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Critical != ordered[j].Critical {
			return ordered[i].Critical
		}
		return strings.ToLower(ordered[i].Name) < strings.ToLower(ordered[j].Name)
	})
	seen := make(map[string]bool, len(ordered))
	names := make([]string, 0, maxNames)
	totalUnique := 0
	for _, it := range ordered {
		name := strings.TrimSpace(it.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		seen[key] = true
		totalUnique++
		if len(names) < maxNames {
			label := name
			if strings.Contains(strings.ToLower(it.Reason), "major") {
				label += " (major)"
			}
			names = append(names, label)
		}
	}
	if len(names) == 0 {
		return ""
	}
	out := strings.Join(names, ", ")
	if extra := totalUnique - len(names); extra > 0 {
		out += fmt.Sprintf(" + %d more", extra)
	}
	return out
}

func pluralWord(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func freshTimeoutIfExpired(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return context.WithTimeout(context.Background(), d)
	}
	return context.WithTimeout(ctx, d)
}

// SendRichNotification delivers a macOS Notification Center banner with the native
// macup.app icon, Title/Subtitle/Body hierarchy, and click-to-open macup:// deeplink.
// Falls back cleanly to safe osascript argv delivery when the helper bundle cannot run.
// Returns usedApp=true when delivered through macup.app and usedApp=false on fallback/no-op.
func SendRichNotification(ctx context.Context, r runner.Runner, n Notification, cfg NotifierConfig) (usedApp bool, err error) {
	if r == nil {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	title := sanitizeNotifyLine(n.Title)
	subtitle := sanitizeNotifyLine(n.Subtitle)
	body := sanitizeNotifyLine(n.Body)
	if body == "" {
		return false, nil
	}
	if title == "" {
		title = "macup"
	}
	deepLink := strings.TrimSpace(n.DeepLink)
	if _, _, ok := ParseDeepLink(deepLink); !ok {
		deepLink = "macup://report"
	}

	appDir := strings.TrimSpace(cfg.AppDir)
	stateDir := strings.TrimSpace(cfg.StateDir)
	if stateDir != "" && appDir != "" {
		buildCtx, buildCancel := context.WithTimeout(ctx, notifierBuildTimeout)
		appPath, _, ensureErr := EnsureNotifierApp(buildCtx, r, cfg)
		buildCancel()

		if ensureErr == nil && appPath != "" {
			cleanupStaleNotifyPayloads(appDir, notifyStalePayloadAge)
			_ = SaveNotifyAction(stateDir, NotifyAction{
				URL:       deepLink,
				Terminal:  cfg.Terminal,
				UpdatedAt: time.Now(),
			})
			if token, terr := generateNotifyToken(); terr == nil {
				payload := title + "\n" + subtitle + "\n" + body + "\n"
				if payloadPath, werr := writeNotifyPayload(appDir, token, []byte(payload)); werr == nil {
					delivCtx, delivCancel := freshTimeoutIfExpired(ctx, notifierDeliverTimeout)
					res := r.Run(delivCtx, runner.CmdSpec{
						Name:    "/usr/bin/open",
						Args:    []string{"-g", "-W", "-n", "--env", "MACUP_NOTIFY_TOKEN=" + token, "--", appPath},
						Timeout: notifierDeliverTimeout,
					})
					delivCancel()
					if res.ExitCode == 0 {
						return true, nil
					}
					if !res.TimedOut {
						_ = os.Remove(payloadPath)
					}
				}
			}
		}
	}

	fbCtx, fbCancel := freshTimeoutIfExpired(ctx, notifierFallbackTimeout)
	defer fbCancel()
	return false, sendOsascriptNotification(fbCtx, r, title, subtitle, body)
}

func sendOsascriptNotification(ctx context.Context, r runner.Runner, title, subtitle, body string) error {
	if r == nil || strings.TrimSpace(body) == "" {
		return nil
	}
	if _, err := r.LookPath("/usr/bin/osascript"); err != nil {
		return nil
	}
	title = sanitizeNotifyLine(title)
	subtitle = sanitizeNotifyLine(subtitle)
	body = sanitizeNotifyLine(body)
	if title == "" {
		title = "macup"
	}
	args := []string{
		"-e", "on run argv",
		"-e", `if (item 2 of argv) is "" then`,
		"-e", "display notification (item 3 of argv) with title (item 1 of argv)",
		"-e", "else",
		"-e", "display notification (item 3 of argv) with title (item 1 of argv) subtitle (item 2 of argv)",
		"-e", "end if",
		"-e", "end run",
		"--", title, subtitle, body,
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/bin/osascript",
		Args:    args,
		Timeout: notifierFallbackTimeout,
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
	secFormulaSet := make(map[string]bool)
	if p.Security != nil {
		for _, f := range p.Security.HighFormulae {
			secFormulaSet[strings.ToLower(f)] = true
		}
	}
	seenFormula := make(map[string]bool, len(p.OutdatedFormulae))

	appendBrew := func(kind, defaultReason string, names []string) {
		for _, name := range names {
			low := strings.ToLower(name)
			if kind == "formula" {
				seenFormula[low] = true
			}
			if rules != nil && rules.IsSnoozed(state.RuleKey(kind, name), "", now) {
				snoozedCount++
				continue
			}
			isSec := kind == "formula" && secFormulaSet[low]
			isMaj := majorSet[low]
			reason := defaultReason
			if isSec {
				reason = "HIGH/CRITICAL security fix"
			} else if isMaj {
				reason = "major bump"
			}
			items = append(items, ActionableItem{
				Kind:     kind,
				Name:     name,
				Reason:   reason,
				Critical: isSec || isMaj,
			})
		}
	}
	appendBrew("formula", "outdated formula", p.OutdatedFormulae)
	if p.Security != nil {
		for _, name := range p.Security.HighFormulae {
			if seenFormula[strings.ToLower(name)] {
				continue
			}
			if rules != nil && rules.IsSnoozed(state.RuleKey("formula", name), "", now) {
				snoozedCount++
				continue
			}
			items = append(items, ActionableItem{
				Kind:     "formula",
				Name:     name,
				Reason:   "HIGH/CRITICAL security fix",
				Critical: true,
			})
		}
	}
	appendBrew("cask", "outdated cask", p.OutdatedCasks)

	for i := 0; i < p.SparkleUpdates; i++ {
		items = append(items, ActionableItem{
			Kind:   "app",
			Reason: "unmanaged app update",
		})
	}
	hasMacOSKEV := p.Security != nil && len(p.Security.MacOSKEVs) > 0
	if p.MacOSUpdates > 0 {
		reason := "macOS update available"
		if hasMacOSKEV {
			reason = fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", len(p.Security.MacOSKEVs))
		} else if p.Security != nil && p.Security.MacOSCVECount > 0 {
			reason = fmt.Sprintf("macOS security update (%d CVEs)", p.Security.MacOSCVECount)
		}
		items = append(items, ActionableItem{
			Kind:     "macos",
			Name:     "macOS",
			Version:  strconv.Itoa(p.MacOSUpdates),
			Reason:   reason,
			Critical: true,
		})
	} else if hasMacOSKEV {
		if rules != nil && rules.IsSnoozed(state.RuleKey("macos", p.Security.MacOSLatest), p.Security.MacOSLatest, now) {
			snoozedCount++
		} else {
			items = append(items, ActionableItem{
				Kind:     "macos",
				Name:     "macOS",
				Version:  p.Security.MacOSLatest,
				Reason:   fmt.Sprintf("%d actively exploited macOS CVE(s) (KEV)", len(p.Security.MacOSKEVs)),
				Critical: true,
			})
		}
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
