package ui

import (
	"fmt"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// chooserOpt is one numbered row in a floating chooser.
type chooserOpt struct{ id, key, label, desc string }

// chooserRows renders the options below the rows already in a box whose first
// body row is at top, and says where each can be clicked.
func chooserRows(opts []chooserOpt, accent int, body []string, x, top, iw int, theme Theme) ([]string, []HitBox) {
	ascii := theme.IsASCII()
	var hits []HitBox
	for i, o := range opts {
		hint := theme.RenderKeyHint(o.key, PadRightRunes(o.label, 7, ascii), i == accent)
		descW := maxInt(10, iw-2-lipgloss.Width(hint)-2)
		hits = append(hits, HitBox{ID: o.id, X: x, Y: top + len(body), W: iw, H: 1})
		body = append(body, TruncateStyled("  "+hint+"  "+theme.Dim.Render(ClipRunes(o.desc, descW, ascii)), iw, ascii))
	}
	return body, hits
}

var policyChoices = []struct {
	policy state.AutoPolicy
	opt    chooserOpt
}{
	{state.PolicyAlwaysAuto, chooserOpt{"policy:auto", "1", "auto", "In the background, major versions too"}},
	{state.PolicyManualOnly, chooserOpt{"policy:manual", "2", "manual", "Never in the background"}},
	{state.PolicyDefault, chooserOpt{"policy:default", "3", "default", "Follow the Autopilot rules"}},
}

// openPolicyChooser asks which automatic-update rule [t] should set.
func (m *ReportModel) openPolicyChooser(kind, name, label string) tea.Cmd {
	if name == "" {
		return m.setToast("Auto-policy is available on packages and apps", true)
	}
	key, lbl := state.RuleKey(kind, name), fallbackStr(label, name)
	m.confirm = confirmState{
		kind:        confirmPolicy,
		snoozeKey:   key,
		snoozeLabel: lbl,
		policyNow:   m.ensureRules().PolicyFor(key),
		prompt:      fmt.Sprintf("Auto-policy for %s: [1] auto  [2] manual  [3] default  [Esc] cancel", lbl),
	}
	return nil
}

// policyChooserRows lists the choices and marks the one in force.
func policyChooserRows(cs confirmState, body []string, x, top, iw int, theme Theme) ([]string, []HitBox) {
	var opts []chooserOpt
	now := 0
	for i, c := range policyChoices {
		o := c.opt
		if c.policy == cs.policyNow {
			now, o.desc = i, "(now) "+o.desc
		}
		opts = append(opts, o)
	}
	return chooserRows(opts, now, body, x, top, iw, theme)
}

// handlePolicyKey applies a choice. Enter keeps what is there.
func (m ReportModel) handlePolicyKey(c confirmState, key string) (tea.Model, tea.Cmd) {
	switch key {
	case "esc", "n", "N", "enter":
		m.confirm = confirmState{}
		return m, nil
	}
	for _, choice := range policyChoices {
		if choice.opt.key != key {
			continue
		}
		m.confirm = confirmState{}
		if err := m.editRule(c.snoozeKey, func(r *state.RuleSet) { r.SetPolicy(c.snoozeKey, choice.policy) }); err != nil {
			return m, m.setToast("Failed to save auto-policy: "+err.Error(), true)
		}
		return m, m.setToast(fmt.Sprintf("Auto-policy for %s -> %s", c.snoozeLabel, choice.policy), false)
	}
	return m, nil
}
