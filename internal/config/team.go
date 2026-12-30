package config

import (
	"fmt"
	"time"
)

// TeamPolicy is a local baseline. It can restrict scheduled updates, never enable them.
type TeamPolicy struct {
	PrefetchOnly        bool `toml:"prefetch_only" json:"prefetch_only"`
	MaxCheckAgeHours    int  `toml:"max_check_age_hours" json:"max_check_age_hours"`
	MaxSecurityFindings int  `toml:"max_security_findings" json:"max_security_findings"`
}

// SecurityChecksEnabled reports whether the configuration permits both Homebrew
// and macOS advisories. A failed check is recorded separately as incomplete.
func (c *Config) SecurityChecksEnabled() bool {
	return c != nil && c.CheckSecurityAdvisories && c.ReportMacOS &&
		!c.IsStepDisabled("macos-updates") && !c.IsStepDisabled("brew-upgrade")
}

// Fleet reports come from other Macs, whose clocks differ by a little.
const maxClockSkew = 5 * time.Minute

// CheckAgeReason is shared by the cached plan, menu and fleet collector.
func (p TeamPolicy) CheckAgeReason(checked, now time.Time) string {
	switch {
	case checked.IsZero():
		return "never checked"
	case checked.Sub(now) > maxClockSkew:
		return "future check time"
	case now.Sub(checked) > time.Duration(p.MaxCheckAgeHours)*time.Hour:
		return "stale check"
	}
	return ""
}

func (p TeamPolicy) EffectiveMode(request string) string {
	mode := NormalizeScheduleMode(request)
	if p.PrefetchOnly && mode == "smart-apply" {
		return "prefetch"
	}
	return mode
}

func (p TeamPolicy) CheckMode(request string) error {
	if !IsValidScheduleMode(request) {
		return fmt.Errorf("invalid Autopilot mode (supported: off, prefetch, smart-apply)")
	}
	if p.EffectiveMode(request) != NormalizeScheduleMode(request) {
		return fmt.Errorf("team policy limits Autopilot to prefetch or off")
	}
	return nil
}
