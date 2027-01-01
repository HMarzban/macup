package main

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

type slowKickstart struct{ launchctlFake }

func (f *slowKickstart) Run(ctx context.Context, spec runner.CmdSpec) runner.Result {
	if spec.Name == "/bin/launchctl" && spec.Args[0] == "kickstart" {
		return runner.Result{TimedOut: true, ExitCode: 1}
	}
	return f.launchctlFake.Run(ctx, spec)
}

// launchd holds back a restart for two minutes; the request is still served.
func TestRunNowRightAfterAPassIsQueued(t *testing.T) {
	cfg, store := scheduleFixture(t)
	var code int
	_, out := captureStdout(t, func() int {
		code = cmdSchedule(context.Background(), cfg, store, &slowKickstart{}, cliFlags{subcmd: "schedule", subArgs: []string{"run-now"}, plain: true})
		return code
	})
	if code != 0 || !strings.Contains(out, "Request saved") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRunNowWithAutopilotOffSuggestsNothingThatDoesNothing(t *testing.T) {
	cfg, store := scheduleFixture(t)
	cfg.Schedule.Mode = "off"
	_, stderr := captureStderr(t, func() int {
		return cmdSchedule(context.Background(), cfg, store, &launchctlFake{}, cliFlags{subcmd: "schedule", subArgs: []string{"run-now"}, plain: true})
	})
	if strings.Contains(stderr, "daemon --force") {
		t.Fatalf("stderr=%q", stderr)
	}
}
