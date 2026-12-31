package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

const (
	AdoptStatusAdopted     = "adopted"
	AdoptStatusSkippedOpen = "skipped_open"
	AdoptStatusDisabled    = "disabled"
	AdoptStatusFailed      = "failed"
)

// AdoptTarget describes one selected unmanaged app queued for Homebrew Cask approval.
type AdoptTarget struct {
	AppName  string
	Cask     string
	Path     string
	Outdated bool
	Open     bool

	OldVer, NewVer string // shown in the confirmation
}

// AdoptOutcome describes the per-app result of a single or batch Homebrew Cask adoption.
type AdoptOutcome struct {
	Cask        string
	AppName     string
	Status      string // AdoptStatusAdopted | AdoptStatusSkippedOpen | AdoptStatusDisabled | AdoptStatusFailed
	Reason      string // concise single-line detail
	ManualClose bool   // true when the app could not be auto-closed (host terminal/IDE, timeout, or orphan helper)
}

// AdoptExecResult captures the outcome of an in-TUI streaming cask adopt.
type AdoptExecResult struct {
	AppName         string
	Cask            string
	VersionMismatch bool
	Outcome         AdoptOutcome
	RunningApps     map[string]bool
	Err             error
}

// BatchAdoptExecResult holds the outcome of adopting multiple selected apps from Tab 6.
type BatchAdoptExecResult struct {
	Adopted     []string
	Failed      []string
	Outcomes    []AdoptOutcome
	RunningApps map[string]bool // fresh lowercased app names (without ".app") after exec
	Err         error
}

type adoptExecOpts struct {
	force    bool
	quitOpen bool
}

func (m *ReportModel) setAppOutcome(o AdoptOutcome) {
	if o.Cask == "" {
		return
	}
	if m.appsOutcomes == nil {
		m.appsOutcomes = make(map[string]AdoptOutcome)
	}
	m.appsOutcomes[o.Cask] = o
}

func (m *ReportModel) clearNonDisabledOutcome(cask string) {
	if cask != "" && m.appsOutcomes != nil && m.appsOutcomes[cask].Status != AdoptStatusDisabled {
		delete(m.appsOutcomes, cask)
	}
}

func (m ReportModel) disabledOutcome(cask string) (AdoptOutcome, bool) {
	if cask == "" || m.appsOutcomes == nil {
		return AdoptOutcome{}, false
	}
	out, ok := m.appsOutcomes[cask]
	return out, ok && out.Status == AdoptStatusDisabled
}

func (m ReportModel) appPathFor(cask, appName string) string {
	for _, a := range m.appsList {
		if cask != "" && a.HomebrewCask == cask {
			return a.Path
		}
	}
	for _, a := range m.appsList {
		if appName != "" && strings.EqualFold(a.Name, appName) {
			return a.Path
		}
	}
	return ""
}

func (m ReportModel) appNameForCask(cask string) string {
	for _, a := range m.appsList {
		if a.HomebrewCask == cask && a.Name != "" {
			return a.Name
		}
	}
	return cask
}

func (m *ReportModel) markCaskAdopted(cask string) {
	if cask == "" {
		return
	}
	if m.appsAdopted == nil {
		m.appsAdopted = make(map[string]bool)
	}
	m.appsAdopted[cask] = true
	delete(m.appsSelected, cask)
	delete(m.appsOutcomes, cask)
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		if it.Kind == AttnSparkle && it.HomebrewCask == cask {
			it.Resolved = true
			it.ResolvedNote = "adopted into Homebrew Cask"
		}
	}
	markCaskAdoptedOnRecord(m.rec, cask)
	m.recomputeUnresolved()
}

// dropReplacedVersions overwrites the scanned version of apps this request had
// Homebrew install over, so their rows do not show the old one until a rescan.
func (m *ReportModel) dropReplacedVersions(req TaskRequest) {
	apps := slices.Clone(m.appsList) // the scan's slice may be a shared cache
	for _, t := range req.Targets {
		if !(req.Force || t.Outdated) || !m.appsAdopted[t.Cask] {
			continue
		}
		for i := range apps {
			if apps[i].HomebrewCask == t.Cask {
				apps[i].Version = "updated"
			}
		}
	}
	m.appsList = apps
}

func (m *ReportModel) applyAdoptOutcome(o AdoptOutcome, keepSelectedOpen, markRunningFallback bool) AdoptOutcome {
	if o.AppName == "" && o.Cask != "" {
		o.AppName = m.appNameForCask(o.Cask)
	}
	switch o.Status {
	case AdoptStatusAdopted:
		m.markCaskAdopted(o.Cask)
	case AdoptStatusSkippedOpen:
		m.setAppOutcome(o)
		if keepSelectedOpen && o.Cask != "" {
			if m.appsSelected == nil {
				m.appsSelected = make(map[string]bool)
			}
			m.appsSelected[o.Cask] = true
		}
		if markRunningFallback {
			m.markAppRunning(fallbackStr(o.AppName, o.Cask))
		}
	case AdoptStatusDisabled:
		m.setAppOutcome(o)
		delete(m.appsSelected, o.Cask)
	default:
		o.Status = AdoptStatusFailed
		m.setAppOutcome(o)
		delete(m.appsSelected, o.Cask)
	}
	return o
}

func formatSingleAdoptPrompt(lead, appName, cask string, isOpen bool, suffix string, maxW int, ascii bool) string {
	app := SanitizeText(strings.TrimSpace(appName), ascii)
	ck := SanitizeText(strings.TrimSpace(cask), ascii)
	if app == "" {
		app = ck
	}
	if maxW < 40 {
		maxW = 40
	}
	if isOpen {
		full := lead + app + " (open)?" + suffix
		if lipgloss.Width(full) <= maxW {
			return full
		}
		avail := maxW - lipgloss.Width(lead) - lipgloss.Width(" (open)?") - lipgloss.Width(suffix)
		if avail >= 4 {
			return lead + ClipRunes(app, avail, ascii) + " (open)?" + suffix
		}
		avail2 := maxW - lipgloss.Width(lead) - 1 - lipgloss.Width(suffix)
		return lead + ClipRunes(app, maxInt(4, avail2), ascii) + "?" + suffix
	}
	if ck != "" {
		full := lead + app + " (" + ck + ")?" + suffix
		if lipgloss.Width(full) <= maxW {
			return full
		}
		availBoth := maxW - lipgloss.Width(lead) - lipgloss.Width(" ()?") - lipgloss.Width(suffix)
		if availBoth >= 12 {
			appLen, ckLen := lipgloss.Width(app), lipgloss.Width(ck)
			appW := minInt(appLen, availBoth*55/100)
			ckW := minInt(ckLen, availBoth-appW)
			if appW+ckW < availBoth {
				if appW < appLen {
					appW = minInt(appLen, availBoth-ckW)
				} else if ckW < ckLen {
					ckW = minInt(ckLen, availBoth-appW)
				}
			}
			return lead + ClipRunes(app, maxInt(4, appW), ascii) + " (" + ClipRunes(ck, maxInt(4, ckW), ascii) + ")?" + suffix
		}
	}
	avail := maxW - lipgloss.Width(lead) - 1 - lipgloss.Width(suffix)
	return lead + ClipRunes(app, maxInt(4, avail), ascii) + "?" + suffix
}

func formatBatchAdoptPrompt(lead, detail, suffix string, maxW int) string {
	full := lead + detail + "?" + suffix
	if maxW <= 0 || lipgloss.Width(full) <= maxW || detail == "" {
		return full
	}
	return lead + "?" + suffix
}

// scannedApp finds the audit entry behind an adopt target.
func (m ReportModel) scannedApp(t AdoptTarget) state.UnmanagedApp {
	for _, a := range m.appsList {
		if t.Path != "" && a.Path == t.Path {
			return a
		}
	}
	for _, a := range m.appsList {
		if a.HomebrewCask == t.Cask {
			return a
		}
	}
	return state.UnmanagedApp{}
}

func (m ReportModel) withVersions(t AdoptTarget) AdoptTarget {
	if t.OldVer == "" && t.NewVer == "" {
		a := m.scannedApp(t)
		t.OldVer, t.NewVer = a.Version, a.Latest
	}
	return t
}

// linkOnly reports that linking this app cannot replace it. Homebrew installs
// its own version over an older app, so only a comparison with the cask catalog
// proves that; the app's own update feed does not.
func (m ReportModel) linkOnly(t AdoptTarget) bool {
	a := m.scannedApp(t)
	return a.UpdateSource == "brew-catalog" && !a.Outdated && a.Version != "" && a.Latest != ""
}

// adoptVersionText is "old -> new", marked MAJOR, or the installed version.
func adoptVersionText(t AdoptTarget) string {
	switch {
	case t.Outdated && t.OldVer != "" && t.NewVer != "" && t.OldVer != t.NewVer:
		v := t.OldVer + " -> " + t.NewVer
		if state.IsMajorBump(t.OldVer, t.NewVer) {
			v += "  MAJOR"
		}
		return v
	case t.OldVer != "":
		return "installed " + t.OldVer
	case t.NewVer != "":
		return "new version " + t.NewVer
	}
	return ""
}

func (m ReportModel) buildSingleAdoptConfirm(t AdoptTarget) confirmState {
	maxW := ShellWidth(m.width)
	ascii := m.theme.IsASCII()
	open := m.isTargetOpen(t.AppName, t.Path)

	cs := confirmState{
		kind:    confirmAdopt,
		appName: t.AppName,
		appPath: t.Path,
		cask:    t.Cask,
		targets: []AdoptTarget{m.withVersions(t)},
	}
	switch {
	case t.Outdated && open:
		cs.adoptPrimary = adoptExecOpts{force: true, quitOpen: true}
		cs.prompt = formatSingleAdoptPrompt("Quit & update ", t.AppName, t.Cask, true, "  [y] quit & reopen  [n/Esc]", maxW, ascii)
	case t.Outdated:
		cs.adoptPrimary = adoptExecOpts{force: true}
		cs.prompt = formatSingleAdoptPrompt("Update & adopt ", t.AppName, t.Cask, false, "  [y] update  [n/Esc]", maxW, ascii)
	case open:
		cs.adoptAltKey = "u"
		cs.adoptAlt = adoptExecOpts{force: true, quitOpen: true}
		cs.prompt = formatSingleAdoptPrompt("Adopt ", t.AppName, t.Cask, true, "  [y] link safely  [u] quit+reinstall  [n/Esc]", maxW, ascii)
	default:
		cs.mayReplace = !m.linkOnly(t)
		cs.adoptAltKey = "f"
		cs.adoptAlt = adoptExecOpts{force: true}
		cs.prompt = formatSingleAdoptPrompt("Adopt ", t.AppName, t.Cask, false, "  [y] link  [f] reinstall  [n/Esc]", maxW, ascii)
	}
	return cs
}

func (m ReportModel) buildAppsApproveConfirm(apps []state.UnmanagedApp) (ReportModel, tea.Cmd) {
	targets := m.selectedAppTargets()
	if len(targets) == 0 && m.appsCursor >= 0 && m.appsCursor < len(apps) {
		a := apps[m.appsCursor]
		if msg, warn := m.nonAdoptableToast(a); msg != "" {
			if warn {
				return m, m.setToastFor(msg, true, 5*time.Second)
			}
			return m, m.setToast(msg, false)
		}
		if m.isAppAdoptable(a) {
			targets = []AdoptTarget{{
				AppName:  a.Name,
				Cask:     a.HomebrewCask,
				Path:     a.Path,
				Outdated: a.Outdated || m.appsOutcomes[a.HomebrewCask].Status == AdoptStatusSkippedOpen,
			}}
		}
	}
	if len(targets) == 0 {
		return m, m.setToast("Select at least one adoptable app with Space first", true)
	}
	if len(targets) == 1 {
		m.confirm = m.buildSingleAdoptConfirm(targets[0])
		return m, nil
	}

	n := len(targets)
	needQuitN, openAnyN, outdatedN := 0, 0, 0
	for i := range targets {
		targets[i] = m.withVersions(targets[i])
		open := m.isTargetOpen(targets[i].AppName, targets[i].Path)
		targets[i].Open = open
		if open {
			openAnyN++
		}
		if targets[i].Outdated {
			outdatedN++
			if open {
				needQuitN++
			}
		}
	}
	readyN := n - needQuitN
	maxW := ShellWidth(m.width)
	cs := confirmState{
		kind:    confirmBatchAdopt,
		targets: targets,
	}
	switch {
	case readyN == 0:
		cs.adoptPrimary = adoptExecOpts{quitOpen: true}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Quit & update %d open %s", n, pluralWord(n, "app", "apps")), "", "  [y] quit & reopen  [n/Esc]", maxW)
	case needQuitN > 0:
		cs.adoptAltKey = "u"
		cs.adoptAlt = adoptExecOpts{quitOpen: true}
		cs.openWarning = fmt.Sprintf("%d ready · %d open — [y] ready only, [u] quit+update all", readyN, needQuitN)
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Approve %d apps", n), fmt.Sprintf(" (%d open)", needQuitN), fmt.Sprintf("  [y] %d ready  [u] quit+update all  [n/Esc]", readyN), maxW)
	case outdatedN == n:
		cs.prompt = formatBatchAdoptPrompt("Update & adopt "+pluralStr(n, "app", "apps"), "", "  [y] update all  [n/Esc]", maxW)
	case outdatedN > 0 && openAnyN == 0:
		cs.adoptAltKey = "f"
		cs.adoptAlt = adoptExecOpts{force: true}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Approve %d apps", n), fmt.Sprintf(" (%d outdated)", outdatedN), "  [y] smart  [f] reinstall all  [n/Esc]", maxW)
	case outdatedN > 0:
		cs.adoptAltKey = "u"
		cs.adoptAlt = adoptExecOpts{force: true, quitOpen: true}
		if closedN := n - openAnyN; closedN > 0 {
			cs.openWarning = fmt.Sprintf("%d ready · %d open — [y] links safely", closedN, openAnyN)
		} else {
			cs.openWarning = fmt.Sprintf("%d open — [y] links safely", openAnyN)
		}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Approve %d apps", n), fmt.Sprintf(" (%d outdated)", outdatedN), "  [y] smart  [u] quit+reinstall all  [n/Esc]", maxW)
	case openAnyN == 0:
		cs.adoptAltKey = "f"
		cs.adoptAlt = adoptExecOpts{force: true}
		cs.prompt = formatBatchAdoptPrompt("Adopt "+pluralStr(n, "app", "apps"), "", "  [y] link all  [f] reinstall  [n/Esc]", maxW)
	default:
		cs.adoptAltKey = "u"
		cs.adoptAlt = adoptExecOpts{force: true, quitOpen: true}
		if closedN := n - openAnyN; closedN > 0 {
			cs.openWarning = fmt.Sprintf("%d ready · %d open — [y] links safely", closedN, openAnyN)
		} else {
			cs.openWarning = fmt.Sprintf("%d open — [y] links safely", openAnyN)
		}
		cs.prompt = formatBatchAdoptPrompt("Adopt "+pluralStr(n, "app", "apps"), fmt.Sprintf(" (%d open)", openAnyN), "  [y] link safely  [u] quit+reinstall  [n/Esc]", maxW)
	}
	m.confirm = cs
	return m, nil
}

func (m ReportModel) dispatchAdoptConfirm(c confirmState, opts adoptExecOpts) (ReportModel, tea.Cmd) {
	m.confirm = confirmState{}
	if c.kind == confirmBatchAdopt {
		return m, m.execBatchAdoptCmd(c.targets, opts.force, opts.quitOpen)
	}
	return m, m.execSingleAdoptCmd(c.appName, c.cask, c.appPath, opts.force, opts.quitOpen)
}

func (m *ReportModel) execSingleAdoptCmd(appName, cask, appPath string, force, quitOpen bool) tea.Cmd {
	if m.actions.StartTask == nil {
		return m.setToast("Adopt action unavailable in this mode", true)
	}
	lbl := fallbackStr(appName, cask)
	return m.startTask(TaskRequest{
		Kind:           TaskAdopt,
		Title:          "Adopt " + lbl,
		Targets:        []AdoptTarget{{AppName: appName, Cask: cask, Path: appPath}},
		Force:          force,
		QuitOpen:       quitOpen,
		TargetRunStart: m.activeTaskRunStart(),
	})
}

func (m *ReportModel) execBatchAdoptCmd(targets []AdoptTarget, forceAll, quitOpen bool) tea.Cmd {
	if m.actions.StartTask == nil {
		return m.setToast("Batch adopt action unavailable in this mode", true)
	}
	return m.startTask(TaskRequest{
		Kind:           TaskAdopt,
		Title:          "Approve " + pluralStr(len(targets), "app", "apps"),
		Targets:        append([]AdoptTarget(nil), targets...),
		Force:          forceAll,
		QuitOpen:       quitOpen,
		TargetRunStart: m.activeTaskRunStart(),
	})
}

func (m ReportModel) formatSingleAdoptToast(res *AdoptExecResult, out AdoptOutcome) (string, bool) {
	name := fallbackStr(out.AppName, out.Cask)
	switch out.Status {
	case AdoptStatusAdopted:
		return "✔ Approved " + name + " into Homebrew — future macup runs will auto-update it", false
	case AdoptStatusDisabled:
		reason := fallbackStr(strings.TrimSpace(out.Reason), "cask disabled by Homebrew — update in-app")
		return fmt.Sprintf("%s: %s", name, reason), true
	case AdoptStatusSkippedOpen:
		if out.ManualClose {
			reason := fallbackStr(strings.TrimSpace(out.Reason), "close app manually and retry")
			return fmt.Sprintf("%s: %s", name, reason), true
		}
		return fmt.Sprintf("%s is open — press [a] to quit, update & reopen", name), true
	default:
		if reason := strings.TrimSpace(out.Reason); reason != "" {
			return fmt.Sprintf("Adopt failed for %s: %s", name, reason), true
		}
		if res != nil && res.VersionMismatch {
			if m.isAppOpen(name) {
				return fmt.Sprintf("%s is open with a version mismatch — press [a] then [u] to quit+reinstall", name), true
			}
			return fmt.Sprintf("Version mismatch for %s — press [a] then [f] to reinstall & adopt", name), true
		}
		if res != nil && res.Err != nil {
			return "Adopt failed for " + name + ": " + res.Err.Error(), true
		}
		return "Adopt failed for " + name, true
	}
}

func formatBatchAdoptToast(adoptedN int, skippedOpen, disabled, failed []AdoptOutcome, batchErr error) (string, bool) {
	if adoptedN > 0 && len(skippedOpen) == 0 && len(disabled) == 0 && len(failed) == 0 {
		if adoptedN == 1 {
			return "✔ Approved 1 app into Homebrew — future macup runs will auto-update it", false
		}
		return fmt.Sprintf("✔ Approved %d apps into Homebrew — future macup runs will auto-update them", adoptedN), false
	}
	if adoptedN == 0 && len(skippedOpen) == 0 && len(disabled) == 0 && len(failed) == 0 {
		if batchErr != nil {
			return "Batch adopt failed: " + batchErr.Error(), true
		}
		return "0 approved — nothing changed", true
	}
	var parts []string
	if adoptedN > 0 {
		parts = append(parts, fmt.Sprintf("Approved %d", adoptedN))
	} else {
		parts = append(parts, "0 approved")
	}
	if len(skippedOpen) > 0 {
		allManual := true
		for _, o := range skippedOpen {
			if !o.ManualClose {
				allManual = false
				break
			}
		}
		switch {
		case allManual:
			parts = append(parts, fmt.Sprintf("%d open (close manually — select row for details)", len(skippedOpen)))
		case adoptedN == 0:
			parts = append(parts, fmt.Sprintf("%d open (Enter to quit+update)", len(skippedOpen)))
		default:
			parts = append(parts, fmt.Sprintf("%d open (kept selected)", len(skippedOpen)))
		}
	}
	if len(disabled) > 0 {
		if len(disabled) == 1 && len(skippedOpen) == 0 && len(failed) == 0 {
			parts = append(parts, fmt.Sprintf("1 disabled (%s)", fallbackStr(disabled[0].AppName, disabled[0].Cask)))
		} else {
			parts = append(parts, fmt.Sprintf("%d disabled", len(disabled)))
		}
	}
	if len(failed) > 0 {
		if len(skippedOpen) == 0 && len(disabled) == 0 {
			if len(failed) == 1 && strings.TrimSpace(failed[0].Reason) != "" {
				parts = append(parts, fmt.Sprintf("1 failed (%s: %s)", fallbackStr(failed[0].AppName, failed[0].Cask), strings.TrimSpace(failed[0].Reason)))
			} else {
				parts = append(parts, fmt.Sprintf("%d failed (select row for details)", len(failed)))
			}
		} else {
			parts = append(parts, fmt.Sprintf("%d failed", len(failed)))
		}
	}
	return strings.Join(parts, " · "), true
}

func isTaskCancelled(modal *taskModalState, out *TaskOutcome) bool {
	if modal != nil && modal.phase == PhaseCancelled {
		return true
	}
	if out == nil {
		return false
	}
	return errors.Is(out.Err, context.Canceled) ||
		(out.Adopt != nil && errors.Is(out.Adopt.Err, context.Canceled)) ||
		(out.BatchAdopt != nil && errors.Is(out.BatchAdopt.Err, context.Canceled)) ||
		(out.Deferred != nil && errors.Is(out.Deferred.Err, context.Canceled)) ||
		(out.BatchCached != nil && errors.Is(out.BatchCached.Err, context.Canceled)) ||
		(out.Migrate != nil && errors.Is(out.Migrate.Err, context.Canceled)) ||
		(out.Rollback != nil && errors.Is(out.Rollback.Err, context.Canceled)) ||
		(out.Retry != nil && errors.Is(out.Retry.Err, context.Canceled))
}

func (m *ReportModel) setCancelledToast(verb string, count int) {
	if count > 0 {
		m.setPendingToast(fmt.Sprintf("Cancelled — %s %d before cancel", verb, count), false)
		return
	}
	m.setPendingToast("Cancelled", false)
}

func (m *ReportModel) reconcileAdoptOutcome(out *TaskOutcome, targetRec *state.RunRecord, isViewed, cancelled bool) bool {
	persistTarget := false
	if out.Adopt != nil {
		res := out.Adopt
		if res.RunningApps != nil {
			m.appsRunning = res.RunningApps
		}
		ao := res.Outcome
		if ao.Cask == "" {
			ao.Cask = res.Cask
		}
		if ao.AppName == "" {
			ao.AppName = res.AppName
		}
		adoptCancelled := cancelled || errors.Is(res.Err, context.Canceled)
		if ao.Status == "" {
			if res.Err == nil && !adoptCancelled {
				ao.Status = AdoptStatusAdopted
			} else if !adoptCancelled {
				ao.Status = AdoptStatusFailed
				if ao.Reason == "" && res.Err != nil {
					ao.Reason = res.Err.Error()
				}
			}
		}
		if ao.Status == AdoptStatusAdopted {
			if targetRec != nil {
				markCaskAdoptedOnRecord(targetRec, ao.Cask)
				persistTarget = true
			}
			if isViewed {
				ao = m.applyAdoptOutcome(ao, false, res.RunningApps == nil)
			} else {
				m.markAdoptedBookkeeping(ao.Cask)
			}
			if adoptCancelled {
				m.setCancelledToast("approved", 1)
			} else if txt, warn := m.formatSingleAdoptToast(res, ao); txt != "" {
				m.setPendingToast(txt, warn)
			}
		} else if adoptCancelled {
			m.setCancelledToast("approved", 0)
		} else {
			ao = m.applyAdoptOutcome(ao, false, res.RunningApps == nil)
			if txt, warn := m.formatSingleAdoptToast(res, ao); txt != "" {
				m.setPendingToast(txt, warn)
			}
		}
	}
	if out.BatchAdopt != nil {
		ba := out.BatchAdopt
		if ba.RunningApps != nil {
			m.appsRunning = ba.RunningApps
		}
		batchCancelled := cancelled || errors.Is(ba.Err, context.Canceled)
		outcomes := ba.Outcomes
		if len(outcomes) == 0 {
			for _, ck := range ba.Adopted {
				outcomes = append(outcomes, AdoptOutcome{Cask: ck, AppName: m.appNameForCask(ck), Status: AdoptStatusAdopted})
			}
			if !batchCancelled {
				errReason := ""
				if ba.Err != nil {
					errReason = ba.Err.Error()
				}
				for _, ck := range ba.Failed {
					outcomes = append(outcomes, AdoptOutcome{Cask: ck, AppName: m.appNameForCask(ck), Status: AdoptStatusFailed, Reason: errReason})
				}
			}
		} else if len(ba.Adopted) > 0 {
			seen := make(map[string]bool, len(outcomes))
			for _, o := range outcomes {
				if o.Cask != "" {
					seen[strings.ToLower(o.Cask)] = true
				}
			}
			for _, ck := range ba.Adopted {
				if ck != "" && !seen[strings.ToLower(ck)] {
					outcomes = append(outcomes, AdoptOutcome{Cask: ck, AppName: m.appNameForCask(ck), Status: AdoptStatusAdopted})
				}
			}
		}
		adoptedN := 0
		var skippedOpen, disabled, failed []AdoptOutcome
		for _, o := range outcomes {
			if o.Status == AdoptStatusAdopted {
				if targetRec != nil {
					markCaskAdoptedOnRecord(targetRec, o.Cask)
					persistTarget = true
				}
				if isViewed {
					o = m.applyAdoptOutcome(o, true, ba.RunningApps == nil)
				} else {
					m.markAdoptedBookkeeping(o.Cask)
				}
				adoptedN++
				continue
			}
			if batchCancelled {
				// Preserve m.appsSelected for all non-adopted items and never stamp
				// unstarted/empty-status outcomes as failed.
				if o.Status != "" {
					wasSel := m.appsSelected[o.Cask]
					o = m.applyAdoptOutcome(o, true, ba.RunningApps == nil)
					if wasSel && o.Cask != "" {
						if m.appsSelected == nil {
							m.appsSelected = make(map[string]bool)
						}
						m.appsSelected[o.Cask] = true
					}
				}
				continue
			}
			o = m.applyAdoptOutcome(o, true, ba.RunningApps == nil)
			switch o.Status {
			case AdoptStatusSkippedOpen:
				skippedOpen = append(skippedOpen, o)
			case AdoptStatusDisabled:
				disabled = append(disabled, o)
			default:
				failed = append(failed, o)
			}
		}
		if batchCancelled {
			m.setCancelledToast("approved", adoptedN)
		} else if txt, warn := formatBatchAdoptToast(adoptedN, skippedOpen, disabled, failed, ba.Err); txt != "" {
			m.setPendingToast(txt, warn)
		}
	}
	if out.Adopt == nil && out.BatchAdopt == nil && cancelled {
		m.setCancelledToast("approved", 0)
	}
	return persistTarget
}

func cachedUpgradeCompositeKey(kind, name string) string {
	return strings.ToLower(fallbackStr(strings.TrimSpace(kind), "cask")) + ":" + strings.ToLower(strings.TrimSpace(name))
}

func narrowRetryTaskRequest(req TaskRequest, out *TaskOutcome) (TaskRequest, bool, string) {
	if out == nil {
		return req, true, ""
	}
	switch req.Kind {
	case TaskAdopt:
		if out.BatchAdopt == nil || len(req.Targets) == 0 {
			return req, true, ""
		}
		done := make(map[string]bool)
		for _, ck := range out.BatchAdopt.Adopted {
			if k := strings.ToLower(strings.TrimSpace(ck)); k != "" {
				done[k] = true
			}
		}
		for _, o := range out.BatchAdopt.Outcomes {
			if o.Status == AdoptStatusAdopted || o.Status == AdoptStatusDisabled {
				if k := strings.ToLower(strings.TrimSpace(o.Cask)); k != "" {
					done[k] = true
				}
			}
		}
		var rem []AdoptTarget
		for _, t := range req.Targets {
			if !done[strings.ToLower(strings.TrimSpace(t.Cask))] {
				rem = append(rem, t)
			}
		}
		if len(rem) == 0 {
			return req, false, "No retryable apps remaining"
		}
		req.Targets = rem
		req.Title = "Approve " + pluralStr(len(rem), "app", "apps")
		return req, true, ""

	case TaskUpgrade:
		if out.BatchCached == nil || len(req.CachedTargets) == 0 {
			return req, true, ""
		}
		done := make(map[string]bool, len(out.BatchCached.Upgraded))
		for _, u := range out.BatchCached.Upgraded {
			done[cachedUpgradeCompositeKey(u.Kind, u.Name)] = true
		}
		var rem []CachedUpgradeTarget
		for _, t := range req.CachedTargets {
			if !done[cachedUpgradeCompositeKey(t.Kind, t.Name)] {
				rem = append(rem, t)
			}
		}
		if len(rem) == 0 {
			return req, false, "No retryable updates remaining"
		}
		req.CachedTargets = rem
		req.Title = "Apply " + pluralStr(len(rem), "cached update", "cached updates")
		return req, true, ""
	}
	return req, true, ""
}
