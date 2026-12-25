package ui

import (
	"context"
	"maps"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

func noopStartTask(_ context.Context, _ TaskRequest) (*TaskHandle, error) {
	evCh := make(chan TaskEvent)
	doneCh := make(chan struct{})
	close(evCh)
	close(doneCh)
	return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
}

func deliverTaskOutcome(m ReportModel, req TaskRequest, out *TaskOutcome) (ReportModel, tea.Cmd) {
	if req.Kind == "" && out != nil {
		req.Kind = out.Kind
	}
	if req.TargetRunStart.IsZero() {
		req.TargetRunStart = m.activeTaskRunStart()
	}
	m.taskSeq++
	m.taskModal = newTaskModalState(m.taskSeq, req, nil, nil)
	mod, cmd := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev:     TaskEvent{Phase: PhaseDone, Done: out},
	})
	rm := mod.(ReportModel)
	closedMod, _ := rm.Update(tea.KeyMsg{Type: tea.KeyEsc})
	return closedMod.(ReportModel), cmd
}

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
			cp := state.NewRuleSet()
			maps.Copy(cp.Snoozes, diskRules.Snoozes)
			maps.Copy(cp.Policies, diskRules.Policies)
			return cp
		},
		UpdateRules: func(edit func(*state.RuleSet) error) error { return edit(diskRules) },
	})

	// Simulate external rollbackExecCmd writing a rollback auto-snooze for demoapp 2.0.0 directly to rules.json!
	diskRules.SetSnooze(state.SnoozeRule{
		Key:           state.RuleKey("cask", "demoapp"),
		IgnoreVersion: "2.0.0",
		CreatedAt:     now,
	})

	// Deliver TaskRollback outcome -> reconcilePostExec MUST reload m.rules from disk!
	rm, _ = deliverTaskOutcome(rm, TaskRequest{Kind: TaskRollback}, &TaskOutcome{
		Kind: TaskRollback,
		Rollback: &RollbackExecResult{
			Record: &state.RollbackRecord{Kind: "cask", Name: "demoapp", OldVer: "1.0.0", NewVer: "2.0.0"},
		},
	})
	if !rm.rules.IsSnoozed(state.RuleKey("cask", "demoapp"), "2.0.0", now) {
		t.Fatal("TaskRollback completion must reload rules.json via reconcilePostExec so rollback snooze is visible in ReportModel")
	}

	// Now user presses [z] -> [1] on cursor (saving rules.json). demoapp's rollback snooze MUST NOT be clobbered!
	rm.activeTab = tabAttention
	rm.attnCursor = 0
	var mod tea.Model = rm
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
	mod, _ = mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}})
	if !diskRules.IsSnoozed(state.RuleKey("cask", "demoapp"), "2.0.0", now) {
		t.Fatalf("subsequent [z] snooze clobbered rollback auto-snooze on disk: %+v", diskRules.Snoozes)
	}
	if !diskRules.IsSnoozed(state.RuleKey("cask", "cursor"), "2.0.0", now) {
		t.Fatalf("expected cursor snooze saved alongside preserved rollback snooze: %+v", diskRules.Snoozes)
	}
}

func TestRollbackInspectorRejectsCompletedRecords(t *testing.T) {
	for _, status := range []string{"rolled_back", "pruned", "failed", "active", "intent"} {
		rm := NewReportModel(&state.RunRecord{}, NewThemeWithIcons(ModeASCII, IconASCII), 110, 30, ReportActions{
			LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
				return []*state.RollbackRecord{{Name: "editor", Kind: "cask", Status: status}}, nil
			},
			StartTask: noopStartTask,
		})
		rm.openRollbackInspector("")
		got, _ := rm.handleRollbackKey(tea.KeyMsg{Type: tea.KeyEnter})
		want := status == "active" || status == "intent" || status == "failed"
		if (got.(ReportModel).confirm.kind == confirmRollback) != want {
			t.Errorf("%s: want rollback confirmation %v", status, want)
		}
	}
}
