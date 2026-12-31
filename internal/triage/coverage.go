package triage

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

var sourceLabels = map[string]string{
	state.SourceHomebrew:         "Homebrew check",
	state.SourceHomebrewSecurity: "Homebrew CVE check",
	state.SourceApps:             "App update check",
	state.SourceMacOS:            "macOS update check",
	state.SourceMacOSSecurity:    "Apple security feed check",
	state.SourceMAS:              "App Store check",
}

// SourceLabel is the user-facing name of an update source.
func SourceLabel(source string) string {
	return state.ToASCIIPlain(fallback(sourceLabels[source], source))
}

// SecurityUnverified reports that a security lookup is failing, so a low or
// zero security count proves nothing.
func (p *Projection) SecurityUnverified() bool {
	if p == nil {
		return false
	}
	return p.Sources[state.SourceHomebrewSecurity].State == state.SourceFailed ||
		p.Sources[state.SourceMacOSSecurity].State == state.SourceFailed
}

// OnlyUnconfirmed reports that the one thing missing is a fix the CVE lookup
// answered for but could not confirm, so another check would say the same.
func OnlyUnconfirmed(sources map[string]state.SourceStatus) bool {
	unconfirmed := false
	for name, s := range sources {
		switch {
		case s.State != state.SourceFailed:
		case name == state.SourceHomebrewSecurity && len(s.Unconfirmed) > 0:
			unconfirmed = true
		default:
			return false
		}
	}
	return unconfirmed
}

// FailedSourceNote is one line about a source that did not complete. A list
// that is only incomplete, or a lookup whose only gap is an unconfirmed fix, is
// not called a failed check.
func FailedSourceNote(source string, s state.SourceStatus) string {
	reason := state.ToASCIIPlain(s.Reason)
	switch {
	case reason == "":
		return SourceLabel(source) + " failed"
	case len(s.Unconfirmed) > 0:
		return SourceLabel(source) + ": " + reason
	case strings.HasSuffix(reason, listIncomplete):
		return reason
	}
	return SourceLabel(source) + " failed: " + reason
}

// CoverageNotes lists, in plain ASCII, what the cached results do not cover.
func (p *Projection) CoverageNotes() []string {
	if p == nil {
		return nil
	}
	var notes []string
	for _, name := range slices.Sorted(maps.Keys(p.Sources)) {
		s := p.Sources[name]
		if s.State == state.SourceFailed {
			note := FailedSourceNote(name, s)
			switch {
			case len(s.Unconfirmed) > 0: // the lookup did run
			case s.CheckedAt.IsZero():
				note += " (never completed)"
			default:
				note += " (last complete " + s.CheckedAt.Local().Format("2006-01-02 15:04") + ")"
			}
			notes = append(notes, note)
		}
		if name == state.SourceHomebrewSecurity && s.Skipped > 0 {
			noun := "formulae are"
			if s.Skipped == 1 {
				noun = "formula is"
			}
			notes = append(notes, fmt.Sprintf("%d %s not covered by the CVE check (tap or third-party)", s.Skipped, noun))
		}
		if note := state.UncoveredCVENote(s.Uncovered); name == state.SourceHomebrewSecurity && note != "" {
			notes = append(notes, note)
		}
	}
	return notes
}
