package state

import (
	"testing"
	"time"
)

// Status matches a rule saved under a formula's short name, so a run must too.
func TestShortNameRulesApplyToTapPackages(t *testing.T) {
	t.Parallel()
	now := time.Now()
	rules := NewRuleSet()
	rules.SetSnooze(SnoozeRule{Key: "formula:ltsolo", Until: now.Add(time.Hour)})
	rules.SetPolicy("cask:ltalpha", PolicyManualOnly)
	if !rules.IsSnoozed(RuleKey("formula", "lifetest/tap/ltsolo"), "2.0", now) {
		t.Error("snooze by short name ignored")
	}
	if rule, ok := rules.ActiveSnooze("formula:lifetest/tap/ltsolo", "2.0", now); !ok || rule.Until.IsZero() {
		t.Error("the matching rule must be readable for its note")
	}
	if got := rules.PolicyFor("cask:lifetest/tap/ltalpha"); got != PolicyManualOnly {
		t.Errorf("policy = %q", got)
	}
	if rules.IsSnoozed("cask:lifetest/tap/ltsolo", "2.0", now) || rules.IsSnoozed("app:lifetest/tap/ltsolo", "2.0", now) {
		t.Error("another kind must not match")
	}
	rules.SetPolicy("cask:lifetest/tap/ltalpha", PolicyAlwaysAuto)
	if got := rules.PolicyFor("cask:lifetest/tap/ltalpha"); got != PolicyAlwaysAuto {
		t.Errorf("the full name wins, got %q", got)
	}
	// An expired rule under the full name does not hide an active short one.
	rules.SetSnooze(SnoozeRule{Key: "formula:lifetest/tap/ltsolo", Until: now.Add(-time.Hour)})
	if !rules.IsSnoozed("formula:lifetest/tap/ltsolo", "2.0", now) {
		t.Error("active short rule hidden by an expired one")
	}
}
