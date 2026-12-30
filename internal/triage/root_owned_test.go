package triage

import (
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func TestRootOwnedCaskIsBlockedWithoutClaimingMDM(t *testing.T) {
	t.Parallel()
	dc := state.DeferredCask{Cask: "tool", Kind: "cask", RiskTags: []state.RiskTag{state.TagRootOwned}, Reason: "owned by root"}
	blocked, isMDM, _ := IsBlockedDeferred(dc)
	if !blocked || isMDM {
		t.Fatalf("blocked %v, mdm %v", blocked, isMDM)
	}
}
