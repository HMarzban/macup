package ui

import (
	"fmt"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

// AttentionAction describes one user-facing action available (or explicitly blocked)
// for a selected AttentionItem across all 5 Attention UI sites:
// 1. Enter/Space primary dispatch
// 2. Single-key dispatch (handleAttentionKey)
// 3. Narrow accordion inline key hints
// 4. Wide right-pane Quick Actions
// 5. Bottom bar footer hints
type AttentionAction struct {
	Key         string // "b", "f", "m", "u", "a", "r", "o", "n", "z", "t", "p", "y", "l"
	FooterLabel string // concise footer / narrow hint label
	DetailLabel string // descriptive wide right-pane label
	Primary     bool   // true for the single Enter/Space default action
	DisabledMsg string // non-empty => hidden from UI hints/Enter; direct key press shows this toast
}

// AttentionPlan is the ordered list of evaluated actions for one AttentionItem.
type AttentionPlan []AttentionAction

// Primary returns the single primary action (invoked by Enter/Space), if any.
func (p AttentionPlan) Primary() (AttentionAction, bool) {
	for _, a := range p {
		if a.Primary && a.DisabledMsg == "" {
			return a, true
		}
	}
	return AttentionAction{}, false
}

// Find returns the action matching key (whether enabled or explicitly disabled).
func (p AttentionPlan) Find(key string) (AttentionAction, bool) {
	for _, a := range p {
		if a.Key == key {
			return a, true
		}
	}
	return AttentionAction{}, false
}

// Enabled returns only actions currently runnable (DisabledMsg == "").
func (p AttentionPlan) Enabled() []AttentionAction {
	out := make([]AttentionAction, 0, len(p))
	for _, a := range p {
		if a.DisabledMsg == "" {
			out = append(out, a)
		}
	}
	return out
}

// AttentionPlanContext supplies live host capabilities to PlanAttentionActions.
type AttentionPlanContext struct {
	CanRetry     bool
	HasRollbacks bool
	CanOpenNotes bool
	DryRun       bool
	RetryVerb    string // "retry" or "re-check"
}

func isPinOrPolicyKind(it AttentionItem) bool {
	if it.Kind == AttnMacOS || it.AdvisoryOnly {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(it.PackageKind)) {
	case "formula", "cask", "app":
		return true
	case "":
		return it.Kind == AttnDeferred || it.Kind == AttnSparkle || (it.Kind == AttnSecurity && it.PackageName != "")
	default:
		return false
	}
}

func (it AttentionItem) upgradeLabel() string {
	pkg := fallbackStr(it.PackageName, it.HomebrewCask)
	if it.PackageKind == "formula" {
		return fmt.Sprintf("Upgrade formula '%s' now", pkg)
	}
	cask := "cask"
	if it.Cached {
		cask = "cached cask"
	}
	if it.AppName != "" {
		return fmt.Sprintf("Quit %s, upgrade %s '%s' & reopen", it.AppName, cask, pkg)
	}
	return fmt.Sprintf("Upgrade %s '%s' now", cask, pkg)
}

// PlanAttentionActions computes the single source-of-truth action plan for one AttentionItem,
// enforcing all safety blocks (BundleIDMismatch, MinMacOS, MDMManaged, AdvisoryOnly/macos/clt)
// consistently across Enter, key dispatch, narrow accordion, wide Quick Actions, and footer.
func PlanAttentionActions(it AttentionItem, ctx AttentionPlanContext) AttentionPlan {
	var plan AttentionPlan
	hasPrimary := false
	seen := make(map[string]bool)
	retryVerb := ctx.RetryVerb
	if retryVerb == "" {
		retryVerb = "retry"
		if ctx.DryRun {
			retryVerb = "re-check"
		}
	}

	add := func(a AttentionAction) {
		if seen[a.Key] {
			return
		}
		seen[a.Key] = true
		if a.DisabledMsg == "" && a.Primary {
			if hasPrimary {
				a.Primary = false
			} else {
				hasPrimary = true
			}
		} else {
			a.Primary = false
		}
		plan = append(plan, a)
	}

	// Denied keys stay out of all hints but explain the restriction on press.
	reason := it.upgradeRestriction()
	if it.Pinned {
		reason = "formula is pinned"
		add(AttentionAction{Key: "p", DisabledMsg: "This formula is already pinned"})
	}
	if reason != "" {
		add(AttentionAction{Key: "u", DisabledMsg: "Upgrade blocked — " + reason})
		add(AttentionAction{Key: "m", DisabledMsg: "Migration blocked — " + reason})
		add(AttentionAction{Key: "t", DisabledMsg: "Auto-policy disabled — " + reason})
	}
	if it.MDMManaged {
		add(AttentionAction{Key: "p", DisabledMsg: "Managed by MDM/IT — already excluded from upgrades"})
	}
	if it.AdvisoryOnly || it.Kind == AttnMacOS ||
		strings.EqualFold(it.PackageKind, "macos") || strings.EqualFold(it.PackageKind, "clt") {
		add(AttentionAction{Key: "p", DisabledMsg: "Pin is only available for Homebrew formulae, casks, and apps"})
		add(AttentionAction{Key: "t", DisabledMsg: "Auto-policy is only available for Homebrew formulae, casks, and apps"})
	}

	// 1. Rollback inspector [b] (Primary on TeamID mismatch or non-deferred auto-rolled-back items).
	if it.AutoRolledBack && ctx.HasRollbacks && !it.Resolved {
		isPri := it.TeamIDMismatch || (it.Kind != AttnDeferred && it.Kind != AttnSparkle && it.Kind != AttnMacOS)
		add(AttentionAction{
			Key:         "b",
			FooterLabel: "rollback",
			DetailLabel: "Inspect rollback snapshot",
			Primary:     isPri,
		})
	}

	// 2. BundleIDMismatch primary unlink copy [y].
	if it.Kind == AttnDeferred && it.BundleIDMismatch && !it.Resolved && len(it.FixCommands) > 0 {
		add(AttentionAction{
			Key:         "y",
			FooterLabel: "copy unlink",
			DetailLabel: "Copy unlink command",
			Primary:     true,
		})
	}

	// 3. Deprecated replacement migration [m].
	if it.Kind == AttnDeferred && it.Replacement != "" && it.canDirectUpgrade() {
		add(AttentionAction{
			Key:         "m",
			FooterLabel: "migrate",
			DetailLabel: fmt.Sprintf("Migrate to '%s' safely", it.Replacement),
			Primary:     true,
		})
	}

	// 4. Direct package upgrade [u].
	if it.canDirectUpgrade() {
		add(AttentionAction{
			Key:         "u",
			FooterLabel: "upgrade",
			DetailLabel: it.upgradeLabel(),
			Primary:     !hasPrimary && it.Replacement == "",
		})
	}

	// 5. Unmanaged Sparkle app adopt via Homebrew Cask [a].
	if it.Kind == AttnSparkle && it.HomebrewCask != "" && !it.Resolved && reason == "" {
		add(AttentionAction{
			Key:         "a",
			FooterLabel: "adopt",
			DetailLabel: "Adopt / upgrade via Homebrew Cask",
			Primary:     true,
		})
	}

	// 5b. Quick-Fix [f]: Unpin blocking/pinned Homebrew formulae or clear quarantine.
	if !it.Resolved {
		switch {
		case len(it.UnpinTargets) > 0:
			lbl := formatUnpinLabel(it.UnpinTargets)
			add(AttentionAction{
				Key:         "f",
				FooterLabel: "unpin",
				DetailLabel: "Unpin " + lbl,
				Primary:     !hasPrimary,
			})
		case it.Pinned && it.PackageName != "" && isPinOrPolicyKind(it):
			add(AttentionAction{
				Key:         "f",
				FooterLabel: "unpin",
				DetailLabel: fmt.Sprintf("Unpin '%s'", it.PackageName),
				Primary:     !hasPrimary,
			})
		case it.Quarantined && it.upgradeRestriction() == "":
			add(AttentionAction{
				Key:         "f",
				FooterLabel: "unquarantine",
				DetailLabel: "Clear quarantine",
				Primary:     false,
			})
		}
	}

	// 6. Step retry / trust-transfer retry [r].
	if !it.Resolved && it.StepID != "" && ctx.CanRetry && (it.Kind == AttnFail || it.Kind == AttnWarn) {
		fLbl := retryVerb
		dLbl := fmt.Sprintf("Retry step '%s' now", it.StepID)
		if ctx.DryRun {
			dLbl = fmt.Sprintf("Re-check step '%s' (dry-run)", it.StepID)
		} else if it.TeamIDMismatch {
			fLbl = "trust & retry"
			dLbl = fmt.Sprintf("Trust vendor transfer & retry '%s'", it.StepID)
		}
		add(AttentionAction{
			Key:         "r",
			FooterLabel: fLbl,
			DetailLabel: dLbl,
			Primary:     !hasPrimary && !it.TeamIDMismatch,
		})
	}

	// 7. External open [o]: macOS Software Update / Apple advisory / CVE advisory / Sparkle download.
	switch {
	case it.Kind == AttnMacOS:
		if it.AdvisoryOnly && it.AdvisoryURL != "" {
			add(AttentionAction{
				Key:         "o",
				FooterLabel: "advisory",
				DetailLabel: "Open Apple security advisory",
				Primary:     !it.Resolved,
			})
		} else {
			add(AttentionAction{
				Key:         "o",
				FooterLabel: "Software Update",
				DetailLabel: "Open macOS Software Update",
				Primary:     !it.Resolved,
			})
		}
	case (it.Kind == AttnDeferred || it.Kind == AttnSecurity) && it.AdvisoryURL != "":
		add(AttentionAction{
			Key:         "o",
			FooterLabel: "advisory",
			DetailLabel: "Open security advisory",
			Primary:     false,
		})
	case it.Kind == AttnSparkle && it.DownloadURL != "":
		add(AttentionAction{
			Key:         "o",
			FooterLabel: "download",
			DetailLabel: "Open release download",
			Primary:     !it.Resolved && it.HomebrewCask == "",
		})
	}

	// 8. On-demand Release Notes [n].
	if ctx.CanOpenNotes {
		add(AttentionAction{
			Key:         "n",
			FooterLabel: "notes",
			DetailLabel: "View release notes",
			Primary:     false,
		})
	}

	// 9. Smart Rules: Snooze [z], Auto-policy [t], Pin [p].
	if it.RuleKey != "" {
		zFoot, zDet := "snooze", "Snooze"
		if it.Snoozed {
			zFoot, zDet = "unsnooze", "Unsnooze"
		}
		add(AttentionAction{
			Key:         "z",
			FooterLabel: zFoot,
			DetailLabel: zDet,
		})
		if isPinOrPolicyKind(it) {
			if !seen["t"] {
				add(AttentionAction{
					Key:         "t",
					FooterLabel: "policy",
					DetailLabel: "Policy",
				})
			}
			if !seen["p"] {
				add(AttentionAction{
					Key:         "p",
					FooterLabel: "pin",
					DetailLabel: "Pin",
				})
			}
		}
	}

	// 10. Copy fix command [y].
	if len(it.FixCommands) > 0 && !seen["y"] {
		add(AttentionAction{
			Key:         "y",
			FooterLabel: "copy cmd",
			DetailLabel: "Copy fix command",
		})
	}

	// 11. Step logs [l] (Primary when resolved or no other primary action exists).
	if it.StepID != "" {
		add(AttentionAction{
			Key:         "l",
			FooterLabel: "logs",
			DetailLabel: "Logs",
			Primary:     it.Resolved || !hasPrimary,
		})
	}

	return plan
}

func formatUnpinLabel(targets []string) string {
	if len(targets) <= 2 {
		return strings.Join(targets, ", ")
	}
	return fmt.Sprintf("%s, %s +%d", targets[0], targets[1], len(targets)-2)
}

func (m ReportModel) planForAttentionItem(it AttentionItem) AttentionPlan {
	if !it.Quarantined {
		it.Quarantined = it.isQuarantinedWith(m.quarantineState())
	}
	return PlanAttentionActions(it, AttentionPlanContext{
		CanRetry:     m.actions.BuildRetryExec != nil || m.actions.StartTask != nil,
		HasRollbacks: m.actions.LoadRollbacks != nil,
		CanOpenNotes: m.canOpenReleaseNotes(),
		DryRun:       m.isDryRun(),
		RetryVerb:    m.retryVerb(),
	})
}

func (m *ReportModel) triggerAttentionQuickFix(it AttentionItem) tea.Cmd {
	var unpin []string
	if len(it.UnpinTargets) > 0 {
		unpin = append([]string(nil), it.UnpinTargets...)
	} else if it.Pinned && it.PackageName != "" && isPinOrPolicyKind(it) {
		unpin = []string{it.PackageName}
	}
	if len(unpin) > 0 {
		for _, tok := range unpin {
			if !state.IsValidBrewToken(tok) {
				return m.setToast("Refused invalid Homebrew token in unpin request", true)
			}
		}
		var stepIDs []string
		if it.StepID != "" {
			stepIDs = []string{it.StepID}
		}
		m.confirm = confirmState{
			kind:         confirmUnpin,
			unpinTargets: unpin,
			stepIDs:      stepIDs,
			cmdPreview:   "brew unpin -- " + strings.Join(unpin, " "),
			authBadge:    "No sudo",
			prompt:       fmt.Sprintf("Unpin %s?  [y] unpin now  [n/Esc] cancel", strings.Join(unpin, ", ")),
		}
		return nil
	}
	if !it.Quarantined {
		it.Quarantined = it.isQuarantinedWith(m.quarantineState())
	}
	if it.Quarantined && it.upgradeRestriction() == "" {
		if m.actions.ClearQuarantine == nil {
			return m.setToast("Clear quarantine unavailable in this mode", true)
		}
		pkg := fallbackStr(it.PackageName, it.HomebrewCask)
		qKey := it.RuleKey
		if qKey == "" && pkg != "" {
			qKey = state.RuleKey(fallbackStr(it.PackageKind, "cask"), pkg)
		}
		if err := m.actions.ClearQuarantine(qKey); err != nil {
			return m.setToast("Clear quarantine failed: "+err.Error(), true)
		}
		if m.actions.LoadRollbacks != nil {
			m.rollbackList, m.rollbackQuar = m.actions.LoadRollbacks()
		}
		if m.autopilotSnap != nil {
			var kept []state.QuarantineEntry
			for _, q := range m.autopilotSnap.Quarantined {
				if !strings.EqualFold(q.Key, qKey) {
					kept = append(kept, q)
				}
			}
			m.autopilotSnap.Quarantined = kept
		}
		for i := range m.digest.AttentionItems {
			if strings.EqualFold(m.digest.AttentionItems[i].RuleKey, qKey) {
				m.digest.AttentionItems[i].Quarantined = false
			}
		}
		return m.setToast("✔ Cleared quarantine for "+fallbackStr(pkg, qKey), false)
	}
	return nil
}
