package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/charmbracelet/lipgloss"
)

// Every change is confirmed with the facts: versions, major bumps, dependents,
// apps that will quit and password prompts. The report and the standalone
// Autopilot screen share this code so they offer the same list under the same
// rules.

// CachedUpgradeTarget identifies one pre-fetched cached cask or formula for batch apply ([U]).
type CachedUpgradeTarget struct {
	AppName string
	Name    string
	Kind    string // "cask" | "formula"

	OldVer, NewVer string
	Major          bool
	Running        bool
	NeedsSudo      bool
	Dependents     int
	Manual         bool // the user set this package to manual-only
	LeftOut        bool // not applied unless the user includes it
}

// ReviewTargets applies the user's rules to candidates for a batch apply:
// snoozed packages are dropped, and manual-only or major updates are listed
// but left out. Included packages come first.
func ReviewTargets(cands []CachedUpgradeTarget, rules *state.RuleSet, now time.Time) []CachedUpgradeTarget {
	if now.IsZero() {
		now = time.Now()
	}
	var out []CachedUpgradeTarget
	for _, t := range cands {
		keys := triage.CanonicalRuleKeys(t.Kind, t.Name, "")
		snoozed, _, policy := triage.CheckRule(rules, keys, t.NewVer, now)
		if snoozed {
			continue
		}
		t.Manual = policy == state.PolicyManualOnly
		t.Major = t.Major || state.IsMajorBump(t.OldVer, t.NewVer)
		t.LeftOut = t.Manual || t.Major
		out = append(out, t)
	}
	slices.SortStableFunc(out, func(a, b CachedUpgradeTarget) int {
		switch {
		case a.LeftOut == b.LeftOut:
			return 0
		case a.LeftOut:
			return 1
		default:
			return -1
		}
	})
	return out
}

func includedTargets(ts []CachedUpgradeTarget) []CachedUpgradeTarget {
	var out []CachedUpgradeTarget
	for _, t := range ts {
		if !t.LeftOut {
			out = append(out, t)
		}
	}
	return out
}

// targetFromAttention carries an Attention item's facts into a confirmation.
func targetFromAttention(it AttentionItem) CachedUpgradeTarget {
	name := fallbackStr(it.PackageName, it.HomebrewCask)
	return CachedUpgradeTarget{
		AppName:    it.AppName,
		Name:       name,
		Kind:       fallbackStr(it.PackageKind, "cask"),
		OldVer:     it.OldVer,
		NewVer:     it.NewVer,
		Major:      state.IsMajorBump(it.OldVer, it.NewVer),
		Running:    slices.Contains(it.RiskTags, state.TagRunningApp) || strings.Contains(strings.ToLower(it.Detail), "is running"),
		NeedsSudo:  it.NeedsSudo || slices.Contains(it.RiskTags, state.TagNeedsSudo),
		Dependents: it.DependentsCount,
	}
}

// changeNotes lists what applying t will do beyond changing its version.
func changeNotes(t CachedUpgradeTarget, withQuit bool) []string {
	var notes []string
	if t.Major {
		notes = append(notes, "MAJOR")
	}
	if t.Manual {
		notes = append(notes, "you set manual-only")
	}
	if withQuit && t.Kind == "cask" {
		switch {
		case t.Running:
			notes = append(notes, "will quit and reopen if running")
		case t.AppName != "":
			notes = append(notes, "quits if running")
		}
	}
	if t.NeedsSudo {
		notes = append(notes, "needs password")
	}
	if t.Dependents > 0 {
		notes = append(notes, pluralStr(t.Dependents, "dependent", "dependents"))
	}
	return notes
}

func versionArrow(t CachedUpgradeTarget) string {
	switch {
	case t.OldVer != "" && t.NewVer != "":
		return t.OldVer + " -> " + t.NewVer
	default:
		return fallbackStr(t.NewVer, t.OldVer)
	}
}

// needsExplicitYes marks the changes Enter must not confirm: several packages
// at once, a major upgrade, a migration, a rollback, anything that replaces an
// installed app and anything that touches a running app or says so.
func (c confirmState) needsExplicitYes() bool {
	if c.openWarning != "" || slices.ContainsFunc(c.cachedTargets, func(t CachedUpgradeTarget) bool { return t.Running }) {
		return true
	}
	switch c.kind {
	case confirmBatchCached, confirmBatchAdopt, confirmMigrate, confirmRollback, confirmUpdateAll:
		return true
	case confirmDeferredUpgrade:
		// A cask upgrade replaces the app.
		return c.pkgKind != "formula" || slices.ContainsFunc(c.cachedTargets, func(t CachedUpgradeTarget) bool { return t.Major })
	case confirmAdopt:
		// It replaces the app, may have to, or the app is open.
		return c.adoptPrimary.force || c.adoptPrimary.quitOpen || c.mayReplace || c.adoptAltKey == "u"
	case confirmRetry, confirmRetryAll:
		// These two steps upgrade apps. A re-check changes nothing.
		return !c.checkNote && slices.ContainsFunc(c.stepIDs, func(id string) bool { return id == "brew-upgrade" || id == "mas" })
	}
	return false
}

// yesKey is the key label on a confirmation's primary button.
func (c confirmState) yesKey() string {
	if c.needsExplicitYes() {
		return "y"
	}
	return "Enter/y"
}

// reviewKey handles selection keys in the batch dialog. It reports whether the
// key was consumed.
func (c *confirmState) reviewKey(key string) bool {
	n := len(c.cachedTargets)
	if c.kind != confirmBatchCached || n == 0 {
		return false
	}
	switch key {
	case "up", "k":
		c.reviewCur = (c.reviewCur + n - 1) % n
	case "down", "j":
		c.reviewCur = (c.reviewCur + 1) % n
	case " ", "space":
		ts := slices.Clone(c.cachedTargets)
		ts[c.reviewCur%n].LeftOut = !ts[c.reviewCur%n].LeftOut
		c.cachedTargets = ts
	default:
		return false
	}
	return true
}

const reviewMaxLines = 12

// reviewBody renders the checklist of a batch dialog. Each hit box toggles the
// row it covers.
func reviewBody(c confirmState, theme Theme, iw int) ([]string, []HitBox) {
	ascii := theme.IsASCII()
	clean := func(s string) string { return SanitizeText(s, ascii) }
	nameW, verW := 6, 0
	for _, t := range c.cachedTargets {
		nameW = maxInt(nameW, lipgloss.Width(clean(fallbackStr(t.AppName, t.Name))))
		verW = maxInt(verW, lipgloss.Width(clean(versionArrow(t))))
	}
	nameW = minInt(nameW, maxInt(12, iw/3))
	verW = minInt(verW, maxInt(16, iw/2))

	var lines []string
	var owner []int // row index behind each line, -1 for headings
	headed := false
	for i, t := range c.cachedTargets {
		if !headed && (t.Major || t.Manual) {
			headed = true
			lines, owner = append(lines, theme.LaneHdr.Render("  Left out")), append(owner, -1)
		}
		cursor, box := "  ", "[x] "
		if i == c.reviewCur {
			cursor = "> "
		}
		if t.LeftOut {
			box = "[ ] "
		}
		row := cursor + box + PadRightRunes(clean(fallbackStr(t.AppName, t.Name)), nameW, ascii) + "  " +
			PadRightRunes(clean(versionArrow(t)), verW, ascii)
		notes := clean(strings.Join(changeNotes(t, true), ", "))
		sty := theme.Dim
		if t.Major {
			sty = theme.YellowB
		}
		if notes != "" && lipgloss.Width(row)+2+lipgloss.Width(notes) <= iw {
			lines, owner = append(lines, row+"  "+sty.Render(notes)), append(owner, i)
			continue
		}
		lines, owner = append(lines, ClipRunes(row, iw, ascii)), append(owner, i)
		if notes != "" {
			for _, l := range wrapText(notes, iw-6, ascii) {
				lines, owner = append(lines, "      "+sty.Render(l)), append(owner, i)
			}
		}
	}

	// Keep the cursor's row in view when the list is taller than the dialog.
	start := 0
	if len(lines) > reviewMaxLines {
		last := 0
		for i, o := range owner {
			if o == c.reviewCur {
				last = i
			}
		}
		start = max(0, min(last-reviewMaxLines+2, len(lines)-reviewMaxLines))
	}
	end := min(start+reviewMaxLines, len(lines))
	var out []string
	var hits []HitBox
	if start > 0 {
		out = append(out, theme.Subtle.Render("  "+pluralStr(start, "more line above", "more lines above")))
	}
	for i := start; i < end; i++ {
		if owner[i] >= 0 {
			hits = append(hits, HitBox{X: 0, Y: len(out), W: iw, H: 1, ID: fmt.Sprintf("review:%d", owner[i])})
		}
		out = append(out, lines[i])
	}
	if end < len(lines) {
		out = append(out, theme.Subtle.Render("  "+pluralStr(len(lines)-end, "more line below", "more lines below")))
	}
	return out, hits
}
