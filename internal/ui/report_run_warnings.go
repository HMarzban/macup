package ui

import (
	"fmt"

	"github.com/HMarzban/macup/internal/state"
)

// appendRunNotices lists warnings about the run itself, such as an incomplete
// snapshot. The header counts them, so the list must show them.
func appendRunNotices(items []AttentionItem, rec *state.RunRecord) []AttentionItem {
	for i, message := range rec.Notices {
		items = append(items, AttentionItem{
			ID: fmt.Sprintf("run-%d", i+1), Kind: AttnWarn, Severity: state.StatusWarn, StepName: "Run", Title: message,
		})
	}
	return items
}
