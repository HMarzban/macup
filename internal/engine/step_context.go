package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/charmbracelet/x/ansi"
)

// StepContext is passed to a step implementation to record structured outputs and run commands.
type StepContext struct {
	Config *config.Config
	Runner runner.Runner
	Feeds  *runner.FeedClient
	Sudo   *runner.SudoManager
	// OtherAdminSteps says another step of this run also needs the sudo ticket.
	OtherAdminSteps  bool
	Shared           *SharedState
	Store            *state.Store
	Plan             *state.PrefetchPlan
	Rules            *state.RuleSet
	DaemonState      *state.DaemonState
	TrustTeamID      bool
	CheckPolicy      PolicyCheckFunc
	DryRun           bool
	ReadOnlyCache    bool
	Verbose          bool
	SafeMode         bool
	MinAutonomy      Autonomy
	KeepRollbackKegs bool
	IncludeSnoozed   bool
	NeutralDir       string
	PreserveCWD      bool
	NetworkGate      *NetworkGate
	RetrySleep       func(context.Context, time.Duration) error
	RetryJitter      func() float64

	mu         sync.Mutex
	rec        *state.StepRecord
	emit       func(Event)
	logWrite   func(stepID, line string)
	lastNetErr bool
}

// NeutralWorkDir returns the neutral working directory when configured, permitted by
// the step (PreserveCWD == false), and present on disk as a directory; otherwise "".
func (sc *StepContext) NeutralWorkDir() string {
	if sc == nil || sc.PreserveCWD || sc.NeutralDir == "" {
		return ""
	}
	if st, err := os.Stat(sc.NeutralDir); err == nil && st.IsDir() {
		return sc.NeutralDir
	}
	return ""
}

// sanitizeRecordString strips ANSI escape sequences, invalid UTF-8, redacts secrets,
// and removes remaining C0/DEL/C1 control characters plus Bidi/LineSep/BOM runes
// (preserving tabs and newlines).
func sanitizeRecordString(s string) string {
	if s == "" {
		return ""
	}
	s = runner.RedactSecrets(strings.ToValidUTF8(ansi.Strip(s), ""))
	return strings.Map(func(r rune) rune {
		if r == '\t' || r == '\n' {
			return r
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || state.IsUnsafeBidiOrLineSep(r) {
			return -1
		}
		return r
	}, s)
}

func sanitizeFields(fields ...*string) {
	for _, p := range fields {
		*p = sanitizeRecordString(*p)
	}
}

// AssessUpdate evaluates risk & unattended safety via the injected CheckPolicy callback
// when present, otherwise via state.AssessRisk enriched with sc.Rules and cfg.Schedule.
func (sc *StepContext) AssessUpdate(in PolicyCheckInput) state.RiskAssessment {
	if sc != nil && sc.CheckPolicy != nil {
		return sc.CheckPolicy(in)
	}
	var override state.AutoPolicy
	if sc != nil && sc.Rules != nil {
		override = sc.Rules.PolicyFor(state.RuleKey(in.Kind, in.Name))
	}
	autoMajor := sc != nil && sc.Config != nil && sc.Config.Schedule.AutoApplyMajor
	return state.AssessRisk(state.RiskInput{
		Name:            in.Name,
		Kind:            in.Kind,
		OldVer:          in.OldVer,
		NewVer:          in.NewVer,
		NeedsSudo:       in.NeedsSudo,
		RunningApp:      in.RunningApp,
		Deprecated:      in.Deprecated,
		Disabled:        in.Disabled,
		SafeCask:        in.SafeCask,
		AutoApplyMajor:  autoMajor,
		DependentsCount: in.DependentsCount,
		PolicyOverride:  override,
	})
}

func (sc *StepContext) stepID() string {
	if sc.rec != nil {
		return sc.rec.ID
	}
	return ""
}

func (sc *StepContext) appendLog(sanitized string) {
	stepID := ""
	sc.mu.Lock()
	if sc.rec != nil {
		stepID = sc.rec.ID
		sc.rec.LogLines = append(sc.rec.LogLines, sanitized)
		if len(sc.rec.LogLines) > 500 {
			sc.rec.LogLines = sc.rec.LogLines[len(sc.rec.LogLines)-500:]
		}
	}
	sc.mu.Unlock()
	if sc.logWrite != nil {
		sc.logWrite(stepID, sanitized)
	}
	if sc.emit != nil {
		sc.emit(Event{Kind: EventStepLog, StepID: stepID, LogLine: sanitized})
	}
}

func (sc *StepContext) emitActivity(sanitized string) {
	if sc.emit != nil {
		sc.emit(Event{Kind: EventStepActivity, StepID: sc.stepID(), Activity: sanitized})
	}
}

func (sc *StepContext) emitRetryActivity(text string, waiting bool, attempt, maxAttempts, waitSec int, cause string) {
	if sc == nil || sc.emit == nil {
		return
	}
	sc.emit(Event{
		Kind:         EventStepActivity,
		StepID:       sc.stepID(),
		Activity:     sanitizeRecordString(text),
		NetWaiting:   waiting,
		RetryAttempt: attempt,
		RetryMax:     maxAttempts,
		RetryWaitSec: waitSec,
		RetryCause:   sanitizeRecordString(cause),
	})
}

func (sc *StepContext) setNetErr(v bool) {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	sc.lastNetErr = v
	sc.mu.Unlock()
}

// MarkNetworkError flags that the most recent command or operation in this step
// failed due to a transient network/offline/captive condition so a subsequent
// Warn or Fail automatically categorizes its Problem as "network".
func (sc *StepContext) MarkNetworkError() { sc.setNetErr(true) }

func (sc *StepContext) consumeNetErr() bool {
	if sc == nil {
		return false
	}
	sc.mu.Lock()
	v := sc.lastNetErr
	sc.lastNetErr = false
	sc.mu.Unlock()
	return v
}

func (sc *StepContext) problemCategory(msg string) string {
	netErr := sc.consumeNetErr()
	if state.HasHardDenyError(msg) {
		return ""
	}
	if netErr || state.IsNetworkError(msg, false) {
		return "network"
	}
	return ""
}

// NetworkAborted reports whether this run has already hit an unrecovered network
// outage or captive portal on the live NetworkGate or pre-seeded SharedState.
func (sc *StepContext) NetworkAborted() (aborted, captive bool) {
	if sc == nil {
		return false, false
	}
	if sc.NetworkGate != nil && sc.NetworkGate.HasOutageFailure() {
		return true, sc.NetworkGate.CaptivePortal()
	}
	if sc.Shared != nil {
		if ab, isCaptive := sc.Shared.NetworkAborted(); ab {
			return true, isCaptive
		}
	}
	return false, false
}

// WaitForNetwork consults the run-wide NetworkGate after a network failure,
// pausing cleanly if the macOS route is offline and returning GateRouteUp when online.
func (sc *StepContext) WaitForNetwork(ctx context.Context) GateOutcome {
	if sc == nil || sc.NetworkGate == nil {
		if ctx != nil && ctx.Err() != nil {
			return GateCancelled
		}
		return GateRouteUp
	}
	outcome := sc.NetworkGate.wait(ctx, true, func() {
		sc.emitRetryActivity("offline — waiting for network…", true, 0, 0, 0, "network drop")
	})
	if outcome == GateStillOffline || outcome == GateCaptivePortal {
		sc.MarkNetworkError()
	}
	return outcome
}

func (sc *StepContext) Log(line string)                 { sc.appendLog(sanitizeRecordString(line)) }
func (sc *StepContext) Logf(format string, args ...any) { sc.Log(fmt.Sprintf(format, args...)) }
func (sc *StepContext) SetActivity(text string)         { sc.emitActivity(sanitizeRecordString(text)) }

func (sc *StepContext) SetProgress(p Progress) {
	if sc.emit != nil {
		cp := p
		sc.emit(Event{Kind: EventStepProgress, StepID: sc.stepID(), Progress: &cp})
	}
}

func (sc *StepContext) bump(st state.Status) {
	if st.Rank() > sc.rec.Status.Rank() {
		sc.rec.Status = st
	}
}

func (sc *StepContext) OK(msg string) {
	sc.mu.Lock()
	sc.lastNetErr = false
	sc.bump(state.StatusOK)
	sc.mu.Unlock()
	sc.Log("   ok: " + msg)
}

// NotChecked records that a check asked this tool nothing, so it must not be
// read as up to date. A later OK or problem replaces it.
func (sc *StepContext) NotChecked() {
	sc.mu.Lock()
	sc.rec.NotChecked = true
	sc.mu.Unlock()
}

func (sc *StepContext) Note(msg string) {
	msg = sanitizeRecordString(msg)
	sc.mu.Lock()
	sc.rec.Notes = append(sc.rec.Notes, msg)
	sc.mu.Unlock()
	sc.appendLog("   note: " + msg)
}

func (sc *StepContext) recordProblem(sev state.Status, prefix, msg string) {
	msg = sanitizeRecordString(msg)
	sc.addProblem(sev, prefix, msg, sc.problemCategory(msg))
}

func (sc *StepContext) addProblem(sev state.Status, prefix, msg, cat string) {
	sc.mu.Lock()
	sc.bump(sev)
	sc.rec.Problems = append(sc.rec.Problems, state.Problem{
		Severity: sev,
		StepID:   sc.rec.ID,
		StepName: sc.rec.ShortName,
		Message:  msg,
		Category: cat,
	})
	sc.mu.Unlock()
	sc.appendLog(prefix + msg)
}

func (sc *StepContext) Warn(msg string) { sc.recordProblem(state.StatusWarn, "   WARN: ", msg) }
func (sc *StepContext) Fail(msg string) { sc.recordProblem(state.StatusFail, "   FAIL: ", msg) }

// WarnNoRetry is a warning that running the step again cannot clear.
func (sc *StepContext) WarnNoRetry(msg string) {
	sc.addProblem(state.StatusWarn, "   WARN: ", sanitizeRecordString(msg), state.ProblemNoRetry)
}

func (sc *StepContext) AddChange(ch state.Change) {
	sanitizeFields(&ch.Group, &ch.Name, &ch.Old, &ch.New, &ch.Display, &ch.URL)
	if len(ch.FixedCVEs) > 0 {
		clean := make([]string, 0, len(ch.FixedCVEs))
		for _, id := range ch.FixedCVEs {
			if s := strings.TrimSpace(sanitizeRecordString(id)); s != "" {
				clean = append(clean, s)
			}
		}
		ch.FixedCVEs = clean
	}
	if !ch.MajorBump && state.IsMajorBump(ch.Old, ch.New) {
		ch.MajorBump = true
	}
	if sc.SafeMode {
		ch.AutoApplied = true
	}
	if ch.Display == "" {
		switch {
		case ch.Name != "" && ch.Old != "" && ch.New != "":
			ch.Display = fmt.Sprintf("%s %s -> %s", ch.Name, ch.Old, ch.New)
		case ch.Old != "" && ch.New != "":
			ch.Display = fmt.Sprintf("%s -> %s", ch.Old, ch.New)
		case ch.Name != "" && ch.New != "":
			ch.Display = fmt.Sprintf("%s %s", ch.Name, ch.New)
		default:
			ch.Display = ch.Name
		}
	}
	sc.mu.Lock()
	sc.rec.Changes = append(sc.rec.Changes, ch)
	sc.mu.Unlock()
	sc.appendLog("   changed: " + ch.Group + ": " + ch.Display)
}

func (sc *StepContext) AddCurrent(name, version string) {
	sanitizeFields(&name, &version)
	sc.mu.Lock()
	sc.rec.Current = append(sc.rec.Current, state.CurrentItem{Name: name, Version: version})
	sc.mu.Unlock()
}

func (sc *StepContext) AddDetail(text string) {
	text = sanitizeRecordString(text)
	sc.mu.Lock()
	sc.rec.Details = append(sc.rec.Details, text)
	sc.mu.Unlock()
}

func (sc *StepContext) AddFix(hint string) {
	hint = sanitizeRecordString(hint)
	if strings.TrimSpace(hint) == "" {
		return
	}
	sc.mu.Lock()
	if !slices.Contains(sc.rec.FixHints, hint) {
		sc.rec.FixHints = append(sc.rec.FixHints, hint)
	}
	sc.mu.Unlock()
}

func (sc *StepContext) AddHealth(key, val string) {
	sanitizeFields(&key, &val)
	sc.mu.Lock()
	sc.rec.Health = append(sc.rec.Health, state.HealthEntry{Key: key, Value: val})
	sc.mu.Unlock()
}

// MarkIncomplete records a partial scan without turning an optional check into a failed run.
func (sc *StepContext) MarkIncomplete() {
	sc.mu.Lock()
	sc.rec.Incomplete = true
	sc.mu.Unlock()
}

func (sc *StepContext) AddPendingUpdates(n int) {
	if n <= 0 {
		return
	}
	sc.mu.Lock()
	sc.rec.PendingUpdates += n
	sc.mu.Unlock()
}

func (sc *StepContext) AddMacOSUpdate(u state.MacOSUpdate) {
	sanitizeFields(&u.Name, &u.Label, &u.Version, &u.AdvisoryURL, &u.ReleaseDate)
	if len(u.ActivelyExploitedCVEs) > 0 {
		clean := make([]string, 0, len(u.ActivelyExploitedCVEs))
		for _, id := range u.ActivelyExploitedCVEs {
			if s := strings.TrimSpace(sanitizeRecordString(id)); s != "" {
				clean = append(clean, s)
			}
		}
		u.ActivelyExploitedCVEs = clean
	}
	sc.mu.Lock()
	sc.rec.MacOSUpdates = append(sc.rec.MacOSUpdates, u)
	sc.mu.Unlock()
}

func (sc *StepContext) AddSparkleUpdate(u state.SparkleUpdate) {
	sanitizeFields(&u.AppName, &u.AppPath, &u.BundleID, &u.Current, &u.Latest, &u.FeedURL, &u.DownloadURL, &u.ReleaseNotesURL, &u.HomebrewCask)
	sc.mu.Lock()
	sc.rec.SparkleUpdates = append(sc.rec.SparkleUpdates, u)
	sc.mu.Unlock()
}

func (sc *StepContext) RecordBrewImpact(kind, name string, assessment state.RiskAssessment, dependents int) {
	key := state.RuleKey(kind, sanitizeRecordString(name))
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.rec.BrewImpact == nil {
		sc.rec.BrewImpact = make(map[string]state.BrewImpact)
	}
	sc.rec.BrewImpact[key] = state.BrewImpact{RiskTier: assessment.Tier, RiskTags: slices.Clone(assessment.Tags), DependentsCount: dependents}
}

func (sc *StepContext) AddDeferredCask(dc state.DeferredCask) {
	sanitizeFields(&dc.Cask, &dc.Kind, &dc.AppName, &dc.Old, &dc.New, &dc.Reason, &dc.Replacement, &dc.MinMacOS, &dc.AdvisoryURL)
	if len(dc.BundleIDs) > 0 {
		cleanIDs := make([]string, len(dc.BundleIDs))
		for i, id := range dc.BundleIDs {
			cleanIDs[i] = sanitizeRecordString(id)
		}
		dc.BundleIDs = cleanIDs
	}
	if len(dc.SecurityCVEs) > 0 {
		clean := make([]string, 0, len(dc.SecurityCVEs))
		for _, id := range dc.SecurityCVEs {
			if s := strings.TrimSpace(sanitizeRecordString(id)); s != "" {
				clean = append(clean, s)
			}
		}
		dc.SecurityCVEs = clean
	}
	sc.mu.Lock()
	sc.rec.DeferredCasks = append(sc.rec.DeferredCasks, dc)
	sc.mu.Unlock()
}

// SetFormulaVulns stores sanitized Homebrew formula security findings on the StepRecord.
func (sc *StepContext) SetFormulaVulns(vulns []state.FormulaVuln) {
	clean := make([]state.FormulaVuln, 0, len(vulns))
	for _, fv := range vulns {
		fv.Formula = state.SanitizeSingleLine(fv.Formula)
		fv.InstalledVer = state.SanitizeSingleLine(fv.InstalledVer)
		fv.FixedInVersion = state.SanitizeSingleLine(fv.FixedInVersion)
		if u, ok := state.ValidatePublicHTTPSURL(fv.RepoURL); ok {
			fv.RepoURL = u
		} else {
			fv.RepoURL = ""
		}
		if u, ok := state.ValidatePublicHTTPSURL(fv.AdvisoryURL); ok {
			fv.AdvisoryURL = u
		} else {
			fv.AdvisoryURL = ""
		}
		entries := make([]state.VulnEntry, 0, min(len(fv.Vulnerabilities), 25))
		for i, v := range fv.Vulnerabilities {
			if i >= 25 {
				break
			}
			v.ID = state.SanitizeSingleLine(v.ID)
			v.CVE = state.SanitizeSingleLine(v.CVE)
			v.Summary = state.SanitizeSingleLine(v.Summary)
			if r := []rune(v.Summary); len(r) > 240 {
				v.Summary = string(r[:240])
			}
			entries = append(entries, v)
		}
		fv.Vulnerabilities = entries
		clean = append(clean, fv)
	}
	sc.mu.Lock()
	sc.rec.FormulaVulns = clean
	sc.mu.Unlock()
}

// SetMacOSAdvisory stores a sanitized Apple SOFA v2 macOS security advisory on the StepRecord.
func (sc *StepContext) SetMacOSAdvisory(adv *state.MacOSSecurityAdvisory) {
	if adv == nil {
		return
	}
	cp := *adv
	cp.CurrentVersion = state.SanitizeSingleLine(cp.CurrentVersion)
	cp.LatestVersion = state.SanitizeSingleLine(cp.LatestVersion)
	cp.LatestBuild = state.SanitizeSingleLine(cp.LatestBuild)
	cp.ReleaseDate = state.SanitizeSingleLine(cp.ReleaseDate)
	if u, ok := state.ValidatePublicHTTPSURL(cp.AdvisoryURL); ok {
		cp.AdvisoryURL = u
	} else {
		cp.AdvisoryURL = ""
	}
	if len(cp.ActivelyExploitedCVEs) > 0 {
		kevs := make([]string, 0, min(len(cp.ActivelyExploitedCVEs), 100))
		for i, k := range cp.ActivelyExploitedCVEs {
			if i >= 100 {
				break
			}
			if s := state.SanitizeSingleLine(k); s != "" {
				kevs = append(kevs, s)
			}
		}
		cp.ActivelyExploitedCVEs = kevs
	}
	sc.mu.Lock()
	sc.rec.MacOSAdvisory = &cp
	sc.mu.Unlock()
}

func (sc *StepContext) SetHeadline(text string) {
	text = strings.TrimSpace(sanitizeRecordString(text))
	if text == "" {
		return
	}
	sc.mu.Lock()
	sc.rec.Summary = text
	sc.mu.Unlock()
}

func isSilentInstallerCmd(spec runner.CmdSpec) bool {
	switch filepath.Base(spec.Name) {
	case "mas", "softwareupdate", "go", "sudo",
		"uv", "pipx", "bun", "npm", "pnpm", "yarn",
		"code", "cursor", "windsurf", "codium":
		return true
	case "git":
		return slices.Contains(spec.Args, "pull")
	case "brew":
		return slices.ContainsFunc(spec.Args, func(a string) bool {
			return a == "upgrade" || a == "install" || a == "reinstall" || a == "fetch" || a == "update"
		})
	}
	return false
}

// RunMutation honors the network gate but never replays a command. A timeout
// or stalled process may already have changed the installed package.
func (sc *StepContext) RunMutation(ctx context.Context, spec runner.CmdSpec) runner.Result {
	if aborted, captive := sc.NetworkAborted(); aborted {
		sc.MarkNetworkError()
		return networkAbortResult(captive)
	}
	outcome := sc.waitGate(ctx, false, 0, 0, "network drop")
	if outcome == GateStillOffline || outcome == GateCaptivePortal {
		sc.MarkNetworkError()
		return networkAbortResult(outcome == GateCaptivePortal)
	}
	if ctx.Err() != nil || outcome == GateCancelled {
		return runner.Result{ExitCode: 130, Err: context.Canceled}
	}
	res := sc.RunCmd(ctx, spec)
	res.TimedOut = res.TimedOut || res.Stalled
	return res
}

// RunCmd executes a command while streaming its lines to the step log and live activity.
func (sc *StepContext) RunCmd(ctx context.Context, spec runner.CmdSpec) runner.Result {
	if spec.Dir == "" {
		spec.Dir = sc.NeutralWorkDir()
	}
	if spec.StallTimeout == 0 && !spec.DisableStall && !spec.AttachTTY && !isSilentInstallerCmd(spec) && sc.Config != nil && sc.Config.StallSec > 0 {
		spec.StallTimeout = time.Duration(sc.Config.StallSec) * time.Second
	}
	origOnLine := spec.OnLine
	spec.OnLine = func(line string) {
		sc.Log(line)
		if clean := runner.CleanActivityLine(line); clean != "" {
			sc.emitActivity(clean)
		}
		if origOnLine != nil {
			origOnLine(line)
		}
	}
	res := sc.Runner.Run(ctx, spec)
	if res.ExitCode == 0 {
		sc.setNetErr(false)
	} else if !res.Stalled {
		if state.HasHardDenyError(res.Output) {
			sc.setNetErr(false)
		} else if state.IsNetworkError(res.Output, res.TimedOut && spec.Timeout < 60*time.Second) {
			sc.MarkNetworkError()
		}
	}
	return res
}
