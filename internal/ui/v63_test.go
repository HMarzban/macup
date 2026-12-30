package ui

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func buildV63SecurityRecord() *state.RunRecord {
	return &state.RunRecord{
		Version:     "v6.3.0",
		Host:        "macbook",
		MacOS:       "26.4",
		Start:       time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC),
		End:         time.Date(2026, 12, 10, 9, 0, 12, 0, time.UTC),
		DurationSec: 12,
		Result:      "warnings",
		Steps: []state.StepRecord{
			{
				Index:     1,
				ID:        "brew-upgrade",
				ShortName: "Homebrew",
				Status:    state.StatusWarn,
				Summary:   "1 upgraded, 2 security advisories",
				Changes: []state.Change{
					{
						Group:       "Formulae",
						Name:        "openssl@3",
						Old:         "3.4.0",
						New:         "3.4.1",
						Display:     "openssl@3 3.4.0 -> 3.4.1",
						SecurityFix: true,
						FixedCVEs:   []string{"CVE-2026-0101"},
					},
				},
				DeferredCasks: []state.DeferredCask{
					{
						Cask:     "curl",
						Kind:     "formula",
						Old:      "8.11.0",
						New:      "8.12.1",
						Cached:   true,
						Reason:   "manual-only policy",
						RiskTier: state.RiskHigh,
					},
					{
						Cask:    "raycast",
						Kind:    "cask",
						AppName: "Raycast",
						Old:     "1.80.0",
						New:     "1.81.0",
						Cached:  true,
						Reason:  "running",
					},
				},
				FormulaVulns: []state.FormulaVuln{
					{
						Formula:        "curl",
						InstalledVer:   "8.11.0",
						FixAvailable:   true,
						FixedInVersion: "8.12.1",
						MaxSeverity:    state.SeverityCritical,
						AdvisoryURL:    "https://curl.se/docs/CVE-2026-1234.html",
						Vulnerabilities: []state.VulnEntry{
							{ID: "GHSA-aaaa-bbbb-cccc", CVE: "CVE-2026-1234", Severity: state.SeverityCritical, Summary: "Heap buffer overflow"},
						},
					},
					{
						Formula:        "jq",
						InstalledVer:   "1.7.0",
						FixAvailable:   true,
						FixedInVersion: "1.7.1",
						MaxSeverity:    state.SeverityHigh,
						Pinned:         true,
						AdvisoryURL:    "https://osv.dev/vulnerability/GHSA-1111-2222-3333",
						Vulnerabilities: []state.VulnEntry{
							{ID: "GHSA-1111-2222-3333", CVE: "CVE-2026-5678", Severity: state.SeverityHigh, Summary: "Stack overflow"},
						},
					},
				},
			},
			{
				Index:     2,
				ID:        "macos-updates",
				ShortName: "macOS",
				Status:    state.StatusWarn,
				Summary:   "macOS 26.4.1 security advisory (1 KEV)",
				MacOSAdvisory: &state.MacOSSecurityAdvisory{
					CurrentVersion:        "26.4",
					LatestVersion:         "26.4.1",
					ReleaseDate:           "2026-12-08",
					UniqueCVECount:        14,
					ActivelyExploitedCVEs: []string{"CVE-2026-9999"},
					AdvisoryURL:           "https://support.apple.com/en-us/123456",
				},
			},
		},
	}
}

func TestV63SOFASeparateFromUnrelatedUpdate(t *testing.T) {
	rec := buildV63SecurityRecord()
	st := &rec.Steps[1]
	st.MacOSUpdates = []state.MacOSUpdate{{Name: "macOS", Version: "27.0"}}
	var found bool
	for _, it := range DigestRun(rec).AttentionItems {
		if it.Kind != AttnMacOS {
			continue
		}
		if it.HasKEV {
			if found || !it.AdvisoryOnly || it.NewVer != "26.4.1" {
				t.Fatalf("unexpected SOFA row: %+v", it)
			}
			found = true
		}
	}
	if !found || len(formatStaticSecurityLines(*st, 100, NewTheme(ModeASCII))) != 1 || len(formatMarkdownSecurityLines(*st)) != 1 {
		t.Fatal("missing standalone KEV advisory for 26.4.1")
	}
}

func TestV63SecurityMergeQueueOrderingAndUnifiedSeverityLadder(t *testing.T) {
	rec := buildV63SecurityRecord()
	// Also add a signing failure + normal step failure so we verify exact bucket order!
	rec.Steps = append(rec.Steps, state.StepRecord{
		Index:     3,
		ID:        "brew-casks",
		ShortName: "Casks",
		Status:    state.StatusFail,
		Problems: []state.Problem{
			{Severity: state.StatusFail, Message: "team-id! docker signing identity changed"},
			{Severity: state.StatusFail, Message: "ordinary build failure"},
		},
	})

	d := DigestRun(rec)

	// Zero-duplicate merge: curl appears ONCE (enriched AttnDeferred), jq ONCE (AttnSecurity pinned),
	// macOS 26.4.1 ONCE (advisory-only AttnMacOS with RuleKey macos:26.4.1), raycast ONCE (normal AttnDeferred).
	curlCount := 0
	var jqItem, macosItem, curlItem AttentionItem
	for _, it := range d.AttentionItems {
		switch it.PackageName {
		case "curl":
			curlCount++
			curlItem = it
		case "jq":
			jqItem = it
		case "26.4.1":
			macosItem = it
		}
	}
	if curlCount != 1 {
		t.Fatalf("expected curl exactly once (zero-duplicate merge), got %d", curlCount)
	}
	if curlItem.Kind != AttnDeferred || !curlItem.HasHighCVE || !curlItem.canDirectUpgrade() {
		t.Fatalf("expected curl enriched AttnDeferred with HasHighCVE & direct upgrade, got %+v", curlItem)
	}
	if jqItem.Kind != AttnSecurity || !jqItem.Pinned || jqItem.canDirectUpgrade() {
		t.Fatalf("expected pinned jq as AttnSecurity with canDirectUpgrade=false, got %+v", jqItem)
	}
	if macosItem.Kind != AttnMacOS || !macosItem.AdvisoryOnly || !macosItem.HasKEV || macosItem.RuleKey != state.RuleKey("macos", "26.4.1") {
		t.Fatalf("expected MDM-hidden macOS KEV advisory item, got %+v", macosItem)
	}

	// Verify exact priority ordering:
	// [0] macOS KEV (exploited) -> [1] team-id! (secFails) -> [2] ordinary fail -> [3..4] curl/jq CVEs -> [5] raycast deferred
	if len(d.AttentionItems) != 6 {
		t.Fatalf("expected 6 attention items, got %d: %+v", len(d.AttentionItems), d.AttentionItems)
	}
	if !d.AttentionItems[0].HasKEV {
		t.Fatalf("item[0] should be KEV, got %+v", d.AttentionItems[0])
	}
	if !d.AttentionItems[1].TeamIDMismatch {
		t.Fatalf("item[1] should be team-id!, got %+v", d.AttentionItems[1])
	}
	if d.AttentionItems[2].Kind != AttnFail || d.AttentionItems[2].TeamIDMismatch {
		t.Fatalf("item[2] should be ordinary fail, got %+v", d.AttentionItems[2])
	}
	if d.AttentionItems[3].PackageName != "curl" || d.AttentionItems[4].PackageName != "jq" {
		t.Fatalf("critical curl fix should precede high jq fix, got %+v / %+v", d.AttentionItems[3], d.AttentionItems[4])
	}
	if d.AttentionItems[5].PackageName != "raycast" {
		t.Fatalf("item[5] should be normal deferred raycast, got %+v", d.AttentionItems[5])
	}

	// Verify Unified Severity Ladder tags & strict <= 1 pill/row!
	m := NewReportModel(rec, NewTheme(ModeColor), 120, 32, ReportActions{})
	if got := ansi.Strip(m.attentionRowTag(d.AttentionItems[0])); !strings.Contains(got, "KEV") {
		t.Fatalf("tag[0] = %q, want KEV", got)
	}
	if got := ansi.Strip(m.attentionRowTag(d.AttentionItems[1])); !strings.Contains(got, "team-id!") {
		t.Fatalf("tag[1] = %q, want team-id!", got)
	}
	if got := ansi.Strip(m.attentionRowTag(curlItem)); !strings.Contains(got, "CVE") || strings.Contains(got, "cached") {
		t.Fatalf("CVE must beat cached with <=1 pill; got %q", got)
	}
	// Verdict escalation when no failures exist (only KEV):
	recKEVOnly := buildV63SecurityRecord()
	dKEV := DigestRun(recKEVOnly)
	if dKEV.VerdictStatus != state.StatusFail || dKEV.VerdictPillText != "1 KEV ALERT" {
		t.Fatalf("expected KEV verdict escalation, got status=%v pill=%q", dKEV.VerdictStatus, dKEV.VerdictPillText)
	}
	cells := buildKPICells(recKEVOnly, dKEV, NewTheme(ModeASCII))
	if !strings.Contains(ansi.Strip(cells[3].val), "1 KEV alert") {
		t.Fatalf("expected KPI HEALTH tile to escalate for KEV, got %q", ansi.Strip(cells[3].val))
	}
}

func TestV63LiveSecurityResolutionAndNoResurrection(t *testing.T) {
	rec := buildV63SecurityRecord()
	// Make jq non-pinned so we test direct AttnSecurity resolution too.
	rec.Steps[0].FormulaVulns[1].Pinned = false
	rec.Steps[1].MacOSAdvisory = nil // isolate formula CVE resolution

	var persisted *state.RunRecord
	m := NewReportModel(rec, NewTheme(ModeColor), 110, 30, ReportActions{
		PersistRun: func(r *state.RunRecord) { persisted = r },
	})
	if m.digest.SecurityAttn != 2 || m.digest.HighCVECount != 2 {
		t.Fatalf("initial security counts = (%d, %d), want (2, 2)", m.digest.SecurityAttn, m.digest.HighCVECount)
	}

	// Simulate completing [u] on curl (AttnDeferred with CVE) and jq (AttnSecurity).
	m, _ = deliverTaskOutcome(m, TaskRequest{Kind: TaskUpgrade}, &TaskOutcome{
		Kind:     TaskUpgrade,
		Deferred: &DeferredUpgradeExecResult{Cask: "curl", Kind: "formula"},
	})
	m, _ = deliverTaskOutcome(m, TaskRequest{Kind: TaskUpgrade}, &TaskOutcome{
		Kind:     TaskUpgrade,
		Deferred: &DeferredUpgradeExecResult{Cask: "jq", Kind: "formula"},
	})

	if m.digest.SecurityAttn != 0 || m.digest.HighCVECount != 0 {
		t.Fatalf("expected security counts to drop to 0 after patching, got (%d, %d)", m.digest.SecurityAttn, m.digest.HighCVECount)
	}
	if persisted == nil {
		t.Fatal("expected PersistRun to be invoked after upgrade")
	}
	for _, fv := range persisted.Steps[0].FormulaVulns {
		if !fv.ResolvedInRun {
			t.Fatalf("expected FormulaVuln %s to be marked ResolvedInRun=true", fv.Formula)
		}
	}

	// Reloading persisted record (like `macup report`) must NEVER resurrect patched CVEs!
	reloaded := DigestRun(persisted)
	if reloaded.SecurityAttn != 0 || reloaded.HighCVECount != 0 {
		t.Fatalf("reloaded digest resurrected resolved CVEs: %+v", reloaded)
	}
	for _, it := range reloaded.AttentionItems {
		if it.PackageName == "curl" || it.PackageName == "jq" {
			t.Fatalf("resolved formula %s resurrected in AttentionItems", it.PackageName)
		}
	}
}

func TestV63SnoozeRespectsKEVAndToggleZ(t *testing.T) {
	rec := buildV63SecurityRecord()
	rec.Steps[0].FormulaVulns = nil
	rec.Steps[0].DeferredCasks = nil

	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{
		Key:   state.RuleKey("macos", "26.4.1"),
		Until: time.Now().Add(7 * 24 * time.Hour),
	})
	m := NewReportModel(rec, NewTheme(ModeColor), 110, 30, ReportActions{
		LoadRules: func() *state.RuleSet { return rules },
	})
	if m.digest.KEVCount != 0 || m.digest.SecurityAttn != 0 || m.digest.SnoozedAttn != 1 {
		t.Fatalf("snoozed KEV should be excluded from active rollups: kev=%d sec=%d snz=%d", m.digest.KEVCount, m.digest.SecurityAttn, m.digest.SnoozedAttn)
	}
	if len(m.visibleAttentionItems()) != 0 {
		t.Fatalf("expected 0 visible items while snoozed")
	}

	// Switch to Tab 3 and press [Z] -> reveals snoozed KEV with red KEV pill intact!
	m.activeTab = tabAttention
	m2, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Z'}})
	m = m2.(ReportModel)
	vis := m.visibleAttentionItems()
	if len(vis) != 1 || !vis[0].Snoozed || !vis[0].HasKEV {
		t.Fatalf("expected 1 revealed snoozed KEV item, got %+v", vis)
	}
	if tag := ansi.Strip(m.attentionRowTag(vis[0])); !strings.Contains(tag, "KEV") {
		t.Fatalf("expected revealed snoozed KEV item to keep KEV pill, got %q", tag)
	}
}

func TestV63DetailPaneSecurityOSC8AndNarrow80x24(t *testing.T) {
	t.Setenv("TERM_PROGRAM", "iTerm.app")
	rec := buildV63SecurityRecord()
	actions := ReportActions{
		FetchReleaseNotes: func(ctx context.Context, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return state.ReleaseNoteResult{Status: state.NotesStatusOK}
		},
	}

	// Standard 110x26 Master-Detail view on macOS KEV advisory item.
	m := NewReportModel(rec, NewTheme(ModeColor), 110, 26, actions)
	m.activeTab = tabAttention
	view := m.View()
	plain := ansi.Strip(view)
	for _, want := range []string{"SECURITY ADVISORIES", "CVE-2026-9999", "Apple Security Content", "Open Apple security advisory"} {
		if !strings.Contains(plain, want) {
			t.Errorf("standard Tab 3 Detail Pane missing %q:\n%s", want, plain)
		}
	}
	// OSC-8 hyperlink for support.apple.com is present in Color mode.
	if !strings.Contains(view, "\x1b]8;;https://support.apple.com/en-us/123456\x1b\\") {
		t.Errorf("expected OSC-8 hyperlink to support.apple.com in Color Detail Pane")
	}

	// Narrow 80x24 accordion renders KEV banner cleanly without crashing.
	mNarrow := NewReportModel(rec, NewTheme(ModeASCII), 80, 24, actions)
	mNarrow.activeTab = tabAttention
	narrowOut := mNarrow.View()
	if !strings.Contains(narrowOut, "KEV ALERT") || !strings.Contains(narrowOut, "[o] advisory") {
		t.Errorf("narrow 80x24 accordion missing KEV banner/hint:\n%s", narrowOut)
	}
}

func TestV63ReleaseNotesModalLifecycleCancelStaleGuardAndScroll(t *testing.T) {
	rec := buildV63SecurityRecord()
	started := make(chan context.Context, 1)
	actions := ReportActions{
		FetchReleaseNotes: func(ctx context.Context, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
			started <- ctx
			<-ctx.Done()
			// Simulate a provider returning a late success despite cancellation.
			return state.ReleaseNoteResult{Status: state.NotesStatusOK, SourceLabel: "STALE"}
		},
	}

	// Start on Tab 2 (Changes) -> move to openssl@3 formula row (idx 1, below group header idx 0).
	m := NewReportModel(rec, NewTheme(ModeColor), 100, 24, actions)
	m.activeTab = tabChanges
	m.chgCursor = 1
	if !m.canOpenReleaseNotes() {
		t.Fatal("expected Tab 2 formula row to allow release notes")
	}

	// Press 'n' -> opens modal in loading state & launches async cmd.
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = next.(ReportModel)
	if m.overlay != overlayNotes || !m.notes.loading || m.notes.reqID != 1 {
		t.Fatalf("expected open loading modal reqID=1, got overlay=%v loading=%v reqID=%d", m.overlay, m.notes.loading, m.notes.reqID)
	}
	if cmd == nil {
		t.Fatal("expected non-nil batch cmd on opening modal")
	}

	t.Cleanup(m.notes.cancel)
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("expected a batch of fetch and spinner commands")
	}
	completed := make(chan notesLoadedMsg, 1)
	go func() {
		for _, sub := range batch {
			if msg, ok := sub().(notesLoadedMsg); ok {
				completed <- msg
				return
			}
		}
	}()
	var fetchCtx context.Context
	select {
	case fetchCtx = <-started:
		if err := fetchCtx.Err(); err != nil {
			t.Fatalf("fetch already canceled before Esc: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("release notes fetch did not start")
	}
	next2, _ := m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next2.(ReportModel)
	if m.overlay == overlayNotes {
		t.Fatal("expected Esc to close notes modal")
	}
	var stale notesLoadedMsg
	select {
	case stale = <-completed:
		if fetchCtx.Err() != context.Canceled || stale.reqID != 1 {
			t.Fatalf("expected cancellation of request 1, got %v for request %d", fetchCtx.Err(), stale.reqID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected Esc to cancel in-flight FetchReleaseNotes context")
	}

	// Stale guard: delivering a response for old reqID=1 after modal reopened with reqID=2 must be dropped!
	m.actions.FetchReleaseNotes = func(ctx context.Context, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
		return state.ReleaseNoteResult{Status: state.NotesStatusOK}
	}
	next3, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = next3.(ReportModel)
	if m.notes.reqID != 2 || !m.notes.loading {
		t.Fatalf("expected reqID=2 loading, got reqID=%d loading=%v", m.notes.reqID, m.notes.loading)
	}
	next4, _ := m.Update(stale)
	m = next4.(ReportModel)
	if !m.notes.loading || m.notes.result.SourceLabel != "" || m.notes.reqID != 2 {
		t.Fatal("stale reqID response must be ignored while loading reqID=2")
	}

	// Matching reqID=2 loads multi-line Markdown body & supports scroll + mouse wheel!
	longBody := "## Security Fixes\n" + strings.Repeat("- Fixed important CVE issue and improved startup performance\n", 40)
	next5, _ := m.Update(notesLoadedMsg{
		reqID: 2,
		result: state.ReleaseNoteResult{
			Status:       state.NotesStatusOK,
			Source:       state.NotesSourceGitHubAtom,
			SourceLabel:  "GitHub Releases (openssl/openssl)",
			ChangelogURL: "https://github.com/openssl/openssl/releases/tag/openssl-3.4.1",
			Entries: []state.ReleaseEntry{{
				Tag:         "openssl-3.4.1",
				Title:       "OpenSSL 3.4.1",
				PublishedAt: time.Now().Add(-48 * time.Hour),
				Body:        longBody,
			}},
		},
	})
	m = next5.(ReportModel)
	if m.notes.loading || m.notesMaxScroll() <= 0 {
		t.Fatalf("expected loaded scrollable notes modal, loading=%v maxScroll=%d", m.notes.loading, m.notesMaxScroll())
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"Release Notes — openssl@3", "SECURITY FIX: CVE-2026-0101", "GitHub Releases (openssl/openssl)", "open in browser"} {
		if !strings.Contains(view, want) {
			t.Errorf("notes modal view missing %q:\n%s", want, view)
		}
	}

	// Mouse wheel down scrolls 3 lines; clicking outside overlayNotes dismisses it without leaking to underlying tab!
	next6, _ := m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonWheelDown})
	m = next6.(ReportModel)
	if m.notes.scroll != 3 {
		t.Fatalf("expected mouse wheel down to scroll 3 lines, got %d", m.notes.scroll)
	}
	late, _ := m.Update(stale)
	m = late.(ReportModel)
	if m.notes.reqID != 2 || m.notes.loading || m.notes.scroll != 3 || m.notes.result.SourceLabel != "GitHub Releases (openssl/openssl)" {
		t.Fatal("late completion overwrote the loaded notes or scroll position")
	}
	next7, _ := m.Update(tea.MouseMsg{Action: tea.MouseActionPress, Button: tea.MouseButtonLeft, X: 5, Y: 1})
	m = next7.(ReportModel)
	if m.overlay != overlayNone || m.activeTab != tabChanges || m.chgCursor != 1 {
		t.Fatalf("click outside notes modal must dismiss cleanly without leaking to underlying tab: overlay=%v tab=%v cursor=%d", m.overlay, m.activeTab, m.chgCursor)
	}
	m.overlay = overlayNotes

	// Offline state shows [r] retry and pressing 'r' starts reqID=3.
	next8, _ := m.Update(notesLoadedMsg{
		reqID: 2,
		result: state.ReleaseNoteResult{
			Status:         state.NotesStatusOffline,
			ChangelogURL:   "https://github.com/openssl/openssl/releases",
			FallbackReason: "Unable to reach GitHub",
		},
	})
	m = next8.(ReportModel)
	if !strings.Contains(ansi.Strip(m.View()), "retry") {
		t.Fatalf("expected offline modal footer to show retry")
	}
	next9, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	m = next9.(ReportModel)
	if m.notes.reqID != 3 || !m.notes.loading {
		t.Fatalf("expected 'r' retry to increment reqID to 3, got %d (loading=%v)", m.notes.reqID, m.notes.loading)
	}
	m.closeNotesModal()
}

func TestV63ZeroKeyCollisionsAndSmartContextAwareFooters(t *testing.T) {
	rec := buildV63SecurityRecord()
	rec.Steps[0].LogLines = []string{"upgrading curl", "done curl", "all good"}
	apps := []state.UnmanagedApp{
		{Name: "Raycast", Version: "1.80", Latest: "1.81", Outdated: true, FeedURL: "https://releases.raycast.com/appcast.xml", Path: "/Applications/Raycast.app"},
		{Name: "MysteryApp", Version: "1.0", UpdateSource: "untracked", Path: "/Applications/MysteryApp.app"},
	}

	actionsWithNotes := ReportActions{
		PreloadedApps: apps,
		FetchReleaseNotes: func(ctx context.Context, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return state.ReleaseNoteResult{Status: state.NotesStatusOK}
		},
	}

	// Tab 5 (Logs): 'n' and 'N' stay search-match navigation (never open release notes)!
	m := NewReportModel(rec, NewTheme(ModeColor), 110, 28, actionsWithNotes)
	m.activeTab = tabLogs
	m.query = "curl"
	m.recomputeLogMatches()
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	m = next.(ReportModel)
	if m.overlay == overlayNotes || m.logCurMatch != 1 {
		t.Fatalf("Tab 5 'n' must navigate log matches without opening notes modal: overlay=%v curMatch=%d", m.overlay, m.logCurMatch)
	}

	// Global 'c' stays Copy Markdown (never opens release notes)!
	m.switchTab(tabChanges)
	m.chgCursor = 1
	nextC, cmdC := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	m = nextC.(ReportModel)
	if m.overlay == overlayNotes || cmdC == nil {
		t.Fatalf("global 'c' must copy markdown, not open notes modal: overlay=%v cmd=%v", m.overlay, cmdC != nil)
	}

	// Context-aware footer checks:
	// 1. Tab 2 group header -> NO `notes`; Tab 2 formula row -> HAS `notes`!
	m.chgCursor = 0
	if strings.Contains(ansi.Strip(m.renderBottomBar(120)), "notes") {
		t.Fatalf("Tab 2 group header must NOT show 'notes' in footer")
	}
	m.chgCursor = 1
	if !strings.Contains(ansi.Strip(m.renderBottomBar(120)), "notes") {
		t.Fatalf("Tab 2 formula row must show 'notes' in footer")
	}

	// 2. Tab 3 macOS KEV -> NO `notes`, HAS `advisory`; Tab 3 curl CVE -> HAS `notes` AND `advisory`!
	m.activeTab = tabAttention
	m.attnCursor = 0 // macOS 26.4.1 KEV advisory
	fMac := ansi.Strip(m.renderBottomBar(120))
	if strings.Contains(fMac, "notes") || !strings.Contains(fMac, "advisory") {
		t.Fatalf("Tab 3 macOS advisory footer unexpected: %q", fMac)
	}
	m.attnCursor = 1 // curl or jq formula CVE
	fPkg := ansi.Strip(m.renderBottomBar(120))
	if !strings.Contains(fPkg, "notes") || !strings.Contains(fPkg, "advisory") {
		t.Fatalf("Tab 3 formula CVE footer must show notes & advisory: %q", fPkg)
	}

	// 3. Tab 6 Raycast (Sparkle) -> HAS `notes`; MysteryApp (untracked) -> NO `notes`!
	m.activeTab = tabApps
	m.appsCursor = 0
	if !strings.Contains(ansi.Strip(m.renderBottomBar(120)), "notes") {
		t.Fatalf("Tab 6 Sparkle app must show 'notes' in footer")
	}
	m.appsCursor = 1
	if strings.Contains(ansi.Strip(m.renderBottomBar(120)), "notes") {
		t.Fatalf("Tab 6 untracked app must NOT show 'notes' in footer")
	}

	// 4. When FetchReleaseNotes == nil -> NEVER shows `notes`!
	mNoFetch := NewReportModel(rec, NewTheme(ModeColor), 110, 28, ReportActions{PreloadedApps: apps})
	mNoFetch.activeTab = tabChanges
	mNoFetch.chgCursor = 1
	if strings.Contains(ansi.Strip(mNoFetch.renderBottomBar(120)), "notes") {
		t.Fatalf("footer must never show dead 'notes' hint when FetchReleaseNotes is nil")
	}
}

func TestV63PlainASCIIPurityAndMarkdownEscaping(t *testing.T) {
	rec := buildV63SecurityRecord()
	// Inject adversarial control/Bidi/Markdown sequences into CVE & advisory fields!
	rec.Steps[0].FormulaVulns[0].Vulnerabilities[0].Summary = "Evil \x1b[31mred\x1b[0m \u202ebidi `[click](https://evil.test)`"
	rec.Steps[1].MacOSAdvisory.ActivelyExploitedCVEs = []string{"CVE-2026-9999"}

	plain := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeASCII, Full: true})
	for i := 0; i < len(plain); i++ {
		b := plain[i]
		if b == 0x1b || b >= 0x80 {
			t.Fatalf("ModeASCII output contained non-7-bit-ASCII or ESC byte 0x%02x at offset %d", b, i)
		}
	}
	for _, want := range []string{"[CVE fix]", "[KEV]", "[CVE]", "macOS 26.4.1 security advisory"} {
		if !strings.Contains(plain, want) {
			t.Errorf("ModeASCII report missing %q:\n%s", want, plain)
		}
	}

	md := RenderReport(rec, ReportOptions{Width: 100, Mode: ModeMD, Full: true})
	for _, want := range []string{"`CVE fix`", "`KEV`", "`CVE`", "CVE-2026-9999"} {
		if !strings.Contains(md, want) {
			t.Errorf("ModeMD report missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "\x1b") || strings.Contains(md, "\u202e") {
		t.Fatalf("ModeMD leaked raw control or bidi sequence")
	}
}

func TestV63AttentionUnsnoozeClearsAliasKeys(t *testing.T) {
	now := time.Now()
	newActions := func(disk *state.RuleSet, apps []state.UnmanagedApp) ReportActions {
		return ReportActions{
			PreloadedApps: apps,
			LoadRules: func() *state.RuleSet {
				cp := state.NewRuleSet()
				maps.Copy(cp.Snoozes, disk.Snoozes)
				maps.Copy(cp.Policies, disk.Policies)
				return cp
			},
			UpdateRules: func(edit func(*state.RuleSet) error) error { return edit(disk) },
		}
	}

	// 1. AttnSparkle with AppName + HomebrewCask snoozed via app:<name> alias (plus an unrelated snooze).
	t.Run("sparkle-app-alias-and-both-keys", func(t *testing.T) {
		disk := state.NewRuleSet()
		disk.SetSnooze(state.SnoozeRule{Key: state.RuleKey("app", "iTerm"), Until: now.Add(7 * 24 * time.Hour)})
		disk.SetSnooze(state.SnoozeRule{Key: state.RuleKey("cask", "iterm2"), IgnoreVersion: "3.7.9"})
		disk.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "unrelated"), Until: now.Add(7 * 24 * time.Hour)})

		rec := &state.RunRecord{
			Version: "6.3.0",
			Steps: []state.StepRecord{{
				ID:        "apps-audit",
				ShortName: "Apps audit",
				Status:    state.StatusWarn,
				SparkleUpdates: []state.SparkleUpdate{{
					AppName:      "iTerm",
					Current:      "3.7.7",
					Latest:       "3.7.9",
					HomebrewCask: "iterm2",
				}},
			}},
		}
		m := NewReportModel(rec, NewTheme(ModeASCII), 110, 30, newActions(disk, nil))
		if m.digest.SnoozedAttn != 1 || m.digest.UnresolvedAttn != 0 {
			t.Fatalf("expected 1 snoozed Sparkle item, got snoozed=%d unresolved=%d", m.digest.SnoozedAttn, m.digest.UnresolvedAttn)
		}

		m.activeTab = tabAttention
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Z'}})
		m = next.(ReportModel)
		if len(m.visibleAttentionItems()) != 1 || !m.visibleAttentionItems()[0].Snoozed {
			t.Fatalf("expected revealed snoozed Sparkle item")
		}

		next2, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
		m = next2.(ReportModel)
		if m.confirm.kind != confirmNone {
			t.Fatalf("pressing [z] on alias-snoozed Sparkle item opened snooze confirm instead of unsnoozing: %+v", m.confirm)
		}
		if m.digest.SnoozedAttn != 0 || m.digest.UnresolvedAttn != 1 {
			t.Fatalf("expected item unsnoozed, got snoozed=%d unresolved=%d", m.digest.SnoozedAttn, m.digest.UnresolvedAttn)
		}
		if disk.IsSnoozed(state.RuleKey("app", "iTerm"), "3.7.9", now) || disk.IsSnoozed(state.RuleKey("cask", "iterm2"), "3.7.9", now) {
			t.Fatalf("expected both app:iterm and cask:iterm2 cleared, remaining=%+v", disk.Snoozes)
		}
		if !disk.IsSnoozed(state.RuleKey("formula", "unrelated"), "", now) {
			t.Fatalf("unrelated snooze was unexpectedly cleared")
		}
	})

	// 2. AttnSparkle snoozed ONLY via app:<name> alias (primary cask:<cask> not set).
	t.Run("sparkle-app-alias-only", func(t *testing.T) {
		disk := state.NewRuleSet()
		disk.SetSnooze(state.SnoozeRule{Key: state.RuleKey("app", "iTerm"), IgnoreVersion: "3.7.9"})

		rec := &state.RunRecord{
			Version: "6.3.0",
			Steps: []state.StepRecord{{
				ID:        "apps-audit",
				ShortName: "Apps audit",
				Status:    state.StatusWarn,
				SparkleUpdates: []state.SparkleUpdate{{
					AppName:      "iTerm",
					Current:      "3.7.7",
					Latest:       "3.7.9",
					HomebrewCask: "iterm2",
				}},
			}},
		}
		m := NewReportModel(rec, NewTheme(ModeASCII), 110, 30, newActions(disk, nil))
		m.activeTab = tabAttention
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Z'}})
		m = next.(ReportModel)
		next2, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
		m = next2.(ReportModel)
		if m.confirm.kind != confirmNone || m.digest.SnoozedAttn != 0 || disk.IsSnoozed(state.RuleKey("app", "iTerm"), "3.7.9", now) {
			t.Fatalf("failed to unsnooze app:iterm alias: confirm=%v snoozed=%d disk=%+v", m.confirm.kind, m.digest.SnoozedAttn, disk.Snoozes)
		}
	})

	// 3. Tap-qualified formula snoozed via short formula:<name> alias.
	t.Run("tap-qualified-formula-alias", func(t *testing.T) {
		disk := state.NewRuleSet()
		disk.SetSnooze(state.SnoozeRule{Key: state.RuleKey("formula", "curl"), IgnoreVersion: "8.12.1"})

		rec := &state.RunRecord{
			Version: "6.3.0",
			Steps: []state.StepRecord{{
				ID:        "brew-upgrade",
				ShortName: "Homebrew",
				Status:    state.StatusWarn,
				DeferredCasks: []state.DeferredCask{{
					Cask: "homebrew/core/curl", Kind: "formula", Old: "8.11.0", New: "8.12.1", Reason: "manual-only",
				}},
			}},
		}
		m := NewReportModel(rec, NewTheme(ModeASCII), 110, 30, newActions(disk, nil))
		m.activeTab = tabAttention
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'Z'}})
		m = next.(ReportModel)
		next2, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
		m = next2.(ReportModel)
		if m.confirm.kind != confirmNone || m.digest.SnoozedAttn != 0 || disk.IsSnoozed(state.RuleKey("formula", "curl"), "8.12.1", now) {
			t.Fatalf("failed to unsnooze short formula alias: confirm=%v snoozed=%d disk=%+v", m.confirm.kind, m.digest.SnoozedAttn, disk.Snoozes)
		}
	})

	// 4. Tab 6 (Apps) pressing [z] on an adoptable app snoozed via app:<name> also clears it.
	t.Run("apps-tab-app-alias", func(t *testing.T) {
		disk := state.NewRuleSet()
		disk.SetSnooze(state.SnoozeRule{Key: state.RuleKey("app", "iTerm"), Until: now.Add(7 * 24 * time.Hour)})
		apps := []state.UnmanagedApp{{Name: "iTerm", Version: "3.7.7", Latest: "3.7.9", Outdated: true, HomebrewCask: "iterm2"}}
		m := NewReportModel(&state.RunRecord{Version: "6.3.0"}, NewTheme(ModeASCII), 110, 30, newActions(disk, apps))
		m.activeTab = tabApps
		m.appsCursor = 0
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}})
		m = next.(ReportModel)
		if m.confirm.kind != confirmNone || disk.IsSnoozed(state.RuleKey("app", "iTerm"), "3.7.9", now) {
			t.Fatalf("Tab 6 failed to unsnooze app:iterm alias: confirm=%v disk=%+v", m.confirm.kind, disk.Snoozes)
		}
	})
}

func TestV63AttentionQuarantineRecommendationAndNotesModalPolish(t *testing.T) {
	// 1. Tab 3 recommendation reflects quarantined DaemonState from PreloadedAutopilot.
	rec := &state.RunRecord{
		Version: "6.3.0",
		Steps: []state.StepRecord{{
			ID:        "brew-upgrade",
			ShortName: "Homebrew",
			Status:    state.StatusWarn,
			DeferredCasks: []state.DeferredCask{{
				Cask:   "raycast",
				Kind:   "cask",
				Old:    "1.80.0",
				New:    "1.81.0",
				Reason: "running",
			}},
		}},
	}
	ap := &AutopilotSnapshot{
		Quarantined: []state.QuarantineEntry{{
			Key:         state.RuleKey("cask", "raycast"),
			BadVersion:  "1.81.0",
			FailCount:   3,
			Quarantined: true,
		}},
	}
	m := NewReportModel(rec, NewTheme(ModeASCII), 110, 30, ReportActions{PreloadedAutopilot: ap})
	m.activeTab = tabAttention
	wideView := m.View()
	if !strings.Contains(wideView, "Review the failed version before retrying") {
		t.Fatalf("wide Tab 3 view did not reflect quarantined state in recommendation:\n%s", wideView)
	}
	mNarrow := NewReportModel(rec, NewTheme(ModeASCII), 80, 26, ReportActions{PreloadedAutopilot: ap})
	mNarrow.activeTab = tabAttention
	if narrowView := mNarrow.View(); !strings.Contains(narrowView, "Review the failed version before retrying") {
		t.Fatalf("narrow Tab 3 view did not reflect quarantined state in recommendation:\n%s", narrowView)
	}

	// 2. openNotesToast surfaces errors instead of claiming success when /usr/bin/open fails.
	okMsg := openNotesToast("https://example.com/notes", "curl", func(string) error { return nil })
	if okMsg.warn || !strings.Contains(okMsg.text, "Opened release notes for curl") {
		t.Fatalf("unexpected success toast: %+v", okMsg)
	}
	errMsg := openNotesToast("https://example.com/notes", "curl", func(string) error { return errors.New("no display") })
	if !errMsg.warn || !strings.Contains(errMsg.text, "Failed to open release notes for curl") {
		t.Fatalf("unexpected error toast: %+v", errMsg)
	}

	// 3. Notes modal in ModeASCII / IconASCII uses pure 7-bit ASCII dash & ellipsis.
	mASCII := NewReportModel(buildV63SecurityRecord(), NewThemeWithIcons(ModeASCII, IconASCII), 100, 24, ReportActions{
		FetchReleaseNotes: func(ctx context.Context, req state.ReleaseNoteRequest) state.ReleaseNoteResult {
			return state.ReleaseNoteResult{Status: state.NotesStatusOK}
		},
	})
	mASCII.activeTab = tabChanges
	mASCII.chgCursor = 1
	next, _ := mASCII.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	mASCII = next.(ReportModel)
	t.Cleanup(mASCII.closeNotesModal)
	loadingView := mASCII.renderNotesOverlay(96, 20)
	if !strings.Contains(loadingView, "Release Notes - openssl@3") || !strings.Contains(loadingView, "...") {
		t.Fatalf("ASCII notes modal missing ASCII dash/ellipsis:\n%s", loadingView)
	}
	for i := 0; i < len(loadingView); i++ {
		if b := loadingView[i]; b == 0x1b || b >= 0x80 {
			t.Fatalf("ASCII notes modal leaked byte 0x%02x at offset %d:\n%s", b, i, loadingView)
		}
	}
}

func TestV63PersistRunFiresOnDryRunAndHistorical(t *testing.T) {
	outcomes := []struct {
		name string
		out  *TaskOutcome
	}{
		{name: "TaskRetry", out: &TaskOutcome{Kind: TaskRetry, Retry: &RetryExecResult{Records: []state.StepRecord{{ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusOK}}}}},
		{name: "TaskUpgrade_Deferred", out: &TaskOutcome{Kind: TaskUpgrade, Deferred: &DeferredUpgradeExecResult{Cask: "curl", Kind: "formula"}}},
		{name: "TaskUpgrade_BatchCached", out: &TaskOutcome{Kind: TaskUpgrade, BatchCached: &BatchCachedExecResult{Upgraded: []CachedUpgradeTarget{{Name: "curl", Kind: "formula"}}}}},
		{name: "TaskMigrate", out: &TaskOutcome{Kind: TaskMigrate, Migrate: &MigrateExecResult{OldPkg: "old-pkg", Replacement: "new-pkg", Kind: "formula"}}},
		{name: "TaskAdopt_Single", out: &TaskOutcome{Kind: TaskAdopt, Adopt: &AdoptExecResult{AppName: "Raycast", Cask: "raycast", Outcome: AdoptOutcome{Cask: "raycast", AppName: "Raycast", Status: AdoptStatusAdopted}}}},
		{name: "TaskAdopt_Batch", out: &TaskOutcome{Kind: TaskAdopt, BatchAdopt: &BatchAdoptExecResult{Adopted: []string{"raycast"}}}},
	}
	modes := []struct {
		name          string
		dryRun        bool
		viewingLatest bool
	}{
		{name: "dry-run", dryRun: true, viewingLatest: true},
		{name: "historical", dryRun: false, viewingLatest: false},
	}
	for _, mode := range modes {
		for _, tc := range outcomes {
			t.Run(mode.name+"/"+tc.name, func(t *testing.T) {
				rec := buildV63SecurityRecord()
				rec.DryRun = mode.dryRun
				var calls int
				var got *state.RunRecord
				m := NewReportModel(rec, NewTheme(ModeASCII), 110, 30, ReportActions{
					PersistRun: func(r *state.RunRecord) {
						calls++
						got = r
					},
				})
				m.viewingLatest = mode.viewingLatest
				_, _ = deliverTaskOutcome(m, TaskRequest{Kind: tc.out.Kind}, tc.out)
				if calls != 1 || got != rec {
					t.Fatalf("PersistRun calls=%d got=%p want=%p", calls, got, rec)
				}
			})
		}
	}
}
