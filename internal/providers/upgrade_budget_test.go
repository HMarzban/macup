package providers

import (
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
)

func TestBrewUpgradeBudgetScalesWithPackageCount(t *testing.T) {
	budget := brewUpgradeStep(&BrewEnv{}).SafeBudget
	if budget == nil {
		t.Fatal("brew-upgrade has no scaled budget")
	}
	shared := engine.NewSharedState()
	many := make([]string, 30)
	for i := range many {
		many[i] = string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	shared.SetOutdated(many, nil)
	if got := budget(shared); got != 75*time.Minute {
		t.Errorf("30 packages: %v, want 75m", got)
	}
	shared.SetOutdated(append(many, many...), many)
	if got := budget(shared); got > 2*time.Hour {
		t.Errorf("the budget must stay bounded, got %v", got)
	}
}
