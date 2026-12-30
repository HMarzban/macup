package automate

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

// PolicyAction is the concrete autonomous execution verdict for a single package update.
type PolicyAction string

const (
	ActionAutoApply       PolicyAction = "auto-apply"
	ActionStageForQuit    PolicyAction = "stage-for-quit"
	ActionDefer           PolicyAction = "defer"
	ActionSkipSnoozed     PolicyAction = "skip-snoozed"
	ActionSkipQuarantined PolicyAction = "skip-quarantined"
)

// PolicyInput bundles package metadata, schedule settings, user rules, and quarantine state.
type PolicyInput struct {
	Name            string
	Kind            string // "formula" | "cask" | "app" | "toolchain"
	OldVer          string
	NewVer          string
	NeedsSudo       bool
	RunningApp      bool
	Deprecated      bool
	Disabled        bool
	PureAppSafe     bool // Brew7 pure-.app non-sudo user-writable cask
	DependentsCount int
	Replacement     string
	Schedule        config.ScheduleConfig
	Rules           *state.RuleSet
	Daemon          *state.DaemonState
	Now             time.Time
}

// PolicyDecision is an explainable verdict suitable for runtime enforcement and `--explain`.
type PolicyDecision struct {
	Name           string               `json:"name"`
	Kind           string               `json:"kind"`
	OldVer         string               `json:"old_ver,omitempty"`
	NewVer         string               `json:"new_ver,omitempty"`
	Action         PolicyAction         `json:"action"`
	Assessment     state.RiskAssessment `json:"assessment"`
	Snoozed        bool                 `json:"snoozed,omitempty"`
	Quarantined    bool                 `json:"quarantined,omitempty"`
	PolicyOverride state.AutoPolicy     `json:"policy_override,omitempty"`
	Explanation    string               `json:"explanation"`
}

// EvaluatePolicy combines transparent RiskTier/RiskTags, user Smart Rules (snooze/policy),
// 3-strike quarantine, schedule mode, and pure-.app cask boundaries into a clear decision.
func EvaluatePolicy(in PolicyInput) PolicyDecision {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	if kind == "" {
		kind = "formula"
	}
	key := state.RuleKey(kind, in.Name)

	quarantined := in.Daemon != nil && in.Daemon.IsQuarantined(key, in.NewVer)
	snoozed := in.Rules != nil && in.Rules.IsSnoozed(key, in.NewVer, now)
	override := state.PolicyDefault
	if in.Rules != nil {
		override = in.Rules.PolicyFor(key)
	}

	assess := state.AssessRisk(state.RiskInput{
		Name:            in.Name,
		Kind:            kind,
		OldVer:          in.OldVer,
		NewVer:          in.NewVer,
		NeedsSudo:       in.NeedsSudo,
		RunningApp:      in.RunningApp,
		Deprecated:      in.Deprecated,
		Disabled:        in.Disabled,
		Quarantined:     quarantined,
		SafeCask:        in.PureAppSafe,
		AutoApplyMajor:  in.Schedule.AutoApplyMajor,
		DependentsCount: in.DependentsCount,
		PolicyOverride:  override,
	})

	dec := PolicyDecision{
		Name:           in.Name,
		Kind:           kind,
		OldVer:         in.OldVer,
		NewVer:         in.NewVer,
		Assessment:     assess,
		Snoozed:        snoozed,
		Quarantined:    quarantined,
		PolicyOverride: override,
	}

	if quarantined {
		dec.Action = ActionSkipQuarantined
		dec.Explanation = fmt.Sprintf("quarantined (%s %s failed verification; resumes on next upstream release)", in.Name, in.NewVer)
		return dec
	}
	if snoozed {
		dec.Action = ActionSkipSnoozed
		dec.Explanation = "snoozed by user rule"
		return dec
	}

	mode := config.NormalizeScheduleMode(in.Schedule.Mode)
	if mode != "smart-apply" {
		dec.Action = ActionDefer
		if mode == "off" {
			dec.Explanation = "autopilot mode is off"
		} else {
			dec.Explanation = "prefetch mode (pre-warmed only; " + assess.Reason + ")"
		}
		return dec
	}

	if kind == "cask" {
		// Hard safety boundaries: only pure-.app non-sudo casks may auto-apply or stage for app-quit.
		if in.Disabled || in.Deprecated || in.NeedsSudo || !in.PureAppSafe || override == state.PolicyManualOnly {
			dec.Action = ActionDefer
			dec.Explanation = assess.Reason
			if in.Deprecated && in.Replacement != "" {
				dec.Explanation += fmt.Sprintf(" (migrate -> %s)", in.Replacement)
			}
			return dec
		}
		if state.IsMajorBump(in.OldVer, in.NewVer) && !in.Schedule.AutoApplyMajor && override != state.PolicyAlwaysAuto {
			dec.Action = ActionDefer
			dec.Explanation = assess.Reason
			return dec
		}
		if state.VersionNeedsReview(in.OldVer, in.NewVer) && override != state.PolicyAlwaysAuto {
			dec.Action = ActionDefer
			dec.Explanation = assess.Reason
			return dec
		}
		if in.RunningApp {
			dec.Action = ActionStageForQuit
			grace := in.Schedule.AppQuitGraceMin
			if grace <= 0 {
				grace = 5
			}
			dec.Explanation = fmt.Sprintf("app running; staged for APFS CoW apply %dm after quit", grace)
			return dec
		}
		if assess.SafeForAuto {
			dec.Action = ActionAutoApply
			dec.Explanation = assess.Reason + " (pure-.app cask closed; APFS CoW protected)"
			return dec
		}
		dec.Action = ActionDefer
		dec.Explanation = assess.Reason
		return dec
	}

	// Formulae & toolchains.
	if assess.SafeForAuto {
		dec.Action = ActionAutoApply
		dec.Explanation = assess.Reason
		return dec
	}
	dec.Action = ActionDefer
	dec.Explanation = assess.Reason
	if in.Deprecated && in.Replacement != "" {
		dec.Explanation += fmt.Sprintf(" (migrate -> %s)", in.Replacement)
	}
	return dec
}

// FormatPolicyExplain renders a clean 7-bit-safe multi-line breakdown for `--explain`.
func FormatPolicyExplain(decisions []PolicyDecision) string {
	if len(decisions) == 0 {
		return "No pending packages to evaluate.\n"
	}
	var b strings.Builder
	for _, d := range decisions {
		ver := ""
		if d.OldVer != "" && d.NewVer != "" {
			ver = fmt.Sprintf(" (%s -> %s)", d.OldVer, d.NewVer)
		} else if d.NewVer != "" {
			ver = fmt.Sprintf(" (%s)", d.NewVer)
		}
		tags := make([]string, 0, len(d.Assessment.Tags))
		for _, t := range d.Assessment.Tags {
			tags = append(tags, string(t))
		}
		tagStr := ""
		if len(tags) > 0 {
			tagStr = " [" + strings.Join(tags, ", ") + "]"
		}
		fmt.Fprintf(&b, "%-16s %-8s %s%s  risk=%-6s  %s%s\n",
			string(d.Action), d.Kind, d.Name, ver, string(d.Assessment.Tier), d.Explanation, tagStr)
	}
	return b.String()
}
