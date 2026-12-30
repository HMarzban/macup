package ui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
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

func (m *ReportModel) editRule(key string, edit func(*state.RuleSet)) error {
	return m.editRules([]string{key}, edit)
}

func (m *ReportModel) editRules(keys []string, edit func(*state.RuleSet)) error {
	if m.actions.UpdateRules == nil || m.actions.LoadRules == nil {
		return errors.New("rule editing unavailable")
	}
	previous := m.ensureRules()
	err := m.actions.UpdateRules(func(current *state.RuleSet) error {
		// The report can outlive a rollback or a rule edit in another session.
		for _, key := range keys {
			a, b := previous.Snoozes[key], current.Snoozes[key]
			if previous.Policies[key] != current.Policies[key] || a.IgnoreVersion != b.IgnoreVersion ||
				!a.Until.Equal(b.Until) || !a.CreatedAt.Equal(b.CreatedAt) {
				return errors.New("rules changed, review and try again")
			}
		}
		edit(current)
		return nil
	})
	m.rules = m.actions.LoadRules()
	m.refreshDigestPreserveResolved()
	return err
}

// applySnoozeRule stores a snooze rule, persists rules.json, refreshes digest & verdict, and returns a toast.
func (m *ReportModel) applySnoozeRule(key, label string, until time.Time, ignoreVer string) tea.Cmd {
	err := m.editRule(key, func(rules *state.RuleSet) {
		rules.SetSnooze(state.SnoozeRule{
			Key:           key,
			Until:         until,
			IgnoreVersion: ignoreVer,
		})
	})
	if err != nil {
		return m.setToast("Failed to save snooze rule: "+err.Error(), true)
	}
	if ignoreVer != "" {
		return m.setToast(fmt.Sprintf("Snoozed %s until next version (ignoring %s)", label, ignoreVer), false)
	}
	days := int((time.Until(until) + 12*time.Hour) / (24 * time.Hour))
	if days < 1 {
		days = 1
	}
	msg := fmt.Sprintf("Snoozed %s for %s", label, pluralStr(days, "day", "days"))
	if m.activeTab != tabAttention {
		msg += " (press [Z] on Attention to review)"
	}
	return m.setToast(msg, false)
}

func (m ReportModel) snoozeKeys(kind, name string) []string {
	switch m.activeTab {
	case tabAttention:
		vis := m.visibleAttentionItems()
		if m.attnCursor < 0 || m.attnCursor >= len(vis) {
			break
		}
		it := vis[m.attnCursor]
		itPkg := fallbackStr(it.PackageName, fallbackStr(it.HomebrewCask, it.AppName))
		itKind := fallbackStr(it.PackageKind, "pkg")
		if itKind != kind || itPkg != name {
			break
		}
		if it.Kind == AttnSparkle {
			return triage.CanonicalRuleKeys(triage.KindApp, it.AppName, it.HomebrewCask)
		}
		if it.PackageKind != "" && it.PackageName != "" {
			return triage.CanonicalRuleKeys(it.PackageKind, it.PackageName, it.HomebrewCask)
		}
		if it.RuleKey != "" {
			return []string{it.RuleKey}
		}
	case tabApps:
		apps := m.filteredApps()
		if m.appsCursor < 0 || m.appsCursor >= len(apps) {
			break
		}
		a := apps[m.appsCursor]
		aKind, aName := "app", a.Name
		if a.HomebrewCask != "" {
			aKind, aName = "cask", a.HomebrewCask
		}
		if aKind == kind && aName == name {
			return triage.CanonicalRuleKeys(triage.KindApp, a.Name, a.HomebrewCask)
		}
	}
	return triage.CanonicalRuleKeys(kind, name, "")
}

// startSnoozeAction either clears an active snooze immediately or opens the 1-line inline snooze picker.
func (m *ReportModel) startSnoozeAction(kind, name, targetVer, label string) tea.Cmd {
	if strings.TrimSpace(name) == "" {
		return m.setToast("This item cannot be snoozed", true)
	}
	key := state.RuleKey(kind, name)
	keys := m.snoozeKeys(kind, name)
	if len(keys) == 0 && key != "" {
		keys = []string{key}
	}
	rules := m.ensureRules()
	if snoozed, _, _ := triage.CheckRule(rules, keys, targetVer, time.Now()); snoozed {
		if err := m.editRules(keys, func(r *state.RuleSet) {
			for _, k := range keys {
				r.ClearSnooze(k)
			}
		}); err != nil {
			return m.setToast("Failed to clear snooze: "+err.Error(), true)
		}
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
	next := state.NextPolicy(m.ensureRules().PolicyFor(key))
	if err := m.editRule(key, func(r *state.RuleSet) { r.SetPolicy(key, next) }); err != nil {
		return m.setToast("Failed to save auto-policy: "+err.Error(), true)
	}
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
		desc = "cask (skip cask in future runs)"
	case "app":
		desc = "app (ignore app in audits)"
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

// collectCachedTargets returns every downloaded update a batch apply may offer:
// cached deferred updates plus daemon-staged casks, under the user's rules.
func (m ReportModel) collectCachedTargets() []CachedUpgradeTarget {
	var out []CachedUpgradeTarget
	seen := make(map[string]bool)
	// A daemon snapshot can predate a restriction in the current report.
	// Reserve blocked keys first so stale staged entries cannot re-add them.
	for _, it := range m.digest.AttentionItems {
		if it.Kind == AttnDeferred && (it.Snoozed || !it.canDirectUpgrade()) {
			seen[state.RuleKey(it.PackageKind, triage.NormalizeFormulaKey(it.PackageName))] = true
		}
	}
	add := func(t CachedUpgradeTarget) {
		key := state.RuleKey(t.Kind, triage.NormalizeFormulaKey(t.Name))
		if seen[key] || strings.TrimSpace(t.Name) == "" {
			return
		}
		seen[key] = true
		out = append(out, t)
	}
	for _, it := range m.digest.AttentionItems {
		if it.cachedReady() {
			add(targetFromAttention(it))
		}
	}
	if m.autopilotSnap != nil {
		for _, sc := range m.autopilotSnap.Staged {
			if quarantinedIn(m.autopilotSnap.Quarantined, "cask", sc.Token, sc.NewVer) {
				continue
			}
			add(CachedUpgradeTarget{Kind: "cask", Name: sc.Token, AppName: sc.AppName, OldVer: sc.OldVer, NewVer: sc.NewVer})
		}
	}
	rules := m.rules
	if rules == nil && m.actions.LoadRules != nil {
		rules = m.actions.LoadRules()
	}
	return ReviewTargets(out, rules, time.Now())
}

func quarantinedIn(entries []state.QuarantineEntry, kind, name, version string) bool {
	ds := state.DaemonState{Quarantine: map[string]state.QuarantineEntry{}}
	for _, e := range entries {
		ds.Quarantine[strings.ToLower(e.Key)] = e
	}
	return ds.IsQuarantined(state.RuleKey(kind, name), version)
}

func (m ReportModel) batchReadyCount() int {
	if m.actions.StartTask == nil {
		return 0
	}
	return len(includedTargets(m.collectCachedTargets()))
}

func (m *ReportModel) triggerBatchCachedConfirm() tea.Cmd {
	targets := m.collectCachedTargets()
	if len(targets) == 0 {
		return m.setToast("No pre-fetched cached updates ready to apply", false)
	}
	if m.actions.StartTask == nil {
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
	kind := fallbackStr(it.PackageKind, "formula")
	if m.actions.StartTask == nil {
		if kind == "cask" {
			return m.setToast("Open the interactive macup report to migrate this cask", false)
		}
		return m.setToast(fmt.Sprintf("Run: brew install %s && brew uninstall %s", it.Replacement, pkg), false)
	}
	order := "installs replacement first"
	if kind == "cask" {
		order = "shared apps require backup and removal first"
	}
	m.confirm = confirmState{
		kind:       confirmMigrate,
		migrateOld: pkg,
		migrateNew: it.Replacement,
		pkgKind:    kind,
		prompt:     fmt.Sprintf("Migrate %s -> %s (%s)?  [y] migrate  [n/Esc] cancel", pkg, it.Replacement, order),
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
	m.autopilotMod.checkSession = m.isDryRun()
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

func stripQuarantineTag(tags []state.RiskTag) []state.RiskTag {
	if len(tags) == 0 {
		return tags
	}
	var out []state.RiskTag
	for _, tg := range tags {
		if tg != state.TagQuarantined {
			out = append(out, tg)
		}
	}
	return out
}

func keyMatchesQuarantine(qKey string, keys []string) bool {
	for _, k := range keys {
		if strings.EqualFold(k, qKey) {
			return true
		}
	}
	return false
}

// clearQuarantineInMemory strips quarantine markers from rollback, autopilot, run-record
// DeferredCasks, and AttentionItems in memory and recomputes unresolved rollups.
func (m *ReportModel) clearQuarantineInMemory(qKey string) {
	if strings.TrimSpace(qKey) == "" {
		return
	}
	if m.actions.LoadRollbacks != nil {
		m.rollbackList, m.rollbackQuar = m.actions.LoadRollbacks()
	}
	if len(m.rollbackQuar) > 0 {
		var kept []state.QuarantineEntry
		for _, q := range m.rollbackQuar {
			if !strings.EqualFold(q.Key, qKey) {
				kept = append(kept, q)
			}
		}
		m.rollbackQuar = kept
	}
	if m.autopilotSnap != nil {
		var kept []state.QuarantineEntry
		for _, q := range m.autopilotSnap.Quarantined {
			if !strings.EqualFold(q.Key, qKey) {
				kept = append(kept, q)
			}
		}
		m.autopilotSnap.Quarantined = kept
	}
	if m.rec != nil {
		for si := range m.rec.Steps {
			for di := range m.rec.Steps[si].DeferredCasks {
				dc := &m.rec.Steps[si].DeferredCasks[di]
				pkgKind := dc.EffectiveKind()
				keys := append([]string{state.RuleKey(pkgKind, dc.Cask)}, triage.CanonicalRuleKeys(pkgKind, dc.Cask, dc.AppName)...)
				if keyMatchesQuarantine(qKey, keys) {
					dc.RiskTags = stripQuarantineTag(dc.RiskTags)
				}
			}
		}
	}
	for i := range m.digest.AttentionItems {
		it := &m.digest.AttentionItems[i]
		var keys []string
		if it.RuleKey != "" {
			keys = append(keys, it.RuleKey)
		}
		if it.Kind == AttnSparkle {
			keys = append(keys, triage.CanonicalRuleKeys(triage.KindApp, it.AppName, it.HomebrewCask)...)
		} else if it.PackageKind != "" && it.PackageName != "" {
			keys = append(keys, triage.CanonicalRuleKeys(it.PackageKind, it.PackageName, it.HomebrewCask)...)
		}
		if keyMatchesQuarantine(qKey, keys) {
			it.Quarantined = false
			it.RiskTags = stripQuarantineTag(it.RiskTags)
		}
	}
	m.recomputeUnresolved()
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
			if !rec.CanRestore() {
				return m, m.setToast("This snapshot is no longer available for restore", false)
			}
			if m.actions.StartTask == nil {
				return m, m.setToast("Run 'macup rollback "+rec.Name+"' from your shell", false)
			}
			m.closeOverlay()
			m.confirm = confirmState{
				securityFix: m.wasSecurityFix(rec),
				kind:        confirmRollback,
				rollbackRec: rec,
				prompt:      SanitizeText(fmt.Sprintf("Roll back %s (%s -> %s)?  [y] restore offline  [n/Esc] cancel", rec.Name, rec.NewVer, rec.OldVer), m.theme.IsASCII()),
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
			m.clearQuarantineInMemory(qKey)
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
	if len(recs) == 0 && m.rollbackFilter != "" && len(m.rollbackList) > 0 {
		lines = append(lines, "",
			"  "+t.Bold.Render(ClipRunes(SanitizeText("No snapshot for "+m.rollbackFilter+".", ascii), iw-2, ascii)),
			"  "+t.RenderKeyHint("a", "show the others", true), "")
	} else if len(recs) == 0 {
		lines = append(lines,
			"",
			"  "+t.Dim.Render("No reversible rollback snapshots available."),
			"  "+t.Subtle.Render(ClipRunes("Covers Homebrew formulae (Cellar) & pure-.app casks (APFS snapshot) for 7d.", iw-2, ascii)),
			"  "+t.Subtle.Render(ClipRunes("Language & toolchain ecosystems self-manage their own versions.", iw-2, ascii)),
			"  "+t.Subtle.Render(ClipRunes("A formula snapshot is lost once brew removes the old version.", iw-2, ascii)),
		)
	} else {
		narrow := iw < 80
		if narrow {
			lines = append(lines, t.Subtle.Render("    PACKAGE             VERSION                 AGE    STATUS"))
		} else {
			lines = append(lines, t.Subtle.Render("    PACKAGE           VERSION             MECHANISM             AGE    STATUS"))
		}
		lines = append(lines, RenderHairline(t, iw))
		var rows []string
		for i, r := range recs {
			sel := i == m.rollbackCur
			mech := "formula · Cellar"
			if r.Kind == "cask" {
				mech = "cask · APFS snapshot"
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
					t.Bold.Render(PadRightRunes(SanitizeText(r.Name, ascii), 16, ascii)),
					ColorizeArrows(PadRightRunes(SanitizeText(ver, ascii), 18, ascii), t, t.Dim),
					t.Dim.Render(PadRightRunes(SanitizeText(mech, ascii), 20, ascii)),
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
		lines = append(lines, t.Yellow.Render(fmt.Sprintf("  %s — select and press [u] to clear quarantine", pluralStr(len(m.rollbackQuar), "quarantined package", "quarantined packages"))))
	}

	snapCount := pluralStr(len(recs), "snapshot", "snapshots")
	meta := snapCount
	if m.rollbackFilter != "" {
		meta = fmt.Sprintf("filter:%s · %s ([a] all)", m.rollbackFilter, snapCount)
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

// hasSnapshot reports whether macup can restore a previous version of name.
func (m ReportModel) hasSnapshot(kind, name string) bool {
	if m.actions.LoadRollbacks == nil {
		return false
	}
	recs, _ := m.actions.LoadRollbacks()
	for _, r := range recs {
		if r.Kind == kind && strings.EqualFold(r.Name, name) && r.CanRestore() {
			return true
		}
	}
	return false
}

// wasSecurityFix reports whether restoring rec undoes an update that fixed one.
func (m ReportModel) wasSecurityFix(rec *state.RollbackRecord) bool {
	for _, run := range append([]*state.RunRecord{m.rec}, m.histRuns...) {
		if run == nil {
			continue
		}
		for _, st := range run.Steps {
			for _, c := range st.Changes {
				if c.SecurityFix && strings.EqualFold(c.Name, rec.Name) && c.New == rec.NewVer {
					return true
				}
			}
		}
	}
	return false
}
