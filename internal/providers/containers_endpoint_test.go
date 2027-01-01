package providers

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// containerHost fakes a docker or podman CLI that reports one endpoint, the way
// `docker context inspect` and `podman system connection list` do.
func containerHost(t *testing.T, cli, endpoint string, engineUp bool, extraPaths ...string) (*ecoMockRunner, *atomic.Bool) {
	t.Helper()
	home := isolateEcosystemEnv(t)
	t.Setenv("CONTAINER_HOST", "")
	t.Setenv("CONTAINER_CONNECTION", "")
	paths := map[string]string{}
	for _, bin := range append([]string{cli}, extraPaths...) {
		p := home + "/bin/" + bin
		mkExec(t, p)
		paths[bin] = p
	}
	var up atomic.Bool
	up.Store(engineUp)
	r := &ecoMockRunner{paths: paths, runFn: func(spec runner.CmdSpec) runner.Result {
		line := strings.Join(spec.Args, " ")
		switch {
		case strings.HasPrefix(line, "context inspect"):
			if endpoint == "" {
				return runner.Result{ExitCode: 1, Stderr: "context not found"}
			}
			return runner.Result{Stdout: endpoint + "\n"}
		case strings.HasPrefix(line, "system connection list"):
			return runner.Result{Stdout: endpoint}
		case line == "info":
			if !up.Load() {
				return runner.Result{ExitCode: 1}
			}
		case strings.HasPrefix(line, "ps -a") && strings.Contains(line, "{{.State}}"):
			return runner.Result{Output: "web-db exited\n"}
		case strings.HasPrefix(line, "ps -a") && strings.Contains(line, "status=restarting"):
			return runner.Result{}
		case strings.HasPrefix(line, "ps"):
			return runner.Result{Output: "web-db\n"}
		case strings.HasPrefix(line, "inspect"):
			return runner.Result{Output: "no\n"}
		case strings.Contains(line, "prune"):
			return runner.Result{Output: "Total reclaimed space: 5GB\n"}
		}
		return runner.Result{}
	}}
	return r, &up
}

// mutations lists every command that would change an engine or start one.
func mutations(r *ecoMockRunner) []string {
	var out []string
	for _, s := range r.recordedSpecs() {
		if len(s.Args) == 0 {
			continue
		}
		base := s.Name[strings.LastIndex(s.Name, "/")+1:]
		line := base + " " + strings.Join(s.Args, " ")
		switch {
		case base == "orb" || base == "colima" || base == "open":
			out = append(out, line)
		case base == "docker" || base == "podman":
			if slices.Contains([]string{"start", "update", "machine"}, s.Args[0]) || slices.Contains(s.Args, "prune") {
				out = append(out, line)
			}
		}
	}
	return out
}

func recordText(sr state.StepRecord) string {
	parts := append([]string{sr.Summary}, sr.Notes...)
	for _, p := range sr.Problems {
		parts = append(parts, p.Message)
	}
	return strings.Join(parts, "\n")
}

var nonLocalDockerEndpoints = map[string]string{
	"tcp":     "tcp://192.0.2.10:2375",
	"ssh":     "ssh://deploy@192.0.2.10",
	"unknown": "",
}

func TestHousekeepingNeverPrunesANonLocalEngine(t *testing.T) {
	for name, endpoint := range nonLocalDockerEndpoints {
		t.Run(name, func(t *testing.T) {
			r, _ := containerHost(t, "docker", endpoint, true)
			t.Setenv("DOCKER_CONTEXT", "prod")
			cfg := testIsolatedConfig(t)
			sr := execStepWithNeutralDir(t, housekeepingStep(nil, nil), cfg, r, false, t.TempDir())
			if got := mutations(r); len(got) != 0 {
				t.Errorf("pruned a non-local engine: %v", got)
			}
			if text := recordText(sr); !strings.Contains(text, "prune skipped") {
				t.Errorf("skip must be named, got %q", text)
			}
			if strings.Contains(sr.Summary, "GB") {
				t.Errorf("nothing was freed, got summary %q", sr.Summary)
			}
		})
	}
}

func TestContainersStepNeverChangesANonLocalEngine(t *testing.T) {
	for name, endpoint := range nonLocalDockerEndpoints {
		t.Run(name, func(t *testing.T) {
			r, _ := containerHost(t, "docker", endpoint, true)
			t.Setenv("DOCKER_CONTEXT", "prod")
			cfg := testIsolatedConfig(t)
			cfg.ContainerFilter = "web"
			sr := execStepWithNeutralDir(t, containersStep(), cfg, r, false, t.TempDir())
			if got := mutations(r); len(got) != 0 {
				t.Errorf("changed containers on a non-local engine: %v", got)
			}
			if text := recordText(sr); !strings.Contains(text, "web") || !strings.Contains(text, "not this Mac") {
				t.Errorf("skip must name the filter and the reason, got %q", text)
			}
		})
	}
}

func TestEngineStepNeverStartsALocalEngineForARemoteContext(t *testing.T) {
	for name, endpoint := range map[string]string{"tcp": "tcp://192.0.2.10:2375", "ssh": "ssh://deploy@192.0.2.10"} {
		t.Run(name, func(t *testing.T) {
			r, _ := containerHost(t, "docker", endpoint, false, "orb", "colima")
			t.Setenv("DOCKER_CONTEXT", "prod")
			cfg := testIsolatedConfig(t)
			st := dockerEngineStep(r)
			sr := execStepWithNeutralDir(t, st, cfg, r, false, t.TempDir())
			if got := mutations(r); len(got) != 0 {
				t.Errorf("started a local engine for a remote context: %v", got)
			}
			if strings.Contains(st.ShortName+st.Name, "OrbStack") || strings.Contains(recordText(sr), "OrbStack") {
				t.Errorf("remote context must not be called OrbStack: %q / %q", st.Name, recordText(sr))
			}
			if sr.Status == state.StatusFail {
				t.Errorf("an unreachable remote engine must not fail the run: %q", recordText(sr))
			}
			if strings.Contains(recordText(sr), "deploy@") {
				t.Errorf("record must not carry the remote user name: %q", recordText(sr))
			}
		})
	}
}

func TestEngineStepRestartsTheLocalEngineTheRunStopped(t *testing.T) {
	r, up := containerHost(t, "docker", "unix:///var/run/docker.sock", false, "orb")
	inner := r.runFn
	r.runFn = func(spec runner.CmdSpec) runner.Result {
		if strings.HasSuffix(spec.Name, "orb") {
			up.Store(true)
		}
		return inner(spec)
	}
	cfg := testIsolatedConfig(t)
	rec := runSteps(t, cfg, r, closedByUpgrade("orbstack"), after(dockerEngineStep(r)))
	sr := rec.Steps[len(rec.Steps)-1]
	if sr.Status != state.StatusOK || len(mutations(r)) != 1 {
		t.Errorf("local engine should be started once: status=%s mutations=%v", sr.Status, mutations(r))
	}
}

func TestPodmanEndpointRules(t *testing.T) {
	conn := func(uri string, machine bool) string {
		m := "false"
		if machine {
			m = "true"
		}
		return `[{"Name":"c","URI":"` + uri + `","IsMachine":` + m + `,"Default":true}]`
	}
	tests := map[string]struct {
		list  string
		local bool
	}{
		"machine on this Mac": {conn("ssh://core@127.0.0.1:53298/run/user/501/podman/podman.sock", true), true},
		"unix socket":         {conn("unix:///run/podman/podman.sock", false), true},
		"remote server":       {conn("ssh://root@example.com/run/podman/podman.sock", false), false},
		"forwarded port":      {conn("ssh://root@127.0.0.1:2222/run/podman/podman.sock", false), false},
		"unreadable list":     {"Error: unknown flag", false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			r, _ := containerHost(t, "podman", tc.list, true)
			t.Setenv("DOCKER_CONTEXT", "podman")
			cfg := testIsolatedConfig(t)
			execStepWithNeutralDir(t, housekeepingStep(nil, nil), cfg, r, false, t.TempDir())
			if got := len(mutations(r)) > 0; got != tc.local {
				t.Errorf("podman %s: pruned=%v, want %v (%v)", name, got, tc.local, mutations(r))
			}
		})
	}
}
