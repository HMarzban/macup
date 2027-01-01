package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

// otherParts counts the updates that have no category of their own under the
// tool that reported them ("1 Rust"), in the order first seen.
func otherParts(proj *triage.Projection) []string {
	var names []string
	count := map[string]int{}
	for _, it := range proj.Items {
		// A failed update is listed on its own and is not in the total.
		if it.Disposition != triage.DispActionable || it.Kind != triage.KindOther || it.Failed {
			continue
		}
		name := it.StepName
		if name == "" && it.Source != triage.KindOther {
			name = triage.SourceLabel(it.Source)
		}
		name = fallbackStr(name, "other")
		if count[name] == 0 {
			names = append(names, name)
		}
		count[name]++
	}
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = fmt.Sprintf("%d %s", count[name], name)
	}
	return parts
}

// partialVerdict names the steps whose listing did not complete.
func partialVerdict(rec *state.RunRecord) string {
	var names []string
	for _, st := range rec.Steps {
		name := fallbackStr(st.ShortName, st.ID)
		if st.Incomplete && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "Partial results"
	}
	if extra := len(names) - 2; extra > 0 {
		names = append(names[:2], fmt.Sprintf("+%d more", extra))
	}
	return "Partial results: " + strings.Join(names, ", ")
}

// partialPill is the header form of partialVerdict.
func partialPill(verdict string) string {
	if _, names, ok := strings.Cut(verdict, ": "); ok {
		return "PARTIAL: " + strings.ToUpper(names)
	}
	return "PARTIAL RESULTS"
}
