package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/HMarzban/macup/internal/config"
)

func TestSettingsKeepBatteryCheckOff(t *testing.T) {
	s := NewSettingsModel(AppSettings{MinBatteryPct: 0}, NewTheme(ModeColor), true, nil)
	if s.cur.MinBatteryPct != 0 {
		t.Fatalf("0 became %d", s.cur.MinBatteryPct)
	}
	if got := ansi.Strip(s.valueDisplay("min_battery")); got != "off" {
		t.Fatalf("shown as %q", got)
	}
}

func TestSettingsKeepIconsOverride(t *testing.T) {
	theme := NewThemeWithIcons(ModeColor, IconUnicode)
	s := NewSettingsModel(AppSettings{Icons: "full"}, theme, true, nil)
	if got := s.applyLivePreview().IconMode; got != IconUnicode {
		t.Fatalf("--icons override lost: %v", got)
	}
	s.cur.Icons = "ascii"
	if got := s.applyLivePreview().IconMode; got != IconASCII {
		t.Fatalf("changing the setting does not preview it: %v", got)
	}
	if got := s.revertPreview().IconMode; got != IconUnicode {
		t.Fatalf("cancel does not restore the override: %v", got)
	}
}

func TestSettingsShowTheDailyTime(t *testing.T) {
	cfg := config.Default()
	cfg.Schedule.Hour, cfg.Schedule.Minute = 8, 30
	s := NewSettingsModel(AppSettingsFromConfig(cfg), NewTheme(ModeColor), true, nil)
	if got := ansi.Strip(s.valueDisplay("sched_cadence")); got != "daily at 08:30" {
		t.Fatalf("daily schedule shown as %q", got)
	}
	for i := range s.rows {
		if s.rows[i].id == "sched_cadence" {
			s.cursor = i
		}
	}
	s.mutateCurrent(1)
	if got := ansi.Strip(s.valueDisplay("sched_cadence")); !strings.HasPrefix(got, "every ") || !s.cur.DailyReplaced {
		t.Fatalf("after choosing an interval: %q replaced=%v", got, s.cur.DailyReplaced)
	}
}
