package providers

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// Root ownership alone says nothing about device management.
func TestRootOwnedCaskIsNotCalledMDM(t *testing.T) {
	old := appNeedsAdmin
	t.Cleanup(func() { appNeedsAdmin = old })
	appNeedsAdmin = func(string) bool { return true }

	cls := ClassifyBrewOutdated(BrewClassifyInput{
		Outdated: &BrewOutdatedJSON{Casks: []BrewOutdatedCask{{Name: "tool", InstalledVersions: []string{"1.0"}, CurrentVersion: "1.1"}}},
		Config:   testIsolatedConfig(t),
		Catalog:  &Brew7Catalog{Casks: map[string]Brew7CaskMeta{"tool": {Token: "tool", Version: "1.1", AppNames: []string{"Tool.app"}, PureAppSafe: true}}},
		CurMacOS: "27.2",
		Now:      time.Now(),
	})
	if len(cls.Casks) != 1 {
		t.Fatalf("casks = %+v", cls.Casks)
	}
	got := cls.Casks[0]
	tags := got.Policy.Assessment.Tags
	if slices.Contains(tags, state.TagMDMManaged) || !slices.Contains(tags, state.TagRootOwned) {
		t.Errorf("tags = %v", tags)
	}
	if strings.Contains(got.Policy.Explanation, "MDM") || !strings.Contains(got.Policy.Explanation, "owned by root") {
		t.Errorf("explanation = %q", got.Policy.Explanation)
	}
	if got.Policy.Assessment.SafeForAuto {
		t.Error("a root-owned app must not be changed unattended")
	}
}
