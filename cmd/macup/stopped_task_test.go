package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/ui"
)

// N-M10: stopping a batch apply must say what was upgraded, what is unknown
// and what was never started.
func TestStoppedBatchApplyListsDoneUnknownAndNotStarted(t *testing.T) {
	isolatedCLIHome(t)
	marker := filepath.Join(t.TempDir(), "node-started")
	brewBin, _ := writeFakeBrew(t, `case "$*" in *--dry-run*) ;; upgrade*node*) : > '`+marker+`'; sleep 5 ;; esac
exit 0`)
	cfg := config.Default()
	cfg.StateDir = t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for range 400 {
			if _, err := os.Stat(marker); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	starter := startReportTask(execActionBase{cfg: cfg, appSys: newStubAppSystem(t, nil), brew: &providers.BrewEnv{Bin: brewBin}}, nil, ui.NewTheme(ui.ModeASCII))
	var req ui.TaskRequest
	req.Kind = ui.TaskUpgrade
	for _, n := range []string{"gh", "node", "yq"} {
		req.CachedTargets = append(req.CachedTargets, ui.CachedUpgradeTarget{Kind: "formula", Name: n})
	}
	out, _, _ := runTaskToOutcome(t, starter, ctx, req)
	bc := out.BatchCached
	if bc == nil || targetsJoined(bc.Upgraded) != "gh" || strings.Join(bc.Unknown, ",") != "node" || strings.Join(bc.NotStarted, ",") != "yq" {
		t.Fatalf("outcome = %+v", bc)
	}
	for _, w := range []string{"Stopped", "gh", "node", "yq"} {
		if !strings.Contains(out.Summary, w) {
			t.Errorf("summary lacks %q: %s", w, out.Summary)
		}
	}
}

func targetsJoined(ts []ui.CachedUpgradeTarget) string {
	var n []string
	for _, t := range ts {
		n = append(n, t.Name)
	}
	return strings.Join(n, ",")
}
