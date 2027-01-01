package ui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/charmbracelet/lipgloss"
)

// AttentionKind classifies unified actionable items in the Attention triage queue.
type AttentionKind int

const (
	AttnFail AttentionKind = iota
	AttnSecurity
	AttnReboot
	AttnWarn
	AttnDeferred
	AttnMacOS
	AttnSparkle
)

// AttentionItem is a normalized, actionable entry for Needs Attention and Tab 3.
type AttentionItem struct {
	ID                    string
	Kind                  AttentionKind
	Severity              state.Status // fail | warn
	StepID                string
	StepName              string
	Title                 string
	Detail                string
	FixCommands           []string
	PackageKind           string // "cask" | "formula" | "app"
	PackageName           string // canonical token/name for rules & upgrades
	RuleKey               string // canonical state.RuleKey(kind, name)
	OldVer                string
	NewVer                string
	Cached                bool
	NeedsSudo             bool
	RiskTier              state.RiskTier
	RiskTags              []state.RiskTag
	DependentsCount       int
	Replacement           string // non-empty for deprecated packages with a migration target
	HomebrewCask          string // set for adoptable Sparkle apps & deferred Brew packages
	AppName               string // set for Sparkle / GUI apps
	AppPath               string // optional /Applications/*.app bundle path
	FeedURL               string // optional Sparkle appcast URL
	ReleaseNotesURL       string // optional Sparkle releaseNotesLink URL
	DownloadURL           string // optional Sparkle/Electron download URL
	SizeText              string // macOS update size
	Restart               bool
	IsBSI                 bool               // Background Security Improvement / RSR
	IsCLT                 bool               // Command Line Tools for Xcode
	Blocked               bool               // triage restriction, including tag-only requirements
	MinMacOS              string             // normalized e.g. "macOS 26+" from depends_on :macos
	MDMManaged            bool               // app or cask under device management
	AutoRolledBack        bool               // automatically rolled back after failed verify
	TeamIDMismatch        bool               // codesign TeamID or CFBundleIdentifier changed post-upgrade
	BundleIDMismatch      bool               // pre-upgrade on-disk app BundleID contradicts Homebrew cask metadata
	ErrorTag              string             // e.g. "sha256!", "http 403"
	SecuritySeverity      state.VulnSeverity // HIGH | CRITICAL when carrying actionable CVEs
	SecurityCVEs          []string           // CVE/GHSA identifiers
	SecurityVulns         []state.VulnEntry  // detailed vulnerability entries for Detail Pane
	AdvisoryURL           string             // validated HTTPS advisory URL
	ReleaseDate           string             // macOS advisory release date
	CVECount              int                // macOS SOFA total CVE count
	ActivelyExploitedCVEs []string           // macOS SOFA CISA KEV list
	HasKEV                bool               // actively exploited vulnerability (CISA KEV)
	HasHighCVE            bool               // unresolved HIGH/CRITICAL formula CVE or macOS CVE set
	Pinned                bool               // vulnerable formula is pinned by user
	Quarantined           bool               // version quarantined after rollback/failure
	UnpinTargets          []string           // validated tokens from Homebrew `brew unpin ...` guidance
	AdvisoryOnly          bool               // macOS SOFA KEV surfaced when softwareupdate hid the update (MDM)
	Snoozed               bool
	SnoozeNote            string
	Policy                state.AutoPolicy
	Resolved              bool
	ResolvedNote          string
	NoRetry               bool // running the step again is not offered
}

func (it AttentionItem) upgradeRestriction() string {
	switch {
	case it.MDMManaged:
		return "managed by MDM/IT"
	case it.BundleIDMismatch:
		return "on-disk app Bundle ID does not match this cask"
	case it.MinMacOS != "":
		return "requires " + it.MinMacOS
	case slices.Contains(it.RiskTags, state.TagRootOwned):
		return "owned by root; update it with an administrator account"
	case it.Blocked:
		return "package is unavailable for this Mac"
	default:
		return ""
	}
}

func (it AttentionItem) canDirectUpgrade() bool {
	return (it.Kind == AttnDeferred || it.Kind == AttnSecurity) && !it.Resolved && !it.Pinned &&
		it.upgradeRestriction() == "" && !it.AdvisoryOnly &&
		(it.PackageKind == "" || it.PackageKind == "formula" || it.PackageKind == "cask") &&
		strings.TrimSpace(fallbackStr(it.PackageName, it.HomebrewCask)) != ""
}

func (it AttentionItem) cachedReady() bool {
	return it.Kind == AttnDeferred && it.Cached && !it.Snoozed && !it.Quarantined && it.canDirectUpgrade()
}

type HealthRow struct {
	Label string
	Val   string
	Kind  string // "" | "g" | "y" | "r"
}

func (h HealthRow) Style(t Theme) lipgloss.Style {
	switch h.Kind {
	case "g":
		return t.Green
	case "y":
		return t.Yellow
	case "r":
		return t.Red
	default:
		return lipgloss.NewStyle()
	}
}

// RunDigest is the single source of truth powering the Interactive Report TUI,
// the Static Bento Card, the Compact Scrollback Receipt, and Markdown export.
type RunDigest struct {
	Incomplete      bool
	VerdictStatus   state.Status
	VerdictPillText string
	VerdictText     string
	CountsText      string
	PWText          string
	StepSumSec      int
	SpeedupRatio    float64

	Groups          []string
	ByGroup         map[string][]state.Change
	TotalChanges    int
	CurrentFiltered []state.CurrentItem
	AllCurrent      []state.CurrentItem

	AttentionSteps   []state.StepRecord
	AttentionItems   []AttentionItem
	UnresolvedAttn   int
	SnoozedAttn      int
	KEVCount         int
	HighCVECount     int
	SecurityAttn     int
	CachedReadyCount int
	NetFailCount     int
	NetFailStepIDs   []string
	TotalRetries     int
	RecoveredRetries int

	HealthMap  map[string]string
	HealthRows []HealthRow
	RanByDur   []state.StepRecord

	OKCount   int
	WarnCount int
	FailCount int
	SkipCount int
	// NotCheckedCount is the part of SkipCount a check asked nothing.
	NotCheckedCount int

	Check *checkSummary // set for dry runs: what is waiting to be updated
	Stop  *stopSummary  // set for live runs the user stopped
}

var preferredGroupOrder = []string{
	"Homebrew", "Formulae", "Casks", "Greedy casks", "MacPorts", "Nix", "macOS CLT", "App Store", "Claude Code",
	"Node (nvm)", "Node (fnm)", "Volta", "npm (nvm)", "npm (brew)", "npm global", "pnpm global", "Yarn global",
	"Rust", "Cargo crates", "uv", "uv tools", "uv Python", "pipx", "Poetry", "PDM", "Pixi", "Conda", "pyenv",
	"Go tools", "bun", "Deno", "SDKMAN!", "Coursier", "JBang", "rbenv", "RubyGems", ".NET tools", "Elixir Mix",
	"GHCup", "Juliaup", "OPAM", "Elan", "ZVM", "mise", "asdf", "proto", "kubectl krew", "Helm", "Azure CLI", "CocoaPods",
	"agy CLI", "Supabase CLI", "tldr", "chezmoi", "oh-my-zsh", "Prezto", "tmux plugins", "vim-plug",
	"VS Code extensions", "VS Code Insiders extensions", "Cursor extensions", "Windsurf extensions",
	"Antigravity extensions", "VSCodium extensions", "Kiro extensions", "Positron extensions",
}

// DigestRun computes the full structured digest for any RunRecord.
func DigestRun(rec *state.RunRecord) RunDigest {
	return DigestRunWithRules(rec, nil, time.Time{})
}

// DigestRunWithRules computes the structured digest applying active Smart Rules (snoozes & policies).
func DigestRunWithRules(rec *state.RunRecord, rules *state.RuleSet, now time.Time) RunDigest {
	if now.IsZero() {
		now = time.Now()
	}
	var d RunDigest
	d.Incomplete = triage.CheckIncomplete(rec)
	d.ByGroup = make(map[string][]state.Change)
	d.HealthMap = make(map[string]string)
	if rec == nil {
		return d
	}

	hSeen := summarizeStepRecords(&d, rec)
	if rec.DryRun {
		check := buildCheckSummary(rec, rules)
		d.Check = &check
	} else if rec.Result == "interrupted" {
		d.Stop = buildStopSummary(rec)
	}

	// Build unified prioritized AttentionItems queue and apply active Smart Rules via internal/triage.
	d.AttentionItems = appendRunNotices(buildAttentionItems(rec), rec)
	for i := range d.AttentionItems {
		it := &d.AttentionItems[i]
		if rules == nil || it.RuleKey == "" {
			continue
		}
		keys := []string{it.RuleKey}
		if it.Kind == AttnSparkle {
			keys = triage.CanonicalRuleKeys(triage.KindApp, it.AppName, it.HomebrewCask)
		} else if it.PackageKind != "" && it.PackageName != "" {
			keys = triage.CanonicalRuleKeys(it.PackageKind, it.PackageName, it.HomebrewCask)
		}
		snoozed, note, pol := triage.CheckRule(rules, keys, it.NewVer, now)
		it.Policy = pol
		if snoozed {
			it.Snoozed, it.SnoozeNote = true, note
		}
	}
	d.UnresolvedAttn, d.SnoozedAttn, d.CachedReadyCount, d.NetFailCount, d.NetFailStepIDs, d.KEVCount, d.HighCVECount, d.SecurityAttn = computeAttentionRollups(d.AttentionItems)

	computeRunVerdict(&d, rec)
	buildDigestHealthRows(&d, rec, hSeen)
	return d
}

func summarizeStepRecords(d *RunDigest, rec *state.RunRecord) (hSeen []string) {
	var gSeen []string
	for _, st := range rec.Steps {
		switch st.Status {
		case state.StatusOK:
			d.OKCount++
		case state.StatusWarn:
			d.WarnCount++
		case state.StatusFail:
			d.FailCount++
		default:
			d.SkipCount++
			if notChecked(st) {
				d.NotCheckedCount++
			}
		}
		if st.Status != state.StatusSkip && st.Status != state.StatusPending {
			d.RanByDur = append(d.RanByDur, st)
			d.StepSumSec += st.DurationSec
		}
		if st.Retries > 0 {
			d.TotalRetries += st.Retries
			if st.Status == state.StatusOK {
				d.RecoveredRetries++
			}
		}
		if shown := withFailedPackages(st); len(shown.Problems) > 0 || len(st.MacOSUpdates) > 0 || len(st.SparkleUpdates) > 0 || len(st.DeferredCasks) > 0 || stepHasActionableSecurity(st) {
			d.AttentionSteps = append(d.AttentionSteps, shown)
		}
		for _, ch := range st.Changes {
			if _, ok := d.ByGroup[ch.Group]; !ok {
				gSeen = append(gSeen, ch.Group)
			}
			ch.Display = markedDisplay(ch)
			d.ByGroup[ch.Group] = append(d.ByGroup[ch.Group], ch)
			if !ch.RolledBack {
				d.TotalChanges++
			}
		}
		d.AllCurrent = append(d.AllCurrent, st.Current...)
		for _, h := range st.Health {
			if _, exists := d.HealthMap[h.Key]; !exists {
				hSeen = append(hSeen, h.Key)
			}
			d.HealthMap[h.Key] = h.Value
		}
	}

	if rec.DurationSec > 0 && d.StepSumSec > rec.DurationSec+5 {
		d.SpeedupRatio = float64(d.StepSumSec) / float64(rec.DurationSec)
	}
	sort.Slice(d.RanByDur, func(i, j int) bool {
		if d.RanByDur[i].DurationSec != d.RanByDur[j].DurationSec {
			return d.RanByDur[i].DurationSec > d.RanByDur[j].DurationSec
		}
		return d.RanByDur[i].Index < d.RanByDur[j].Index
	})

	inPref := make(map[string]bool)
	for _, g := range preferredGroupOrder {
		inPref[g] = true
		if len(d.ByGroup[g]) > 0 {
			d.Groups = append(d.Groups, g)
		}
	}
	for _, g := range gSeen {
		if !inPref[g] {
			d.Groups = append(d.Groups, g)
		}
	}
	return hSeen
}

func computeRunVerdict(d *RunDigest, rec *state.RunRecord) {
	switch {
	case rec.Result == "interrupted":
		d.VerdictStatus, d.VerdictPillText, d.VerdictText = state.StatusFail, "STOPPED", "Stopped"
		if len(rec.InterruptedIn) > 0 {
			d.VerdictText += " during " + strings.Join(rec.InterruptedIn, ", ")
		}
	case len(rec.Failures) > 0 || rec.Result == "failed":
		d.VerdictStatus = state.StatusFail
		d.VerdictText = pluralStr(max1(len(rec.Failures)), "failure", "failures")
		if d.KEVCount > 0 {
			d.VerdictText = fmt.Sprintf("%d exploited, %s", d.KEVCount, d.VerdictText)
		}
		d.VerdictPillText = strings.ToUpper(d.VerdictText)
		if len(rec.Warnings) > 0 {
			d.VerdictText += ", " + pluralStr(len(rec.Warnings), "warning", "warnings")
		}
	case d.KEVCount > 0:
		d.VerdictStatus = state.StatusFail
		d.VerdictText = pluralStr(d.KEVCount, "KEV alert", "KEV alerts")
		d.VerdictPillText = strings.ToUpper(d.VerdictText)
	case len(rec.Warnings) > 0 || rec.Result == "warnings" || d.UnresolvedAttn > 0:
		d.VerdictStatus = state.StatusWarn
		if d.UnresolvedAttn > 0 {
			d.VerdictText = pluralStr(d.UnresolvedAttn, "action", "actions")
		} else {
			d.VerdictText = pluralStr(max1(len(rec.Warnings)), "warning", "warnings")
		}
		d.VerdictPillText = strings.ToUpper(d.VerdictText)
	case d.Incomplete:
		d.VerdictStatus, d.VerdictText = state.StatusWarn, partialVerdict(rec)
		d.VerdictPillText = partialPill(d.VerdictText)
	default:
		d.VerdictStatus = state.StatusOK
		if rec.DryRun {
			d.VerdictText, d.VerdictPillText = "Check complete", "CHECK COMPLETE"
		} else {
			d.VerdictText, d.VerdictPillText = "All good", "ALL GOOD"
		}
	}

	partial := rec.SelectedSteps > 0 && rec.TotalSteps > 0 && rec.SelectedSteps < rec.TotalSteps
	nns := 0
	if partial {
		nns = minInt(rec.TotalSteps-rec.SelectedSteps, d.SkipCount)
	}
	headCnt := pluralStr(len(rec.Steps), "step", "steps") + ":"
	if partial {
		headCnt = fmt.Sprintf("%d of %d steps:", rec.SelectedSteps, rec.TotalSteps)
	}
	cParts := []string{fmt.Sprintf("%d ok", d.OKCount)}
	if d.WarnCount > 0 {
		cParts = append(cParts, fmt.Sprintf("%d warn", d.WarnCount))
	}
	if d.FailCount > 0 {
		cParts = append(cParts, fmt.Sprintf("%d fail", d.FailCount))
	}
	if d.NotCheckedCount > 0 {
		cParts = append(cParts, fmt.Sprintf("%d not checked", d.NotCheckedCount))
	}
	if skipped := d.SkipCount - nns - d.NotCheckedCount; skipped > 0 {
		cParts = append(cParts, fmt.Sprintf("%d skipped", skipped))
	}
	d.CountsText = headCnt + " " + strings.Join(cParts, " · ")

	if rec.PasswordCount > 0 {
		times := fmt.Sprintf("%d times", rec.PasswordCount)
		if rec.PasswordCount == 1 {
			times = "once"
		} else if rec.PasswordCount == 2 {
			times = "twice"
		}
		d.PWText = "auth asked " + times
	} else if rec.SudoNeeded {
		d.PWText = "no password needed"
	}
	if len(rec.PasswordMaybe) > 0 {
		if d.PWText != "" {
			d.PWText += "; "
		}
		d.PWText += "brew may have asked again for " + strings.Join(rec.PasswordMaybe, ", ")
	}
}

func buildDigestHealthRows(d *RunDigest, rec *state.RunRecord, hSeen []string) {
	if rec.DiskAfterKiB > 0 {
		t := formatGB(rec.DiskAfterKiB) + " free"
		if rec.DiskBeforeKiB > 0 && !rec.DryRun {
			diff := rec.DiskAfterKiB - rec.DiskBeforeKiB
			if diff >= 51200 {
				t += " (+" + formatGB(diff) + ")"
			} else if diff <= -51200 {
				t += " (-" + formatGB(-diff) + ")"
			}
		}
		d.HealthRows = append(d.HealthRows, HealthRow{Label: "Disk", Val: t})
		var reclaimed []string
		if v := d.HealthMap["brewfreed"]; v != "" {
			reclaimed = append(reclaimed, "brew "+v)
		}
		if v := d.HealthMap["freed"]; v != "" {
			reclaimed = append(reclaimed, "clean "+v)
		}
		if len(reclaimed) > 0 && !rec.DryRun {
			d.HealthRows = append(d.HealthRows, HealthRow{Label: "Freed", Val: strings.Join(reclaimed, " · "), Kind: "g"})
		}
	}
	if v, ok := d.HealthMap["Homebrew"]; ok {
		k := "y"
		if strings.HasPrefix(v, "0 ") {
			k = "g"
		}
		d.HealthRows = append(d.HealthRows, HealthRow{Label: "Homebrew", Val: v, Kind: k})
	}
	var dk []string
	for _, k := range []string{"Docker", "Containers", "Supabase"} {
		if v := d.HealthMap[k]; v != "" {
			dk = append(dk, v)
		}
	}
	if len(dk) > 0 {
		d.HealthRows = append(d.HealthRows, HealthRow{Label: "Docker", Val: strings.Join(dk, " · ")})
	}

	verKeys := []string{"Claude Code", "Node (nvm)", "Node (brew)", "npm (nvm)", "npm (brew)"}
	vShown := make(map[string]bool)
	var vPool []state.CurrentItem
	for _, k := range verKeys {
		v := d.HealthMap[k]
		if v == "" && k == "npm (nvm)" {
			for _, c := range d.AllCurrent {
				if c.Name == k {
					v = c.Version
					break
				}
			}
		}
		if v == "" || len(d.ByGroup[k]) > 0 {
			continue
		}
		vShown[k] = true
		vPool = append(vPool, state.CurrentItem{Name: k, Version: v})
	}
	if merged := mergeVersionItems(vPool); len(merged) > 0 {
		d.HealthRows = append(d.HealthRows, HealthRow{Label: "Versions", Val: strings.Join(merged, " · ")})
	}

	seenCur := make(map[string]bool)
	for _, c := range d.AllCurrent {
		if vShown[c.Name] || seenCur[c.Name] {
			continue
		}
		seenCur[c.Name] = true
		d.CurrentFiltered = append(d.CurrentFiltered, c)
	}

	doneH := map[string]bool{
		"freed": true, "brewfreed": true, "Homebrew": true, "Docker": true, "Containers": true, "Supabase": true,
		"Claude Code": true, "Node (nvm)": true, "Node (brew)": true, "npm (nvm)": true, "npm (brew)": true,
	}
	for _, k := range hSeen {
		if !doneH[k] {
			d.HealthRows = append(d.HealthRows, HealthRow{Label: k, Val: d.HealthMap[k]})
		}
	}
	if d.RecoveredRetries > 0 {
		netVal := fmt.Sprintf("recovered (%s)", pluralStr(d.TotalRetries, "retry", "retries"))
		if d.NetFailCount > 0 {
			netVal = fmt.Sprintf("%s; %s recovered", pluralStr(d.NetFailCount, "drop", "drops"), pluralStr(d.RecoveredRetries, "step", "steps"))
		}
		d.HealthRows = append(d.HealthRows, HealthRow{Label: "Network", Val: netVal, Kind: "y"})
	}
}

func buildAttentionItems(rec *state.RunRecord) []AttentionItem {
	var secFails, fails, reboots, warns, deferreds, macos, sparkles []AttentionItem
	seq := 0
	nextID := func(prefix string) string {
		seq++
		return fmt.Sprintf("%s-%d", prefix, seq)
	}

	if rec.RebootNotice != "" {
		reboots = append(reboots, AttentionItem{
			ID:       nextID("reboot"),
			Kind:     AttnReboot,
			Severity: state.StatusWarn,
			StepName: "Restart needed",
			Title:    "Restart required",
			Detail:   rec.RebootNotice,
		})
	}

	var stepLogs map[string][]string
	logsLoaded := false
	loadStepLogs := func(stepID string) []string {
		if !logsLoaded {
			logsLoaded = true
			_, stepLogs = LoadStepLogsFromFile(rec.LogPath)
		}
		return stepLogs[stepID]
	}

	for _, st := range rec.Steps {
		macos = appendMacOSAttention(macos, st, nextID)
		if len(st.SparkleUpdates) > 0 {
			sparkles = appendSparkleAttention(sparkles, st, nextID)
			continue
		}
		deferreds = appendDeferredAttention(deferreds, st, nextID)
		secFails, fails, warns = appendStepDiagnosticAttention(secFails, fails, warns, st, loadStepLogs, nextID)
		fails, warns = appendFailedPackageAttention(secFails, fails, warns, st, nextID)
	}

	var secFormula []AttentionItem
	deferreds, macos, secFormula = mergeSecurityAttention(rec, deferreds, macos, nextID)
	return partitionSecurityItems(secFails, fails, reboots, warns, deferreds, macos, sparkles, secFormula)
}

func appendMacOSAttention(dst []AttentionItem, st state.StepRecord, nextID func(string) string) []AttentionItem {
	for _, u := range st.MacOSUpdates {
		nm := u.Name
		if u.Version != "" && !strings.Contains(nm, u.Version) {
			nm += " " + u.Version
		}
		sz := ""
		if u.SizeKiB > 0 {
			sz = formatGB(u.SizeKiB)
		}
		kind, target := triage.SystemUpdateIdentity(u)
		isCLT := kind == triage.KindCLT
		var ruleKey string
		if target != "" {
			ruleKey = state.RuleKey(kind, target)
		}
		det := "macOS system update available"
		if u.IsBSI {
			det = "Background Security Improvement (BSI) available"
		} else if isCLT {
			det = "Command Line Tools update available (rebootless)"
		}
		if sz != "" {
			det += " · " + sz
		}
		if u.Restart {
			det += " · restart required"
		}
		if len(u.ActivelyExploitedCVEs) > 0 {
			det += fmt.Sprintf(" · %s", pluralStr(len(u.ActivelyExploitedCVEs), "KEV", "KEVs"))
		} else if u.CVECount > 0 {
			det += fmt.Sprintf(" · %s", pluralStr(u.CVECount, "CVE", "CVEs"))
		}
		sev := state.StatusWarn
		if len(u.ActivelyExploitedCVEs) > 0 {
			sev = state.StatusFail
		}
		fixCmds := []string{"System Settings -> General -> Software Update"}
		if lbl := strings.TrimSpace(u.Label); lbl != "" && !strings.HasPrefix(lbl, "-") {
			fixCmds = []string{fmt.Sprintf("sudo softwareupdate -i %q", lbl), "System Settings -> General -> Software Update"}
		}
		dst = append(dst, AttentionItem{
			ID:                    nextID("macos"),
			Kind:                  AttnMacOS,
			Severity:              sev,
			StepID:                st.ID,
			StepName:              st.ShortName,
			Title:                 nm,
			Detail:                det,
			PackageKind:           kind,
			PackageName:           target,
			RuleKey:               ruleKey,
			NewVer:                u.Version,
			SizeText:              sz,
			Restart:               u.Restart,
			IsBSI:                 u.IsBSI,
			IsCLT:                 isCLT,
			CVECount:              u.CVECount,
			ActivelyExploitedCVEs: append([]string(nil), u.ActivelyExploitedCVEs...),
			HasKEV:                len(u.ActivelyExploitedCVEs) > 0,
			HasHighCVE:            u.CVECount > 0,
			AdvisoryURL:           u.AdvisoryURL,
			ReleaseDate:           state.NormalizeISODate(u.ReleaseDate),
			FixCommands:           fixCmds,
		})
	}
	return dst
}

func appendSparkleAttention(dst []AttentionItem, st state.StepRecord, nextID func(string) string) []AttentionItem {
	for _, sp := range st.SparkleUpdates {
		ruleKind, ruleName := "app", sp.AppName
		spFixes := []string{"Update inside " + sp.AppName}
		detail := "Outside Brew/MAS — update in-app via Sparkle"
		if sp.HomebrewCask != "" {
			ruleKind, ruleName = "cask", sp.HomebrewCask
			spFixes = []string{"macup adopt --force " + sp.HomebrewCask}
			detail = fmt.Sprintf("Outside Brew/MAS — adopt into Homebrew cask '%s' to auto-update going forward", sp.HomebrewCask)
		}
		dst = append(dst, AttentionItem{
			ID:              nextID("sparkle"),
			Kind:            AttnSparkle,
			Severity:        state.StatusWarn,
			StepID:          st.ID,
			StepName:        st.ShortName,
			PackageKind:     ruleKind,
			PackageName:     ruleName,
			RuleKey:         state.RuleKey(ruleKind, ruleName),
			OldVer:          sp.Current,
			NewVer:          sp.Latest,
			AppName:         sp.AppName,
			AppPath:         sp.AppPath,
			FeedURL:         sp.FeedURL,
			ReleaseNotesURL: sp.ReleaseNotesURL,
			HomebrewCask:    sp.HomebrewCask,
			DownloadURL:     sp.DownloadURL,
			Title:           fmt.Sprintf("%s %s -> %s", sp.AppName, sp.Current, sp.Latest),
			Detail:          detail,
			FixCommands:     spFixes,
		})
	}
	return dst
}

func appendDeferredAttention(dst []AttentionItem, st state.StepRecord, nextID func(string) string) []AttentionItem {
	for _, dc := range st.DeferredCasks {
		dc = triage.DeferredWithImpact(dc, st.BrewImpact)
		pkgKind := dc.EffectiveKind()
		label := dc.Cask
		if dc.AppName != "" && !strings.EqualFold(dc.AppName, dc.Cask) {
			label = dc.AppName + " (" + dc.Cask + ")"
		}
		blocked, isMDM, isBundleMismatch := triage.IsBlockedDeferred(dc)
		var title string
		switch {
		case isBundleMismatch:
			title = "Blocked: " + label + " (app mismatch)"
		case dc.Replacement != "" && (dc.Old == dc.New || dc.New == ""):
			title = "Deprecated: " + label + " -> " + dc.Replacement
		case dc.Old != "" && dc.New != "" && dc.Old != dc.New:
			title = fmt.Sprintf("Deferred: %s %s -> %s", label, dc.Old, dc.New)
		case dc.Old != "":
			title = "Deferred: " + label + " " + dc.Old
		default:
			title = "Deferred: " + label
		}
		det := dc.Reason
		if dc.Cached && !blocked {
			det += " — update is already downloaded in Homebrew cache"
		}
		var fixList []string
		if isBundleMismatch && !isMDM {
			fixList = []string{"brew uninstall --cask " + dc.Cask}
		} else if !blocked {
			flag := "--cask "
			if pkgKind == "formula" {
				flag = ""
			}
			fixList = []string{"brew upgrade " + flag + dc.Cask}
			if dc.Replacement != "" {
				fixList = append([]string{fmt.Sprintf("brew install %s%s && brew uninstall %s%s", flag, dc.Replacement, flag, dc.Cask)}, fixList...)
			}
		}
		sev := state.StatusWarn
		hasHighCVE := dc.SecuritySeverity == state.SeverityHigh || dc.SecuritySeverity == state.SeverityCritical
		if hasHighCVE {
			sev = state.StatusFail
		}
		dst = append(dst, AttentionItem{
			ID:               nextID("deferred"),
			Kind:             AttnDeferred,
			Severity:         sev,
			StepID:           st.ID,
			StepName:         st.ShortName,
			PackageKind:      pkgKind,
			PackageName:      dc.Cask,
			RuleKey:          state.RuleKey(pkgKind, dc.Cask),
			OldVer:           dc.Old,
			NewVer:           dc.New,
			Blocked:          blocked,
			Cached:           dc.Cached && !blocked,
			Quarantined:      slices.Contains(dc.RiskTags, state.TagQuarantined),
			NeedsSudo:        dc.NeedsSudo,
			RiskTier:         dc.RiskTier,
			RiskTags:         dc.RiskTags,
			DependentsCount:  dc.DependentsCount,
			Replacement:      dc.Replacement,
			MinMacOS:         formatMinMacOSTag(dc.MinMacOS),
			MDMManaged:       isMDM,
			BundleIDMismatch: isBundleMismatch,
			SecuritySeverity: dc.SecuritySeverity,
			SecurityCVEs:     append([]string(nil), dc.SecurityCVEs...),
			AdvisoryURL:      dc.AdvisoryURL,
			HasHighCVE:       hasHighCVE,
			AppName:          dc.AppName,
			HomebrewCask:     dc.Cask,
			Title:            title,
			Detail:           det,
			FixCommands:      fixList,
		})
	}
	return dst
}

func appendStepDiagnosticAttention(secFails, fails, warns []AttentionItem, st state.StepRecord, loadLogs func(string) []string, nextID func(string) string) ([]AttentionItem, []AttentionItem, []AttentionItem) {
	if len(st.Problems) == 0 {
		return secFails, fails, warns
	}
	fixes := collectFixes(st)
	unpinTargets := ParseBrewUnpinTargets(st.LogLines)
	hasExplicitUnpin, hasBrewUnpin := false, false
	msgs := make([]string, 0, len(st.Problems))
	for _, p := range st.Problems {
		msgs = append(msgs, p.Message)
		hasExplicitUnpin = hasExplicitUnpin || asciiIndexFold(p.Message, "unpin") >= 0
		hasBrewUnpin = hasBrewUnpin || asciiIndexFold(p.Message, "brew unpin") >= 0
	}
	if len(unpinTargets) == 0 && len(st.LogLines) == 0 {
		if unpinTargets = ParseBrewUnpinTargets(msgs); len(unpinTargets) == 0 && hasBrewUnpin && loadLogs != nil {
			unpinTargets = ParseBrewUnpinTargets(loadLogs(st.ID))
		}
	}
	hasExplicitUnpin = hasExplicitUnpin && len(unpinTargets) > 0
	unpinAttached := false
	for _, p := range st.Problems {
		low := strings.ToLower(p.Message)
		if p.Severity == state.StatusWarn && len(st.DeferredCasks) > 0 && strings.Contains(low, "deferred") {
			continue
		}
		if p.Severity == state.StatusWarn && len(st.MacOSUpdates) > 0 && (strings.Contains(low, "macos update") || strings.Contains(low, "xcode clt update")) && strings.Contains(low, "available") {
			continue
		}
		teamMismatch, rolledBack, errTag := triage.ClassifyProblem(p)
		pkgName := ""
		if teamMismatch || rolledBack {
			pkgName = extractProblemPackageToken(p.Message)
		}
		cleanMsg := strings.TrimSpace(p.Message)
		for _, pfx := range []string{"sha256! ", "http 403 ", "team-id! ", "net: "} {
			if strings.HasPrefix(strings.ToLower(cleanMsg), pfx) {
				cleanMsg = strings.TrimSpace(cleanMsg[len(pfx):])
			}
		}
		itemFixes := problemFixes(st, p, fixes)
		var itemUnpin []string
		if len(unpinTargets) > 0 && ((hasExplicitUnpin && strings.Contains(low, "unpin")) || (!hasExplicitUnpin && !unpinAttached && p.Severity == state.StatusFail)) {
			itemUnpin = append([]string(nil), unpinTargets...)
			unpinAttached = true
			if len(itemFixes) == 0 {
				itemFixes = []string{"brew unpin " + strings.Join(itemUnpin, " ")}
			}
		}
		item := AttentionItem{
			ID:             nextID(string(p.Severity)),
			Severity:       p.Severity,
			StepID:         st.ID,
			StepName:       st.ShortName,
			Title:          st.ShortName + ": " + cleanMsg,
			Detail:         cleanMsg,
			PackageName:    pkgName,
			TeamIDMismatch: teamMismatch,
			AutoRolledBack: rolledBack,
			ErrorTag:       errTag,
			UnpinTargets:   itemUnpin,
			FixCommands:    itemFixes,
			NoRetry:        p.Category == state.ProblemNoRetry || !canRetryStep(st.ID),
		}
		switch {
		case teamMismatch:
			item.Kind, item.Severity = AttnFail, state.StatusFail
			secFails = append(secFails, item)
		case p.Severity == state.StatusFail:
			item.Kind = AttnFail
			fails = append(fails, item)
		default:
			item.Kind = AttnWarn
			warns = append(warns, item)
		}
	}
	return secFails, fails, warns
}

// ParseBrewUnpinTargets extracts validated Homebrew formula tokens from full step log lines
// matching Homebrew's "You must `brew unpin <tok1> [tok2...]`" diagnostic. Requires a closing
// backtick (rejecting truncated problem summaries) and fails closed if any token is invalid.
func ParseBrewUnpinTargets(lines []string) []string {
	const marker = "you must `brew unpin "
	var out []string
	seen := make(map[string]bool)
	for _, line := range lines {
		idx := asciiIndexFold(line, marker)
		if idx < 0 {
			continue
		}
		rest := line[idx+len(marker):]
		closeIdx := strings.IndexByte(rest, '`')
		if closeIdx <= 0 {
			continue
		}
		fields := strings.Fields(rest[:closeIdx])
		if len(fields) == 0 {
			return nil
		}
		for _, tok := range fields {
			if !state.IsValidBrewToken(tok) {
				return nil
			}
			if !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
			}
		}
	}
	return out
}

// asciiIndexFold matches a lowercase ASCII needle case-insensitively over raw UTF-8 bytes
// of s, returning an exact byte offset into s (immune to UTF-8 expanding case folds like U+0130).
func asciiIndexFold(s, lower string) int {
	for i := 0; i+len(lower) <= len(s); i++ {
		j := 0
		for ; j < len(lower); j++ {
			b := s[i+j]
			if b >= 'A' && b <= 'Z' {
				b |= 0x20
			}
			if b != lower[j] {
				break
			}
		}
		if j == len(lower) {
			return i
		}
	}
	return -1
}

func isNetworkProblem(p state.Problem) bool {
	_, _, tag := triage.ClassifyProblem(p)
	return tag == "net"
}

func teamBlockedSteps(items []AttentionItem) map[string]bool {
	blocked := make(map[string]bool)
	for _, it := range items {
		if !it.Resolved && !it.Snoozed && it.TeamIDMismatch && it.StepID != "" {
			blocked[it.StepID] = true
		}
	}
	return blocked
}

func computeAttentionRollups(items []AttentionItem) (unresolved, snoozed, cachedReady, netFailCount int, netFailStepIDs []string, kevCount, highCVECount, securityAttn int) {
	teamBlocked := teamBlockedSteps(items)
	seenNet := make(map[string]bool)
	for _, it := range items {
		if it.Snoozed {
			snoozed++
			continue
		}
		if it.Resolved {
			continue
		}
		unresolved++
		if it.HasKEV {
			kevCount += max1(len(it.ActivelyExploitedCVEs))
			securityAttn++
		} else if it.HasHighCVE && it.Kind != AttnMacOS {
			highCVECount++
			securityAttn++
		}
		if it.cachedReady() {
			cachedReady++
		}
		if it.ErrorTag == "net" && !it.TeamIDMismatch {
			netFailCount++
			if it.StepID != "" && it.StepID != "apps-audit" && !teamBlocked[it.StepID] && !seenNet[it.StepID] {
				seenNet[it.StepID] = true
				netFailStepIDs = append(netFailStepIDs, it.StepID)
			}
		}
	}
	return unresolved, snoozed, cachedReady, netFailCount, netFailStepIDs, kevCount, highCVECount, securityAttn
}

func formatMinMacOSTag(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(v), "macos") {
		return v
	}
	if !strings.HasSuffix(v, "+") {
		v += "+"
	}
	return "macOS " + v
}

func extractProblemPackageToken(msg string) string {
	s := strings.TrimSpace(msg)
	if s == "" {
		return ""
	}
	// Pattern: "<pkg>: ..." or "cask <pkg> ..."
	if idx := strings.Index(s, ":"); idx > 0 && idx < 40 {
		cand := strings.TrimSpace(s[:idx])
		fields := strings.Fields(cand)
		if len(fields) == 1 {
			low := strings.ToLower(fields[0])
			if low != "error" && low != "warning" && low != "security" && low != "rollback" && low != "brew" {
				return strings.Trim(fields[0], "'\"`")
			}
		}
	}
	for _, f := range strings.Fields(s) {
		tok := strings.Trim(f, ":,.'\"`()[]")
		low := strings.ToLower(tok)
		if tok == "" || low == "cask" || low == "formula" || low == "security" || low == "rollback" || low == "rolled" || low == "back" || low == "auto-rolled" || low == "failed" || low == "warning" || low == "error" {
			continue
		}
		return tok
	}
	return ""
}

const maxStepLogReadBytes = 4 << 20 // 4 MiB cap on saved run log reads

// LoadStepLogsFromFile lazily parses `[stepID] <line>` entries from a saved run log
// so Tab 5 (Logs) works identically on historical `macup report` / `macup --last` sessions.
func LoadStepLogsFromFile(logPath string) (all []string, byStep map[string][]string) {
	byStep = make(map[string][]string)
	if logPath == "" {
		return nil, byStep
	}
	f, err := os.Open(logPath)
	if err != nil {
		return nil, byStep
	}
	defer f.Close()

	lr := &io.LimitedReader{R: f, N: maxStepLogReadBytes}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	hitCard := false
	for sc.Scan() {
		line := sc.Text()
		// Stop before the appended static ASCII report card at the bottom of the log.
		trimL := strings.TrimLeft(line, " ")
		if strings.HasPrefix(trimL, "+- macup ") || strings.HasPrefix(trimL, "+--") || strings.HasPrefix(trimL, "╭") {
			hitCard = true
			break
		}
		all = append(all, line)
		if strings.HasPrefix(line, "[") {
			if closeIdx := strings.Index(line, "] "); closeIdx > 1 {
				stepID := line[1:closeIdx]
				byStep[stepID] = append(byStep[stepID], line[closeIdx+2:])
			}
		}
	}
	if !hitCard && lr.N == 0 {
		var probe [1]byte
		if n, _ := f.Read(probe[:]); n > 0 {
			all = append(all, "[macup] ... log truncated at 4 MiB cap (press : and choose pager for full file)")
		}
	}
	return all, byStep
}
