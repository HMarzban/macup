package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func runCmdBatchForMsg(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if msg == nil {
		return nil
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, sub := range batch {
			out = append(out, runCmdBatchForMsg(sub)...)
		}
		return out
	}
	return []tea.Msg{msg}
}

func makeTaskTestRecord(start time.Time) *state.RunRecord {
	return &state.RunRecord{
		Version:     "6.4.0",
		Start:       start,
		End:         start.Add(12 * time.Second),
		DurationSec: 12,
		Result:      "failed",
		Failures:    []string{"brew-upgrade failed"},
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
				Status:   state.StatusFail,
				Summary:  "1 error",
				LogLines: []string{"old failure line", "You must `brew unpin ada-url`"},
				Problems: []state.Problem{
					{Severity: state.StatusFail, StepID: "brew-upgrade", StepName: "Homebrew upgrade", Message: "brew-upgrade failed"},
				},
			},
		},
	}
}

func TestTaskModalStepperOmitsAuthWhenNotNeededAndShowsNoiseFold(t *testing.T) {
	evCh := make(chan TaskEvent, 8)
	doneCh := make(chan struct{})
	defer close(doneCh)

	rec := makeTaskTestRecord(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	var gotReq TaskRequest
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			gotReq = req
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
	})

	cmd := m.startTask(TaskRequest{
		Kind:    TaskAdopt,
		Title:   "Adopt AnyDesk",
		Targets: []AdoptTarget{{AppName: "AnyDesk", Cask: "anydesk"}},
	})
	if cmd == nil || m.taskModal == nil {
		t.Fatalf("expected taskModal active and subscription cmd non-nil")
	}
	if gotReq.Kind != TaskAdopt {
		t.Fatalf("expected TaskAdopt, got %q", gotReq.Kind)
	}

	// Push PhaseFetch -> PhaseInstall with 3 folded tap warnings and 5 log lines.
	ev1 := TaskEvent{Phase: PhaseFetch, StatusLine: "Fetching anydesk 9.8.2"}
	mod, _ := m.Update(taskEventMsg{taskID: m.taskModal.id, ev: ev1})
	m = mod.(ReportModel)

	ev2 := TaskEvent{
		Phase:       PhaseInstall,
		StatusLine:  "Installing AnyDesk.app",
		NoiseFolded: 3,
		LogLines:    []string{"==> Downloading anydesk", "==> Verifying SHA-256", "==> Extracting", "==> Moving App", "==> Linking"},
	}
	mod, _ = m.Update(taskEventMsg{taskID: m.taskModal.id, ev: ev2})
	m = mod.(ReportModel)

	plain := ansi.Strip(m.View())
	if strings.Contains(plain, "Auth") {
		t.Fatalf("stepper must omit Auth node when auth did not run:\n%s", plain)
	}
	if !strings.Contains(plain, "3 tap warnings folded") {
		t.Fatalf("expected folded noise badge '3 tap warnings folded' in view:\n%s", plain)
	}
	if !strings.Contains(plain, "Logs (5)") {
		t.Fatalf("expected 'Logs (5)' button in view:\n%s", plain)
	}
	if m.taskModal.expanded {
		t.Fatalf("expected task modal collapsed by default while running")
	}

	// Press 'l' to expand to 90% scrollable log sheet.
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	m = mod.(ReportModel)
	if !m.taskModal.expanded {
		t.Fatalf("expected [l] to toggle taskModal.expanded=true")
	}
	expPlain := ansi.Strip(m.View())
	if !strings.Contains(expPlain, "==> Linking") {
		t.Fatalf("expected expanded log sheet to display streamed log lines:\n%s", expPlain)
	}

	// Press 'l' again to collapse back.
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	m = mod.(ReportModel)
	if m.taskModal.expanded {
		t.Fatalf("expected second [l] to collapse taskModal")
	}
}

func TestTaskModalInlineAuthMorphAndPasswordClear(t *testing.T) {
	evCh := make(chan TaskEvent, 8)
	doneCh := make(chan struct{})
	defer close(doneCh)

	var gotAuth AuthResponse
	var authSent atomic.Bool

	rec := makeTaskTestRecord(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			return &TaskHandle{
				Events: evCh,
				Done:   doneCh,
				Cancel: func() {},
				SendAuth: func(resp AuthResponse) {
					gotAuth = resp
					authSent.Store(true)
				},
			}, nil
		},
	})
	_ = m.startTask(TaskRequest{Kind: TaskAdopt, Title: "Adopt Privileged App"})

	// 1. Touch ID prompt
	mod, _ := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase:    PhaseAuth,
			NeedAuth: &AuthPromptReq{Mode: AuthTouchID, Reason: "Install Privileged App"},
		},
	})
	m = mod.(ReportModel)
	viewTouch := ansi.Strip(m.View())
	if !strings.Contains(viewTouch, "Waiting for Touch ID") {
		t.Fatalf("expected Touch ID inline auth prompt:\n%s", viewTouch)
	}

	// 2. Morph in-place to Password prompt (attempt 1)
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase:    PhaseAuth,
			NeedAuth: &AuthPromptReq{Mode: AuthPassword, Reason: "Install Privileged App", Attempt: 1},
		},
	})
	m = mod.(ReportModel)
	viewPW := ansi.Strip(m.View())
	if !strings.Contains(viewPW, "Password:") {
		t.Fatalf("expected Password inline auth prompt:\n%s", viewPW)
	}

	// 3. Type password + Enter
	for _, r := range "s3cr3t" {
		mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = mod.(ReportModel)
	}
	if m.taskModal.pw.Len() != 6 {
		t.Fatalf("expected 6 chars in PasswordBuf, got %d", m.taskModal.pw.Len())
	}

	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mod.(ReportModel)

	if !authSent.Load() {
		t.Fatal("expected SendAuth to be invoked on Enter")
	}
	if gotAuth.Cancelled || string(gotAuth.Password) != "s3cr3t" {
		t.Fatalf("unexpected AuthResponse: cancelled=%v pw=%q", gotAuth.Cancelled, string(gotAuth.Password))
	}
	// Verify PasswordBuf backing array is completely zeroed.
	if m.taskModal.pw.Len() != 0 {
		t.Fatalf("expected PasswordBuf cleared after submit, len=%d", m.taskModal.pw.Len())
	}
	full := m.taskModal.pw.buf[:cap(m.taskModal.pw.buf)]
	for i, b := range full {
		if b != 0 {
			t.Fatalf("PasswordBuf backing byte[%d] = 0x%02x, want 0x00", i, b)
		}
	}

	viewVerifying := ansi.Strip(m.View())
	if !strings.Contains(viewVerifying, "Verifying") {
		t.Fatalf("expected modal to show Verifying immediately after submit:\n%s", viewVerifying)
	}

	// 4. Advance to PhaseFetch -> Auth node must now appear in stepper!
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev:     TaskEvent{Phase: PhaseFetch, StatusLine: "Downloading cask"},
	})
	m = mod.(ReportModel)
	viewFetch := ansi.Strip(m.View())
	if !strings.Contains(viewFetch, "Auth") || !strings.Contains(viewFetch, "Fetch") {
		t.Fatalf("expected Auth node in stepper after auth ran:\n%s", viewFetch)
	}
}

func TestTaskModalUninterruptibleRollbackBlocksQuitAndCancel(t *testing.T) {
	evCh := make(chan TaskEvent, 8)
	doneCh := make(chan struct{})
	defer close(doneCh)

	var cancelCalls atomic.Int32
	rec := makeTaskTestRecord(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			return &TaskHandle{
				Events: evCh,
				Done:   doneCh,
				Cancel: func() { cancelCalls.Add(1) },
			}, nil
		},
	})
	_ = m.startTask(TaskRequest{
		Kind:        TaskRollback,
		Title:       "Rollback jq",
		RollbackRec: &state.RollbackRecord{ID: "rb-1", Name: "jq", Kind: "formula", OldVer: "1.7.0", NewVer: "1.7.1"},
	})

	// Enter Uninterruptible rollback phase.
	mod, _ := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase:           PhaseInstall,
			StatusLine:      "Restoring APFS snapshot",
			Uninterruptible: true,
		},
	})
	m = mod.(ReportModel)

	// Press Ctrl+C -> must NOT cancel and must NOT emit tea.Quit!
	mod, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = mod.(ReportModel)
	if cancelCalls.Load() != 0 {
		t.Fatalf("Cancel must NOT be called when Uninterruptible==true, got %d", cancelCalls.Load())
	}
	if cmd != nil || m.quitting {
		t.Fatalf("Ctrl+C during Uninterruptible rollback must NOT return tea.Quit (cmd=%v quitting=%v)", cmd != nil, m.quitting)
	}

	// Press q -> must NOT cancel and must NOT emit tea.Quit!
	mod, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	m = mod.(ReportModel)
	if cancelCalls.Load() != 0 || cmd != nil || m.quitting {
		t.Fatalf("q during Uninterruptible rollback must be refused (cancel=%d cmd=%v quitting=%v)", cancelCalls.Load(), cmd != nil, m.quitting)
	}

	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "Completing rollback safely — do not interrupt") {
		t.Fatalf("expected uninterruptible rollback warning banner:\n%s", plain)
	}

	// Once Uninterruptible clears, Ctrl+C invokes Cancel (still without quitting the TUI).
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev:     TaskEvent{Phase: PhaseVerify, Uninterruptible: false, StatusLine: "Verifying"},
	})
	m = mod.(ReportModel)
	mod, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = mod.(ReportModel)
	if cancelCalls.Load() != 1 {
		t.Fatalf("expected Cancel invoked once after Uninterruptible cleared, got %d", cancelCalls.Load())
	}
	if m.quitting {
		t.Fatalf("Ctrl+C on cancelable task must cancel task, not quit TUI")
	}
	_ = cmd
}

func TestTaskModalFailureAutoExpandsAndUnpinOffersRetryCTA(t *testing.T) {
	rec := makeTaskTestRecord(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	var starts []TaskRequest
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			starts = append(starts, req)
			evCh := make(chan TaskEvent, 4)
			doneCh := make(chan struct{})
			close(doneCh)
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
	})

	// Part 1: Failure auto-expands log sheet with pinned Error: + [r] Retry + [y] Copy error.
	_ = m.startTask(TaskRequest{Kind: TaskUpgrade, Title: "Upgrade Cursor"})
	mod, _ := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase:    PhaseFailed,
			LogLines: []string{"==> Upgrading cursor", "Error: SHA256 mismatch"},
			Done: &TaskOutcome{
				Kind: TaskUpgrade,
				Err:  errors.New("SHA256 mismatch"),
			},
		},
	})
	m = mod.(ReportModel)

	if !m.taskModal.expanded {
		t.Fatal("expected failure to auto-expand taskModal log sheet")
	}
	failPlain := ansi.Strip(m.View())
	for _, want := range []string{"Error:", "SHA256 mismatch", "Retry", "Copy error", "Collapse", "Close"} {
		if !strings.Contains(failPlain, want) {
			t.Errorf("failure modal missing %q:\n%s", want, failPlain)
		}
	}

	// Pressing 'y' returns a clipboard copy command.
	mod, copyCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	m = mod.(ReportModel)
	if copyCmd == nil {
		t.Fatal("expected [y] on failed taskModal to return copyToClipboardCmd")
	}

	// Pressing 'r' retries the failed task request.
	mod, retryCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = mod.(ReportModel)
	if retryCmd == nil || len(starts) != 2 || starts[1].Kind != TaskUpgrade {
		t.Fatalf("expected [r] on failed taskModal to restart TaskUpgrade, starts=%+v", starts)
	}

	// Part 2: TaskUnpin success promotes [r] Retry step and dispatches TaskRetry on 'r'.
	m.taskModal = nil
	_ = m.startTask(TaskRequest{
		Kind:        TaskUnpin,
		Title:       "Unpin ada-url",
		UnpinTokens: []string{"ada-url"},
		StepIDs:     []string{"brew-upgrade"},
	})
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done: &TaskOutcome{
				Kind:        TaskUnpin,
				Summary:     "Unpinned ada-url",
				Unpinned:    []string{"ada-url"},
				RetryStepID: "brew-upgrade",
			},
		},
	})
	m = mod.(ReportModel)
	okPlain := ansi.Strip(m.View())
	if !strings.Contains(okPlain, "Retry step") {
		t.Fatalf("expected TaskUnpin success card to promote '[r] Retry step':\n%s", okPlain)
	}
	if m.taskModal.expanded {
		t.Fatal("expected TaskUnpin success summary to stay collapsed")
	}

	mod, stepRetryCmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = mod.(ReportModel)
	if stepRetryCmd == nil || len(starts) != 4 || starts[3].Kind != TaskRetry {
		t.Fatalf("expected [r] after TaskUnpin to launch TaskRetry, starts=%+v", starts)
	}
	if len(starts[3].StepIDs) != 1 || starts[3].StepIDs[0] != "brew-upgrade" {
		t.Fatalf("expected TaskRetry for brew-upgrade, got %+v", starts[3].StepIDs)
	}
}

func TestTaskEventDoneRespectsTargetRunStartAndReanchorsCursors(t *testing.T) {
	t1 := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)

	run1 := makeTaskTestRecord(t1)
	run2 := makeTaskTestRecord(t2)
	run2.Steps[0].Summary = "historical run2 error"
	run2.Steps[0].LogLines = []string{"historical log line"}

	rbA := &state.RollbackRecord{ID: "rb-a", Name: "jq", Kind: "formula", OldVer: "1.7.0", NewVer: "1.7.1", Status: "active"}
	rbB := &state.RollbackRecord{ID: "rb-b", Name: "bat", Kind: "formula", OldVer: "0.24", NewVer: "0.25", Status: "active"}
	rbNew := &state.RollbackRecord{ID: "rb-new", Name: "fd", Kind: "formula", OldVer: "9.0", NewVer: "10.0", Status: "active"}
	loadCount := 0
	var apRefreshCalls atomic.Int32
	var persisted []*state.RunRecord

	m := NewReportModel(run1, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			evCh := make(chan TaskEvent, 4)
			doneCh := make(chan struct{})
			close(doneCh)
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) {
			loadCount++
			if loadCount == 1 {
				return []*state.RollbackRecord{rbA, rbB}, nil
			}
			// New record prepended at index 0 -> rbB shifts from idx 1 to idx 2!
			return []*state.RollbackRecord{rbNew, rbA, rbB}, nil
		},
		PersistRun: func(r *state.RunRecord) {
			persisted = append(persisted, r)
		},
		Autopilot: AutopilotActions{
			Refresh: func() AutopilotSnapshot {
				apRefreshCalls.Add(1)
				return AutopilotSnapshot{Mode: "smart-apply", Installed: true, LastRun: "just now"}
			},
		},
	})
	m.histLoaded = true
	m.histRuns = []*state.RunRecord{run1, run2}

	// Open rollback inspector and select rbB (index 1).
	m.openRollbackInspector("")
	m.rollbackCur = 1
	// Also initialize autopilotMod so we can verify m.autopilotMod.snap sync.
	m.autopilotMod = NewAutopilotModel(AutopilotSnapshot{Mode: "prefetch"}, m.theme, false, m.actions.Autopilot)
	m.overlay = overlayAutopilot

	// Switch report view to historical Run #2 (run2)!
	m.loadRunIntoReport(run2, false, 2)

	// Start task stamped with Run #1's TargetRunStart (t1).
	_ = m.startTask(TaskRequest{
		Kind:           TaskRetry,
		Title:          "Retry brew-upgrade",
		StepIDs:        []string{"brew-upgrade"},
		TargetRunStart: t1,
	})

	// Deliver TaskEvent.Done for Run #1 while Run #2 is loaded in Tab 7.
	newRec := state.StepRecord{
		Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Lane: state.LaneBrew,
		Status: state.StatusOK, Summary: "upgraded cleanly", DurationSec: 4,
		LogLines: []string{"retry success line 1", "retry needle match"},
	}
	mod, doneCmd := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done: &TaskOutcome{
				Kind:    TaskRetry,
				Summary: "Retried brew-upgrade",
				Retry:   &RetryExecResult{StepIDs: []string{"brew-upgrade"}, Records: []state.StepRecord{newRec}},
			},
		},
	})
	m = mod.(ReportModel)

	// 1. Autopilot.Refresh MUST be async via tea.Cmd (not synchronous in Update!).
	if apRefreshCalls.Load() != 0 {
		t.Fatalf("Autopilot.Refresh must NOT block synchronously in Update(), calls=%d", apRefreshCalls.Load())
	}

	// 2. Historical Run #2 (m.histRuns[1] / m.rec) must be UNTOUCHED!
	if m.histRuns[1].Steps[0].Status != state.StatusFail || m.histRuns[1].Steps[0].Summary != "historical run2 error" {
		t.Fatalf("historical Run #2 was mutated: %+v", m.histRuns[1].Steps[0])
	}
	// 3. Target Run #1 (m.histRuns[0]) MUST be patched and persisted!
	if m.histRuns[0].Steps[0].Status != state.StatusOK || m.histRuns[0].Result != "ok" {
		t.Fatalf("target Run #1 was not patched: status=%v result=%q", m.histRuns[0].Steps[0].Status, m.histRuns[0].Result)
	}
	if len(persisted) != 1 || persisted[0] != run1 {
		t.Fatalf("expected PersistRun called for run1 only, got %v", persisted)
	}

	// 4. Rollback cursor must be re-anchored by RollbackRecord.ID (rbB moved 1 -> 2).
	if m.rollbackCur != 2 || m.rollbackList[m.rollbackCur].ID != "rb-b" {
		t.Fatalf("expected rollbackCur re-anchored to rb-b at index 2, got cur=%d listLen=%d", m.rollbackCur, len(m.rollbackList))
	}

	// 5. Execute returned async tea.Cmd -> delivers autopilotRefreshedMsg -> updates m.autopilotSnap & m.autopilotMod.snap!
	for _, msg := range runCmdBatchForMsg(doneCmd) {
		mod, _ = m.Update(msg)
		m = mod.(ReportModel)
	}
	if apRefreshCalls.Load() != 1 {
		t.Fatalf("expected async Autopilot.Refresh to run once via tea.Cmd, got %d", apRefreshCalls.Load())
	}
	if m.autopilotSnap == nil || m.autopilotSnap.Mode != "smart-apply" {
		t.Fatalf("expected m.autopilotSnap updated to smart-apply, got %+v", m.autopilotSnap)
	}
	if m.autopilotMod.snap.Mode != "smart-apply" || m.autopilotMod.snap.LastRun != "just now" {
		t.Fatalf("expected m.autopilotMod.snap synced when overlayAutopilot open, got %+v", m.autopilotMod.snap)
	}

	// 6. When retry targets the currently viewed run, m.allLogs & m.logMatchIdx MUST rebuild!
	m.loadRunIntoReport(run2, false, 2)
	m.query = "needle"
	m.taskModal = nil
	_ = m.startTask(TaskRequest{
		Kind:           TaskRetry,
		Title:          "Retry run2",
		StepIDs:        []string{"brew-upgrade"},
		TargetRunStart: t2,
	})
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done: &TaskOutcome{
				Kind:  TaskRetry,
				Retry: &RetryExecResult{StepIDs: []string{"brew-upgrade"}, Records: []state.StepRecord{newRec}},
			},
		},
	})
	m = mod.(ReportModel)
	foundNeedle := false
	for _, ln := range m.allLogs {
		if strings.Contains(ln, "retry needle match") {
			foundNeedle = true
			break
		}
	}
	if !foundNeedle {
		t.Fatalf("expected m.allLogs rebuilt with new retry logs, got %v", m.allLogs)
	}
	if len(m.logMatchIdx) != 1 {
		t.Fatalf("expected m.logMatchIdx rebuilt with 1 match for 'needle', got %v", m.logMatchIdx)
	}
}

func TestAutopilotStandaloneUsesStartFlushTask(t *testing.T) {
	evCh := make(chan TaskEvent, 8)
	doneCh := make(chan struct{})
	defer close(doneCh)

	var startCalls atomic.Int32
	var refreshCalls atomic.Int32
	snap := AutopilotSnapshot{
		Mode:      "smart-apply",
		Installed: true,
		Staged: []state.StagedCask{
			{Token: "cursor", AppName: "Cursor", OldVer: "0.45", NewVer: "0.46"},
		},
	}
	a := NewAutopilotModel(snap, NewTheme(ModeColor), true, AutopilotActions{
		FlushCandidates: func() []CachedUpgradeTarget {
			return []CachedUpgradeTarget{{AppName: "Cursor", Name: "cursor", Kind: "cask", OldVer: "0.45", NewVer: "0.46"}}
		},
		StartFlushTask: func(ctx context.Context, _ []CachedUpgradeTarget) (*TaskHandle, error) {
			startCalls.Add(1)
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
		Refresh: func() AutopilotSnapshot {
			refreshCalls.Add(1)
			return AutopilotSnapshot{Mode: "smart-apply", Installed: true}
		},
	})

	// Press 'U', confirm with 'y' -> modalTask via StartFlushTask (zero tea.Exec).
	mod, _ := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'U'}})
	mod, cmd := mod.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	a = mod.(AutopilotModel)
	if startCalls.Load() != 1 || a.taskModal == nil || cmd == nil {
		t.Fatalf("expected StartFlushTask launched in modalTask (calls=%d modal=%v cmd=%v)", startCalls.Load(), a.taskModal != nil, cmd != nil)
	}

	// Stream progress & completion.
	mod, _ = a.Update(taskEventMsg{
		taskID: a.taskModal.id,
		ev:     TaskEvent{Phase: PhaseFetch, StatusLine: "Applying Cursor 0.46"},
	})
	a = mod.(AutopilotModel)
	viewRun := ansi.Strip(a.View())
	if !strings.Contains(viewRun, "Applying Cursor 0.46") {
		t.Fatalf("standalone Autopilot View missing modalTask status:\n%s", viewRun)
	}

	mod, doneCmd := a.Update(taskEventMsg{
		taskID: a.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done: &TaskOutcome{
				Kind:    TaskUpgrade,
				Summary: "Applied 1 cached update",
				BatchCached: &BatchCachedExecResult{
					Upgraded: []CachedUpgradeTarget{{AppName: "Cursor", Name: "cursor", Kind: "cask"}},
				},
			},
		},
	})
	a = mod.(AutopilotModel)
	for _, msg := range runCmdBatchForMsg(doneCmd) {
		mod, _ = a.Update(msg)
		a = mod.(AutopilotModel)
	}
	if refreshCalls.Load() != 1 {
		t.Fatalf("expected async Refresh called after flush done, got %d", refreshCalls.Load())
	}
	if len(a.snap.Staged) != 0 {
		t.Fatalf("expected staged casks cleared after refresh, got %d", len(a.snap.Staged))
	}

	// Enter closes finished modal without quitting standalone Autopilot.
	mod, closeCmd := a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	a = mod.(AutopilotModel)
	if a.taskModal != nil || a.quitting || closeCmd != nil {
		t.Fatalf("expected Enter to close finished taskModal without quitting (modal=%v quitting=%v)", a.taskModal != nil, a.quitting)
	}
}

func TestTab2InitialCursorAndSparseCurrentGrid(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	rec := &state.RunRecord{
		Version:      "6.4.0",
		Start:        now,
		End:          now.Add(8 * time.Second),
		DurationSec:  8,
		Result:       "ok",
		TotalChanges: 1,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew", Lane: state.LaneBrew,
				Status: state.StatusOK,
				Changes: []state.Change{
					{Group: "Homebrew formulae", Name: "jq", Display: "jq 1.7.0 -> 1.7.1"},
				},
				Current: []state.CurrentItem{
					{Name: "Homebrew", Version: "4.4.0"},
					{Name: "Git", Version: "2.47.1"},
					{Name: "Go", Version: "1.26.0"},
					{Name: "Node", Version: "22.12.0"},
				},
			},
		},
	}

	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) { return nil, nil },
	})
	if m.chgCursor != 1 {
		t.Fatalf("expected initial chgCursor=1 (first item row), got %d", m.chgCursor)
	}
	m.activeTab = tabChanges
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "VERIFIED CURRENT (4)") {
		t.Fatalf("expected sparse Tab 2 Changes to show 'VERIFIED CURRENT (4)' muted grid:\n%s", plain)
	}
	if !strings.Contains(plain, "brew-upgrade") || !strings.Contains(plain, "Policy:") {
		t.Fatalf("expected Tab 2 bottom inspector strip with step & policy:\n%s", plain)
	}

	// Explicit chgCursor = 0 set by callers/tests must be preserved on render.
	m.chgCursor = 0
	_ = m.View()
	if m.chgCursor != 0 {
		t.Fatalf("expected explicit chgCursor=0 preserved, got %d", m.chgCursor)
	}
}

func TestTaskModalLogRingCapAndASCIIPurity(t *testing.T) {
	rec := makeTaskTestRecord(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	m := NewReportModel(rec, NewThemeWithIcons(ModeASCII, IconASCII), 100, 30, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			evCh := make(chan TaskEvent, 4)
			doneCh := make(chan struct{})
			close(doneCh)
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
	})
	_ = m.startTask(TaskRequest{Kind: TaskRetry, Title: "Retry brew-upgrade"})

	big := make([]string, 2500)
	for i := range big {
		big[i] = fmt.Sprintf("line-%04d", i)
	}
	mod, _ := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev:     TaskEvent{Phase: PhaseInstall, LogLines: big, NoiseFolded: 2},
	})
	m = mod.(ReportModel)

	if len(m.taskModal.logLines) != taskLogMaxLines {
		t.Fatalf("expected ring-capped logLines=%d, got %d", taskLogMaxLines, len(m.taskModal.logLines))
	}
	if m.taskModal.logLines[0] != "line-0500" || m.taskModal.logLines[taskLogMaxLines-1] != "line-2499" {
		t.Fatalf("unexpected ring window: first=%q last=%q", m.taskModal.logLines[0], m.taskModal.logLines[taskLogMaxLines-1])
	}
	if m.taskModal.totalLogCount != 2500 {
		t.Fatalf("expected totalLogCount=2500, got %d", m.taskModal.totalLogCount)
	}

	v := m.View()
	if strings.Contains(v, "\x1b") {
		t.Fatalf("ModeASCII taskModal view must contain zero ANSI escapes")
	}
	for i := 0; i < len(v); i++ {
		if v[i] > 0x7F {
			t.Fatalf("ModeASCII taskModal view contains non-ASCII byte 0x%02x at offset %d", v[i], i)
		}
	}
}

func TestConfirmedActionsRouteToStartTaskAndClickOutsidePolicy(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	rec := makeTaskTestRecord(now)

	var started []TaskRequest
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			started = append(started, req)
			evCh := make(chan TaskEvent, 4)
			doneCh := make(chan struct{})
			close(doneCh)
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
	})

	cases := []struct {
		cs   confirmState
		want TaskKind
	}{
		{confirmState{kind: confirmAdopt, appName: "AnyDesk", cask: "anydesk"}, TaskAdopt},
		{confirmState{kind: confirmBatchAdopt, targets: []AdoptTarget{{AppName: "A", Cask: "a"}}}, TaskAdopt},
		{confirmState{kind: confirmDeferredUpgrade, appName: "Cursor", cask: "cursor", pkgKind: "cask"}, TaskUpgrade},
		{confirmState{kind: confirmBatchCached, cachedTargets: []CachedUpgradeTarget{{Name: "jq", Kind: "formula"}}}, TaskUpgrade},
		{confirmState{kind: confirmMigrate, migrateOld: "old", migrateNew: "new", pkgKind: "formula"}, TaskMigrate},
		{confirmState{kind: confirmRollback, rollbackRec: &state.RollbackRecord{ID: "r1", Name: "jq"}}, TaskRollback},
		{confirmState{kind: confirmRetry, stepIDs: []string{"brew-upgrade"}}, TaskRetry},
		{confirmState{kind: confirmUnpin, unpinTargets: []string{"ada-url", "node"}, stepIDs: []string{"brew-upgrade"}}, TaskUnpin},
	}

	for i, tc := range cases {
		m.taskModal = nil
		m.confirm = tc.cs
		key := tea.KeyMsg{Type: tea.KeyEnter}
		if tc.cs.needsExplicitYes() {
			key = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}}
		}
		mod, cmd := m.Update(key)
		m = mod.(ReportModel)
		if cmd == nil || m.taskModal == nil {
			t.Fatalf("case %d (%v): expected modalTask started", i, tc.want)
		}
		if len(started) != i+1 || started[i].Kind != tc.want {
			t.Fatalf("case %d: got kind %q, want %q", i, started[len(started)-1].Kind, tc.want)
		}
		if !started[i].TargetRunStart.Equal(now) {
			t.Fatalf("case %d: expected TargetRunStart=%v, got %v", i, now, started[i].TargetRunStart)
		}
	}

	// Click outside while running is a no-op (prevents accidental abort).
	mod, _ := m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 1, Y: 1})
	m = mod.(ReportModel)
	if m.taskModal == nil {
		t.Fatal("click outside while modalTask is running must be a no-op")
	}

	// Once done, click outside closes modalTask cleanly.
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev:     TaskEvent{Phase: PhaseDone, Done: &TaskOutcome{Kind: TaskUnpin, Summary: "Unpinned"}},
	})
	m = mod.(ReportModel)
	mod, _ = m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 1, Y: 1})
	m = mod.(ReportModel)
	if m.taskModal != nil {
		t.Fatal("click outside finished modalTask must close it")
	}
}

func TestTaskModalCollapsedFailureCtrlCCloseAndNilSendAuth(t *testing.T) {
	rec := makeTaskTestRecord(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC))
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask: func(ctx context.Context, req TaskRequest) (*TaskHandle, error) {
			evCh := make(chan TaskEvent, 4)
			doneCh := make(chan struct{})
			close(doneCh)
			return &TaskHandle{Events: evCh, Done: doneCh, Cancel: func() {}}, nil
		},
	})

	_ = m.startTask(TaskRequest{Kind: TaskUpgrade, Title: "Upgrade Cursor"})
	// Verify submitting password when handle.SendAuth is nil clears PasswordBuf safely.
	mod, _ := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev:     TaskEvent{Phase: PhaseAuth, NeedAuth: &AuthPromptReq{Mode: AuthPassword, Reason: "Test"}},
	})
	m = mod.(ReportModel)
	for _, r := range "secret" {
		mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		m = mod.(ReportModel)
	}
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = mod.(ReportModel)
	if m.taskModal.pw.Len() != 0 {
		t.Fatalf("expected PasswordBuf cleared even when SendAuth is nil, len=%d", m.taskModal.pw.Len())
	}

	// Deliver failure -> auto-expands -> press [l] to collapse -> must show fail glyph + error, NOT green OK / "Upgrade complete".
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase:    PhaseFailed,
			LogLines: []string{"Error: SHA256 mismatch"},
			Done:     &TaskOutcome{Kind: TaskUpgrade, Err: errors.New("SHA256 mismatch")},
		},
	})
	m = mod.(ReportModel)
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	m = mod.(ReportModel)
	if m.taskModal.expanded {
		t.Fatal("expected [l] to collapse failed modalTask")
	}
	collapsed := ansi.Strip(m.View())
	if !strings.Contains(collapsed, "SHA256 mismatch") {
		t.Fatalf("collapsed failed modalTask missing error text:\n%s", collapsed)
	}
	if strings.Contains(collapsed, "Upgrade complete") || strings.Contains(collapsed, "✔") {
		t.Fatalf("collapsed failed modalTask must NOT render green OK / Upgrade complete:\n%s", collapsed)
	}

	// Ctrl+C closes completed modalTask without quitting ReportModel.
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m = mod.(ReportModel)
	if m.taskModal != nil || m.quitting {
		t.Fatalf("expected Ctrl+C to close completed modalTask without quitting (modal=%v quitting=%v)", m.taskModal != nil, m.quitting)
	}
}

func TestReconcileRetryBeforeTab5LoadsAndTaskUnpinClearsPinnedVulns(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	logPath := filepath.Join(t.TempDir(), "pre-retry.log")
	if err := os.WriteFile(logPath, []byte("[brew-upgrade] pre-retry stale line\n[other-step] other step preserved\n"), 0o600); err != nil {
		t.Fatalf("write log: %v", err)
	}
	rec := &state.RunRecord{
		Version: "6.4.0", Start: now, Result: "failed", LogPath: logPath,
		Steps: []state.StepRecord{
			{
				Index: 1, ID: "brew-upgrade", ShortName: "Homebrew", Lane: state.LaneBrew, Status: state.StatusFail,
				Problems: []state.Problem{{Severity: state.StatusFail, Message: "brew-upgrade failed"}},
				FormulaVulns: []state.FormulaVuln{
					{Formula: "openssl@3", Pinned: true, MaxSeverity: state.SeverityHigh, FixAvailable: true},
					{Formula: "curl", Pinned: true, MaxSeverity: state.SeverityHigh, FixAvailable: true},
				},
			},
			{Index: 2, ID: "other-step", ShortName: "Other", Lane: state.LaneToolchains, Status: state.StatusOK},
		},
	}

	var persisted int
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 34, ReportActions{
		StartTask:  noopStartTask,
		PersistRun: func(*state.RunRecord) { persisted++ },
	})
	if m.logsLoaded {
		t.Fatal("expected logsLoaded=false before Tab 5 visited")
	}

	// 1. Retry BEFORE Tab 5 loads must call ensureLogsLoaded() so visiting Tab 5 later does NOT overwrite retried logs!
	_ = m.startTask(TaskRequest{Kind: TaskRetry, StepIDs: []string{"brew-upgrade"}, TargetRunStart: now})
	mod, _ := m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done: &TaskOutcome{
				Kind: TaskRetry,
				Retry: &RetryExecResult{
					StepIDs: []string{"brew-upgrade"},
					Records: []state.StepRecord{{
						Index: 1, ID: "brew-upgrade", ShortName: "Homebrew", Lane: state.LaneBrew, Status: state.StatusOK,
						LogLines:     []string{"fresh retry line"},
						FormulaVulns: rec.Steps[0].FormulaVulns,
					}},
				},
			},
		},
	})
	m = mod.(ReportModel)
	m.taskModal = nil
	if !m.logsLoaded {
		t.Fatal("expected logsLoaded=true after TaskRetry reconcile")
	}
	// Visit Tab 5 now: retried logs must remain intact and other-step logs must be preserved.
	mod, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'5'}})
	m = mod.(ReportModel)
	if got := strings.Join(m.logsByStep["brew-upgrade"], "\n"); got != "fresh retry line" {
		t.Fatalf("Tab 5 overwrote retried logs: got %q, want %q", got, "fresh retry line")
	}
	if got := strings.Join(m.logsByStep["other-step"], "\n"); got != "other step preserved" {
		t.Fatalf("expected other-step logs preserved from LogPath, got %q", got)
	}

	// 2. TaskUnpin clears Pinned=false on matching FormulaVulns in targetRec and persists only when mutated.
	persistedBefore := persisted
	_ = m.startTask(TaskRequest{Kind: TaskUnpin, UnpinTokens: []string{"openssl@3"}, TargetRunStart: now})
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done:  &TaskOutcome{Kind: TaskUnpin, Summary: "Unpinned openssl@3", Unpinned: []string{"openssl@3"}},
		},
	})
	m = mod.(ReportModel)
	m.taskModal = nil
	if rec.Steps[0].FormulaVulns[0].Pinned {
		t.Fatal("expected openssl@3 FormulaVuln.Pinned cleared to false after TaskUnpin")
	}
	if !rec.Steps[0].FormulaVulns[1].Pinned {
		t.Fatal("expected unrelated curl FormulaVuln.Pinned to remain true")
	}
	if persisted != persistedBefore+1 {
		t.Fatalf("expected PersistRun called once after TaskUnpin mutation, got delta=%d", persisted-persistedBefore)
	}
	for _, it := range m.digest.AttentionItems {
		if it.PackageName == "openssl@3" && it.Pinned {
			t.Fatalf("expected refreshed digest item for openssl@3 to have Pinned=false, got %+v", it)
		}
	}

	// Unpinning a non-vulnerable formula does not mutate FormulaVulns and must not trigger PersistRun.
	persistedBefore = persisted
	_ = m.startTask(TaskRequest{Kind: TaskUnpin, UnpinTokens: []string{"ada-url"}, TargetRunStart: now})
	mod, _ = m.Update(taskEventMsg{
		taskID: m.taskModal.id,
		ev: TaskEvent{
			Phase: PhaseDone,
			Done:  &TaskOutcome{Kind: TaskUnpin, Summary: "Unpinned ada-url", Unpinned: []string{"ada-url"}},
		},
	})
	m = mod.(ReportModel)
	if persisted != persistedBefore {
		t.Fatalf("expected no PersistRun when TaskUnpin did not mutate FormulaVulns, got delta=%d", persisted-persistedBefore)
	}
}
