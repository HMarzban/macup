package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func TestMajorBumpAndDeferredCaskRendering(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{
		Version:     "5.0.0",
		Start:       now,
		End:         now.Add(12 * time.Second),
		DurationSec: 12,
		Result:      "ok",
		Parallel:    true,
		Host:        "MacBook Pro",
		MacOS:       "27.2.1",
		Steps: []state.StepRecord{
			{
				Index:     1,
				ID:        "brew-upgrade",
				ShortName: "Homebrew upgrade",
				Lane:      state.LaneBrew,
				Status:    state.StatusOK,
				Summary:   "1 upgraded · 1 deferred",
				Changes: []state.Change{
					{
						Group:     "Formulae",
						Name:      "gh",
						Old:       "2.105.0",
						New:       "3.0.0",
						Display:   "gh 2.105.0 -> 3.0.0",
						MajorBump: true,
					},
				},
				DeferredCasks: []state.DeferredCask{
					{
						Cask:    "cursor",
						AppName: "Cursor",
						Old:     "2.1.0",
						New:     "2.2.0",
						Reason:  "Cursor.app is running",
						Cached:  true,
					},
				},
			},
		},
		TotalChanges: 1,
	}

	d := DigestRun(rec)
	if d.UnresolvedAttn != 1 || len(d.AttentionItems) != 1 || d.AttentionItems[0].Kind != AttnDeferred {
		t.Fatalf("expected 1 AttnDeferred item, got %+v", d.AttentionItems)
	}

	// Verify ASCII report contains [MAJOR] and Deferred and stays pure 7-bit ASCII!
	asciiOut := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
	if !strings.Contains(asciiOut, "[MAJOR]") {
		t.Errorf("ASCII report missing [MAJOR] badge:\n%s", asciiOut)
	}
	if !strings.Contains(asciiOut, "Deferred") || !strings.Contains(asciiOut, "Cursor") {
		t.Errorf("ASCII report missing deferred cask callout:\n%s", asciiOut)
	}
	for i := 0; i < len(asciiOut); i++ {
		if asciiOut[i] >= 128 {
			t.Fatalf("ASCII report contains non-ASCII byte 0x%x at pos %d", asciiOut[i], i)
		}
	}

	// Verify Markdown includes `MAJOR` and Deferred cask.
	mdOut := RenderReport(rec, ReportOptions{Mode: ModeMD, Full: true})
	if !strings.Contains(mdOut, "`MAJOR`") || !strings.Contains(mdOut, "Deferred `cursor`") {
		t.Errorf("Markdown output missing MAJOR or Deferred:\n%s", mdOut)
	}

	// Verify Interactive Report Tab 2 (Changes) & Tab 3 (Attention) render cleanly!
	rm := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{})
	rm.activeTab = tabChanges
	chgView := rm.View()
	if !strings.Contains(chgView, "MAJOR") {
		t.Errorf("Tab 2 Changes missing MAJOR pill")
	}
	rm.activeTab = tabAttention
	attnView := rm.View()
	if !strings.Contains(attnView, "Quit Cursor, upgrade cached cask") {
		t.Errorf("Tab 3 Attention missing [u] deferred upgrade action")
	}
}
