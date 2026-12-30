package ui

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/state"
)

func TestRootOwnedAppSaysWhyItIsNotAdopted(t *testing.T) {
	msg, _ := ReportModel{}.nonAdoptableToast(state.UnmanagedApp{Name: "Owned", NeedsAdmin: true})
	if !strings.Contains(msg, "owned by root") || strings.Contains(msg, "MDM") {
		t.Errorf("toast = %q", msg)
	}
}
