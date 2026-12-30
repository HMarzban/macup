package config

import (
	"testing"
	"time"
)

func TestCheckAgeAllowsSmallClockSkewBetweenMacs(t *testing.T) {
	now := time.Now()
	p := TeamPolicy{MaxCheckAgeHours: 24}
	if got := p.CheckAgeReason(now.Add(90*time.Second), now); got != "" {
		t.Errorf("90 seconds ahead: %q", got)
	}
	if got := p.CheckAgeReason(now.Add(time.Hour), now); got != "future check time" {
		t.Errorf("an hour ahead: %q", got)
	}
}
