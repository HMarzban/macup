package engine

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/harvey/macup/internal/config"
	"github.com/harvey/macup/internal/runner"
	"github.com/harvey/macup/internal/state"
)

// EventKind identifies real-time UI/telemetry events emitted by the DAG engine.
type EventKind int

const (
	EventStepStart EventKind = iota
	EventStepActivity
	EventStepProgress
	EventStepLog
	EventStepDone
	EventRunDone
)

type Progress struct {
	Current int
	Total   int
	Label   string
	Active  []string // currently running sub-items (e.g. concurrent downloads)
}

type Event struct {
	Kind     EventKind
	StepID   string
	Activity string
	LogLine  string
	Progress *Progress
	Record   *state.StepRecord
	Run      *state.RunRecord
}

// SharedState lets earlier DAG nodes publish structured facts (e.g. outdated Homebrew
// casks, already-upgraded packages for deduplication, discovered unmanaged apps)
// to downstream nodes safely.
type SharedState struct {
	mu              sync.RWMutex
	OutdatedCasks   map[string]bool
	OutdatedFormula map[string]bool
	UpgradedBrew    map[string]bool // formulae/casks upgraded in brew-upgrade (dedup supabase/claude)
	DockerUp        bool
	MacOSUpdates    []state.MacOSUpdate
	UnmanagedApps   []state.UnmanagedApp
	BrewPrefix      string
	BrewBin         string
	Extra           map[string]string
}

func NewSharedState() *SharedState {
	return &SharedState{
		OutdatedCasks:   make(map[string]bool),
		OutdatedFormula: make(map[string]bool),
		UpgradedBrew:    make(map[string]bool),
		Extra:           make(map[string]string),
	}
}

func (s *SharedState) SetOutdated(formulae, casks []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OutdatedFormula = make(map[string]bool, len(formulae))
	for _, f := range formulae {
		s.OutdatedFormula[f] = true
	}
	s.OutdatedCasks = make(map[string]bool, len(casks))
	for _, c := range casks {
		s.OutdatedCasks[c] = true
	}
}

func (s *SharedState) HasOutdatedCask(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.OutdatedCasks[name]
}

func (s *SharedState) MarkBrewUpgraded(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.UpgradedBrew[strings.ToLower(name)] = true
}

func (s *SharedState) WasBrewUpgraded(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.UpgradedBrew[strings.ToLower(name)]
}

func (s *SharedState) SetDockerUp(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.DockerUp = v
}

func (s *SharedState) IsDockerUp() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.DockerUp
}

func (s *SharedState) SetExtra(k, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Extra[k] = v
}

func (s *SharedState) GetExtra(k string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Extra[k]
}

func (s *SharedState) SetUnmanagedApps(apps []state.UnmanagedApp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.UnmanagedApps = append([]state.UnmanagedApp(nil), apps...)
}

func (s *SharedState) GetUnmanagedApps() []state.UnmanagedApp {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]state.UnmanagedApp(nil), s.UnmanagedApps...)
}

func (s *SharedState) SetMacOSUpdates(u []state.MacOSUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.MacOSUpdates = append([]state.MacOSUpdate(nil), u...)
}

func (s *SharedState) GetMacOSUpdates() []state.MacOSUpdate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]state.MacOSUpdate(nil), s.MacOSUpdates...)
}

// Step defines one node in the macup update DAG.
type Step struct {
	ID          string
	Name        string
	ShortName   string
	Lane        state.Lane
	DependsOn   []string
	// WaitForCask, if non-empty, makes this step wait on brew-upgrade ONLY when
	// that cask is actually outdated (otherwise it runs right after brew-update!).
	WaitForCask string
	NeedsSudo   bool
	// AutoDiscovered marks optional ecosystems that only appear when detected on the machine.
	AutoDiscovered bool
	Detect         func(ctx context.Context, r runner.Runner, cfg *config.Config) bool
	Run            func(ctx context.Context, sc *StepContext)
}

// StepContext is passed to a step implementation to record structured outputs and run commands.
type StepContext struct {
	Config  *config.Config
	Runner  runner.Runner
	Sudo    *runner.SudoManager
	Shared  *SharedState
	DryRun  bool
	Verbose bool

	mu       sync.Mutex
	rec      *state.StepRecord
	emit     func(Event)
	logWrite func(stepID, line string)
}

func (sc *StepContext) Log(line string) {
	sc.mu.Lock()
	sc.rec.LogLines = append(sc.rec.LogLines, line)
	if len(sc.rec.LogLines) > 500 {
		sc.rec.LogLines = sc.rec.LogLines[len(sc.rec.LogLines)-500:]
	}
	sc.mu.Unlock()
	if sc.logWrite != nil {
		sc.logWrite(sc.rec.ID, line)
	}
	if sc.emit != nil {
		sc.emit(Event{Kind: EventStepLog, StepID: sc.rec.ID, LogLine: line})
	}
}

func (sc *StepContext) Logf(format string, args ...any) {
	sc.Log(fmt.Sprintf(format, args...))
}

func (sc *StepContext) SetActivity(text string) {
	if sc.emit != nil {
		sc.emit(Event{Kind: EventStepActivity, StepID: sc.rec.ID, Activity: text})
	}
}

func (sc *StepContext) SetProgress(p Progress) {
	if sc.emit != nil {
		cp := p
		sc.emit(Event{Kind: EventStepProgress, StepID: sc.rec.ID, Progress: &cp})
	}
}

func (sc *StepContext) bump(st state.Status) {
	if st.Rank() > sc.rec.Status.Rank() {
		sc.rec.Status = st
	}
}

func (sc *StepContext) OK(msg string) {
	sc.mu.Lock()
	sc.bump(state.StatusOK)
	sc.mu.Unlock()
	sc.Log("   ok: " + msg)
}

func (sc *StepContext) Note(msg string) {
	sc.mu.Lock()
	sc.rec.Notes = append(sc.rec.Notes, msg)
	sc.mu.Unlock()
	sc.Log("   note: " + msg)
}

func (sc *StepContext) Warn(msg string) {
	sc.mu.Lock()
	sc.bump(state.StatusWarn)
	sc.rec.Problems = append(sc.rec.Problems, state.Problem{
		Severity: state.StatusWarn,
		StepID:   sc.rec.ID,
		StepName: sc.rec.ShortName,
		Message:  msg,
	})
	sc.mu.Unlock()
	sc.Log("   WARN: " + msg)
}

func (sc *StepContext) Fail(msg string) {
	sc.mu.Lock()
	sc.bump(state.StatusFail)
	sc.rec.Problems = append(sc.rec.Problems, state.Problem{
		Severity: state.StatusFail,
		StepID:   sc.rec.ID,
		StepName: sc.rec.ShortName,
		Message:  msg,
	})
	sc.mu.Unlock()
	sc.Log("   FAIL: " + msg)
}

func (sc *StepContext) AddChange(ch state.Change) {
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
	sc.Log("   changed: " + ch.Group + ": " + ch.Display)
}

func (sc *StepContext) AddCurrent(name, version string) {
	sc.mu.Lock()
	sc.rec.Current = append(sc.rec.Current, state.CurrentItem{Name: name, Version: version})
	sc.mu.Unlock()
}

func (sc *StepContext) AddDetail(text string) {
	sc.mu.Lock()
	sc.rec.Details = append(sc.rec.Details, text)
	sc.mu.Unlock()
}

func (sc *StepContext) AddFix(hint string) {
	if strings.TrimSpace(hint) == "" {
		return
	}
	sc.mu.Lock()
	for _, existing := range sc.rec.FixHints {
		if existing == hint {
			sc.mu.Unlock()
			return
		}
	}
	sc.rec.FixHints = append(sc.rec.FixHints, hint)
	sc.mu.Unlock()
}

func (sc *StepContext) AddHealth(key, val string) {
	sc.mu.Lock()
	sc.rec.Health = append(sc.rec.Health, state.HealthEntry{Key: key, Value: val})
	sc.mu.Unlock()
}

func (sc *StepContext) AddMacOSUpdate(u state.MacOSUpdate) {
	sc.mu.Lock()
	sc.rec.MacOSUpdates = append(sc.rec.MacOSUpdates, u)
	sc.mu.Unlock()
}

func (sc *StepContext) AddSparkleUpdate(u state.SparkleUpdate) {
	sc.mu.Lock()
	sc.rec.SparkleUpdates = append(sc.rec.SparkleUpdates, u)
	sc.mu.Unlock()
}

func (sc *StepContext) SetHeadline(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	sc.mu.Lock()
	sc.rec.Summary = text
	sc.mu.Unlock()
}

// RunCmd executes a command while streaming its lines to the step log and live activity.
func (sc *StepContext) RunCmd(ctx context.Context, spec runner.CmdSpec) runner.Result {
	origOnLine := spec.OnLine
	spec.OnLine = func(line string) {
		sc.Log(line)
		if clean := runner.CleanActivityLine(line); clean != "" {
			sc.SetActivity(clean)
		}
		if origOnLine != nil {
			origOnLine(line)
		}
	}
	return sc.Runner.Run(ctx, spec)
}

// Options configures a DAG execution run.
type Options struct {
	Steps      []*Step
	Selected   map[string]bool
	Estimates  map[string]int
	Parallel   bool
	MaxWorkers int
	DryRun     bool
	Verbose    bool
	LogWriter  io.Writer
	Events     chan<- Event
	Shared     *SharedState
	Config     *config.Config
	Runner     runner.Runner
	Sudo       *runner.SudoManager
	RunStart   time.Time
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
		if !sel {
			r.Status = state.StatusSkip
			r.Summary = "not selected"
		}
		records[i] = r
		recByID[st.ID] = r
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
			// Never block step execution if consumer is slow; critical lifecycle events wait.
			if ev.Kind == EventStepStart || ev.Kind == EventStepDone || ev.Kind == EventRunDone {
				opts.Events <- ev
			}
		}
	}

	var (
		mu          sync.Mutex
		doneSet     = make(map[string]bool)
		startedSet  = make(map[string]bool)
		running     = 0
		interrupted []string
		cond        = sync.NewCond(&mu)
	)

	// Mark unselected steps as already done so downstream selected steps aren't deadlocked.
	for _, r := range records {
		if r.Status == state.StatusSkip {
			doneSet[r.ID] = true
		}
	}

	depsSatisfied := func(st *Step) bool {
		for _, dep := range st.DependsOn {
			if _, exists := stepByID[dep]; exists && !doneSet[dep] {
				return false
			}
		}
		// Smart dynamic dependency: if step cares about a specific cask (e.g. orbstack, raycast),
		// wait for brew-update first; only wait for brew-upgrade if that cask is actually outdated!
		if st.WaitForCask != "" {
			if _, hasUpd := stepByID["brew-update"]; hasUpd && !doneSet["brew-update"] {
				return false
			}
			if _, hasUpg := stepByID["brew-upgrade"]; hasUpg && opts.Shared.HasOutdatedCask(st.WaitForCask) && !doneSet["brew-upgrade"] {
				return false
			}
		}
		return true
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
		// Launch as many ready steps as maxW allows (when not cancelled).
		launched := false
		if ctx.Err() == nil {
			for _, st := range opts.Steps {
				if running >= maxW {
					break
				}
				if doneSet[st.ID] || startedSet[st.ID] {
					continue
				}
				if !depsSatisfied(st) {
					continue
				}
				startedSet[st.ID] = true
				running++
				launched = true

				step := st
				rec := recByID[step.ID]
				wg.Add(1)
				go func() {
					defer wg.Done()
					runStep(ctx, step, rec, opts, emit, writeLog)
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
		if allDone || (ctx.Err() != nil && running == 0) || (!launched && running == 0) {
			mu.Unlock()
			break
		}
		cond.Wait()
		mu.Unlock()
	}

	close(cancelDone)
	wg.Wait()

	// Build final RunRecord cleanly in step order.
	end := time.Now()
	runRec := &state.RunRecord{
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

	emit(Event{Kind: EventRunDone, Run: runRec})
	return runRec
}

func runStep(ctx context.Context, st *Step, rec *state.StepRecord, opts Options, emit func(Event), writeLog func(string, string)) {
	start := time.Now()
	rec.Status = state.StatusRunning
	rec.StartedAt = start
	rec.StartOffsetSec = int(start.Sub(opts.RunStart).Seconds())
	if rec.StartOffsetSec < 0 {
		rec.StartOffsetSec = 0
	}
	writeLog(st.ID, fmt.Sprintf("==> [%02d] %s", rec.Index, st.Name))
	emit(Event{Kind: EventStepStart, StepID: st.ID})

	sc := &StepContext{
		Config:   opts.Config,
		Runner:   opts.Runner,
		Sudo:     opts.Sudo,
		Shared:   opts.Shared,
		DryRun:   opts.DryRun,
		Verbose:  opts.Verbose,
		rec:      rec,
		emit:     emit,
		logWrite: writeLog,
	}

	// Execute step with panic recovery so one bad provider can never crash the engine.
	func() {
		defer func() {
			if pv := recover(); pv != nil {
				sc.Fail(fmt.Sprintf("internal error: %v", pv))
				sc.SetHeadline("internal error")
			}
		}()
		st.Run(ctx, sc)
	}()

	end := time.Now()
	rec.FinishedAt = end
	rec.DurationSec = int(end.Sub(start).Seconds())

	if ctx.Err() != nil {
		rec.Status = state.StatusFail
		rec.Summary = "interrupted"
		rec.Problems = append(rec.Problems, state.Problem{
			Severity: state.StatusFail,
			StepID:   st.ID,
			StepName: st.ShortName,
			Message:  "interrupted",
		})
	} else if rec.Status == state.StatusRunning {
		// Step recorded neither ok/warn/fail -> treat as skip if only notes, else ok.
		if len(rec.Notes) > 0 && len(rec.Changes) == 0 {
			rec.Status = state.StatusSkip
		} else {
			rec.Status = state.StatusOK
		}
	}

	// Fallback summary if step didn't explicitly set a non-empty headline.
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
