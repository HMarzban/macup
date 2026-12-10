package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

// visibleAttentionItems returns the Attention queue honoring the [Z] show-snoozed toggle.
func (m ReportModel) visibleAttentionItems() []AttentionItem {
	if m.showSnoozed {
		return m.digest.AttentionItems
	}
	var out []AttentionItem
	for _, it := range m.digest.AttentionItems {
		if !it.Snoozed {
			out = append(out, it)
		}
	}
	return out
}

func (m *ReportModel) ensureRules() *state.RuleSet {
	if m.rules == nil {
		if m.actions.LoadRules != nil {
			m.rules = m.actions.LoadRules()
		}
		if m.rules == nil {
			m.rules = state.NewRuleSet()
		}
	}
	return m.rules
}

func (m *ReportModel) persistRules() error {
	if m.actions.SaveRules != nil && m.rules != nil {
		return m.actions.SaveRules(m.rules)
	}
	return nil
}

// applySnoozeRule stores a snooze rule, persists rules.json, refreshes digest & verdict, and returns a toast.
func (m *ReportModel) applySnoozeRule(key, label string, until time.Time, ignoreVer string) tea.Cmd {
	rules := m.ensureRules()
	rules.SetSnooze(state.SnoozeRule{
		Key:           key,
		Until:         until,
		IgnoreVersion: ignoreVer,
		CreatedAt:     time.Now(),
	})
	if err := m.persistRules(); err != nil {
		return m.setToast("Failed to save snooze rule: "+err.Error(), true)
	}
	m.refreshDigestPreserveResolved()
	if ignoreVer != "" {
		return m.setToast(fmt.Sprintf("Snoozed %s until next version (ignoring %s)", label, ignoreVer), false)
	}
	return m.setToast(fmt.Sprintf("Snoozed %s for 7 days (press [Z] on Attention to review)", label), false)
}

// startSnoozeAction either clears an active snooze immediately or opens the 1-line inline snooze picker.
func (m *ReportModel) startSnoozeAction(kind, name, targetVer, label string) tea.Cmd {
	if strings.TrimSpace(name) == "" {
		return m.setToast("This item cannot be snoozed", true)
	}
	key := state.RuleKey(kind, name)
	rules := m.ensureRules()
	if rules.IsSnoozed(key, targetVer, time.Now()) {
		rules.ClearSnooze(key)
		if err := m.persistRules(); err != nil {
			return m.setToast("Failed to clear snooze: "+err.Error(), true)
		}
		m.refreshDigestPreserveResolved()
		return m.setToast("Unsnoozed "+fallbackStr(label, name), false)
	}
	lbl := fallbackStr(label, name)
	prompt := fmt.Sprintf("Snooze %s?  [1] 7 days  [2] until next version  [Esc] cancel", lbl)
	if strings.TrimSpace(targetVer) == "" {
		prompt = fmt.Sprintf("Snooze %s for 7 days?  [1/y] snooze  [Esc] cancel", lbl)
	}
	m.confirm = confirmState{
		kind:        confirmSnooze,
		prompt:      prompt,
		snoozeKey:   key,
		snoozeLabel: lbl,
		snoozeVer:   targetVer,
	}
	return nil
}

// cyclePolicyAction cycles AutoPolicy (default -> always-auto -> manual-only -> default) in 1 keystroke [t].
func (m *ReportModel) cyclePolicyAction(kind, name, label string) tea.Cmd {
	if strings.TrimSpace(name) == "" {
		return m.setToast("Auto-policy is available on packages and apps", true)
	}
	key := state.RuleKey(kind, name)
	rules := m.ensureRules()
	next := state.NextPolicy(rules.PolicyFor(key))
	rules.SetPolicy(key, next)
	if err := m.persistRules(); err != nil {
		return m.setToast("Failed to save auto-policy: "+err.Error(), true)
	}
	m.refreshDigestPreserveResolved()
	return m.setToast(fmt.Sprintf("Auto-policy for %s -> %s", fallbackStr(label, name), next), false)
}

// startUnifiedPinPrompt opens the inline pin/ignore confirmation for formula, cask, or unmanaged app.
func (m *ReportModel) startUnifiedPinPrompt(kind, group, name string) tea.Cmd {
	if strings.TrimSpace(name) == "" {
		return m.setToast("Nothing pin-able selected", true)
	}
	if m.actions.PinItem == nil {
		return m.setToast("Run 'macup pin "+name+"' from your shell", false)
	}
	desc := "formula (brew pin)"
	switch kind {
	case "cask":
		desc = "cask (toggle ignore_casks)"
	case "app":
		desc = "app (toggle ignore_apps)"
	}
	m.confirm = confirmState{
		kind:     confirmPin,
		pinGroup: group,
		pinKind:  kind,
		pinPkg:   name,
		prompt:   fmt.Sprintf("Pin/ignore %s as %s?  [y] apply  [n/Esc] cancel", name, desc),
	}
	return nil
}

// collectCachedTargets returns all unresolved, unsnoozed cached deferred updates
// plus daemon-staged pure-.app casks ready for batch flush [U].
func (m ReportModel) collectCachedTargets() []CachedUpgradeTarget {
	var out []CachedUpgradeTarget
	seen := make(map[string]bool)
	add := func(kind, name, app string) {
		k := strings.ToLower(strings.TrimSpace(kind))
		if k == "" {
			k = "cask"
		}
		n := strings.TrimSpace(name)
		if n == "" {
			return
		}
		key := k + ":" + strings.ToLower(n)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, CachedUpgradeTarget{AppName: app, Name: n, Kind: k})
	}
	for _, it := range m.digest.AttentionItems {
		if it.Resolved || it.Snoozed || it.Kind != AttnDeferred || !it.Cached || it.MinMacOS != "" || it.MDMManaged || it.BundleIDMismatch {
			continue
		}
		add(fallbackStr(it.PackageKind, "cask"), fallbackStr(it.PackageName, it.HomebrewCask), it.AppName)
	}
	if m.autopilotSnap != nil {
		now := time.Now()
		for _, sc := range m.autopilotSnap.Staged {
			key := state.RuleKey("cask", sc.Token)
			if m.rules != nil && m.rules.IsSnoozed(key, sc.NewVer, now) {
				continue
			}
			add("cask", sc.Token, sc.AppName)
		}
	}
	return out
}

func (m *ReportModel) triggerBatchCachedConfirm() tea.Cmd {
	targets := m.collectCachedTargets()
	if len(targets) == 0 {
		return m.setToast("No pre-fetched cached updates ready to apply", false)
	}
	if m.actions.BuildBatchCachedExec == nil {
		return m.setToast("Run 'macup' to apply cached updates", false)
	}
	m.confirm = confirmState{
		kind:          confirmBatchCached,
		cachedTargets: targets,
		prompt:        fmt.Sprintf("Apply all %d pre-fetched cached updates now?  [y] apply batch  [n/Esc] cancel", len(targets)),
	}
	return nil
}

func (m *ReportModel) triggerMigrateConfirm(it AttentionItem) tea.Cmd {
	if it.Replacement == "" {
		return m.setToast("No replacement package recorded for this item", true)
	}
	pkg := fallbackStr(it.PackageName, it.HomebrewCask)
	if m.actions.BuildMigrateExec == nil {
		return m.setToast(fmt.Sprintf("Run: brew install %s && brew uninstall %s", it.Replacement, pkg), false)
	}
	m.confirm = confirmState{
		kind:       confirmMigrate,
		migrateOld: pkg,
		migrateNew: it.Replacement,
		pkgKind:    fallbackStr(it.PackageKind, "formula"),
		prompt:     fmt.Sprintf("Migrate %s -> %s (installs replacement first)?  [y] migrate  [n/Esc] cancel", pkg, it.Replacement),
	}
	return nil
}

// openAutopilot opens the interactive [P] Autopilot Control Plane overlay.
func (m *ReportModel) openAutopilot() {
	var snap AutopilotSnapshot
	if m.actions.Autopilot.Refresh != nil {
		snap = m.actions.Autopilot.Refresh()
		cp := snap
		m.autopilotSnap = &cp
	} else if m.autopilotSnap != nil {
		snap = *m.autopilotSnap
	} else {
		snap = AutopilotSnapshot{Mode: "off"}
	}
	snap.Rules = m.ensureRules()
	m.autopilotMod = NewAutopilotModel(snap, m.theme, false, m.actions.Autopilot)
	m.autopilotMod.width = m.width
	m.autopilotMod.height = m.height
	m.setOverlay(overlayAutopilot)
}

// ---- Rollback & Version Inspector Overlay ([b] on Tab 2 / Tab 7 / : rollback) ----

func (m *ReportModel) openRollbackInspector(filterPkg string) {
	m.rollbackFilter = strings.TrimSpace(filterPkg)
	m.rollbackCur = 0
	m.rollbackScroll = 0
	if m.actions.LoadRollbacks != nil {
		m.rollbackList, m.rollbackQuar = m.actions.LoadRollbacks()
	} else if m.autopilotSnap != nil {
		m.rollbackList = m.autopilotSnap.Rollbacks
		m.rollbackQuar = m.autopilotSnap.Quarantined
	}
	// If filtering for a package that has no direct snapshots, show all snapshots gracefully.
	if m.rollbackFilter != "" && len(m.filteredRollbacks()) == 0 {
		m.rollbackFilter = ""
	}
	m.setOverlay(overlayRollback)
}

func (m ReportModel) filteredRollbacks() []*state.RollbackRecord {
	if m.rollbackFilter == "" {
		return m.rollbackList
	}
	var out []*state.RollbackRecord
	for _, r := range m.rollbackList {
		if strings.EqualFold(r.Name, m.rollbackFilter) || strings.EqualFold(r.AppName, m.rollbackFilter) {
			out = append(out, r)
		}
	}
	return out
}

func (m ReportModel) isRollbackQuarantined(r *state.RollbackRecord) (state.QuarantineEntry, bool) {
	key := state.RuleKey(r.Kind, r.Name)
	for _, q := range m.rollbackQuar {
		if strings.EqualFold(q.Key, key) && q.Quarantined {
			return q, true
		}
	}
	return state.QuarantineEntry{}, false
}

func (m ReportModel) handleRollbackKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	recs := m.filteredRollbacks()
	key := msg.String()
	viewH := maxInt(3, m.bodyHeight()-CardChromeRows(m.theme)-6)
	if moveCursor(&m.rollbackCur, len(recs), key) {
		m.rollbackScroll = keepCursorVisible(m.rollbackCur, m.rollbackScroll, viewH)
		return m, nil
	}
	switch key {
	case "esc", "q":
		m.closeOverlay()
		return m, nil
	case "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	case "a":
		if m.rollbackFilter != "" {
			m.rollbackFilter = ""
			m.rollbackCur = 0
			m.rollbackScroll = 0
		}
	case "enter", " ":
		if m.rollbackCur >= 0 && m.rollbackCur < len(recs) {
			rec := recs[m.rollbackCur]
			if m.actions.BuildRollbackExec == nil {
				return m, m.setToast("Run 'macup rollback "+rec.Name+"' from your shell", false)
			}
			m.closeOverlay()
			m.confirm = confirmState{
				kind:        confirmRollback,
				rollbackRec: rec,
				prompt:      fmt.Sprintf("Rollback %s (%s -> %s)?  [y] restore offline  [n/Esc] cancel", rec.Name, rec.NewVer, rec.OldVer),
			}
		}
	case "u":
		if m.rollbackCur >= 0 && m.rollbackCur < len(recs) {
			rec := recs[m.rollbackCur]
			qKey := state.RuleKey(rec.Kind, rec.Name)
			if _, isQ := m.isRollbackQuarantined(rec); !isQ {
				return m, m.setToast(rec.Name+" is not quarantined", false)
			}
			if m.actions.ClearQuarantine == nil {
				return m, m.setToast("Clear quarantine unavailable in this mode", true)
			}
			if err := m.actions.ClearQuarantine(qKey); err != nil {
				return m, m.setToast("Un-quarantine failed: "+err.Error(), true)
			}
			if m.actions.LoadRollbacks != nil {
				m.rollbackList, m.rollbackQuar = m.actions.LoadRollbacks()
			}
			return m, m.setToast("Cleared quarantine for "+rec.Name, false)
		}
	}
	return m, nil
}

func (m ReportModel) renderRollbackOverlay(w, bodyH int) string {
	t := m.theme
	ascii := t.IsASCII()
	ic := t.Icons
	mw := autopilotModalWidth(w)
	iw := CardInnerWidth(mw, t)
	chromeH := CardChromeRows(t)
	viewH := maxInt(5, bodyH-chromeH-4)

	recs := m.filteredRollbacks()
	if m.rollbackCur >= len(recs) && len(recs) > 0 {
		m.rollbackCur = len(recs) - 1
	}

	var lines []string
	if len(recs) == 0 {
		lines = append(lines,
			"",
			"  "+t.Dim.Render("No reversible rollback snapshots available."),
			"  "+t.Subtle.Render(ClipRunes("Covers Homebrew formulae (Cellar) & pure-.app casks (APFS CoW) for 7d.", iw-2, ascii)),
			"  "+t.Subtle.Render(ClipRunes("Language & toolchain ecosystems self-manage their own versions.", iw-2, ascii)),
		)
	} else {
		narrow := iw < 80
		if narrow {
			lines = append(lines, t.Subtle.Render("    PACKAGE             VERSION                 AGE    STATUS"))
		} else {
			lines = append(lines, t.Subtle.Render("    PACKAGE            VERSION              MECHANISM          AGE   STATUS"))
		}
		lines = append(lines, RenderHairline(t, iw))
		var rows []string
		for i, r := range recs {
			sel := i == m.rollbackCur
			mech := "formula · Cellar"
			if r.Kind == "cask" {
				mech = "cask · APFS CoW"
			}
			age := HumanAge(time.Since(r.Timestamp))
			ver := fmt.Sprintf("%s -> %s", r.NewVer, r.OldVer)
			stDisp := r.Status
			stSty := t.Dim
			if _, isQ := m.isRollbackQuarantined(r); isQ {
				if t.Mode == ModeColor {
					stDisp = t.RenderPill("quarantined", t.PillSoftWarn)
				} else {
					stDisp = "[quarantined]"
				}
			} else {
				switch r.Status {
				case "active":
					stSty = t.Green
				case "rolled_back":
					stSty = t.Cyan
				case "failed":
					stSty = t.Red
				}
				stDisp = stSty.Render(SanitizeText(stDisp, ascii))
			}
			var core string
			if narrow {
				core = fmt.Sprintf("%s  %s  %s  %s",
					t.Bold.Render(PadRightRunes(SanitizeText(r.Name, ascii), 18, ascii)),
					ColorizeArrows(PadRightRunes(SanitizeText(ver, ascii), 22, ascii), t, t.Dim),
					t.Subtle.Render(PadRightRunes(age, 5, ascii)),
					stDisp,
				)
			} else {
				core = fmt.Sprintf("%s  %s  %s  %s  %s",
					t.Bold.Render(PadRightRunes(SanitizeText(r.Name, ascii), 17, ascii)),
					ColorizeArrows(PadRightRunes(SanitizeText(ver, ascii), 19, ascii), t, t.Dim),
					t.Dim.Render(PadRightRunes(SanitizeText(mech, ascii), 17, ascii)),
					t.Subtle.Render(PadRightRunes(age, 5, ascii)),
					stDisp,
				)
			}
			if sel {
				rows = append(rows, t.RenderHighlightRow(iw, true, core))
			} else {
				rows = append(rows, "  "+core)
			}
		}
		listRows := maxInt(3, viewH-2)
		scroll := keepCursorVisible(m.rollbackCur, m.rollbackScroll, listRows)
		lines = append(lines, slicePlain(rows, scroll, listRows)...)
	}

	if len(m.rollbackQuar) > 0 {
		lines = append(lines, RenderHairline(t, iw))
		lines = append(lines, t.Yellow.Render(fmt.Sprintf("  %d quarantined package(s) — select and press [u] to clear quarantine", len(m.rollbackQuar))))
	}

	meta := fmt.Sprintf("%d snapshots", len(recs))
	if m.rollbackFilter != "" {
		meta = fmt.Sprintf("filter:%s · %d snapshots ([a] all)", m.rollbackFilter, len(recs))
	}
	if len(recs) > maxInt(3, viewH-2) {
		listRows := maxInt(3, viewH-2)
		scroll := keepCursorVisible(m.rollbackCur, m.rollbackScroll, listRows)
		meta = prependScrollRange(meta, scroll, listRows, len(recs), t)
	}

	card := RenderTitledCard(IconPrefix(ic.Rollback, "Rollback & Version Inspector"), meta, lines, mw, 0, t.BorderFocus, t.BorderFocusC, t)
	cardLines := strings.Split(card, "\n")
	padLeft := ""
	if mw < w {
		padLeft = strings.Repeat(" ", (w-mw)/2)
	}
	var out []string
	for _, cl := range cardLines {
		if len(out) >= bodyH {
			break
		}
		out = append(out, padLeft+cl)
	}
	return padToHeight(strings.Join(out, "\n"), bodyH)
}
