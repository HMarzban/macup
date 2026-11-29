package engine

import (
	"context"

	"github.com/HMarzban/macup/internal/state"
)

// Autonomy classifies whether a DAG step may run unattended in background Autopilot mode.
// Zero-value is AutonomyInteractiveOnly so any step or custom_step that omits Autonomy fails closed.
type Autonomy uint8

const (
	AutonomyInteractiveOnly Autonomy = iota // Never run unattended in background daemon
	AutonomyIdleOnly                        // Allowed unattended only when user is idle or screen-locked
	AutonomySafe                            // Safe to run unattended in background anytime guards allow
)

func (a Autonomy) String() string {
	switch a {
	case AutonomySafe:
		return "safe"
	case AutonomyIdleOnly:
		return "idle-only"
	default:
		return "interactive-only"
	}
}

// PolicyCheckInput supplies structured package facts to an optional external policy hook
// (such as automate/policy.go) without coupling internal/engine or internal/providers to internal/automate.
type PolicyCheckInput struct {
	Kind            string // "formula" | "cask" | "toolchain"
	Name            string
	OldVer          string
	NewVer          string
	NeedsSudo       bool
	RunningApp      bool
	SafeCask        bool
	Deprecated      bool
	Disabled        bool
	DependentsCount int
	Replacement     string
}

// PolicyCheckFunc evaluates whether a package update is safe for unattended auto-apply.
type PolicyCheckFunc func(in PolicyCheckInput) state.RiskAssessment

// PkgBeforeHook is invoked immediately before an autonomous package upgrade (e.g. to record a rollback intent).
type PkgBeforeHook func(ctx context.Context, kind, name, oldVer, newVer string) error

// PkgAfterHook is invoked immediately after an autonomous package upgrade (e.g. for post-apply verification & rollback).
// If rolledBack is true, the engine records the package in SharedState.RolledBack and AutonomousSummary.
type PkgAfterHook func(ctx context.Context, kind, name, oldVer, newVer string, upgradeOK bool) (rolledBack bool, note string)

// ComputeBLevels calculates bottom-level critical-path priority for every step in the DAG:
//
//	bLevel[u] = est[u] + max_{v depends on u}(bLevel[v])
//
// Unselected steps contribute 0, and cycles are broken safely so custom_steps can never loop.
func ComputeBLevels(steps []*Step, selected map[string]bool, est map[string]int) map[string]int {
	inGraph := make(map[string]bool, len(steps))
	children := make(map[string][]string, len(steps))
	for _, st := range steps {
		if selected != nil && !selected[st.ID] {
			continue
		}
		inGraph[st.ID] = true
	}
	addEdge := func(parent, child string) {
		if parent == child || !inGraph[parent] || !inGraph[child] {
			return
		}
		for _, ex := range children[parent] {
			if ex == child {
				return
			}
		}
		children[parent] = append(children[parent], child)
	}
	for _, st := range steps {
		if !inGraph[st.ID] {
			continue
		}
		for _, dep := range st.DependsOn {
			addEdge(dep, st.ID)
		}
		for _, dep := range st.HardDependsOn {
			addEdge(dep, st.ID)
		}
		if st.WaitForCask != "" {
			addEdge("brew-update", st.ID)
		}
	}

	memo := make(map[string]int, len(inGraph))
	visiting := make(map[string]bool, len(inGraph))
	var dfs func(id string) int
	dfs = func(id string) int {
		if v, ok := memo[id]; ok {
			return v
		}
		if visiting[id] {
			return 0 // cycle guard
		}
		visiting[id] = true
		maxChild := 0
		for _, ch := range children[id] {
			if cv := dfs(ch); cv > maxChild {
				maxChild = cv
			}
		}
		delete(visiting, id)
		own := est[id]
		if own < 0 {
			own = 0
		}
		total := own + maxChild
		memo[id] = total
		return total
	}

	for id := range inGraph {
		dfs(id)
	}
	return memo
}

// EstimateCriticalPathSec returns the exact DAG critical-path ETA in seconds when parallel is true,
// or the serial sum of selected step estimates when parallel is false.
func EstimateCriticalPathSec(steps []*Step, selected map[string]bool, est map[string]int, parallel bool) int {
	if !parallel {
		sum := 0
		for _, st := range steps {
			if selected == nil || selected[st.ID] {
				if v := est[st.ID]; v > 0 {
					sum += v
				}
			}
		}
		return sum
	}
	bLevels := ComputeBLevels(steps, selected, est)
	best := 0
	for _, v := range bLevels {
		if v > best {
			best = v
		}
	}
	return best
}
