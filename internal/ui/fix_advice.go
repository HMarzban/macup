package ui

import (
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// canRetryStep reports whether --only accepts this record's ID.
func canRetryStep(id string) bool { return id != "pre-run" && id != "staged-apply" }

// retryCannotHelp reports that every problem of a step is one that running it
// again cannot clear.
func retryCannotHelp(st state.StepRecord) bool {
	return len(st.Problems) > 0 && len(st.FailedPackages) == 0 &&
		!slices.ContainsFunc(st.Problems, func(p state.Problem) bool { return p.Category != state.ProblemNoRetry })
}

// problemFixes picks from a step's commands those that belong with one of its
// problems, so that one package never carries another's command.
func problemFixes(st state.StepRecord, p state.Problem, fixes []string) []string {
	if p.Category == state.ProblemNoRetry {
		return nil
	}
	subject := p.Message
	for _, f := range st.FailedPackages {
		if len(f.Reason) > 8 && strings.Contains(p.Message, f.Reason) {
			subject += " " + f.Name
		}
	}
	var out []string
	for _, fix := range fixes {
		targets := commandPackages(fix)
		if len(targets) == 0 || slices.ContainsFunc(targets, func(name string) bool { return mentionsName(subject, name) }) {
			out = append(out, fix)
		}
	}
	return out
}

// commandPackages lists the packages a brew or macup command acts on.
func commandPackages(cmd string) []string {
	var out []string
	fields := strings.Fields(cmd)
	acting := false
	for i, f := range fields {
		switch {
		case f == "&&" || f == "brew" || f == "macup":
			acting = false
		case i > 0 && (fields[i-1] == "brew" || fields[i-1] == "macup"):
			acting = slices.Contains([]string{"upgrade", "reinstall", "install", "uninstall", "unpin", "fetch", "trust", "rollback"}, f)
		case acting && !strings.HasPrefix(f, "-"):
			out = append(out, f)
		}
	}
	return out
}

// onlySnoozed reports that all a step left undone is what the user snoozed.
func onlySnoozed(st state.StepRecord) bool {
	return st.Status != state.StatusFail && len(st.Problems) == 0 && len(st.FailedPackages) == 0 && len(st.DeferredCasks) > 0 &&
		!slices.ContainsFunc(st.DeferredCasks, func(d state.DeferredCask) bool { return d.Reason != "snoozed by user rule" })
}
