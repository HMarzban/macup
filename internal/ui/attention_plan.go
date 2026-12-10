package ui

import (
	"fmt"
	"strings"
)

// AttentionAction describes one user-facing action available (or explicitly blocked)
// for a selected AttentionItem across all 5 Attention UI sites:
// 1. Enter/Space primary dispatch
// 2. Single-key dispatch (handleAttentionKey)
// 3. Narrow accordion inline key hints
// 4. Wide right-pane Quick Actions
// 5. Bottom bar footer hints
type AttentionAction struct {
	Key         string // "b", "m", "u", "a", "r", "o", "n", "z", "t", "p", "y", "l"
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
	CanRetry        bool
	HasRollbacks    bool
	CanOpenNotes    bool
	DryRun          bool
	RetryVerb       string // "retry" or "re-check"
	DirectUpgradeOK bool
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

	// Explicit security/policy denials (hidden from UI hints/Enter; key press gives clear feedback).
	if it.BundleIDMismatch && !it.Resolved {
		add(AttentionAction{Key: "u", DisabledMsg: "Upgrade blocked — on-disk app Bundle ID does not match this cask"})
		add(AttentionAction{Key: "m", DisabledMsg: "Migration blocked — on-disk app Bundle ID does not match this cask"})
		add(AttentionAction{Key: "t", DisabledMsg: "Auto-policy disabled — resolve Bundle ID mismatch first"})
	}
	if it.MinMacOS != "" && !it.Resolved {
		add(AttentionAction{Key: "u", DisabledMsg: "Upgrade blocked — requires " + it.MinMacOS})
		add(AttentionAction{Key: "m", DisabledMsg: "Migration blocked — requires " + it.MinMacOS})
		add(AttentionAction{Key: "t", DisabledMsg: "Auto-policy disabled — requires " + it.MinMacOS})
	}
	if it.MDMManaged {
		add(AttentionAction{Key: "u", DisabledMsg: "Managed by MDM/IT — upgrade disabled"})
		add(AttentionAction{Key: "m", DisabledMsg: "Managed by MDM/IT — migration disabled"})
		add(AttentionAction{Key: "t", DisabledMsg: "Managed by MDM/IT — auto-policy disabled"})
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
	if it.Kind == AttnDeferred && it.Replacement != "" && !it.MDMManaged && !it.BundleIDMismatch && it.MinMacOS == "" && !it.Resolved {
		add(AttentionAction{
			Key:         "m",
			FooterLabel: "migrate",
			DetailLabel: fmt.Sprintf("Migrate to '%s' safely", it.Replacement),
			Primary:     true,
		})
	}

	// 4. Direct package upgrade [u].
	if it.canDirectUpgrade() && !seen["u"] {
		pkg := fallbackStr(it.PackageName, it.HomebrewCask)
		var detail string
		switch {
		case it.PackageKind == "formula":
			detail = fmt.Sprintf("Upgrade formula '%s' now", pkg)
		case it.AppName != "":
			detail = fmt.Sprintf("Quit %s, upgrade cached cask & reopen", it.AppName)
		default:
			detail = fmt.Sprintf("Upgrade cached '%s' now", pkg)
		}
		add(AttentionAction{
			Key:         "u",
			FooterLabel: "upgrade",
			DetailLabel: detail,
			Primary:     !hasPrimary && it.Replacement == "",
		})
	}

	// 5. Unmanaged Sparkle app adopt via Homebrew Cask [a].
	if it.Kind == AttnSparkle && it.HomebrewCask != "" && !it.Resolved {
		add(AttentionAction{
			Key:         "a",
			FooterLabel: "adopt",
			DetailLabel: "Adopt / upgrade via Homebrew Cask",
			Primary:     true,
		})
	}

	// 6. Step retry / trust-transfer retry [r].
	if !it.Resolved && it.StepID != "" && ctx.CanRetry {
		isFailOrWarn := it.Kind == AttnFail || it.Kind == AttnWarn
		if isFailOrWarn || (!hasPrimary && it.Kind != AttnMacOS && it.Kind != AttnSparkle && !it.BundleIDMismatch && it.MinMacOS == "" && !it.MDMManaged) {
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

func (m ReportModel) planForAttentionItem(it AttentionItem) AttentionPlan {
	return PlanAttentionActions(it, AttentionPlanContext{
		CanRetry:        m.actions.BuildRetryExec != nil,
		HasRollbacks:    m.actions.LoadRollbacks != nil,
		CanOpenNotes:    m.canOpenReleaseNotes(),
		DryRun:          m.isDryRun(),
		RetryVerb:       m.retryVerb(),
		DirectUpgradeOK: m.actions.BuildDeferredItemUpgradeExec != nil,
	})
}
