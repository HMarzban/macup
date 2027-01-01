package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
	"github.com/HMarzban/macup/internal/ui"
)

const (
	taskPumpFlushInterval = 35 * time.Millisecond
	rollbackSafeTimeout   = 3 * time.Minute
)

var (
	// retryCustomizeOptsHook is an internal test seam for injecting engine.Options
	// overrides in TaskRetry unit tests without changing exported signatures.
	retryCustomizeOptsHook func(*engine.Options)

	curlProgressRe = regexp.MustCompile(`^[#=O\s-]*[0-9.]+%$|^#+$|^\s*% Total\s+% Received|^\s*Dload\s+Upload\s+Total|^\s*\d+\s+\d+[kKmMgG]?\s+\d+\s+\d+`)
)

// taskEventPump batches raw subprocess lines on a 35ms tick, redacts secrets,
// folds curl \r progress redraws and Homebrew untrusted-tap warning walls, and
// guarantees lossless NeedAuth / Done delivery with sticky Uninterruptible flags.
type taskEventPump struct {
	eventsCh chan ui.TaskEvent
	ascii    bool
	interval time.Duration

	mu              sync.Mutex
	phase           ui.TaskPhase
	itemIndex       int
	itemTotal       int
	itemLabel       string
	statusLine      string
	bufLogs         []string
	noiseFolded     int
	uninterruptible bool
	dirty           bool
	inTapWarning    bool
	tapWarnCount    int
	stopped         bool

	stopCh chan struct{}
	doneCh chan struct{}
}

func newTaskEventPump(eventsCh chan ui.TaskEvent, ascii bool) *taskEventPump {
	p := &taskEventPump{
		eventsCh: eventsCh,
		ascii:    ascii,
		interval: taskPumpFlushInterval,
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	go p.loop()
	return p
}

func (p *taskEventPump) loop() {
	defer close(p.doneCh)
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			p.flushNow(false)
		case <-p.stopCh:
			p.flushNow(true)
			return
		}
	}
}

func (p *taskEventPump) Stop() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		<-p.doneCh
		return
	}
	p.stopped = true
	close(p.stopCh)
	p.mu.Unlock()
	<-p.doneCh
}

func (p *taskEventPump) flushNow(force bool) {
	p.mu.Lock()
	if !p.dirty && len(p.bufLogs) == 0 && p.noiseFolded == 0 {
		p.mu.Unlock()
		return
	}
	ev := ui.TaskEvent{
		Phase:           p.phase,
		ItemIndex:       p.itemIndex,
		ItemTotal:       p.itemTotal,
		ItemLabel:       p.itemLabel,
		StatusLine:      p.statusLine,
		LogLines:        p.bufLogs,
		NoiseFolded:     p.noiseFolded,
		Uninterruptible: p.uninterruptible,
	}
	p.bufLogs = nil
	p.noiseFolded = 0
	p.dirty = false
	p.mu.Unlock()

	if force {
		p.eventsCh <- ev
		return
	}
	select {
	case p.eventsCh <- ev:
	default:
		// Re-queue if consumer is momentarily busy so no lines or noise counts are lost.
		p.mu.Lock()
		p.bufLogs = append(ev.LogLines, p.bufLogs...)
		p.noiseFolded += ev.NoiseFolded
		p.dirty = true
		p.mu.Unlock()
	}
}

func (p *taskEventPump) EmitImmediate(ev ui.TaskEvent) {
	p.flushNow(true)
	p.mu.Lock()
	if ev.Phase != "" {
		p.phase = ev.Phase
	}
	if ev.ItemIndex > 0 {
		p.itemIndex = ev.ItemIndex
	}
	if ev.ItemTotal > 0 {
		p.itemTotal = ev.ItemTotal
	}
	if ev.ItemLabel != "" {
		p.itemLabel = ev.ItemLabel
	}
	if ev.StatusLine != "" {
		p.statusLine = ev.StatusLine
	}
	if ev.Uninterruptible {
		p.uninterruptible = true
	}
	ev.Uninterruptible = p.uninterruptible
	p.mu.Unlock()
	p.eventsCh <- ev
}

func (p *taskEventPump) SetUninterruptible(v bool) {
	p.mu.Lock()
	p.uninterruptible = v
	p.dirty = true
	p.mu.Unlock()
	p.flushNow(true)
}

func (p *taskEventPump) SetProgress(phase ui.TaskPhase, idx, total int, label, status string) {
	if label != "" {
		label = strings.TrimSpace(runner.RedactSecrets(ui.SanitizeText(label, p.ascii)))
	}
	if status != "" {
		status = strings.TrimSpace(runner.RedactSecrets(ui.SanitizeText(status, p.ascii)))
	}
	p.mu.Lock()
	if phase != "" {
		p.phase = phase
	}
	if idx > 0 {
		p.itemIndex = idx
	}
	if total > 0 {
		p.itemTotal = total
	}
	if label != "" {
		p.itemLabel = label
	}
	if status != "" {
		p.statusLine = status
	}
	p.dirty = true
	p.mu.Unlock()
}

func (p *taskEventPump) PushLine(raw string) {
	// Fast-path discard pure \r curl/brew progress meter redraws before running
	// 14 secret redaction regexes; discarded lines are never stored or displayed.
	sanRaw := ui.SanitizeText(raw, p.ascii)
	trimRaw := strings.TrimSpace(sanRaw)
	if trimRaw != "" && curlProgressRe.MatchString(trimRaw) {
		return
	}

	var sanitized, trimmed string
	if trimRaw != "" {
		sanitized = ui.SanitizeText(runner.RedactSecrets(raw), p.ascii)
		trimmed = strings.TrimSpace(sanitized)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if trimmed == "" {
		p.inTapWarning = false
		return
	}

	// Fold Homebrew untrusted-tap warning walls.
	if strings.Contains(trimmed, "The following taps are not trusted:") {
		p.inTapWarning = true
		p.tapWarnCount = 0
		p.noiseFolded++
		p.dirty = true
		return
	}
	if p.inTapWarning {
		if isUntrustedTapContinuation(sanitized, trimmed) {
			if isIndentedTapName(sanitized, trimmed) {
				p.tapWarnCount++
				if p.tapWarnCount > 1 {
					p.noiseFolded++
					p.dirty = true
				}
			}
			return
		}
		p.inTapWarning = false
	}

	p.bufLogs = append(p.bufLogs, trimmed)
	if phase, status := classifyBrewLogLine(trimmed); status != "" {
		if phase != "" {
			p.phase = phase
		}
		p.statusLine = status
	}
	if strings.Contains(trimmed, "Rolling back") || strings.Contains(trimmed, "Restoring ") {
		p.uninterruptible = true
	}
	p.dirty = true
}

func (p *taskEventPump) Writer() io.Writer {
	return &taskLineWriter{pump: p}
}

type taskLineWriter struct {
	pump *taskEventPump
	mu   sync.Mutex
	rem  bytes.Buffer
}

func (w *taskLineWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, ch := range b {
		if ch == '\n' || ch == '\r' {
			if w.rem.Len() > 0 {
				w.pump.PushLine(w.rem.String())
				w.rem.Reset()
			}
			continue
		}
		w.rem.WriteByte(ch)
	}
	return len(b), nil
}

func isUntrustedTapContinuation(raw, trimmed string) bool {
	if strings.HasPrefix(raw, "  ") || strings.HasPrefix(raw, "\t") {
		return true
	}
	low := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"to trust", "you can trust", "brew tap", "they are not from",
		"homebrew_", "these taps", "if you trust",
	} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	return false
}

func isIndentedTapName(raw, trimmed string) bool {
	if !strings.HasPrefix(raw, "  ") && !strings.HasPrefix(raw, "\t") {
		return false
	}
	return strings.Contains(trimmed, "/") && !strings.ContainsAny(trimmed, " \t")
}

func classifyBrewLogLine(trimmed string) (ui.TaskPhase, string) {
	clean := runner.CleanActivityLine(trimmed)
	if clean == "" {
		return "", ""
	}
	low := strings.ToLower(clean)
	switch {
	case strings.HasPrefix(low, "fetching "), strings.HasPrefix(low, "downloading "):
		return ui.PhaseFetch, clean
	case strings.HasPrefix(low, "pouring "), strings.HasPrefix(low, "installing "),
		strings.HasPrefix(low, "upgrading "), strings.HasPrefix(low, "moving "),
		strings.HasPrefix(low, "linking "), strings.HasPrefix(low, "uninstalling "),
		strings.HasPrefix(low, "restoring "):
		return ui.PhaseInstall, clean
	case strings.HasPrefix(low, "verifying "), strings.HasPrefix(low, "checking "),
		strings.HasPrefix(low, "caveats"):
		return ui.PhaseVerify, clean
	case strings.HasPrefix(trimmed, "==> "):
		return "", clean
	default:
		return "", ""
	}
}

func taskBrewBaseEnv(cfg *config.Config, execRunner *runner.ExecRunner, sudoMgr *runner.SudoManager, ctx context.Context) []string {
	var env []string
	if execRunner != nil {
		if base := execRunner.BaseEnv(); len(base) > 0 {
			env = append(env, base...)
		}
	}
	env = appendEnvOverrides(env, []string{
		"HOMEBREW_NO_ENV_HINTS=1",
		"HOMEBREW_NO_AUTO_UPDATE=1",
		"NONINTERACTIVE=1",
		"SUDO_ASKPASS=/usr/bin/false",
	})
	if cfg != nil && sudoMgr != nil && !cfg.BrewSudoReset && sudoMgr.ValidCtx(ctx) {
		env = appendEnvOverrides(env, []string{"HOMEBREW_SUDO_CHECKED=1"})
	}
	if cfg != nil && cfg.Schedule.RollbackRetentionDays > 0 {
		env = appendEnvOverrides(env, []string{"HOMEBREW_NO_INSTALL_CLEANUP=1"})
	}
	return env
}

func appendEnvOverrides(base, overrides []string) []string {
	if len(overrides) == 0 {
		return append([]string(nil), base...)
	}
	overKeys := make(map[string]bool, len(overrides))
	for _, kv := range overrides {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overKeys[k] = true
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && !overKeys[k] {
			out = append(out, kv)
		}
	}
	return append(out, overrides...)
}

func detectSudoRequiredErr(output, cmdHint string) error {
	low := strings.ToLower(output)
	for _, needle := range []string{
		"a password is required",
		"a terminal is required to read the password",
		"no askpass program specified",
		"sudo_askpass",
	} {
		if strings.Contains(low, needle) {
			if cmdHint != "" {
				return fmt.Errorf("administrator password required; run directly in your shell: %s", cmdHint)
			}
			return errors.New("administrator password required; run this command directly in your shell")
		}
	}
	return nil
}

// startReportTask returns the ReportActions.StartTask callback executing all
// mutating report tasks inside the foreground streaming modalTask.
func startReportTask(base execActionBase, allSteps []*engine.Step, theme ui.Theme) func(context.Context, ui.TaskRequest) (*ui.TaskHandle, error) {
	return func(parentCtx context.Context, req ui.TaskRequest) (*ui.TaskHandle, error) {
		if parentCtx == nil {
			parentCtx = context.Background()
		}
		taskCtx, cancel := context.WithCancel(parentCtx)
		eventsCh := make(chan ui.TaskEvent, 64)
		doneCh := make(chan struct{})
		authCh := make(chan ui.AuthResponse, 2)

		handle := &ui.TaskHandle{
			Events: eventsCh,
			Done:   doneCh,
			Cancel: cancel,
			SendAuth: func(resp ui.AuthResponse) {
				select {
				case <-doneCh:
					clear(resp.Password)
					return
				case <-taskCtx.Done():
					clear(resp.Password)
					return
				default:
				}
				select {
				case authCh <- resp:
				case <-doneCh:
					clear(resp.Password)
				case <-taskCtx.Done():
					clear(resp.Password)
				}
			},
		}

		go func() {
			defer close(doneCh)   // Strictly last: after child exit, lock release, sudo stop, and eventsCh close.
			defer close(eventsCh) // Closed right after final Done event.

			var lock lockHolder
			neutralDir, cleanupNeutralDir := runner.PrepareNeutralWorkDir(stateDirOf(base.cfg))
			cleanedUp := false
			cleanupAll := func() {
				if cleanedUp {
					return
				}
				cleanedUp = true
				drainAuthRespCh(authCh)
				if cleanupNeutralDir != nil {
					cleanupNeutralDir()
				}
				lock.releaseActive()
				if base.sudoMgr != nil {
					base.sudoMgr.Stop()
				}
			}
			defer cleanupAll()
			defer cancel()
			defer keepAwake()()

			pump := newTaskEventPump(eventsCh, theme.IsASCII())
			var outcome *ui.TaskOutcome
			var finalPhase ui.TaskPhase

			switch req.Kind {
			case ui.TaskUnpin:
				outcome, finalPhase = runTaskUnpin(taskCtx, base, &lock, neutralDir, req, pump)
			case ui.TaskAdopt:
				outcome, finalPhase = runTaskAdopt(taskCtx, base, &lock, neutralDir, req, pump, authCh)
			case ui.TaskUpgrade:
				outcome, finalPhase = runTaskUpgrade(taskCtx, base, &lock, neutralDir, req, pump, authCh)
			case ui.TaskMigrate:
				outcome, finalPhase = runTaskMigrate(taskCtx, base, &lock, neutralDir, req, pump, authCh)
			case ui.TaskRollback:
				outcome, finalPhase = runTaskRollback(taskCtx, base, &lock, req, pump)
			case ui.TaskRetry:
				outcome, finalPhase = runTaskRetry(taskCtx, base, allSteps, theme, &lock, neutralDir, req, pump, authCh)
			default:
				outcome = &ui.TaskOutcome{Kind: req.Kind, Err: fmt.Errorf("unsupported task kind %q", req.Kind)}
				finalPhase = ui.PhaseFailed
			}

			pump.Stop()
			// Cancel taskCtx BEFORE cleanupAll so no concurrent SendAuth can enqueue
			// password bytes after authCh is drained, and release neutralDir, macup.lock,
			// and sudo keepalive BEFORE delivering Done.
			cancel()
			cleanupAll()

			if outcome == nil {
				outcome = &ui.TaskOutcome{Kind: req.Kind}
			}
			if finalPhase == "" {
				if outcome.Err != nil {
					if errors.Is(outcome.Err, context.Canceled) {
						finalPhase = ui.PhaseCancelled
					} else {
						finalPhase = ui.PhaseFailed
					}
				} else {
					finalPhase = ui.PhaseDone
				}
			}
			eventsCh <- ui.TaskEvent{
				Phase: finalPhase,
				Done:  outcome,
			}
		}()

		return handle, nil
	}
}

// startAutopilotFlushTask returns the AutopilotActions.StartFlushTask callback so
// standalone `macup autopilot` [U] flushes cached updates inside modalTask.
func startAutopilotFlushTask(hostCtx context.Context, cfg *config.Config, store *state.Store, r *runner.ExecRunner, brew *providers.BrewEnv, sudoMgr *runner.SudoManager, themeOpt ...ui.Theme) func(context.Context, []ui.CachedUpgradeTarget) (*ui.TaskHandle, error) {
	theme := ui.NewTheme(ui.ModeASCII)
	if len(themeOpt) > 0 && themeOpt[0].Icons.StatusOK != "" {
		theme = themeOpt[0]
	}
	base := execActionBase{cfg: cfg, store: store, execRunner: r, brew: brew, sudoMgr: sudoMgr}
	starter := startReportTask(base, nil, theme)
	return wrapFlushStarterWithHostCtx(hostCtx, func(ctx context.Context, targets []ui.CachedUpgradeTarget) (*ui.TaskHandle, error) {
		if len(targets) == 0 {
			return nil, errors.New("no cached updates ready to flush")
		}
		return starter(ctx, ui.TaskRequest{
			Kind:          ui.TaskUpgrade,
			Title:         "Flush Cached Updates",
			CachedTargets: targets,
		})
	})
}

func runTaskUnpin(
	ctx context.Context,
	base execActionBase,
	lock *lockHolder,
	neutralDir string,
	req ui.TaskRequest,
	pump *taskEventPump,
) (*ui.TaskOutcome, ui.TaskPhase) {
	out := &ui.TaskOutcome{Kind: ui.TaskUnpin}
	if len(req.UnpinTokens) == 0 {
		out.Err = errors.New("no formulae specified to unpin")
		return out, ui.PhaseFailed
	}
	tokens := make([]string, 0, len(req.UnpinTokens))
	for _, raw := range req.UnpinTokens {
		tok := strings.TrimSpace(raw)
		if !state.IsValidBrewToken(tok) {
			out.Err = fmt.Errorf("invalid formula token %q", raw)
			return out, ui.PhaseFailed
		}
		tokens = append(tokens, tok)
	}
	if base.brew == nil {
		out.Err = errors.New("Homebrew not found")
		return out, ui.PhaseFailed
	}
	if err := lock.acquire(base.store); err != nil {
		out.Err = err
		return out, ui.PhaseFailed
	}

	pump.SetProgress(ui.PhaseInstall, 1, 1, strings.Join(tokens, ", "), "Unpinning "+strings.Join(tokens, ", "))
	args := append([]string{"unpin", "--"}, tokens...)
	env := taskBrewBaseEnv(base.cfg, base.execRunner, nil, ctx)
	r := resolveTaskRunner(base.execRunner)
	res := r.Run(ctx, runner.CmdSpec{
		Name:   base.brew.Bin,
		Args:   args,
		Dir:    neutralDir,
		Env:    env,
		Stdin:  nil,
		OnLine: pump.PushLine,
	})
	if ctx.Err() != nil {
		out.Err = ctx.Err()
		return out, ui.PhaseCancelled
	}
	if res.ExitCode != 0 {
		out.Err = errors.New(firstErrSummary(res.Output, res.ExitCode))
		return out, ui.PhaseFailed
	}
	if base.store != nil {
		_ = base.store.InvalidatePlan()
	}
	out.Unpinned = tokens
	if len(req.StepIDs) > 0 {
		out.RetryStepID = req.StepIDs[0]
	}
	out.Summary = "Unpinned " + strings.Join(tokens, ", ")
	return out, ui.PhaseDone
}

func runTaskRetry(
	ctx context.Context,
	base execActionBase,
	allSteps []*engine.Step,
	theme ui.Theme,
	lock *lockHolder,
	neutralDir string,
	req ui.TaskRequest,
	pump *taskEventPump,
	authCh <-chan ui.AuthResponse,
) (*ui.TaskOutcome, ui.TaskPhase) {
	rres := &ui.RetryExecResult{StepIDs: append([]string(nil), req.StepIDs...)}
	out := &ui.TaskOutcome{Kind: ui.TaskRetry, Retry: rres}

	if !req.DryRun {
		if err := lock.acquire(base.store); err != nil {
			rres.Err = err
			out.Err = err
			return out, ui.PhaseFailed
		}
	}

	sel := make(map[string]bool, len(req.StepIDs))
	for _, id := range req.StepIDs {
		sel[id] = true
	}
	steps := allSteps
	if len(steps) == 0 {
		steps, _ = providers.BuildSteps(ctx, base.cfg, base.execRunner, base.brew)
	}

	if !req.DryRun {
		stepNeedsSudo := false
		for _, st := range steps {
			if sel[st.ID] && st.NeedsSudo {
				stepNeedsSudo = true
				break
			}
		}
		if stepNeedsSudo && base.sudoMgr != nil {
			if err := runUpfrontTaskAuth(ctx, base.sudoMgr, lock, base.store, "Administrator permission required to retry step", pump.EmitImmediate, authCh); err != nil {
				rres.Err = err
				out.Err = err
				if errors.Is(err, context.Canceled) {
					return out, ui.PhaseCancelled
				}
				return out, ui.PhaseFailed
			}
		}
	}

	actionLbl := "Retrying " + strings.Join(req.StepIDs, ", ")
	if req.DryRun {
		actionLbl = "Re-checking " + strings.Join(req.StepIDs, ", ") + " (dry-run)"
	}
	totalSteps := max(1, len(req.StepIDs))
	stepNames := make(map[string]string, len(steps))
	for _, st := range steps {
		stepNames[st.ID] = fallbackStr(st.ShortName, st.ID)
	}
	pump.SetProgress(ui.PhaseFetch, 1, totalSteps, strings.Join(req.StepIDs, ", "), actionLbl)
	pump.PushLine("==> " + actionLbl)

	shared := engine.NewSharedState()
	if base.brew != nil {
		shared.BrewBin = base.brew.Bin
		shared.BrewPrefix = base.brew.Prefix
	}
	events := make(chan engine.Event, 64)
	evDone := make(chan struct{})
	go func() {
		defer close(evDone)
		var netPrint plainNetPrinter
		startedSteps := 0
		doneSteps := 0
		for ev := range events {
			switch ev.Kind {
			case engine.EventStepStart:
				if !sel[ev.StepID] {
					continue
				}
				startedSteps++
				idx := min(startedSteps, totalSteps)
				lbl := fallbackStr(stepNames[ev.StepID], ev.StepID)
				verb := "Retrying "
				if req.DryRun {
					verb = "Re-checking "
				}
				pump.SetProgress(ui.PhaseFetch, idx, totalSteps, lbl, verb+lbl)
			case engine.EventStepDone:
				if !sel[ev.StepID] {
					continue
				}
				doneSteps++
				idx := min(max(doneSteps, startedSteps), totalSteps)
				lbl := fallbackStr(stepNames[ev.StepID], ev.StepID)
				stTxt := "done"
				if ev.Record != nil {
					stTxt = fallbackStr(ev.Record.Summary, string(ev.Record.Status))
				}
				pump.SetProgress(ui.PhaseVerify, idx, totalSteps, lbl, lbl+": "+stTxt)
			case engine.EventStepLog:
				pump.PushLine(ev.LogLine)
			case engine.EventStepActivity:
				if ev.Activity != "" {
					pump.SetProgress(ui.PhaseInstall, 0, 0, "", ev.Activity)
				}
			case engine.EventNetworkState:
				var buf bytes.Buffer
				netPrint.handle(&buf, ev.Network)
				for _, ln := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
					if ln != "" {
						pump.PushLine(ln)
					}
				}
			}
		}
	}()

	var rules *state.RuleSet
	if base.store != nil {
		rules, _ = base.store.LoadRules()
	}
	var (
		sudoMgr        *runner.SudoManager
		keepRollback   bool
		trustTeamID    bool
		networkMaxWait time.Duration
	)
	if req.DryRun {
		networkMaxWait = -1
	} else {
		sudoMgr = base.sudoMgr
		keepRollback = base.cfg != nil && base.cfg.Schedule.RollbackRetentionDays > 0
		trustTeamID = req.TrustTeamID
	}
	if sudoMgr != nil && !sudoMgr.InTUIMode() {
		sudoMgr.SetInTUIAuth(ctx.Done(), failClosedInTUIAuth)
		defer sudoMgr.SetInTUIAuth(nil, nil)
	}
	opts := engine.Options{
		Steps:            steps,
		Selected:         sel,
		Parallel:         false,
		MaxWorkers:       1,
		DryRun:           req.DryRun,
		Verbose:          true,
		KeepRollbackKegs: keepRollback,
		TrustTeamID:      trustTeamID,
		NeutralDir:       neutralDir,
		Store:            base.store,
		Rules:            rules,
		Events:           events,
		Shared:           shared,
		Config:           base.cfg,
		Runner:           base.execRunner,
		Sudo:             sudoMgr,
		RunStart:         time.Now(),
		NetworkMaxWait:   networkMaxWait,
	}
	applyNetworkOptions(&opts, base.execRunner)
	if retryCustomizeOptsHook != nil {
		retryCustomizeOptsHook(&opts)
	}
	rec := engine.Execute(ctx, opts)
	close(events)
	<-evDone

	anyFail := false
	for _, st := range rec.Steps {
		if !sel[st.ID] {
			continue
		}
		if ctx.Err() != nil && isCancelledStepRecord(st) {
			continue
		}
		rres.Records = append(rres.Records, st)
		if st.Status == state.StatusFail {
			anyFail = true
		}
		lbl := fallbackStr(st.ShortName, st.ID)
		sum := ui.SanitizeText(fallbackStr(st.Summary, string(st.Status)), theme.IsASCII())
		pump.PushLine(fmt.Sprintf("%s: %s (%s)", lbl, sum, ui.FormatDur(st.DurationSec)))
	}
	if ctx.Err() != nil {
		rres.Err = ctx.Err()
		out.Err = ctx.Err()
		return out, ui.PhaseCancelled
	}
	if anyFail {
		out.Err = errors.New("step retry completed with errors")
		out.Summary = "Retry finished with errors"
		return out, ui.PhaseFailed
	}
	out.Summary = "Retried " + strings.Join(req.StepIDs, ", ")
	return out, ui.PhaseDone
}

func isCancelledStepRecord(st state.StepRecord) bool {
	if st.Status == state.StatusPending {
		return true
	}
	if st.Status == state.StatusSkip && (st.Summary == "cancelled" || st.Summary == "not selected") {
		return true
	}
	if st.Status == state.StatusFail && strings.HasPrefix(st.Summary, "interrupted") {
		return true
	}
	return false
}

// reconcilePendingPackages removes upgraded/migrated/adopted packages directly from
// pending.json while holding macup.lock so daemon-discovered items stay accurate.
func reconcilePendingPackages(store *state.Store, resolved []ui.CachedUpgradeTarget, now time.Time) {
	if store == nil || len(resolved) == 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	rules, _ := store.LoadRules()

	formulaSet := make(map[string]bool)
	caskSet := make(map[string]bool)
	for _, t := range resolved {
		k := strings.ToLower(strings.TrimSpace(t.Kind))
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		if k == "formula" {
			formulaSet[triage.NormalizeFormulaKey(name)] = true
		} else {
			caskSet[strings.ToLower(name)] = true
			if idx := strings.LastIndex(name, "/"); idx >= 0 && idx+1 < len(name) {
				caskSet[strings.ToLower(name[idx+1:])] = true
			}
		}
	}

	_ = store.UpdatePending(func(pending *state.PendingStatus) *state.PendingStatus {
		if pending == nil || pending.CheckedAt.IsZero() {
			return nil
		}
		return dropResolved(pending, rules, formulaSet, caskSet, now)
	})
}

// dropResolved returns pending without the named packages, or nil when unchanged.
func dropResolved(pending *state.PendingStatus, rules *state.RuleSet, formulaSet, caskSet map[string]bool, now time.Time) *state.PendingStatus {
	proj := triage.FromPending(pending, rules, now)
	before := len(proj.Items)
	proj.Items = slices.DeleteFunc(proj.Items, func(it triage.Item) bool {
		matched := false
		switch it.Kind {
		case triage.KindFormula:
			matched = formulaSet[triage.NormalizeFormulaKey(it.Name)]
		case triage.KindCask:
			low := strings.ToLower(it.Name)
			short := low
			if idx := strings.LastIndex(low, "/"); idx >= 0 && idx+1 < len(low) {
				short = low[idx+1:]
			}
			matched = caskSet[low] || caskSet[short]
		case triage.KindApp:
			// The app is Homebrew's to update from here on.
			matched = it.AltCask != "" && caskSet[strings.ToLower(it.AltCask)]
		}
		if matched && (it.Cached || it.NewVer == "") && proj.PrefetchedCount > 0 {
			proj.PrefetchedCount--
		}
		return matched
	})

	stagedChanged := false
	if len(pending.StagedReady) > 0 && len(caskSet) > 0 {
		var kept []string
		for _, tok := range pending.StagedReady {
			if caskSet[strings.ToLower(tok)] {
				stagedChanged = true
				continue
			}
			kept = append(kept, tok)
		}
		pending.StagedReady = kept
	}

	if len(proj.Items) == before && !stagedChanged {
		return nil
	}

	fresh := proj.ToPendingStatus(triage.PendingOpts{
		Mode:               pending.Mode,
		CheckedAt:          pending.CheckedAt,
		Prev:               pending,
		PreserveAutonomous: true,
	})
	fresh.CheckedAt = pending.CheckedAt
	fresh.SkippedReason = pending.SkippedReason
	fresh.LastGuardAt = pending.LastGuardAt
	fresh.StagedReady = pending.StagedReady
	return fresh
}

func resolveTaskRunner(r runner.Runner) runner.Runner {
	if r == nil {
		return runner.NewExecRunner(nil)
	}
	if er, ok := r.(*runner.ExecRunner); ok && er == nil {
		return runner.NewExecRunner(nil)
	}
	return r
}

func fallbackStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
