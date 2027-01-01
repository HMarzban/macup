package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

const rollbackScopeNote = "Homebrew formulae & pure-.app casks; ecosystems self-manage."

// RenderAutopilotCard renders a static Bento summary of Autopilot state (for --plain / non-TTY `macup autopilot`).
func RenderAutopilotCard(snap AutopilotSnapshot, theme Theme, w int) string {
	snap.Mode = config.NormalizeScheduleMode(snap.Mode)
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(w, theme)
	stTxt := "active"
	if snap.Mode == "off" || !snap.Installed {
		stTxt = "off"
	} else if snap.Paused {
		stTxt = "paused"
	}
	var lines []string
	lines = append(lines,
		theme.Dim.Render("Mode        ")+theme.Bold.Render(SanitizeText(snap.Mode, ascii))+theme.Dim.Render(" ("+stTxt+")"),
		theme.Dim.Render("Summary     ")+SanitizeText(autopilotModeDesc(snap.Mode), ascii),
	)
	if snap.Cadence != "" {
		sched := snap.Cadence
		if snap.NextRun != "" && snap.Installed && !snap.Paused && snap.Mode != "off" {
			sched += " · next " + snap.NextRun
		}
		lines = append(lines, theme.Dim.Render("Schedule    ")+SanitizeText(sched, ascii))
	}
	guardTxt := "all clear"
	if !snap.GuardsClear && snap.GuardReason != "" {
		guardTxt = "deferred: " + snap.GuardReason
	}
	lines = append(lines, theme.Dim.Render("Guards      ")+SanitizeText(guardTxt, ascii))
	for _, g := range snap.Guards {
		sg, ss := theme.StatusGlyph(state.StatusOK)
		if !g.OK {
			sg, ss = theme.StatusGlyph(state.StatusWarn)
		}
		lines = append(lines, "  "+ss.Render(sg)+" "+PadRightRunes(SanitizeText(g.Label, ascii), 14, ascii)+" "+SanitizeText(g.Value, ascii))
	}
	if len(snap.Staged) > 0 {
		lines = append(lines, theme.Dim.Render("Staged      ")+pluralStr(len(snap.Staged), "GUI cask awaiting quit", "GUI casks awaiting quit"))
	}
	snz, autoC, manC := 0, 0, 0
	if snap.Rules != nil {
		snz, autoC, manC = snap.Rules.ActiveCounts(time.Now())
	}
	lines = append(lines, theme.Dim.Render("Rules       ")+SanitizeText(fmt.Sprintf("%d snoozed · %d auto · %d manual · %d pinned", snz, autoC, manC, snap.PinnedCount), ascii))
	lines = append(lines, theme.Dim.Render("Rollback    ")+ClipRunes(SanitizeText(rollbackScopeNote, ascii), maxInt(16, iw-12), ascii))
	if snap.NotifyPolicy != "" {
		lines = append(lines, theme.Dim.Render("Notify      ")+SanitizeText(snap.NotifyPolicy+" (quiet "+fallbackStr(snap.QuietHours, "22:00-08:00")+")", ascii))
	}
	return RenderTitledCard(IconPrefix(ic.Autopilot, "macup autopilot"), stTxt, lines, w, 0, theme.Border, theme.BorderFg, theme)
}

// StatusCardInput bundles the fast <1ms data for RenderStatusCard (shared by cmd/macup/status.go).
type StatusCardInput struct {
	Projection  *triage.Projection
	Refresh     bool
	Pending     *state.PendingStatus
	Rules       *state.RuleSet
	Mode        string
	AgentActive bool
	AgentPaused bool
	NextRun     string
	Now         time.Time
}

// RenderStatusCard renders the upgraded <1ms `macup status` Bento card splitting
// "WHILE YOU WORKED" (autonomous silent wins) from "NEEDS YOUR CALL" (decisions).
func RenderStatusCard(in StatusCardInput, theme Theme, w int) string {
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(w, theme)
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	p := in.Pending
	if p == nil {
		p = &state.PendingStatus{Mode: in.Mode}
	}
	mode := config.NormalizeScheduleMode(fallbackStr(p.Mode, in.Mode))

	var lines []string
	if !in.AgentActive && mode != "off" {
		mode, in.NextRun = "not set up", ""
	}
	meta := mode
	if mode == "not set up" {
		meta = "Autopilot not set up"
	}
	if !p.CheckedAt.IsZero() {
		meta += " · " + HumanAge(now.Sub(p.CheckedAt)) + " ago"
	}

	attention, broken := alertLines(p.Alerts, theme, iw)
	if p.CheckedAt.IsZero() && !p.HasAutonomousActivity() {
		bdr, col := theme.Border, theme.BorderFg
		if len(attention) > 0 {
			lines = append(append(lines, attention...), RenderHairline(theme, iw))
			bdr, col = theme.BorderWarn, theme.BorderWarnC
			if broken {
				bdr, col = theme.BorderDanger, theme.BorderDangC
			}
		}
		none := "No update check cached yet."
		if p.Incomplete {
			none = "No update check has finished yet."
		}
		lines = append(lines,
			theme.Dim.Render(none),
			"",
			theme.Dim.Render("Check now          ")+theme.Cyan.Render("macup check"),
			theme.Dim.Render("Enable Autopilot   ")+theme.Cyan.Render("macup autopilot"),
		)
		return RenderTitledCard(IconPrefix(ic.KPIUpdates, "macup status"), meta, lines, w, 0, bdr, col, theme)
	}

	lines = append(lines, attention...)

	// Optional active guard pause line
	if in.AgentPaused {
		lines = append(lines, theme.YellowB.Render(IconPrefix(ic.StatusDeferred, "Autopilot paused"))+theme.Dim.Render(SanitizeText(" — run 'macup autopilot' to resume", ascii)))
	} else if p.SkippedReason != "" {
		ageNote := ""
		if !p.LastGuardAt.IsZero() {
			ageNote = " (" + HumanAge(now.Sub(p.LastGuardAt)) + " ago)"
		}
		lines = append(lines, theme.Yellow.Render(IconPrefix(ic.StatusDeferred, "Guard deferred: "+SanitizeText(p.SkippedReason+ageNote, ascii))))
	}

	proj := in.Projection
	if proj == nil {
		proj = triage.FromPending(p, in.Rules, now)
	}
	bd := proj.Breakdown()
	cached := min(p.PrefetchedCount, bd.Total)

	// Section 1: WHILE YOU WORKED (omitted if empty)
	if p.HasAutonomousActivity() || cached > 0 {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		lines = append(lines, theme.LaneHdr.Render(IconPrefix(ic.Autopilot, "WHILE YOU WORKED")))
		if len(p.AutoAppliedRecent) > 0 {
			names := make([]string, 0, len(p.AutoAppliedRecent))
			for _, ch := range p.AutoAppliedRecent {
				names = append(names, fallbackStr(ch.Name, ch.Display))
			}
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, "  "+gs.Render(g)+" "+theme.Green.Render(fmt.Sprintf("%d silently updated", len(p.AutoAppliedRecent)))+
				theme.Dim.Render("  ("+oneLineItems(maxInt(16, iw-28), names, ascii)+")"))
		}
		if len(p.StagedReady) > 0 {
			lines = append(lines, "  "+theme.Cyan.Render(IconPrefix(ic.Cached, fmt.Sprintf("%d staged for app-quit apply", len(p.StagedReady))))+
				theme.Dim.Render("  ("+oneLineItems(maxInt(16, iw-34), p.StagedReady, ascii)+")"))
		}
		if cached > 0 {
			est := ""
			if p.EstApplySec > 0 {
				est = fmt.Sprintf(" (~%ds to apply)", p.EstApplySec)
			}
			lines = append(lines, "  "+theme.Green.Render(IconPrefix(ic.Cached, fmt.Sprintf("%d pre-warmed in cache%s", cached, est))))
		}
		if p.LastRollbackNote != "" {
			lines = append(lines, "  "+theme.YellowB.Render(IconPrefix(ic.Rollback, "Auto-rollback: "+SanitizeText(p.LastRollbackNote, ascii))))
		}
	}

	refresh := in.Refresh || proj.Incomplete
	if refresh && (proj.Stale || !triage.OnlyUnconfirmed(proj.Sources)) {
		lines = append(lines, theme.Yellow.Render("Refresh results with macup check."))
	}
	snoozedN := len(proj.Snoozed())
	secHigh, macosKEV, _, highFormulae, _, _ := proj.SecurityCounts()

	// Section 2: NEEDS YOUR CALL (omitted if 0 pending and 0 snoozed)
	if bd.Total > 0 || snoozedN > 0 || len(bd.Failed) > 0 {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		lines = append(lines, theme.LaneHdr.Render(IconPrefix(ic.TabAttention, "NEEDS YOUR CALL")))
		if len(bd.Failed) > 0 {
			lines = append(lines, "  "+theme.RedBold.Render("Failed        ")+theme.Dim.Render(oneLineItems(maxInt(16, iw-18), bd.Failed, ascii)))
			lines = append(lines, "    "+theme.Dim.Render("see  ")+theme.Cyan.Render("macup report"))
		}
		if bd.Total == 0 && len(bd.Failed) == 0 {
			g, gs := theme.StatusGlyph(state.StatusOK)
			lines = append(lines, "  "+gs.Render(g)+" "+theme.Green.Render("No unsnoozed actions pending"))
		} else if bd.Total > 0 {
			var parts []string
			if bd.Formulae > 0 {
				parts = append(parts, pluralStr(bd.Formulae, "formula", "formulae"))
			}
			if bd.Casks > 0 {
				parts = append(parts, pluralStr(bd.Casks, "cask", "casks"))
			}
			if bd.Apps > 0 {
				parts = append(parts, pluralStr(bd.Apps, "app", "apps"))
			}
			if bd.MacOS > 0 {
				parts = append(parts, fmt.Sprintf("%d macOS", bd.MacOS))
			}
			if bd.CLT > 0 {
				parts = append(parts, fmt.Sprintf("%d CLT", bd.CLT))
			}
			if bd.MAS > 0 {
				parts = append(parts, fmt.Sprintf("%d App Store", bd.MAS))
			}
			if bd.Deprecated > 0 {
				parts = append(parts, fmt.Sprintf("%d deprecated", bd.Deprecated))
			}
			if bd.MacOSKEV > 0 {
				parts = append(parts, fmt.Sprintf("%d macOS KEV", bd.MacOSKEV))
			}
			if bd.PinnedCVE > 0 {
				parts = append(parts, fmt.Sprintf("%d pinned CVE", bd.PinnedCVE))
			}
			parts = append(parts, otherParts(proj)...)
			avail := theme.YellowB.Render(fmt.Sprintf("%d available", bd.Total))
			if len(parts) > 0 {
				avail += theme.Dim.Render(" (" + strings.Join(parts, ", ") + ")")
			}
			lines = append(lines, "  "+TruncateStyled(avail, maxInt(16, iw-2), ascii))
			if macosKEV > 0 || secHigh > 0 {
				var secParts []string
				if macosKEV > 0 {
					secParts = append(secParts, fmt.Sprintf("%d macOS KEV", macosKEV))
				}
				if len(highFormulae) > 0 {
					secParts = append(secParts, oneLineItems(maxInt(12, iw-24), highFormulae, ascii))
				}
				lines = append(lines, "  "+theme.RedBold.Render("Security      ")+theme.Dim.Render(SanitizeText(strings.Join(secParts, " · "), ascii)))
			}
			if len(bd.MajorBumps) > 0 {
				lines = append(lines, "  "+theme.YellowB.Render("Major bumps   ")+theme.Dim.Render(oneLineItems(maxInt(16, iw-18), bd.MajorBumps, ascii)))
			}
			if len(bd.RunningApps) > 0 {
				lines = append(lines, "  "+theme.Yellow.Render("Running apps  ")+theme.Dim.Render(oneLineItems(maxInt(16, iw-18), bd.RunningApps, ascii)))
			}
		}
		if snoozedN > 0 {
			lines = append(lines, "  "+theme.Subtle.Render(SanitizeText(fmt.Sprintf("· %d snoozed", snoozedN), ascii)))
		}
	} else if !refresh && len(p.Alerts) == 0 {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		g, gs := theme.StatusGlyph(state.StatusOK)
		lines = append(lines, "  "+gs.Render(g)+" "+theme.GreenBold.Render("Up to date"))
	}

	// 1-line cached-scope note & CLI footer
	scopeNote := "Cached: Brew, apps, macOS/CLT & mas. Run 'macup check' for all tools."
	if refresh {
		scopeNote = "Cached: Brew, apps, macOS/CLT & mas."
	}
	lines = append(lines, "  "+theme.Subtle.Render(ClipRunes(SanitizeText(scopeNote, ascii), maxInt(16, iw-2), ascii)))
	lines = append(lines, RenderHairline(theme, iw))
	sep := theme.Subtle.Render(SanitizeText("  ·  ", ascii))
	foot := theme.Cyan.Render("macup") + sep + theme.Cyan.Render("macup autopilot") + sep + theme.Cyan.Render("macup report")
	if in.NextRun != "" && !in.AgentPaused && mode != "off" {
		foot = FitLineLeftRight(foot, theme.Subtle.Render("next "+SanitizeText(in.NextRun, ascii)), iw)
	}
	lines = append(lines, foot)

	bdr, col := theme.Border, theme.BorderFg
	if broken || macosKEV > 0 || secHigh > 0 {
		bdr, col = theme.BorderDanger, theme.BorderDangC
	} else if refresh || p.LastRollbackNote != "" || bd.Total > 0 || len(bd.Failed) > 0 || len(p.Alerts) > 0 {
		bdr, col = theme.BorderWarn, theme.BorderWarnC
	} else if !p.CheckedAt.IsZero() {
		bdr, col = theme.BorderOK, theme.BorderOKC
	}
	return RenderTitledCard(IconPrefix(ic.KPIUpdates, "macup status"), meta, lines, w, 0, bdr, col, theme)
}

// alertLines is the card section for what needs repair now; broken reports
// whether any of it is damage rather than a reminder. The command gets its own
// line so that it is never cut off.
func alertLines(alerts []state.Alert, theme Theme, iw int) (lines []string, broken bool) {
	if len(alerts) == 0 {
		return nil, false
	}
	ascii := theme.IsASCII()
	lines = append(lines, theme.LaneHdr.Render(IconPrefix(theme.Icons.TabAttention, "NEEDS ATTENTION")))
	for _, a := range alerts {
		sty := theme.Yellow
		if a.Critical {
			sty, broken = theme.RedBold, true
		}
		lines = append(lines, "  "+sty.Render(ClipRunes(SanitizeText(a.Name+": "+a.Message, ascii), maxInt(16, iw-2), ascii)))
		if a.Fix != "" {
			lines = append(lines, "    "+theme.Dim.Render("run  ")+theme.Cyan.Render(SanitizeText(a.Fix, ascii)))
		}
	}
	return lines, broken
}

// RenderRollbackCard renders a static Bento table of reversible snapshots & quarantines
// (shared by `macup rollback --list` / `--plain` and non-TTY callers).
func RenderRollbackCard(records []*state.RollbackRecord, quarantine []state.QuarantineEntry, theme Theme, w int) string {
	ascii := theme.IsASCII()
	ic := theme.Icons
	iw := CardInnerWidth(w, theme)
	var lines []string
	if len(records) == 0 && len(quarantine) == 0 {
		lines = append(lines,
			theme.Dim.Render(ClipRunes(SanitizeText("No rollback snapshots yet (retained 7 days after Brew upgrades).", ascii), iw, ascii)),
			theme.Subtle.Render(ClipRunes(SanitizeText("Scope: "+rollbackScopeNote, ascii), iw, ascii)),
		)
		return RenderTitledCard(IconPrefix(ic.Rollback, "macup rollback"), "0 snapshots", lines, w, 0, theme.Border, theme.BorderFg, theme)
	}
	if len(records) > 0 {
		lines = append(lines, theme.Subtle.Render("  PACKAGE              VERSION                 KIND / MECHANISM    AGE     STATUS"))
		lines = append(lines, RenderHairline(theme, iw))
		for _, r := range records {
			mech := "formula · Cellar"
			if r.Kind == "cask" {
				mech = "cask · APFS CoW"
			}
			age := HumanAge(time.Since(r.Timestamp))
			ver := fmt.Sprintf("%s -> %s", r.NewVer, r.OldVer)
			stSty := theme.Dim
			switch r.Status {
			case "active":
				stSty = theme.Green
			case "rolled_back":
				stSty = theme.Cyan
			case "failed":
				stSty = theme.Red
			}
			row := fmt.Sprintf("  %s  %s  %s  %s  %s",
				theme.Bold.Render(PadRightRunes(SanitizeText(r.Name, ascii), 19, ascii)),
				ColorizeArrows(PadRightRunes(SanitizeText(ver, ascii), 22, ascii), theme, theme.Dim),
				theme.Dim.Render(PadRightRunes(SanitizeText(mech, ascii), 18, ascii)),
				theme.Subtle.Render(PadRightRunes(age, 6, ascii)),
				stSty.Render(SanitizeText(r.Status, ascii)),
			)
			lines = append(lines, TruncateStyled(row, iw, ascii))
		}
	}
	if len(quarantine) > 0 {
		if len(lines) > 0 {
			lines = append(lines, RenderHairline(theme, iw))
		}
		lines = append(lines, theme.YellowB.Render(fmt.Sprintf("QUARANTINED (%d)", len(quarantine))))
		for _, q := range quarantine {
			lines = append(lines, "  "+theme.Yellow.Render(SanitizeText(fmt.Sprintf("%s @ %s (%s): %s", q.Key, q.BadVersion, pluralStr(q.FailCount, "failure", "failures"), q.LastError), ascii)))
		}
	}
	lines = append(lines, RenderHairline(theme, iw))
	lines = append(lines, theme.Subtle.Render(ClipRunes(SanitizeText("Scope: "+rollbackScopeNote, ascii), iw, ascii)))
	return RenderTitledCard(IconPrefix(ic.Rollback, "macup rollback"), pluralStr(len(records), "snapshot", "snapshots"), lines, w, 0, theme.Border, theme.BorderFg, theme)
}

// HumanAge formats a duration into a compact human-readable age ("42s", "15m", "7h", "2d").
func HumanAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
