package main

import (
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/ui"
)

func TestSavingSettingsKeepsZeroBatteryAndReplacesDailyTimeOnRequest(t *testing.T) {
	isolatedCLIHome(t)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cur := ui.AppSettingsFromConfig(cfg)
	cur.MinBatteryPct = 0
	cur.ScheduleIntervalHours = 6
	if err := saveAppSettings(cfg, cur); err != nil {
		t.Fatal(err)
	}
	cfg.Schedule.Hour = 8
	if err := config.SetTOMLSectionInt(cfg.ConfigPath, "schedule", "hour", 8); err != nil {
		t.Fatal(err)
	}
	saved, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Schedule.MinBatteryPct != 0 {
		t.Fatalf("battery check turned back on: %d", saved.Schedule.MinBatteryPct)
	}
	keep := ui.AppSettingsFromConfig(saved)
	if err := saveAppSettings(saved, keep); err != nil {
		t.Fatal(err)
	}
	if again, _ := config.Load(); again.Schedule.Hour != 8 {
		t.Fatalf("saving dropped the daily time: hour=%d", again.Schedule.Hour)
	}
	keep.DailyReplaced = true // cycled away from the daily time and back to 6h
	if err := saveAppSettings(saved, keep); err != nil {
		t.Fatal(err)
	}
	if again, _ := config.Load(); again.Schedule.Hour != -1 {
		t.Fatalf("chosen interval not applied: hour=%d", again.Schedule.Hour)
	}
}
