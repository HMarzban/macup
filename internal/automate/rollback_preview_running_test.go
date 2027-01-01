package automate

import (
	"context"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// The preview and the restore give the same answer about a running app.
func TestRunningRefusal(t *testing.T) {
	m := &mockRunner{handler: func(runner.CmdSpec) runner.Result {
		return runner.Result{Output: "/Applications/Stats.app/Contents/MacOS/Stats\n"}
	}}
	rec := &state.RollbackRecord{Kind: "cask", Name: "stats", AppName: "Stats.app"}
	if err := RunningRefusal(context.Background(), m, rec, false); err == nil || !strings.Contains(err.Error(), "is currently running") {
		t.Errorf("running: %v", err)
	}
	if err := RunningRefusal(context.Background(), m, rec, true); err != nil {
		t.Errorf("forced: %v", err)
	}
	other := &state.RollbackRecord{Kind: "cask", Name: "maccy", AppName: "Maccy.app"}
	if err := RunningRefusal(context.Background(), m, other, false); err != nil {
		t.Errorf("closed: %v", err)
	}
}
