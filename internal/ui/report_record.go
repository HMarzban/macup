package ui

import (
	"time"

	"github.com/HMarzban/macup/internal/state"
)

const reportStepID = "report-actions"

// appliedChanges lists what a finished report task changed on the Mac.
// A rollback is not here: it marks the run that made the update.
func appliedChanges(req TaskRequest, out *TaskOutcome) []state.Change {
	var changes []state.Change
	add := func(kind, name, oldVer, newVer, what string) {
		group := "Formulae"
		if kind != "formula" {
			group = "Casks"
		}
		if what == "" {
			what = name
			if oldVer != "" && newVer != "" {
				what += " " + oldVer + " -> " + newVer
			} else {
				what += " upgraded"
			}
		}
		changes = append(changes, state.Change{Group: group, Name: name, Old: oldVer, New: newVer, Display: what})
	}
	if d := out.Deferred; d != nil && d.Err == nil {
		var oldVer, newVer string
		if len(req.CachedTargets) == 1 {
			oldVer, newVer = req.CachedTargets[0].OldVer, req.CachedTargets[0].NewVer
		}
		add(d.Kind, d.Cask, oldVer, newVer, "")
	}
	if b := out.BatchCached; b != nil {
		for _, t := range b.Upgraded {
			add(t.Kind, t.Name, t.OldVer, t.NewVer, "")
		}
	}
	if mg := out.Migrate; mg != nil && mg.Err == nil {
		add(mg.Kind, mg.Replacement, "", "", mg.OldPkg+" -> "+mg.Replacement+" (migrated)")
	}
	if a := out.Adopt; a != nil && a.Err == nil && (a.Outcome.Status == "" || a.Outcome.Status == AdoptStatusAdopted) {
		add("cask", a.Cask, "", "", a.Cask+" adopted")
	}
	if b := out.BatchAdopt; b != nil {
		for _, cask := range b.Adopted {
			add("cask", cask, "", "", cask+" adopted")
		}
	}
	return changes
}

func appendReportChanges(rec *state.RunRecord, changes []state.Change) {
	rec.TotalChanges += len(changes)
	for i := range rec.Steps {
		if rec.Steps[i].ID == reportStepID {
			rec.Steps[i].Changes = append(rec.Steps[i].Changes, changes...)
			return
		}
	}
	rec.Steps = append(rec.Steps, state.StepRecord{
		Index: len(rec.Steps) + 1, ID: reportStepID, ShortName: "From report", Name: "Changes made from a report",
		Lane: state.LaneWrapup, Status: state.StatusOK, Changes: changes,
	})
}

// recordApplied keeps a report's changes in history. A run gets them appended;
// a check changed nothing and is not history, so they become their own entry.
// It reports whether target changed and needs saving.
func (m *ReportModel) recordApplied(target *state.RunRecord, changes []state.Change, notice string) bool {
	if len(changes) == 0 {
		return false
	}
	if target != nil && !target.DryRun {
		appendReportChanges(target, changes)
		warnRun(target, notice)
		if target == m.rec {
			m.digest = DigestRunWithRules(m.rec, m.rules, time.Now())
			if m.chgStepMap != nil {
				for _, c := range changes {
					m.chgStepMap[c.Group+"\x00"+c.Display] = reportStepID
				}
			}
		}
		return true
	}
	if m.actions.RecordAction == nil {
		return false
	}
	now := time.Now()
	entry := &state.RunRecord{Trigger: "report", Start: now, End: now, Result: "ok", TotalSteps: 1, SelectedSteps: 1}
	if target != nil {
		entry.Version, entry.Host, entry.MacOS = target.Version, target.Host, target.MacOS
	}
	appendReportChanges(entry, changes)
	warnRun(entry, notice)
	m.actions.RecordAction(entry)
	return false
}

// warnRun keeps a task's warning with a run, so that run no longer reads all good.
func warnRun(rec *state.RunRecord, notice string) {
	if notice == "" {
		return
	}
	rec.AddNotice(notice)
	if rec.Result == "ok" {
		rec.Result = "warnings"
	}
}
