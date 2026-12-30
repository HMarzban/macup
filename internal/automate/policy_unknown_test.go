package automate

import (
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestEvaluatePolicyDoesNotStageUnreadableCaskVersion(t *testing.T) {
	in := PolicyInput{
		Name: "toy", Kind: "cask", OldVer: "r3108", NewVer: "r3222",
		PureAppSafe: true, RunningApp: true, Schedule: config.Default().Schedule,
	}
	in.Schedule.Mode = "smart-apply"
	if dec := EvaluatePolicy(in); dec.Action != ActionDefer {
		t.Fatalf("running app with unreadable version: action=%s (%s), want defer", dec.Action, dec.Explanation)
	}
	rules := &state.RuleSet{}
	rules.SetPolicy(state.RuleKey("cask", "toy"), state.PolicyAlwaysAuto)
	in.Rules, in.RunningApp = rules, false
	if dec := EvaluatePolicy(in); dec.Action != ActionAutoApply {
		t.Fatalf("always-auto rule: action=%s (%s), want auto-apply", dec.Action, dec.Explanation)
	}
}
