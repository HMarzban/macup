package state

import (
	"testing"
	"time"
)

func TestComputeRunDiffCoalescesVersionsAndMetrics(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	runNewest := &RunRecord{
		Version:       "4.1.0",
		Start:         now,
		DiskBeforeKiB: 500_000_000,
		DiskAfterKiB:  501_000_000,
		Warnings:      []string{"w1"},
		Steps: []StepRecord{
			{
				ID: "brew-upgrade", ShortName: "Homebrew upgrade",
				Changes: []Change{
					{Group: "Casks", Name: "ghostex", Old: "12.3.0", New: "12.5.0", Display: "ghostex 12.3.0 -> 12.5.0"},
					{Group: "Formulae", Name: "gh", Old: "2.105.0", New: "2.106.0", Display: "gh 2.105.0 -> 2.106.0"},
				},
			},
		},
	}
	runDry := &RunRecord{
		Version: "4.1.0",
		Start:   now.Add(-2 * time.Hour),
		DryRun:  true,
		Steps: []StepRecord{
			{ID: "brew-upgrade", Changes: []Change{{Group: "Casks", Name: "ignored", Old: "1", New: "2", Display: "ignored 1 -> 2"}}},
		},
	}
	runOlder := &RunRecord{
		Version:       "4.0.0",
		Start:         now.Add(-48 * time.Hour),
		DiskBeforeKiB: 498_000_000,
		DiskAfterKiB:  500_000_000,
		Steps: []StepRecord{
			{
				ID: "brew-upgrade", ShortName: "Homebrew upgrade",
				Changes: []Change{
					{Group: "Casks", Name: "ghostex", Old: "11.15.0", New: "12.3.0", Display: "ghostex 11.15.0 -> 12.3.0"},
				},
			},
		},
	}
	runTooOld := &RunRecord{
		Version: "4.0.0",
		Start:   now.Add(-14 * 24 * time.Hour),
		Steps: []StepRecord{
			{ID: "rust", Changes: []Change{{Group: "Rust", Name: "rustc", Old: "1.99.0", New: "1.100.0", Display: "rustc 1.99.0 -> 1.100.0"}}},
		},
	}

	runs := []*RunRecord{runNewest, runDry, runOlder, runTooOld}
	d := ComputeRunDiffSince(runs, 7*24*time.Hour, now)

	if d.RunCount != 3 {
		t.Fatalf("expected 3 runs within 7d window, got %d", d.RunCount)
	}
	if d.TotalUpdates != 3 {
		t.Fatalf("expected 3 real updates (excluding dry-run), got %d", d.TotalUpdates)
	}
	if d.UniqueItems != 2 {
		t.Fatalf("expected 2 unique packages (ghostex coalesced + gh), got %d", d.UniqueItems)
	}
	if d.NetDiskKiB != 3_000_000 {
		t.Fatalf("expected net disk +3,000,000 KiB, got %d", d.NetDiskKiB)
	}
	casks := d.ByGroup["Casks"]
	if len(casks) != 1 || casks[0].Old != "11.15.0" || casks[0].New != "12.5.0" || casks[0].Runs != 2 {
		t.Fatalf("expected ghostex coalesced 11.15.0 -> 12.5.0 across 2 runs, got %+v", casks)
	}
}

func TestParseSinceDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"7d":  7 * 24 * time.Hour,
		"2w":  14 * 24 * time.Hour,
		"24h": 24 * time.Hour,
	}
	for in, want := range cases {
		got, err := ParseSinceDuration(in)
		if err != nil || got != want {
			t.Errorf("ParseSinceDuration(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "0d", "-3d", "abc"} {
		if _, err := ParseSinceDuration(bad); err == nil {
			t.Errorf("ParseSinceDuration(%q) expected error, got nil", bad)
		}
	}
}

func TestComputeRunDiffUnnamedToolAndMalformedArrowNoPanic(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rNew := &RunRecord{
		Version: "5.1.0",
		Start:   now,
		Steps: []StepRecord{{
			ID: "brew-update", ShortName: "Homebrew update",
			Changes: []Change{
				{Group: "Homebrew", Old: "4.1.0", New: "4.2.0", Display: "4.1.0 -> 4.2.0"},
				{Group: "Custom", Display: "weird-tool 1.0 ->"}, // malformed trailing arrow must not panic
			},
		}},
	}
	rOld := &RunRecord{
		Version: "5.1.0",
		Start:   now.Add(-24 * time.Hour),
		Steps: []StepRecord{{
			ID: "brew-update", ShortName: "Homebrew update",
			Changes: []Change{
				{Group: "Homebrew", Old: "4.0.0", New: "4.1.0", Display: "4.0.0 -> 4.1.0"},
			},
		}},
	}
	d := ComputeRunDiff([]*RunRecord{rNew, rOld}, 1, 2)
	hb := d.ByGroup["Homebrew"]
	if len(hb) != 1 || hb[0].Old != "4.0.0" || hb[0].New != "4.2.0" || hb[0].Display != "4.0.0 -> 4.2.0" || hb[0].Runs != 2 {
		t.Fatalf("expected unnamed Homebrew coalesced 4.0.0 -> 4.2.0 across 2 runs, got %+v", hb)
	}
}
