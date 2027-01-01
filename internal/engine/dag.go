package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const defaultSafeModeStepTimeout = 15 * time.Minute

// EventKind identifies real-time UI/telemetry events emitted by the DAG engine.
type EventKind int

const (
	EventStepStart EventKind = iota
	EventStepActivity
	EventStepProgress
	EventStepLog
	EventStepDone
	EventRunDone
	EventNetworkState
)

type Progress struct {
	Current  int
	Total    int
	Retrying int
	Label    string
	Active   []string // currently running sub-items (e.g. concurrent downloads)
}

type Event struct {
	Kind         EventKind
	StepID       string
	Activity     string
	LogLine      string
	Progress     *Progress
	Record       *state.StepRecord
	Run          *state.RunRecord
	Network      *NetworkState
	NetWaiting   bool
	RetryAttempt int
	RetryMax     int
	RetryWaitSec int
	RetryCause   string
}

// Step defines one node in the macup update DAG.
type Step struct {
	ID        string
	Name      string
	ShortName string
	Lane      state.Lane
	DependsOn []string
	// HardDependsOn acts like DependsOn, except if any listed dependency ends in StatusFail
	// this step is skipped cleanly instead of cascading redundant failures.
	HardDependsOn []string
	// WaitForCask, if non-empty, makes this step wait on brew-upgrade ONLY when
	// that cask is actually outdated (otherwise it runs right after brew-update!).
	WaitForCask string
	// WaitForFormulae, if non-empty, makes this step wait on brew-update and wait on
	// brew-upgrade whenever any matching formula (or core shared Brew library) is outdated.
	WaitForFormulae []string
	// WaitForAnyOutdatedCask makes this step wait on brew-update and wait on brew-upgrade
	// whenever any Homebrew cask is outdated.
	WaitForAnyOutdatedCask bool
	// PreserveCWD opts this step out of Options.NeutralDir so subprocesses inherit the caller's CWD.
	PreserveCWD bool
	// Timeout optionally bounds this step's wall-clock execution duration.
	// When <= 0, Options.StepTimeout (or the SafeMode default ceiling) applies.
	Timeout time.Duration
	// SafeBudget raises the SafeMode ceiling to fit the work earlier steps found.
	SafeBudget func(*SharedState) time.Duration
	NeedsSudo  bool
	// SudoOnDemand marks a NeedsSudo step that asks for admin access itself once it
	// knows it has sudo work, so the run does not prompt before it starts.
	SudoOnDemand bool
	// LocalOnly marks steps that operate strictly offline/locally (e.g. housekeeping,
	// snapshots, final health check) so offline pre-flight checks do not block them.
	LocalOnly bool
	// Autonomy governs background daemon eligibility; zero-value fails closed (AutonomyInteractiveOnly).
	Autonomy Autonomy
	// AutoDiscovered marks optional ecosystems that only appear when detected on the machine.
	AutoDiscovered bool
	Detect         func(ctx context.Context, r runner.Runner, cfg *config.Config) bool
	Run            func(ctx context.Context, sc *StepContext)
}

func (st *Step) hasBrewWait() bool {
	return st != nil && (st.WaitForCask != "" || len(st.WaitForFormulae) > 0 || st.WaitForAnyOutdatedCask)
}

func (st *Step) forEachStaticDep(includeBrewUpgrade bool, fn func(string)) {
	if st == nil {
		return
	}
	for _, dep := range st.DependsOn {
		fn(dep)
	}
	for _, dep := range st.HardDependsOn {
		fn(dep)
	}
	if st.hasBrewWait() {
		fn("brew-update")
		if includeBrewUpgrade {
			fn("brew-upgrade")
		}
	}
}

func (st *Step) needsBrewUpgradeWait(sh *SharedState) bool {
	if !st.hasBrewWait() {
		return false
	}
	if !sh.OutdatedPublished() {
		return true
	}
	if st.WaitForCask != "" && sh.HasOutdatedCask(st.WaitForCask) {
		return true
	}
	if st.WaitForAnyOutdatedCask && sh.HasAnyOutdatedCask() {
		return true
	}
	if len(st.WaitForFormulae) > 0 && sh.HasOutdatedFormulaMatch(st.WaitForFormulae, true) {
		return true
	}
	return false
}

// Options configures a DAG execution run.
type Options struct {
	Steps         []*Step
	Selected      map[string]bool
	Estimates     map[string]int
	Parallel      bool
	MaxWorkers    int
	DryRun        bool
	ReadOnlyCache bool // true on `check --exit-code`: never mutate disk caches (SOFA, feeds)
	Verbose       bool
	SafeMode      bool
	MinAutonomy   Autonomy // enforced when SafeMode == true (defaults to AutonomySafe)
	// StepTimeout optionally sets a default per-step wall-clock budget when Step.Timeout <= 0.
	// In SafeMode, a 15m ceiling applies if both Step.Timeout and StepTimeout are <= 0.
	StepTimeout        time.Duration
	KeepRollbackKegs   bool
	IncludeSnoozed     bool
	NeutralDir         string
	LogWriter          io.Writer
	Events             chan<- Event
	Shared             *SharedState
	Store              *state.Store
	Plan               *state.PrefetchPlan
	Rules              *state.RuleSet
	DaemonState        *state.DaemonState
	TrustTeamID        bool
	CheckPolicy        PolicyCheckFunc
	Config             *config.Config
	Runner             runner.Runner
	Feeds              *runner.FeedClient // optional; lazy-created & closed by Execute honoring ReadOnlyCache
	Sudo               *runner.SudoManager
	RunStart           time.Time
	NetworkGate        *NetworkGate
	CheckRoute         RouteProbeFunc
	CheckCaptive       CaptiveProbeFunc
	OnNetworkRecovered func()
	NetworkMaxWait     time.Duration
	adminSteps         int // selected steps that need sudo, set by Execute
}

// Execute runs the selected steps according to their DAG dependencies,
// maximizing safe parallelism and preserving all finished + interrupted records on cancel.
func Execute(ctx context.Context, opts Options) *state.RunRecord {
	if opts.RunStart.IsZero() {
		opts.RunStart = time.Now()
	}
	if opts.Shared == nil {
		opts.Shared = NewSharedState()
	}
	maxW := opts.MaxWorkers
	if !opts.Parallel || maxW < 1 {
		maxW = 1
	}
	if opts.SafeMode && maxW > 3 {
		maxW = 3
	}
	reqAutonomy := opts.MinAutonomy
	if opts.SafeMode && reqAutonomy == AutonomyInteractiveOnly {
		reqAutonomy = AutonomySafe
	}
	enforceAutonomy := opts.SafeMode || reqAutonomy > AutonomyInteractiveOnly

	// Deduplicate step IDs defensively so duplicate IDs can never race or stall termination.
	uniqueSteps := make([]*Step, 0, len(opts.Steps))
	seenStep := make(map[string]bool, len(opts.Steps))
	for _, st := range opts.Steps {
		if st == nil || st.ID == "" || seenStep[st.ID] {
			continue
		}
		seenStep[st.ID] = true
		uniqueSteps = append(uniqueSteps, st)
	}
	opts.Steps = uniqueSteps

	stepByID := make(map[string]*Step, len(opts.Steps))
	recByID := make(map[string]*state.StepRecord, len(opts.Steps))
	records := make([]*state.StepRecord, len(opts.Steps))

	selectedCount := 0
	for i, st := range opts.Steps {
		stepByID[st.ID] = st
		sel := opts.Selected == nil || opts.Selected[st.ID]
		if sel {
			selectedCount++
		}
		r := &state.StepRecord{
			Index:     i + 1,
			ID:        st.ID,
			Name:      st.Name,
			ShortName: st.ShortName,
			Lane:      st.Lane,
			Status:    state.StatusPending,
			EstSec:    opts.Estimates[st.ID],
		}
		effAutonomy := st.Autonomy
		if effAutonomy > AutonomySafe {
			effAutonomy = AutonomyInteractiveOnly
		}
		if !sel {
			r.Status = state.StatusSkip
			r.Summary = "not selected"
		} else if enforceAutonomy {
			switch {
			case effAutonomy < reqAutonomy:
				r.Status = state.StatusSkip
				switch {
				case effAutonomy == AutonomyIdleOnly:
					r.Summary = "skipped (safe-apply: idle-only)"
				case st.NeedsSudo:
					r.Summary = "skipped (safe-apply: requires sudo)"
				default:
					r.Summary = "skipped (safe-apply: interactive-only)"
				}
			case opts.SafeMode && st.NeedsSudo && st.ID != "brew-upgrade":
				r.Status = state.StatusSkip
				r.Summary = "skipped (safe-apply: requires sudo)"
			}
		}
		records[i] = r
		recByID[st.ID] = r
		if st.NeedsSudo && r.Status == state.StatusPending {
			opts.adminSteps++
		}
	}

	var logMu sync.Mutex
	writeLog := func(stepID, line string) {
		if opts.LogWriter == nil {
			return
		}
		logMu.Lock()
		_, _ = fmt.Fprintf(opts.LogWriter, "[%s] %s\n", stepID, line)
		logMu.Unlock()
	}

	emit := func(ev Event) {
		if opts.Events == nil {
			return
		}
		select {
		case opts.Events <- ev:
		default:
			// Never block step execution if consumer is slow; critical lifecycle & network
			// state transitions (Online/Offline/Captive) wait instead of dropping.
			if isCriticalEvent(ev) {
				opts.Events <- ev
			}
		}
	}

	feeds := opts.Feeds
	if feeds == nil {
		stateDir := ""
		if opts.Store != nil && strings.TrimSpace(opts.Store.StateDir) != "" {
			stateDir = opts.Store.StateDir
		} else if opts.Config != nil && strings.TrimSpace(opts.Config.StateDir) != "" {
			stateDir = opts.Config.StateDir
		}
		feeds = runner.NewFeedClient(runner.FeedClientOptions{
			StateDir:  stateDir,
			ReadOnly:  opts.ReadOnlyCache,
			UserAgent: "macup/" + config.Version,
		})
		defer feeds.CloseIdleConnections()
	}
	opts.Feeds = feeds

	onRecovered := opts.OnNetworkRecovered
	if feeds != nil {
		prev := onRecovered
		onRecovered = func() {
			feeds.CloseIdleConnections()
			if prev != nil {
				prev()
			}
		}
	}

	gate := opts.NetworkGate
	ownsGate := false
	if gate == nil && opts.Runner != nil && (opts.Config == nil || opts.Config.AutoRetryTransient) {
		probe := opts.CheckRoute
		if probe == nil {
			r := opts.Runner
			probe = func(pctx context.Context) (bool, string) { return runner.CheckNetworkRoute(pctx, r) }
		}
		maxWait := opts.NetworkMaxWait
		if maxWait < 0 || opts.DryRun {
			maxWait = 0
		} else if maxWait == 0 {
			maxWait = 45 * time.Second
			if opts.SafeMode {
				maxWait = 15 * time.Second
			}
		}
		gate = NewNetworkGate(ctx, NetworkGateConfig{
			Probe:        probe,
			CheckCaptive: opts.CheckCaptive,
			OnRecovered:  onRecovered,
			MaxWait:      maxWait,
			OnStateChange: func(ns NetworkState) {
				cp := ns
				emit(Event{Kind: EventNetworkState, Network: &cp})
			},
		})
		ownsGate = true
		defer gate.Close()
	}
	opts.NetworkGate = gate

	var (
		mu          sync.Mutex
		doneSet     = make(map[string]bool)
		startedSet  = make(map[string]bool)
		running     = 0
		interrupted []string
		cond        = sync.NewCond(&mu)
	)

	// Unselected and autonomy-skipped steps never run, but they still hold their place
	// in the graph (see passSkipped). b-levels are computed strictly over active steps so
	// skipped interactive-only children never inflate parent priorities in SafeMode.
	activeSet := make(map[string]bool, len(opts.Steps))
	allSet := make(map[string]bool, len(opts.Steps))
	for _, r := range records {
		allSet[r.ID] = true
		if r.Status != state.StatusSkip {
			activeSet[r.ID] = true
		}
	}
	bLevels := ComputeBLevels(opts.Steps, activeSet, opts.Estimates)

	// Fail cyclic steps up front so healthy steps still run. A loop that passes through
	// a skipped step is still a loop.
	if cycleSteps := detectCycleSteps(opts.Steps, allSet); len(cycleSteps) > 0 {
		for _, st := range opts.Steps {
			if !cycleSteps[st.ID] {
				continue
			}
			rec := recByID[st.ID]
			doneSet[st.ID] = true
			if !activeSet[st.ID] {
				continue
			}
			failStepRecord(rec, st, "dependency cycle detected")
			writeLog(st.ID, fmt.Sprintf(" %s [%02d] %s (0s): %s", rec.Status, rec.Index, st.ShortName, rec.Summary))
			cp := *rec
			emit(Event{Kind: EventStepDone, StepID: st.ID, Record: &cp})
		}
	}

	depsSatisfied := func(st *Step) bool {
		satisfied := true
		st.forEachStaticDep(false, func(dep string) {
			if satisfied && stepByID[dep] != nil && !doneSet[dep] {
				satisfied = false
			}
		})
		if !satisfied {
			return false
		}
		return !st.hasBrewWait() || stepByID["brew-upgrade"] == nil || doneSet["brew-upgrade"] || !st.needsBrewUpgradeWait(opts.Shared)
	}

	// passSkipped completes each skipped step once its own dependencies are done, so a
	// skip never releases the steps behind it early.
	passSkipped := func() {
		for changed := true; changed; {
			changed = false
			for _, st := range opts.Steps {
				if !doneSet[st.ID] && !activeSet[st.ID] && depsSatisfied(st) {
					doneSet[st.ID] = true
					changed = true
				}
			}
		}
	}

	failedHardDep := func(st *Step) string {
		for _, dep := range st.HardDependsOn {
			if rec, ok := recByID[dep]; ok && rec.Status == state.StatusFail {
				return dep
			}
		}
		return ""
	}

	// Cancel watcher wakes the scheduler loop immediately on Ctrl+C.
	cancelDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			mu.Lock()
			cond.Broadcast()
			mu.Unlock()
		case <-cancelDone:
		}
	}()

	var wg sync.WaitGroup
	for {
		mu.Lock()
		// True b-level critical-path scheduling: prioritize steps unlocking the longest
		// remaining dependency chain so bottleneck chains (e.g. brew-update -> brew-upgrade) start first.
		launched := false
		var pendingEvents []Event
		if ctx.Err() == nil {
			passSkipped()
			var ready []*Step
			for _, st := range opts.Steps {
				if doneSet[st.ID] || startedSet[st.ID] {
					continue
				}
				if !depsSatisfied(st) {
					continue
				}
				if dep := failedHardDep(st); dep != "" {
					rec := recByID[st.ID]
					rec.Status = state.StatusSkip
					rec.Summary = fmt.Sprintf("skipped (%s failed)", dep)
					doneSet[st.ID] = true
					launched = true
					cp := *rec
					pendingEvents = append(pendingEvents, Event{Kind: EventStepDone, StepID: st.ID, Record: &cp})
					continue
				}
				ready = append(ready, st)
			}
			sort.SliceStable(ready, func(i, j int) bool {
				idI, idJ := ready[i].ID, ready[j].ID
				if bLevels[idI] != bLevels[idJ] {
					return bLevels[idI] > bLevels[idJ]
				}
				if opts.Estimates[idI] != opts.Estimates[idJ] {
					return opts.Estimates[idI] > opts.Estimates[idJ]
				}
				return recByID[idI].Index < recByID[idJ].Index
			})
			for _, st := range ready {
				if running >= maxW {
					break
				}
				startedSet[st.ID] = true
				running++
				launched = true

				step := st
				rec := recByID[step.ID]
				wg.Add(1)
				go func() {
					defer wg.Done()
					runStep(ctx, step, rec, opts, reqAutonomy, emit, writeLog)
					mu.Lock()
					if ctx.Err() != nil && rec.Status == state.StatusFail && strings.HasPrefix(rec.Summary, "interrupted") {
						interrupted = append(interrupted, step.ShortName)
					}
					doneSet[step.ID] = true
					running--
					cond.Broadcast()
					mu.Unlock()
				}()
			}
		}

		// Termination condition: all steps done, OR cancelled and all running goroutines finished,
		// OR deadlock safety (nothing running and nothing launchable).
		allDone := len(doneSet) == len(opts.Steps)
		done := allDone || (ctx.Err() != nil && running == 0) || (!launched && running == 0)
		if len(pendingEvents) > 0 {
			mu.Unlock()
			for _, ev := range pendingEvents {
				emit(ev)
			}
			if done {
				break
			}
			continue
		}
		if done {
			mu.Unlock()
			break
		}
		cond.Wait()
		mu.Unlock()
	}

	close(cancelDone)
	wg.Wait()
	if ownsGate {
		gate.Close()
	}
	if gate != nil && gate.HadOutage() {
		opts.Shared.SetNetworkAborted(gate.CaptivePortal())
	}

	// Build final RunRecord cleanly in step order.
	end := time.Now()
	runRec := &state.RunRecord{
		SecurityChecksEnabled: opts.Config.SecurityChecksEnabled(),

		Version:       config.Version,
		Start:         opts.RunStart,
		End:           end,
		DurationSec:   int(end.Sub(opts.RunStart).Seconds()),
		Parallel:      opts.Parallel && maxW > 1,
		DryRun:        opts.DryRun,
		TotalSteps:    len(opts.Steps),
		SelectedSteps: selectedCount,
		InterruptedIn: interrupted,
		Steps:         make([]state.StepRecord, 0, len(records)),
		Warnings:      []string{},
		Failures:      []string{},
	}

	for _, r := range records {
		if r.Status == state.StatusPending {
			r.Status = state.StatusSkip
			if ctx.Err() != nil {
				r.Summary = "cancelled"
			}
		}
		for _, p := range r.Problems {
			if p.Severity == state.StatusFail {
				runRec.Failures = append(runRec.Failures, p.Message)
			} else if p.Severity == state.StatusWarn {
				runRec.Warnings = append(runRec.Warnings, p.Message)
			}
		}
		runRec.TotalChanges += len(r.Changes)
		runRec.Steps = append(runRec.Steps, *r)
	}

	if !opts.DryRun {
		runRec.PromoteFailedOperations()
	}
	switch {
	case ctx.Err() != nil:
		runRec.Result = "interrupted"
	case len(runRec.Failures) > 0:
		runRec.Result = "failed"
	case len(runRec.Warnings) > 0:
		runRec.Result = "warnings"
	default:
		runRec.Result = "ok"
	}

	if opts.SafeMode {
		auto := &state.AutonomousSummary{
			RolledBack: opts.Shared.GetRolledBack(),
		}
		for _, st := range runRec.Steps {
			for _, ch := range st.Changes {
				if ch.AutoApplied {
					auto.AutoApplied = append(auto.AutoApplied, ch)
				}
			}
			for _, dc := range st.DeferredCasks {
				auto.DeferredCount++
				if dc.EffectiveKind() == "cask" && dc.SafeAutoApply && dc.Cached {
					auto.StagedCount++
				}
			}
		}
		runRec.Autonomous = auto
	}

	emit(Event{Kind: EventRunDone, Run: runRec})
	return runRec
}

func runStep(ctx context.Context, st *Step, rec *state.StepRecord, opts Options, reqAutonomy Autonomy, emit func(Event), writeLog func(string, string)) {
	start := time.Now()
	rec.Status = state.StatusRunning
	rec.StartedAt = start
	rec.StartOffsetSec = max(int(start.Sub(opts.RunStart).Seconds()), 0)
	writeLog(st.ID, fmt.Sprintf("==> [%02d] %s", rec.Index, st.Name))
	emit(Event{Kind: EventStepStart, StepID: st.ID})

	sc := &StepContext{
		Config:           opts.Config,
		Runner:           opts.Runner,
		Feeds:            opts.Feeds,
		Sudo:             opts.Sudo,
		Shared:           opts.Shared,
		Store:            opts.Store,
		Plan:             opts.Plan,
		Rules:            opts.Rules,
		DaemonState:      opts.DaemonState,
		TrustTeamID:      opts.TrustTeamID,
		CheckPolicy:      opts.CheckPolicy,
		DryRun:           opts.DryRun,
		ReadOnlyCache:    opts.ReadOnlyCache,
		Verbose:          opts.Verbose,
		SafeMode:         opts.SafeMode,
		MinAutonomy:      reqAutonomy,
		KeepRollbackKegs: opts.KeepRollbackKegs,
		IncludeSnoozed:   opts.IncludeSnoozed,
		NeutralDir:       opts.NeutralDir,
		PreserveCWD:      st.PreserveCWD,
		NetworkGate:      opts.NetworkGate,
		OtherAdminSteps:  opts.adminSteps > 1 || (opts.adminSteps == 1 && !st.NeedsSudo),
		rec:              rec,
		emit:             emit,
		logWrite:         writeLog,
	}

	stepBudget := st.Timeout
	if stepBudget <= 0 {
		stepBudget = opts.StepTimeout
	}
	if stepBudget <= 0 && opts.SafeMode {
		stepBudget = defaultSafeModeStepTimeout
		if st.SafeBudget != nil {
			stepBudget = max(stepBudget, st.SafeBudget(sc.Shared))
		}
	}
	stepCtx := ctx
	if stepBudget > 0 {
		var stepCancel context.CancelFunc
		stepCtx, stepCancel = context.WithTimeout(ctx, stepBudget)
		defer stepCancel()
	}

	// Execute step with panic recovery so one bad provider can never crash the engine.
	func() {
		defer func() {
			if pv := recover(); pv != nil {
				sc.Fail(fmt.Sprintf("internal error: %v", pv))
				sc.SetHeadline("internal error")
			}
		}()
		st.Run(stepCtx, sc)
	}()

	stepErr := stepCtx.Err()
	end := time.Now()
	rec.FinishedAt = end
	rec.DurationSec = int(end.Sub(start).Seconds())

	if ctx.Err() != nil {
		failStepRecord(rec, st, "interrupted")
	} else if stepBudget > 0 && errors.Is(stepErr, context.DeadlineExceeded) {
		failStepRecord(rec, st, fmt.Sprintf("timed out after %s", formatStepTimeout(stepBudget)))
	} else if rec.Status == state.StatusRunning {
		if rec.NotChecked || (len(rec.Notes) > 0 && len(rec.Changes) == 0) {
			rec.Status = state.StatusSkip
		} else {
			rec.Status = state.StatusOK
		}
	}
	finishNotChecked(rec)

	if rec.Summary == "" {
		switch {
		case len(rec.Problems) > 0:
			rec.Summary = rec.Problems[0].Message
		case len(rec.Notes) > 0:
			rec.Summary = rec.Notes[0]
		case rec.Status == state.StatusOK:
			rec.Summary = "up to date"
		case rec.Status == state.StatusSkip:
			rec.Summary = "skipped"
		}
	}

	writeLog(st.ID, fmt.Sprintf(" %s [%02d] %s (%ds): %s", rec.Status, rec.Index, st.ShortName, rec.DurationSec, rec.Summary))
	cp := *rec
	emit(Event{Kind: EventStepDone, StepID: st.ID, Record: &cp})
}

func failStepRecord(rec *state.StepRecord, st *Step, msg string) {
	rec.Status = state.StatusFail
	rec.Summary = msg
	rec.Problems = append(rec.Problems, state.Problem{
		Severity: state.StatusFail,
		StepID:   st.ID,
		StepName: st.ShortName,
		Message:  msg,
	})
}

func isCriticalEvent(ev Event) bool {
	switch ev.Kind {
	case EventStepStart, EventStepDone, EventRunDone:
		return true
	case EventNetworkState:
		return ev.Network != nil && ev.Network.Status != NetworkReconnecting
	default:
		return false
	}
}

func formatStepTimeout(d time.Duration) string {
	if d < time.Second {
		return d.String()
	}
	return d.Round(time.Second).String()
}

// detectCycleSteps returns every active step participating in a dependency cycle
// (including self-loops and implicit WaitFor* brew-update/brew-upgrade edges) via Tarjan SCC.
func detectCycleSteps(steps []*Step, active map[string]bool) map[string]bool {
	adj := make(map[string][]string, len(active))
	for _, st := range steps {
		if st == nil || !active[st.ID] {
			continue
		}
		st.forEachStaticDep(true, func(dep string) {
			if active[dep] {
				adj[st.ID] = append(adj[st.ID], dep)
			}
		})
	}

	const (
		colorWhite uint8 = iota
		colorGray
		colorBlack
	)
	color := make(map[string]uint8, len(active))
	disc := make(map[string]int, len(active))
	low := make(map[string]int, len(active))
	var stack []string
	inCycle := make(map[string]bool)
	timer := 0

	var dfs func(u string)
	dfs = func(u string) {
		timer++
		disc[u], low[u], color[u] = timer, timer, colorGray
		stack = append(stack, u)

		for _, v := range adj[u] {
			if v == u {
				inCycle[u] = true
				continue
			}
			switch color[v] {
			case colorWhite:
				dfs(v)
				low[u] = min(low[u], low[v])
			case colorGray:
				low[u] = min(low[u], disc[v])
			}
		}

		if low[u] == disc[u] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				color[w] = colorBlack
				comp = append(comp, w)
				if w == u {
					break
				}
			}
			if len(comp) > 1 {
				for _, w := range comp {
					inCycle[w] = true
				}
			}
		}
	}

	for _, st := range steps {
		if st != nil && active[st.ID] && color[st.ID] == colorWhite {
			dfs(st.ID)
		}
	}
	return inCycle
}

// finishNotChecked labels a step that asked its tool nothing.
func finishNotChecked(rec *state.StepRecord) {
	rec.NotChecked = rec.NotChecked && rec.Status == state.StatusSkip
	if !rec.NotChecked {
		return
	}
	detail := strings.TrimSuffix(rec.Summary, " (dry-run)")
	rec.Summary = "not checked"
	if detail != "" {
		rec.Summary += " · " + detail
	}
}
