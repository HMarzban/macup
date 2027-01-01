package triage

import (
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

// SourceForStep maps a step ID to the cached source its findings belong to.
func SourceForStep(stepID string) string {
	switch stepID {
	case "brew-upgrade":
		return state.SourceHomebrew
	case "apps-audit":
		return state.SourceApps
	case "macos-updates":
		return state.SourceMacOS
	default:
		return stepID
	}
}

// sourceForKind places entries that do not name their source (older caches).
func sourceForKind(kind string) string {
	switch kind {
	case KindFormula, KindCask:
		return state.SourceHomebrew
	case KindApp:
		return state.SourceApps
	case KindMacOS, KindCLT:
		return state.SourceMacOS
	case KindMAS:
		return state.SourceMAS
	case KindDeprecated:
		return state.SourceHomebrewDeprecated
	default:
		return KindOther
	}
}

// stepScan reads from one step record whether its listing completed.
func stepScan(st state.StepRecord) state.SourceStatus {
	failed := func(reason string) state.SourceStatus {
		return state.SourceStatus{State: state.SourceFailed, Reason: state.ToASCIIPlain(reason)}
	}
	notChecked := state.SourceStatus{State: state.SourceNotChecked}
	switch st.Status {
	case state.StatusFail:
		return failed(fallback(st.Summary, "step failed"))
	case state.StatusPending, state.StatusRunning:
		return notChecked
	case state.StatusSkip:
		switch {
		case st.Summary == "cancelled":
			return failed(notStarted)
		case strings.HasPrefix(st.Summary, "skipped (") && strings.HasSuffix(st.Summary, " failed)"):
			return failed(st.Summary)
		case st.Scan == nil && st.PendingUpdates == 0 && len(st.Changes) == 0:
			return notChecked
		}
	}
	if st.Scan != nil {
		return *st.Scan
	}
	if st.Incomplete {
		reason := "check did not complete"
		if len(st.Problems) > 0 {
			reason = st.Problems[0].Message
		}
		return failed(reason)
	}
	return state.SourceStatus{State: state.SourceOK}
}

// sourcesFromRun reports, per source, whether this run completed it.
func sourcesFromRun(rec *state.RunRecord, now time.Time) map[string]state.SourceStatus {
	at := rec.End
	if at.IsZero() {
		at = rec.Start
	}
	if at.IsZero() {
		at = now
	}
	out := make(map[string]state.SourceStatus)
	set := func(name string, s state.SourceStatus) {
		if s.State == state.SourceOK {
			s.CheckedAt = at
		}
		out[name] = s
	}
	listGap := homebrewListGap(rec)
	for _, st := range rec.Steps {
		if st.ID == "" || st.ID == "brew-update" {
			continue
		}
		scan := stepScan(st)
		if st.ID == "brew-upgrade" && listGap != "" && scan.State == state.SourceOK {
			scan = state.SourceStatus{State: state.SourceFailed, Reason: listGap}
		}
		set(SourceForStep(st.ID), scan)

		security := ""
		switch st.ID {
		case "brew-upgrade":
			security = state.SourceHomebrewSecurity
		case "macos-updates":
			security = state.SourceMacOSSecurity
		}
		// The run-wide flag also needs macOS reporting; a step that recorded its
		// own lookup still counts.
		if security == "" || (st.Advisory == nil && !rec.SecurityChecksEnabled) {
			continue
		}
		if st.Advisory != nil && scan.State != state.SourceNotChecked {
			set(security, *st.Advisory)
		} else {
			set(security, scan)
		}
	}
	return out
}

const listIncomplete = "the list may be incomplete"

// notStarted is the reason of a step that a stopped run never reached.
const notStarted = "run was interrupted"

// homebrewListGap explains why the outdated list cannot be fully trusted, or
// returns "" when the update step completed.
func homebrewListGap(rec *state.RunRecord) string {
	for _, st := range rec.Steps {
		if st.ID != "brew-update" || (st.Status != state.StatusFail && !st.Incomplete) {
			continue
		}
		commandFailed := st.Status == state.StatusFail || slices.ContainsFunc(st.FailedPackages, func(f state.FailedPackage) bool {
			return f.Name == "brew update"
		})
		if commandFailed {
			return "brew update failed; the list may be out of date"
		}
		return "Homebrew reported a problem; " + listIncomplete
	}
	return ""
}
