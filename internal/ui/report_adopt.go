package ui

import (
	"fmt"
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
}

// AdoptOutcome describes the per-app result of a single or batch Homebrew Cask adoption.
type AdoptOutcome struct {
	Cask        string
	AppName     string
	Status      string // AdoptStatusAdopted | AdoptStatusSkippedOpen | AdoptStatusDisabled | AdoptStatusFailed
	Reason      string // concise single-line detail
	ManualClose bool   // true when the app could not be auto-closed (host terminal/IDE, timeout, or orphan helper)
}

// AdoptExecResult captures the outcome of an interactive `tea.Exec` cask adopt.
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

func (m ReportModel) buildSingleAdoptConfirm(t AdoptTarget) confirmState {
	maxW := ShellWidth(m.width)
	ascii := m.theme.IsASCII()
	open := m.isTargetOpen(t.AppName, t.Path)

	cs := confirmState{
		kind:    confirmAdopt,
		appName: t.AppName,
		appPath: t.Path,
		cask:    t.Cask,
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
	for _, t := range targets {
		open := m.isTargetOpen(t.AppName, t.Path)
		if open {
			openAnyN++
		}
		if t.Outdated {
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
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Quit & update %d open apps", n), "", "  [y] quit & reopen  [n/Esc]", maxW)
	case needQuitN > 0:
		cs.adoptAltKey = "u"
		cs.adoptAlt = adoptExecOpts{quitOpen: true}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Approve %d apps", n), fmt.Sprintf(" (%d open)", needQuitN), fmt.Sprintf("  [y] %d ready  [u] quit+update all  [n/Esc]", readyN), maxW)
	case outdatedN == n:
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Update & adopt %d apps", n), "", "  [y] update all  [n/Esc]", maxW)
	case outdatedN > 0 && openAnyN == 0:
		cs.adoptAltKey = "f"
		cs.adoptAlt = adoptExecOpts{force: true}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Approve %d apps", n), fmt.Sprintf(" (%d outdated)", outdatedN), "  [y] smart  [f] reinstall all  [n/Esc]", maxW)
	case outdatedN > 0:
		cs.adoptAltKey = "u"
		cs.adoptAlt = adoptExecOpts{force: true, quitOpen: true}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Approve %d apps", n), fmt.Sprintf(" (%d outdated)", outdatedN), "  [y] smart  [u] quit+reinstall all  [n/Esc]", maxW)
	case openAnyN == 0:
		cs.adoptAltKey = "f"
		cs.adoptAlt = adoptExecOpts{force: true}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Adopt %d apps", n), "", "  [y] link all  [f] reinstall  [n/Esc]", maxW)
	default:
		cs.adoptAltKey = "u"
		cs.adoptAlt = adoptExecOpts{force: true, quitOpen: true}
		cs.prompt = formatBatchAdoptPrompt(fmt.Sprintf("Adopt %d apps", n), fmt.Sprintf(" (%d open)", openAnyN), "  [y] link safely  [u] quit+reinstall  [n/Esc]", maxW)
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
