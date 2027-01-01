package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

func undoModel(t *testing.T) ReportModel {
	t.Helper()
	rec := &state.RunRecord{
		Version: "6.5.0", Result: "ok", TotalSteps: 1, SelectedSteps: 1, TotalChanges: 2,
		Start: time.Date(2026, 12, 28, 10, 0, 0, 0, time.Local),
		Steps: []state.StepRecord{{Index: 1, ID: "brew-upgrade", ShortName: "Homebrew upgrade", Status: state.StatusOK,
			Changes: []state.Change{
				{Group: "Formulae", Name: "openssl@3", Old: "3.3.2", New: "3.4.0", Display: "openssl@3 3.3.2 -> 3.4.0", SecurityFix: true},
				{Group: "Formulae", Name: "ripgrep", Old: "14.1.0", New: "14.1.1", Display: "ripgrep 14.1.0 -> 14.1.1"},
			}}},
	}
	snaps := []*state.RollbackRecord{{ID: "1", Kind: "formula", Name: "openssl@3", OldVer: "3.3.2", NewVer: "3.4.0", Status: "active",
		Timestamp: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}}
	return NewReportModel(rec, NewThemeWithIcons(ModeColor, IconUnicode), 100, 40, ReportActions{
		LoadRollbacks: func() ([]*state.RollbackRecord, []state.QuarantineEntry) { return snaps, nil },
		StartTask:     func(context.Context, TaskRequest) (*TaskHandle, error) { return doneHandle(), nil },
	})
}

func TestChangesSayWhetherASnapshotExists(t *testing.T) {
	m := press(t, undoModel(t), "2").(ReportModel)
	seen := map[string]bool{}
	for range 4 {
		out := ansi.Strip(m.View())
		switch {
		case strings.Contains(out, "Rollback: available"):
			seen["available"] = true
		case strings.Contains(out, "Rollback: no snapshot"):
			seen["none"] = true
		}
		m = press(t, m, "down").(ReportModel)
	}
	if !seen["available"] || !seen["none"] {
		t.Fatalf("inspector must tell both cases apart: %v", seen)
	}
}

func TestRollbackFilterNeverShowsAnotherPackage(t *testing.T) {
	m := undoModel(t)
	m.openRollbackInspector("ripgrep")
	out := ansi.Strip(m.View())
	if !strings.Contains(out, "No snapshot for ripgrep") || !strings.Contains(out, "show the others") || strings.Contains(out, "3.4.0 -> 3.3.2") {
		t.Fatalf("inspector:\n%s", out)
	}
	if got := press(t, m, "enter").(ReportModel); got.confirm.kind != confirmNone {
		t.Fatal("Enter opened a rollback for a different package")
	}
	if out := ansi.Strip(press(t, m, "a").(ReportModel).View()); !strings.Contains(out, "openssl@3") {
		t.Fatalf("a must show the others:\n%s", out)
	}
}

func TestRollbackDialogStatesPinAndSecurityLoss(t *testing.T) {
	m := undoModel(t)
	m.openRollbackInspector("openssl@3")
	m = press(t, m, "enter").(ReportModel)
	out := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(m.View()), "│", " ")), " ")
	for _, w := range []string{"pinned at 3.3.2", "removes a security fix"} {
		if !strings.Contains(out, w) {
			t.Errorf("dialog lacks %q:\n%s", w, out)
		}
	}
}

func TestMigrateDialogSaysTheBackupIsDeleted(t *testing.T) {
	box, _ := RenderPromptModal(confirmState{kind: confirmMigrate, pkgKind: "cask", migrateOld: "a", migrateNew: "b"}, NewThemeWithIcons(ModeColor, IconUnicode), 100)
	out := strings.Join(strings.Fields(strings.ReplaceAll(ansi.Strip(box), "│", " ")), " ")
	if !strings.Contains(out, "deleted when it succeeds") {
		t.Fatalf("migrate dialog:\n%s", out)
	}
}

func TestQuitAndUpdateNeedsY(t *testing.T) {
	c := confirmState{kind: confirmAdopt, adoptPrimary: adoptExecOpts{force: true, quitOpen: true}}
	if !c.needsExplicitYes() {
		t.Fatal("Enter must not quit an app")
	}
	c.adoptPrimary = adoptExecOpts{}
	if c.needsExplicitYes() {
		t.Fatal("linking an app keeps Enter")
	}
}

func TestDialogFromAnOlderRunNamesItsDate(t *testing.T) {
	m := undoModel(t)
	older := *m.rec
	m.loadRunIntoReport(&older, false, 2)
	m.confirm = confirmState{kind: confirmPin, cask: "ripgrep"}
	if out := ansi.Strip(m.View()); !strings.Contains(out, "28 Dec 10:00") || !strings.Contains(out, "older run") {
		t.Fatalf("dialog does not say it comes from an older run:\n%s", out)
	}
}
