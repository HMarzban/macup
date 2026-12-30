package ui

import (
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

// A header that counts a warning must not sit above "nothing needs attention".
func TestARunNoticeIsListedInAttention(t *testing.T) {
	const snapshot = "snapshot is incomplete, could not read: brew"
	rec := &state.RunRecord{Result: "warnings", Steps: []state.StepRecord{{ID: "rust", ShortName: "Rust", Status: state.StatusOK}}}
	rec.AddNotice(snapshot)
	d := DigestRun(rec)
	if len(d.AttentionItems) != 1 || d.AttentionItems[0].Title != snapshot || d.UnresolvedAttn != 1 {
		t.Fatalf("attention = %+v, unresolved %d", d.AttentionItems, d.UnresolvedAttn)
	}
}
