package providers

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

func assertCheckCoverage(t *testing.T, rec *state.RunRecord, partial bool, pending int) {
	t.Helper()
	now := time.Now()
	step := rec.Steps[0]
	proj := triage.FromRun(rec, nil, now)
	cached := triage.FromPending(proj.ToPendingStatus(triage.PendingOpts{Mode: "check"}), nil, now)
	if step.Incomplete != partial || triage.CheckIncomplete(rec) != partial || cached.Incomplete != partial ||
		step.PendingUpdates != pending || len(cached.Actionable()) != pending || len(step.Changes) != 0 ||
		partial && (step.Status != state.StatusWarn || len(step.Current) > 0) {
		t.Fatalf("status=%s partial=%v cached partial=%v pending=%d cached=%d summary=%q",
			step.Status, step.Incomplete, cached.Incomplete, step.PendingUpdates, len(cached.Actionable()), step.Summary)
	}
}

func TestMASCheckCoverage(t *testing.T) {
	home := isolateEcosystemEnv(t)
	for _, tc := range []struct {
		name    string
		out     runner.Result
		partial bool
		pending int
	}{
		{"command failed", runner.Result{ExitCode: 1}, true, 0},
		{"timeout despite zero exit", runner.Result{TimedOut: true}, true, 0},
		{"stalled", runner.Result{Stalled: true}, true, 0},
		{"empty successful list", runner.Result{}, false, 0},
		{"stderr only", runner.Result{Output: "warning", Stderr: "warning"}, false, 0},
		{"malformed", runner.Result{Output: "lookup failed", Stdout: "lookup failed"}, true, 0},
		{"mixed", runner.Result{Output: "lookup failed\n123456789 Editor (1.0 -> 1.1)", Stdout: "lookup failed\n123456789 Editor (1.0 -> 1.1)"}, true, 1},
		{"excluded Xcode", runner.Result{Output: "497799835 Xcode (1.0 -> 2.0)", Stdout: "497799835 Xcode (1.0 -> 2.0)"}, false, 0},
		{"update", runner.Result{Output: "123456789 Editor (1.0 -> 1.1)", Stdout: "123456789 Editor (1.0 -> 1.1)"}, false, 1},
		{"disabled", runner.Result{}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testIsolatedConfig(t)
			cfg.UpdateMAS, cfg.UpdateMASXcode = tc.name != "disabled", false
			r := fnRunner("mas", filepath.Join(home, "mas"), func(spec runner.CmdSpec) runner.Result {
				if !cfg.UpdateMAS || spec.Name != "mas" || strings.Join(spec.Args, " ") != "outdated" {
					t.Errorf("unexpected command %+v", spec)
				}
				return tc.out
			})
			rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{masStep()}, Config: cfg, Runner: r, DryRun: true})
			assertCheckCoverage(t, rec, tc.partial, tc.pending)
		})
	}
}

func TestUnsafeNVMScriptCheckIncomplete(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	path := filepath.Join(cfg.NVMDir, "nvm.sh")
	mkFile(t, path, "#!/bin/bash\n", 0o644)
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}
	r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
		t.Errorf("unsafe nvm script invoked: %v", spec.Args)
		return runner.Result{ExitCode: 1}
	})
	rec := engine.Execute(t.Context(), engine.Options{Steps: []*engine.Step{nvmStep()}, Config: cfg, Runner: r, DryRun: true})
	assertCheckCoverage(t, rec, true, 0)
}

func TestNodeCheckCoverage(t *testing.T) {
	home := isolateEcosystemEnv(t)
	t.Setenv("NVM_NODEJS_ORG_MIRROR", "")
	t.Setenv("FNM_NODE_DIST_MIRROR", "")
	const current = "v22.13.0"
	const next = "v22.13.1"
	fnm := filepath.Join(home, "bin", "fnm")
	mkExec(t, fnm)
	for _, tc := range []struct {
		name, feed string
		fallback   runner.Result
		partial    bool
		pending    int
	}{
		{"nvm/empty failure", "", runner.Result{ExitCode: 1}, true, 0},
		{"nvm/failed with version", "", runner.Result{ExitCode: 1, Output: next, Stdout: next}, true, 0},
		{"nvm/timed out with version", "", runner.Result{TimedOut: true, Output: current, Stdout: current}, true, 0},
		{"nvm/fallback current", "", runner.Result{Output: current, Stdout: current}, false, 0},
		{"nvm/fallback update", "", runner.Result{Output: next + "\nwarning", Stdout: next, Stderr: "warning"}, false, 1},
		{"nvm/current", current, runner.Result{}, false, 0},
		{"nvm/aborted", "", runner.Result{}, true, 0},
		{"fnm/empty failure", "", runner.Result{}, true, 0},
		{"fnm/invalid version", "unknown", runner.Result{}, true, 0},
		{"fnm/current", current, runner.Result{}, false, 0},
		{"fnm/update", next, runner.Result{}, false, 1},
		{"fnm/aborted", "", runner.Result{}, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testIsolatedConfig(t)
			cfg.NodeChannel = "lts"
			step := fnmStep()
			if strings.HasPrefix(tc.name, "nvm/") {
				step = nvmStep()
				mkFile(t, filepath.Join(cfg.NVMDir, "nvm.sh"), "#!/bin/bash\n", 0o644)
				mkFile(t, filepath.Join(cfg.NVMDir, "alias/default"), current, 0o644)
				mkExec(t, filepath.Join(cfg.NVMDir, "versions/node", current, "bin/node"))
			}
			shared := engine.NewSharedState()
			aborted := strings.HasSuffix(tc.name, "/aborted")
			if aborted {
				shared.SetNetworkAborted(true)
			}
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				if aborted {
					t.Error("unexpected HTTP request")
				}
				if tc.feed == "" {
					return nil, errors.New("test transport offline")
				}
				body := strings.NewReader(`[{"version":"` + tc.feed + `","lts":"Jod"}]`)
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(body)}, nil
			})}
			feeds := runner.NewFeedClient(runner.FeedClientOptions{ReadOnly: true, HTTPClient: client})
			defer feeds.CloseIdleConnections()
			r := fnRunner("fnm", fnm, func(spec runner.CmdSpec) runner.Result {
				if spec.Name == fnm && strings.Join(spec.Args, " ") == "current" {
					return runner.Result{Output: current, Stdout: current}
				}
				if spec.Name == "/bin/bash" && !aborted && tc.feed == "" && strings.Contains(spec.Args[1], "nvm version-remote") {
					return tc.fallback
				}
				t.Errorf("unexpected command %+v", spec)
				return runner.Result{ExitCode: 1}
			})
			rec := engine.Execute(t.Context(), engine.Options{
				Steps: []*engine.Step{step}, Runner: r, Config: cfg, Feeds: feeds, Shared: shared, DryRun: true,
			})
			assertCheckCoverage(t, rec, tc.partial, tc.pending)
		})
	}
}
