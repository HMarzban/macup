package ui

import (
	"slices"
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

// appendFailedPackageAttention lists every package or command that was tried
// and did not work. A warning already describing it becomes the failed item, so
// each one is listed once and keeps the fix commands the warning carried.
func appendFailedPackageAttention(secFails, fails, warns []AttentionItem, st state.StepRecord, nextID func(string) string) ([]AttentionItem, []AttentionItem) {
	for _, f := range st.FailedPackages {
		covers := func(it AttentionItem) bool {
			return it.StepID == st.ID &&
				(mentionsName(it.Detail, f.Name) || len(f.Reason) > 8 && strings.Contains(it.Detail, f.Reason))
		}
		if slices.ContainsFunc(secFails, covers) || slices.ContainsFunc(fails, covers) {
			continue
		}
		if i := slices.IndexFunc(warns, covers); i >= 0 {
			it := warns[i]
			warns = slices.Delete(warns, i, i+1)
			it.Kind, it.Severity = AttnFail, state.StatusFail
			fails = append(fails, it)
			continue
		}
		detail := failedPackageLine(f)
		fixes := collectFixes(st)
		if (f.Kind == "formula" || f.Kind == "cask") && state.IsValidBrewToken(f.Name) {
			fixes = []string{"brew upgrade --" + f.Kind + " " + f.Name}
		}
		fails = append(fails, AttentionItem{
			ID:          nextID("fail"),
			Kind:        AttnFail,
			Severity:    state.StatusFail,
			StepID:      st.ID,
			StepName:    st.ShortName,
			Title:       st.ShortName + ": " + detail,
			Detail:      detail,
			PackageName: f.Name,
			FixCommands: fixes,
		})
	}
	return fails, warns
}

func failedPackageLine(f state.FailedPackage) string {
	line := f.Name
	if f.OldVer != "" && f.NewVer != "" {
		line += " " + f.OldVer + " -> " + f.NewVer
	}
	return line + ": " + fallbackStr(f.Reason, "failed")
}

// withFailedPackages returns the step with each failed package among its
// problems, for the card and the Markdown report. The record is not changed.
func withFailedPackages(st state.StepRecord) state.StepRecord {
	if len(st.FailedPackages) == 0 {
		return st
	}
	st.Problems = slices.Clone(st.Problems)
	for _, f := range st.FailedPackages {
		i := slices.IndexFunc(st.Problems, func(p state.Problem) bool {
			return mentionsName(p.Message, f.Name) || len(f.Reason) > 8 && strings.Contains(p.Message, f.Reason)
		})
		if i < 0 {
			st.Problems = append(st.Problems, state.Problem{Severity: state.StatusFail, Message: failedPackageLine(f)})
			continue
		}
		st.Problems[i].Severity = state.StatusFail
	}
	return st
}

// mentionsName reports whether msg names a package as a whole word, so that
// "go" is not found inside "google-chrome".
func mentionsName(msg, name string) bool {
	if name == "" {
		return false
	}
	inName := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
			b == '-' || b == '_' || b == '@' || b == '+'
	}
	for from := 0; ; {
		i := strings.Index(msg[from:], name)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(name)
		if (i == 0 || !inName(msg[i-1])) && (end == len(msg) || !inName(msg[end])) {
			return true
		}
		from = i + 1
	}
}

// dropUpgradeCommands removes the suggestions to upgrade a package that has
// since been upgraded. A command that names other packages too stays.
func dropUpgradeCommands(fixes []string, kind string, matches func(string) bool) []string {
	return slices.DeleteFunc(slices.Clone(fixes), func(fix string) bool {
		i := strings.LastIndex(fix, "brew upgrade ")
		if i < 0 {
			return false
		}
		var names []string
		sameKind := false
		for _, arg := range strings.Fields(fix[i+len("brew upgrade "):]) {
			switch {
			case arg == "--"+kind:
				sameKind = true
			case !strings.HasPrefix(arg, "-"):
				names = append(names, arg)
			}
		}
		return sameKind && len(names) == 1 && matches(names[0])
	})
}

// clearFailedPackageOnRecord drops a failure, and the commands to upgrade the
// package, once it was upgraded.
func clearFailedPackageOnRecord(rec *state.RunRecord, step *state.StepRecord, matches func(string) bool, kind string) {
	step.FixHints = dropUpgradeCommands(step.FixHints, kind, matches)
	step.FailedPackages = slices.DeleteFunc(slices.Clone(step.FailedPackages), func(f state.FailedPackage) bool {
		if f.Kind != kind || !matches(f.Name) {
			return false
		}
		rec.Failures = slices.DeleteFunc(slices.Clone(rec.Failures), func(line string) bool {
			return line == f.Name+": "+f.Reason
		})
		return true
	})
}

// markedDisplay says which listed updates were undone later.
func markedDisplay(ch state.Change) string {
	if ch.RolledBack {
		return ch.Display + " (rolled back)"
	}
	return ch.Display
}
