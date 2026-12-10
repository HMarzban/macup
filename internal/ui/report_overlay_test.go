package ui

import (
	"context"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func TestReportOverlayMutualExclusionAndNotesCancellation(t *testing.T) {
	theme := NewThemeWithIcons(ModeASCII, IconASCII)
	rec := &state.RunRecord{
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusOK,
			Changes: []state.Change{{
				Group: "Formulae", Name: "jq", Old: "1.7.1", New: "1.7.2", Display: "jq 1.7.1 -> 1.7.2",
			}},
		}},
	}

	notesCanceled := make(chan struct{}, 1)
	rm := NewReportModel(rec, theme, 120, 36, ReportActions{
		LoadSettings: func() AppSettings { return AppSettingsFromConfig(nil) },
		RunDoctor:    func() DoctorReport { return DoctorReport{} },
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
			return nil, nil
		},
		HasReleaseNotesTarget: func(state.ReleaseNoteRequest) bool { return true },
		FetchReleaseNotes: func(ctx context.Context, _ state.ReleaseNoteRequest) state.ReleaseNoteResult {
			<-ctx.Done()
			select {
			case notesCanceled <- struct{}{}:
			default:
			}
			return state.ReleaseNoteResult{Status: state.NotesStatusError}
		},
	})

	// Open release notes modal; then transition directly into Settings via setOverlay -> must cancel notes ctx!
	rm.activeTab = tabChanges
	rm.chgCursor = 1 // jq row
	cmd := rm.openSelectedReleaseNotes()
	if rm.overlay != overlayNotes || cmd == nil {
		t.Fatalf("expected overlayNotes open, got overlay=%v cmd=%v", rm.overlay, cmd != nil)
	}
	// Transition directly to Settings via openSettings (no stale notes overlay left open).
	rm.openSettings()
	if rm.overlay != overlaySettings {
		t.Fatalf("expected overlaySettings after openSettings, got %v", rm.overlay)
	}
	if rm.notes.cancel != nil || rm.notes.loading {
		t.Fatalf("leaving overlayNotes must cancel and reset notes state; loading=%v cancel=%v", rm.notes.loading, rm.notes.cancel != nil)
	}

	// Open Autopilot -> open Rollback -> close -> back to overlayNone.
	rm.openAutopilot()
	if rm.overlay != overlayAutopilot {
		t.Fatalf("expected overlayAutopilot, got %v", rm.overlay)
	}
	rm.openRollbackInspector("")
	if rm.overlay != overlayRollback {
		t.Fatalf("expected overlayRollback, got %v", rm.overlay)
	}
	rm.closeOverlay()
	if rm.overlay != overlayNone {
		t.Fatalf("expected overlayNone after closeOverlay, got %v", rm.overlay)
	}
}

func TestRollbackDoneMsgReloadsRulesBeforeNextSnooze(t *testing.T) {
	theme := NewThemeWithIcons(ModeASCII, IconASCII)
	now := time.Now()

	// Simulated on-disk rules.json shared between TxManager.Rollback and ReportModel.
	diskRules := state.NewRuleSet()
	rec := &state.RunRecord{
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusWarn,
			DeferredCasks: []state.DeferredCask{{
				Cask:   "cursor",
				Kind:   "cask",
				Old:    "1.0.0",
				New:    "2.0.0",
				Cached: true,
			}},
		}},
	}

	rm := NewReportModel(rec, theme, 120, 36, ReportActions{
		LoadRules: func() *state.RuleSet {
			// Return a deep copy so mutations in ReportModel only persist via SaveRules.
			cp := state.NewRuleSet()
			for k, s := range diskRules.Snoozes {
				cp.Snoozes[k] = s
			}
			for k, p := range diskRules.Policies {
				cp.Policies[k] = p
			}
			return cp
		},
		SaveRules: func(rs *state.RuleSet) error {
			cp := state.NewRuleSet()
			for k, s := range rs.Snoozes {
				cp.Snoozes[k] = s
			}
			for k, p := range rs.Policies {
				cp.Policies[k] = p
			}
			diskRules = cp
			return nil
		},
	})

	// Simulate external rollbackExecCmd writing a rollback auto-snooze for demoapp 2.0.0 directly to rules.json!
	diskRules.SetSnooze(state.SnoozeRule{
		Key:           state.RuleKey("cask", "demoapp"),
		IgnoreVersion: "2.0.0",
		CreatedAt:     now,
	})

	// Deliver rollbackDoneMsg -> reconcilePostExec MUST reload m.rules from disk!
	var mod tea.Model = rm
	mod, _ = mod.Update(rollbackDoneMsg{res: &RollbackExecResult{
		Record: &state.RollbackRecord{Kind: "cask", Name: "demoapp", OldVer: "1.0.0", NewVer: "2.0.0"},
	}})
	rm = mod.(ReportModel)
	if !rm.rules.IsSnoozed(state.RuleKey("cask", "demoapp"), "2.0.0", now) {
		t.Fatal("rollbackDoneMsg must reload rules.json via reconcilePostExec so rollback snooze is visible in ReportModel")
	}

	// Now user presses [z] -> [1] on cursor (saving rules.json). demoapp's rollback snooze MUST NOT be clobbered!
	rm.activeTab = tabAttention
	rm.attnCursor = 0
	mod, _ = rm.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if !diskRules.IsSnoozed(state.RuleKey("cask", "demoapp"), "2.0.0", now) {
		t.Fatalf("subsequent [z] snooze clobbered rollback auto-snooze on disk: %+v", diskRules.Snoozes)
	}
	if !diskRules.IsSnoozed(state.RuleKey("cask", "cursor"), "2.0.0", now) {
		t.Fatalf("expected cursor snooze saved alongside preserved rollback snooze: %+v", diskRules.Snoozes)
	}
}
