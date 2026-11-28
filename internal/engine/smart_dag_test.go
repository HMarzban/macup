package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

type stubRunner struct {
	mu    sync.Mutex
	calls int
	fn    func(call int, spec runner.CmdSpec) runner.Result
}

func (s *stubRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	s.mu.Lock()
	s.calls++
	c := s.calls
	s.mu.Unlock()
	if s.fn != nil {
		return s.fn(c, spec)
	}
	return runner.Result{ExitCode: 0}
}

func (s *stubRunner) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (s *stubRunner) BaseEnv() []string                    { return nil }

func TestCriticalPathFirstOrdering(t *testing.T) {
	var order []string
	var mu sync.Mutex
	mkStep := func(id string) *Step {
		return &Step{
			ID:        id,
			Name:      id,
			ShortName: id,
			Lane:      state.LaneToolchains,
			Run: func(_ context.Context, sc *StepContext) {
				mu.Lock()
				order = append(order, id)
				mu.Unlock()
				sc.OK("done")
			},
		}
	}
	steps := []*Step{mkStep("tiny"), mkStep("heavy"), mkStep("medium")}
	Execute(context.Background(), Options{
		Steps:      steps,
		Estimates:  map[string]int{"tiny": 2, "heavy": 60, "medium": 15},
		Parallel:   false,
		MaxWorkers: 1,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	want := []string{"heavy", "medium", "tiny"}
	if len(order) != len(want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order = %v, want %v", order, want)
		}
	}
}

func TestSafeModeSkipsSudoSteps(t *testing.T) {
	ranSudo := false
	ranSafe := false
	steps := []*Step{
		{
			ID:        "sudo-step",
			Name:      "Sudo step",
			ShortName: "Sudo",
			Lane:      state.LaneSystem,
			NeedsSudo: true,
			Run:       func(_ context.Context, _ *StepContext) { ranSudo = true },
		},
		{
			ID:        "safe-step",
			Name:      "Safe step",
			ShortName: "Safe",
			Lane:      state.LaneToolchains,
			Run:       func(_ context.Context, sc *StepContext) { ranSafe = true; sc.OK("ok") },
		},
	}
	rec := Execute(context.Background(), Options{
		Steps:      steps,
		Parallel:   true,
		MaxWorkers: 2,
		SafeMode:   true,
		Config:     config.Default(),
		Runner:     &stubRunner{},
	})
	if ranSudo {
		t.Fatalf("SafeMode must skip NeedsSudo steps")
	}
	if !ranSafe {
		t.Fatalf("SafeMode must run non-sudo steps")
	}
	if rec.Steps[0].Status != state.StatusSkip {
		t.Errorf("sudo step status = %s, want skip", rec.Steps[0].Status)
	}
}

func TestRunCmdSmartTransientRetry(t *testing.T) {
	oldBackoff := retryBackoff
	retryBackoff = 5 * time.Millisecond
	defer func() { retryBackoff = oldBackoff }()

	if !IsTransientError("curl: (22) The requested URL returned error: 503 Service Unavailable", false) {
		t.Errorf("expected 503 to be transient")
	}
	if IsTransientError("Error: No available formula with the name 'nonexistent'", false) {
		t.Errorf("expected formula-not-found to be non-transient")
	}

	r := &stubRunner{
		fn: func(call int, _ runner.CmdSpec) runner.Result {
			if call == 1 {
				return runner.Result{ExitCode: 1, Output: "HTTP 503 Service Unavailable"}
			}
			return runner.Result{ExitCode: 0, Output: "ok"}
		},
	}
	sc := &StepContext{
		Config: config.Default(),
		Runner: r,
		rec:    &state.StepRecord{ID: "test"},
	}
	res := sc.RunCmdSmart(context.Background(), runner.CmdSpec{Name: "brew"})
	if res.ExitCode != 0 || r.calls != 2 {
		t.Fatalf("expected 1 transient retry succeeding on call 2; got exit=%d calls=%d", res.ExitCode, r.calls)
	}
}
