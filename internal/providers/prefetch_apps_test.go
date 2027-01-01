package providers

import (
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// With feed checks off the live step still audits apps, so the background pass
// must too. Otherwise the apps source never gets newer and status stays stale.
func TestPrefetchRescansAppsWithFeedChecksOff(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.AuditUnmanagedApps, cfg.CheckSparkleUpdates = true, false
	cfg.ReportMacOS, cfg.CheckSecurityAdvisories = false, false
	r := &vulnsStubRunner{handler: func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1} }}
	p, _ := RunPrefetchPlan(t.Context(), cfg, r, nil, nil)
	if got := p.Sources[state.SourceApps]; got.State != state.SourceOK || got.CheckedAt.IsZero() {
		t.Fatalf("apps = %+v, want checked", got)
	}

	cfg.AuditUnmanagedApps = false
	p, _ = RunPrefetchPlan(t.Context(), cfg, r, nil, nil)
	if got := p.Sources[state.SourceApps].State; got != state.SourceNotChecked {
		t.Fatalf("apps = %q with the audit off, want not_checked", got)
	}
}
