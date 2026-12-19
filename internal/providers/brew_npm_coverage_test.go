package providers

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

func TestNPMLocalCheckCoverage(t *testing.T) {
	home := isolateEcosystemEnv(t)
	brew := &BrewEnv{Prefix: home, NPM: filepath.Join(home, "bin/npm"), Claude: filepath.Join(home, "bin/claude")}
	mkExec(t, brew.NPM)
	mkExec(t, brew.Claude)
	const current = "11.21.3"
	for _, step := range []*engine.Step{brewNPMStep(brew), claudeStep(brew)} {
		for _, tc := range []struct {
			name    string
			local   runner.Result
			partial bool
		}{
			{"warning", runner.Result{Output: "warning\n" + current, Stdout: current, Stderr: "warning"}, false},
			{"failure", runner.Result{ExitCode: 1, Output: "command failed"}, true},
			{"nonzero with version", runner.Result{ExitCode: 1, Output: current, Stdout: current}, true},
			{"timeout", runner.Result{TimedOut: true, Output: current, Stdout: current}, true},
			{"no version", runner.Result{}, true},
		} {
			t.Run(step.ID+"/"+tc.name, func(t *testing.T) {
				feeds := runner.NewFeedClient(runner.FeedClientOptions{ReadOnly: true, HTTPClient: &http.Client{
					Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
						return nil, errors.New("offline")
					}),
				}})
				defer feeds.CloseIdleConnections()
				r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
					switch spec.Args[0] {
					case "-v", "--version":
						if !spec.SeparateStreams {
							t.Error("version probe must separate diagnostics from stdout")
						}
						return tc.local
					case "view":
						return runner.Result{Output: current, Stdout: current}
					default:
						t.Errorf("unexpected command %v", spec.Args)
						return runner.Result{ExitCode: 1}
					}
				})
				rec := engine.Execute(t.Context(), engine.Options{
					Steps: []*engine.Step{step}, Runner: r, Config: testIsolatedConfig(t), Feeds: feeds, DryRun: true,
				})
				assertCheckCoverage(t, rec, tc.partial, 0)
			})
		}
	}
}

func TestNPMRegistryCheckCoverage(t *testing.T) {
	home := isolateEcosystemEnv(t)
	t.Setenv("NPM_CONFIG_REGISTRY", "")
	t.Setenv("npm_config_registry", "")
	brew := &BrewEnv{Prefix: home, NPM: filepath.Join(home, "bin/npm"), Claude: filepath.Join(home, "bin/claude")}
	mkExec(t, brew.NPM)
	mkExec(t, brew.Claude)
	const current = "11.21.3"
	for _, pkg := range []string{"npm", claudePkg} {
		for _, tc := range []struct {
			name, feed string
			view       runner.Result
			partial    bool
			pending    int
		}{
			{"failed lookup", "", runner.Result{ExitCode: 1}, true, 0},
			{"failed with diagnostics", "", runner.Result{ExitCode: 1, Output: "npm error EAI_AGAIN"}, true, 0},
			{"failed with version", "", runner.Result{ExitCode: 1, Output: "12.0.0", Stdout: "12.0.0"}, true, 0},
			{"empty success", "", runner.Result{}, true, 0},
			{"invalid version", "unknown", runner.Result{Output: "invalid", Stdout: "invalid"}, true, 0},
			{"timeout", "", runner.Result{TimedOut: true, Output: "12.0.0", Stdout: "12.0.0"}, true, 0},
			{"fallback current", "", runner.Result{Output: "npm warn\n" + current, Stdout: current + "\n", Stderr: "npm warn\n"}, false, 0},
			{"fallback update", "", runner.Result{Output: "12.0.0", Stdout: "12.0.0"}, false, 1},
			{"current", current, runner.Result{}, false, 0},
			{"update", "12.0.0", runner.Result{}, false, 1},
		} {
			t.Run(pkg+"/"+tc.name, func(t *testing.T) {
				client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					if tc.feed == "" {
						return nil, errors.New("registry offline")
					}
					body := strings.NewReader(`{"version":"` + tc.feed + `"}`)
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(body)}, nil
				})}
				feeds := runner.NewFeedClient(runner.FeedClientOptions{ReadOnly: true, HTTPClient: client})
				defer feeds.CloseIdleConnections()
				r := fnRunner("", "", func(spec runner.CmdSpec) runner.Result {
					switch strings.Join(spec.Args, " ") {
					case "-v", "--version":
						return runner.Result{Output: current, Stdout: current}
					case "view " + pkg + " version":
						return tc.view
					default:
						t.Errorf("unexpected command %v", spec.Args)
						return runner.Result{ExitCode: 1}
					}
				})
				step := brewNPMStep(brew)
				if pkg == claudePkg {
					step = claudeStep(brew)
				}
				rec := engine.Execute(t.Context(), engine.Options{
					Steps: []*engine.Step{step}, Runner: r, Config: testIsolatedConfig(t), Feeds: feeds, DryRun: true,
				})
				now := time.Now()
				proj := triage.FromRun(rec, nil, now)
				cached := triage.FromPending(proj.ToPendingStatus(triage.PendingOpts{Mode: "check", CheckedAt: now}), nil, now)
				s := rec.Steps[0]
				if (s.Status == state.StatusWarn) != tc.partial || triage.CheckIncomplete(rec) != tc.partial ||
					cached.Incomplete != tc.partial || s.PendingUpdates != tc.pending || len(cached.Actionable()) != tc.pending ||
					proj.HasInstallableUpdates(false) != (tc.pending > 0) {
					t.Fatalf("status=%s partial=%v cached partial=%v pending=%d cached=%d", s.Status, s.Incomplete, cached.Incomplete, s.PendingUpdates, len(cached.Actionable()))
				}
			})
		}
	}
}
