package providers

import (
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func wantUnknown(t *testing.T, rec state.StepRecord, mustNot string) {
	t.Helper()
	text := recordText(rec)
	if rec.Status != state.StatusWarn || !rec.Incomplete {
		t.Errorf("status = %s incomplete = %v, want an incomplete warning\n%s", rec.Status, rec.Incomplete, text)
	}
	if strings.Contains(text, mustNot) {
		t.Errorf("a failed probe must not report %q:\n%s", mustNot, text)
	}
}

// A stderr line mixed into the output must not turn an installed set into none.
func TestPipxReadsJSONFromStdoutOnly(t *testing.T) {
	rec, _ := toolRun(t, pipxStep(), "pipx", false, nil, map[string]runner.Result{
		"list --json": {Stdout: pipxListJSON, Output: pipxListJSON + "\n⚠ environment broken {see pipx list}\n"},
	})
	if strings.Contains(recordText(rec), "none installed") || strings.Contains(recordText(rec), "No pipx packages") {
		t.Errorf("read as no packages:\n%s", recordText(rec))
	}
}

func TestPipxProbeFailureIsNotZeroPackages(t *testing.T) {
	broken := map[string]runner.Result{"list --json": {Output: "Traceback (most recent call last):", ExitCode: 1}}
	rec, calls := toolRun(t, pipxStep(), "pipx", false, nil, broken)
	wantUnknown(t, rec, "none installed")
	if len(calls) != 1 {
		t.Errorf("must not upgrade blind, ran %q", calls)
	}
}

func TestPipxUnverifiedUpgradeIsReported(t *testing.T) {
	listed := 0
	isolateEcosystemEnv(t)
	r := fnRunner("pipx", "/opt/fake/bin/pipx", func(spec runner.CmdSpec) runner.Result {
		if spec.Args[0] == "list" {
			listed++
			if listed > 1 {
				return runner.Result{ExitCode: -1, TimedOut: true}
			}
			return runner.Result{Stdout: pipxListJSON, Output: pipxListJSON}
		}
		return runner.Result{}
	})
	wantUnknown(t, execStep(t, pipxStep(), r, false), "0 current")
}

func TestUVListFailureIsNotZeroTools(t *testing.T) {
	rec, _ := toolRunDry(t, uvStep(), "uv", map[string]runner.Result{"tool list": {ExitCode: -1, TimedOut: true}})
	wantUnknown(t, rec, "0 uv tools")
}
