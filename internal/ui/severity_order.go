package ui

import (
	"slices"

	"github.com/HMarzban/macup/internal/state"
)

// orderAttentionSteps puts the static card's steps in the order of the
// attention list (exploited, failed, high security, restart, warning,
// deferred) and says how many of them come before the restart notice.
func orderAttentionSteps(d RunDigest) ([]state.StepRecord, int) {
	first := make(map[string]int, len(d.AttentionItems))
	reboot := len(d.AttentionItems)
	for i, it := range d.AttentionItems {
		if it.Kind == AttnReboot {
			reboot = i
		}
		if _, ok := first[it.StepID]; !ok && it.StepID != "" {
			first[it.StepID] = i
		}
	}
	rank := func(st state.StepRecord) int {
		if i, ok := first[st.ID]; ok {
			return i
		}
		return len(d.AttentionItems)
	}
	steps := slices.Clone(d.AttentionSteps)
	slices.SortStableFunc(steps, func(a, b state.StepRecord) int { return rank(a) - rank(b) })
	before := 0
	for _, st := range steps {
		if rank(st) < reboot {
			before++
		}
	}
	return steps, before
}
