package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// DockerRuntime describes whichever container engine is installed on this Mac.
type DockerRuntime struct {
	Name      string
	CLI       string // "docker" | "podman"
	Cask      string
	StartCmd  string
	StartArgs []string
	FixHint   string
}

func readDockerCurrentContext() string {
	dir := envOrHomeDir("DOCKER_CONFIG", ".docker")
	if dir == "" {
		return ""
	}
	data, ok := readBoundedRegularFile(filepath.Join(dir, "config.json"), 256*1024)
	if !ok {
		return ""
	}
	var doc struct {
		CurrentContext string `json:"currentContext"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return ""
	}
	return strings.TrimSpace(doc.CurrentContext)
}

// containerEndpoint is where a container CLI would send its commands. Only a
// local endpoint may be started, pruned or have its containers changed.
type containerEndpoint struct {
	Address string // "unix://…", "tcp://…", "ssh://…"; "" when unknown
	Local   bool
}

// Describe names the endpoint without any user name or password.
func (e containerEndpoint) Describe() string {
	if e.Address == "" {
		return "an endpoint that could not be read"
	}
	if u, err := url.Parse(e.Address); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	return e.Address
}

func (e containerEndpoint) Remote() bool { return e.Address != "" && !e.Local }

func isUnixEndpoint(addr string) bool { return strings.HasPrefix(addr, "unix://") }

// resolveContainerEndpoint asks the CLI itself, so DOCKER_HOST, DOCKER_CONTEXT
// and the current context are applied with the CLI's own precedence.
func resolveContainerEndpoint(ctx context.Context, r runner.Runner, cli string) containerEndpoint {
	envKey := "DOCKER_HOST"
	if cli == "podman" {
		envKey = "CONTAINER_HOST"
	}
	host := strings.TrimSpace(os.Getenv(envKey))
	if _, err := r.LookPath(cli); err != nil {
		return containerEndpoint{Address: host, Local: host == "" || isUnixEndpoint(host)}
	}
	if cli == "podman" {
		if host != "" {
			return containerEndpoint{Address: host, Local: isUnixEndpoint(host)}
		}
		return podmanEndpoint(ctx, r)
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name: cli, Args: []string{"context", "inspect", "--format", "{{.Endpoints.docker.Host}}"},
		Timeout: 10 * time.Second, SeparateStreams: true,
	})
	addr := lastNonEmptyLine(res.Stdout)
	if res.ExitCode != 0 || !strings.Contains(addr, "://") {
		return containerEndpoint{}
	}
	return containerEndpoint{Address: addr, Local: isUnixEndpoint(addr)}
}

// podmanEndpoint reads the default connection. On macOS a local podman machine
// is reached over SSH on the loopback interface, which counts as this Mac.
func podmanEndpoint(ctx context.Context, r runner.Runner) containerEndpoint {
	res := r.Run(ctx, runner.CmdSpec{
		Name: "podman", Args: []string{"system", "connection", "list", "--format", "json"},
		Timeout: 10 * time.Second, SeparateStreams: true,
	})
	var conns []struct {
		Name      string
		URI       string
		IsMachine bool
		Default   bool
	}
	if res.ExitCode != 0 || json.Unmarshal([]byte(res.Stdout), &conns) != nil {
		return containerEndpoint{}
	}
	want := strings.TrimSpace(os.Getenv("CONTAINER_CONNECTION"))
	for _, c := range conns {
		if (want != "" && c.Name != want) || (want == "" && !c.Default) {
			continue
		}
		local := isUnixEndpoint(c.URI)
		if u, err := url.Parse(c.URI); err == nil && c.IsMachine {
			switch u.Hostname() {
			case "127.0.0.1", "localhost", "::1":
				local = true
			}
		}
		return containerEndpoint{Address: c.URI, Local: local}
	}
	if want == "" && len(conns) == 0 {
		// No connections configured: podman talks to its local socket.
		return containerEndpoint{Address: "unix://", Local: true}
	}
	return containerEndpoint{}
}

// customContainerTarget reports a configured host or context that might point
// away from this Mac, so only then is the CLI asked while building steps.
func customContainerTarget() bool {
	for _, v := range []string{os.Getenv("DOCKER_HOST"), os.Getenv("DOCKER_CONTEXT"), readDockerCurrentContext()} {
		if v = strings.TrimSpace(v); v != "" && v != "default" {
			return true
		}
	}
	return false
}

func remoteDockerRuntime() DockerRuntime {
	return DockerRuntime{Name: "Remote Docker", CLI: "docker"}
}

// DetectDockerRuntime discovers OrbStack, Docker Desktop, Colima, Rancher Desktop, Podman, or generic Docker CLI.
// Active DOCKER_HOST, DOCKER_CONTEXT, and ~/.docker/config.json currentContext take precedence before static probing.
func DetectDockerRuntime(r runner.Runner) DockerRuntime {
	has := func(bin string) bool {
		if r == nil {
			return false
		}
		_, err := r.LookPath(bin)
		return err == nil
	}
	hasApp := func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}

	orbRT := DockerRuntime{Name: "OrbStack", CLI: "docker", Cask: "orbstack", StartCmd: "orb", StartArgs: []string{"start"}, FixHint: "orb start"}
	desktopRT := DockerRuntime{Name: "Docker Desktop", CLI: "docker", Cask: "docker-desktop", StartCmd: "/usr/bin/open", StartArgs: []string{"-ga", "Docker"}, FixHint: "open -a Docker"}
	colimaRT := DockerRuntime{Name: "Colima", CLI: "docker", StartCmd: "colima", StartArgs: []string{"start"}, FixHint: "colima start"}
	rancherRT := DockerRuntime{Name: "Rancher Desktop", CLI: "docker", Cask: "rancher", StartCmd: "/usr/bin/open", StartArgs: []string{"-ga", "Rancher Desktop"}, FixHint: `open -a "Rancher Desktop"`}
	podmanRT := DockerRuntime{Name: "Podman", CLI: "podman", StartCmd: "podman", StartArgs: []string{"machine", "start"}, FixHint: "podman machine start"}

	matchHint := func(hint string) (DockerRuntime, bool) {
		h := strings.ToLower(strings.TrimSpace(hint))
		if h == "" || h == "default" {
			return DockerRuntime{}, false
		}
		switch {
		case strings.Contains(h, "orbstack"):
			if has("orb") || hasApp("/Applications/OrbStack.app") {
				return orbRT, true
			}
		case h == "colima" || strings.HasPrefix(h, "colima-") || strings.Contains(h, "/colima/") || strings.Contains(h, ".colima"):
			if has("colima") {
				return colimaRT, true
			}
		case strings.Contains(h, "rancher") || strings.Contains(h, "/.rd/"):
			if hasApp("/Applications/Rancher Desktop.app") {
				return rancherRT, true
			}
		case strings.Contains(h, "podman"):
			if has("podman") {
				return podmanRT, true
			}
		case h == "desktop-linux" || strings.Contains(h, "docker-desktop"):
			if hasApp("/Applications/Docker.app") {
				return desktopRT, true
			}
		}
		return DockerRuntime{}, false
	}

	if h := strings.TrimSpace(os.Getenv("DOCKER_HOST")); strings.HasPrefix(h, "tcp://") || strings.HasPrefix(h, "ssh://") {
		return remoteDockerRuntime()
	}

	for _, hint := range []string{os.Getenv("DOCKER_HOST"), os.Getenv("DOCKER_CONTEXT"), readDockerCurrentContext()} {
		if rt, ok := matchHint(hint); ok {
			return rt
		}
	}

	switch {
	case has("orb") || hasApp("/Applications/OrbStack.app"):
		return orbRT
	case hasApp("/Applications/Docker.app"):
		return desktopRT
	case has("colima"):
		return colimaRT
	case hasApp("/Applications/Rancher Desktop.app"):
		return rancherRT
	case has("docker"):
		return DockerRuntime{Name: "Docker", CLI: "docker", FixHint: "Start your Docker runtime"}
	case has("podman"):
		return podmanRT
	default:
		return DockerRuntime{}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func dockerUp(ctx context.Context, r runner.Runner) bool {
	if r == nil {
		return false
	}
	rt := DetectDockerRuntime(r)
	var clis []string
	if rt.CLI != "" {
		clis = append(clis, rt.CLI)
	}
	for _, c := range []string{"docker", "podman"} {
		if c != rt.CLI {
			clis = append(clis, c)
		}
	}
	for _, cli := range clis {
		if _, err := r.LookPath(cli); err == nil {
			if r.Run(ctx, runner.CmdSpec{Name: cli, Args: []string{"info"}, Timeout: 10 * time.Second}).ExitCode == 0 {
				return true
			}
		}
	}
	return false
}

func dockerEngineStep(r runner.Runner) *engine.Step {
	rt := DetectDockerRuntime(r)
	if r != nil && rt.CLI == "docker" && customContainerTarget() &&
		resolveContainerEndpoint(context.Background(), r, rt.CLI).Remote() {
		rt = remoteDockerRuntime()
	}
	short := "Docker"
	fullName := "Container engine (Docker/OrbStack)"
	if rt.Name != "" {
		short = rt.Name
		fullName = rt.Name + " engine"
	}
	var waitFormulae []string
	if rt.Cask == "" {
		if rt.CLI == "podman" {
			waitFormulae = []string{"podman"}
		} else {
			waitFormulae = []string{"colima", "docker"}
		}
	}
	return &engine.Step{
		ID:              "docker",
		Name:            fullName,
		ShortName:       short,
		Lane:            state.LaneServices,
		WaitForCask:     rt.Cask,
		WaitForFormulae: waitFormulae,
		LocalOnly:       true,
		Autonomy:        engine.AutonomyInteractiveOnly,
		Detect: func(_ context.Context, rr runner.Runner, cfg *config.Config) bool {
			if cfg.SkipDocker || cfg.IsStepDisabled("orbstack") {
				return false
			}
			return DetectDockerRuntime(rr).Name != ""
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.Config.SkipDocker {
				sc.CheckedEmpty()
				sc.Note("Skipped (skip_docker = true)")
				sc.AddHealth("Docker", "skipped")
				sc.SetHeadline("skipped")
				return
			}
			curRT := DetectDockerRuntime(sc.Runner)
			if curRT.Name == "" {
				sc.CheckedEmpty()
				sc.Note("No container runtime installed")
				sc.SetHeadline("not installed")
				return
			}
			if ep := resolveContainerEndpoint(ctx, sc.Runner, curRT.CLI); ep.Remote() {
				reportRemoteEngine(ctx, sc, curRT.CLI, ep)
				return
			}
			if dockerUp(ctx, sc.Runner) {
				sc.Shared.SetDockerUp(true)
				sc.OK(curRT.Name + " engine is up")
				sc.AddHealth("Docker", curRT.Name+" engine up")
				sc.SetHeadline("engine up")
				return
			}
			// Only put back what this run stopped; an engine the user closed stays closed.
			if curRT.StartCmd == "" || !sc.Shared.WasAppClosing(curRT.Cask) {
				msg := curRT.Name + " engine is not running"
				if curRT.FixHint != "" {
					msg += " (start it with: " + curRT.FixHint + ")"
				}
				sc.Note(msg)
				sc.AddHealth("Docker", "not running")
				sc.SetHeadline("not running")
				return
			}
			sc.SetActivity("starting " + curRT.Name + " engine…")
			sc.RunCmd(ctx, runner.CmdSpec{Name: curRT.StartCmd, Args: curRT.StartArgs, Timeout: 60 * time.Second})
			for i := 0; i < 30; i++ {
				if ctx.Err() != nil {
					return
				}
				if dockerUp(ctx, sc.Runner) {
					sc.Shared.SetDockerUp(true)
					sc.OK("Started " + curRT.Name + " engine")
					sc.AddHealth("Docker", curRT.Name+" engine started")
					sc.SetHeadline("engine started")
					return
				}
				if !sleepCtx(ctx, 3*time.Second) {
					return
				}
			}
			sc.Fail(curRT.Name + " engine didn't start within 90s (skip_docker = true skips this)")
			if curRT.FixHint != "" {
				sc.AddFix(curRT.FixHint)
			}
			sc.AddHealth("Docker", curRT.Name+" engine not running")
			sc.SetHeadline("engine not running")
		},
	}
}

// reportRemoteEngine checks a non-local engine read-only. No local engine is
// started for it, and its being down is not a failure of this Mac.
func reportRemoteEngine(ctx context.Context, sc *engine.StepContext, cli string, ep containerEndpoint) {
	if sc.Runner.Run(ctx, runner.CmdSpec{Name: cli, Args: []string{"info"}, Timeout: 10 * time.Second}).ExitCode == 0 {
		sc.OK(fmt.Sprintf("Remote engine at %s is up (not managed by macup)", ep.Describe()))
		sc.AddHealth("Docker", "remote engine up")
		sc.SetHeadline("remote engine, not managed")
		return
	}
	sc.Warn(fmt.Sprintf("Docker points at %s, not this Mac, and it is unreachable; no local engine was started", ep.Describe()))
	sc.AddHealth("Docker", "remote engine unreachable")
	sc.SetHeadline("remote engine unreachable")
}

func startStoppedContainers(ctx context.Context, sc *engine.StepContext, cli, filter string, all []string) int {
	started := 0
	stateRes := sc.Runner.Run(ctx, runner.CmdSpec{
		Name: cli, Args: []string{"ps", "-a", "--filter", "name=" + filter, "--format", "{{.Names}} {{.State}}"}, Timeout: 15 * time.Second,
	})
	for _, line := range nonEmptyLines(stateRes.Output) {
		f := strings.Fields(line)
		if len(f) < 2 || f[1] == "running" {
			continue
		}
		if sc.RunCmd(ctx, runner.CmdSpec{Name: cli, Args: []string{"start", f[0]}, Timeout: 30 * time.Second}).ExitCode == 0 {
			sc.OK("Started " + f[0])
			started++
		} else {
			sc.Warn("Couldn't start " + f[0])
		}
	}
	// Ensure matched containers auto-restart.
	for _, c := range all {
		pol := firstLine(sc.Runner.Run(ctx, runner.CmdSpec{
			Name: cli, Args: []string{"inspect", "-f", "{{.HostConfig.RestartPolicy.Name}}", c}, Timeout: 5 * time.Second,
		}).Output)
		if pol != "no" {
			continue
		}
		if sc.Runner.Run(ctx, runner.CmdSpec{Name: cli, Args: []string{"update", "--restart", "unless-stopped", c}, Timeout: 10 * time.Second}).ExitCode == 0 {
			sc.Note("Set " + c + " to restart automatically")
		}
	}
	return started
}

func containersStep() *engine.Step {
	return &engine.Step{
		ID:            "containers",
		Name:          "Managed Docker containers",
		ShortName:     "Containers",
		Lane:          state.LaneServices,
		HardDependsOn: []string{"docker"},
		LocalOnly:     true,
		Autonomy:      engine.AutonomyInteractiveOnly,
		Detect: func(_ context.Context, r runner.Runner, cfg *config.Config) bool {
			if cfg.SkipDocker || cfg.IsStepDisabled("supabase-containers") || cfg.EffectiveContainerFilter() == "" {
				return false
			}
			_, err := r.LookPath(effectiveContainerCLI(r))
			return err == nil
		},
		Run: func(ctx context.Context, sc *engine.StepContext) {
			if sc.Config.SkipDocker {
				sc.CheckedEmpty()
				sc.Note("Skipped (skip_docker = true)")
				sc.SetHeadline("skipped")
				return
			}
			filter := sc.Config.EffectiveContainerFilter()
			if filter == "" {
				sc.CheckedEmpty()
				sc.Note("No container_filter configured")
				sc.SetHeadline("not configured")
				return
			}
			cli := effectiveContainerCLI(sc.Runner)
			if ep := resolveContainerEndpoint(ctx, sc.Runner, cli); !ep.Local {
				sc.Note(fmt.Sprintf("Skipped starting and checking containers matching '%s': %s points at %s, not this Mac", filter, cli, ep.Describe()))
				sc.SetHeadline("skipped (not a local engine)")
				return
			}
			// Always check live container engine status so `macup --only containers` works standalone.
			if !sc.Shared.IsDockerUp() && !dockerUp(ctx, sc.Runner) {
				sc.Note("Skipped (container engine not running)")
				sc.SetHeadline("skipped (engine not running)")
				return
			}
			sc.Shared.SetDockerUp(true)
			listAll := func(extra ...string) []string {
				args := []string{"ps", "-a", "--filter", "name=" + filter}
				args = append(args, extra...)
				args = append(args, "--format", "{{.Names}}")
				res := sc.Runner.Run(ctx, runner.CmdSpec{Name: cli, Args: args, Timeout: 15 * time.Second})
				return nonEmptyLines(res.Output)
			}
			settle := func() {
				for k := 0; k < 12; k++ {
					if ctx.Err() != nil {
						return
					}
					restarting := listAll("--filter", "status=restarting")
					if len(restarting) == 0 {
						return
					}
					sc.SetActivity("waiting for " + plural(len(restarting), "restarting container", "restarting containers") + "…")
					if !sleepCtx(ctx, 5*time.Second) {
						return
					}
				}
			}

			settle()
			all := listAll()
			if len(all) == 0 {
				sc.Fail("No containers matching '" + filter + "'")
				sc.AddFix(cli + " ps -a")
				sc.AddHealth("Containers", "no matching containers")
				sc.SetHeadline("no containers")
				return
			}

			started := 0
			if !sc.DryRun {
				started = startStoppedContainers(ctx, sc, cli, filter, all)
				settle()
			}

			running := nonEmptyLines(sc.Runner.Run(ctx, runner.CmdSpec{
				Name: cli, Args: []string{"ps", "--filter", "name=" + filter, "--format", "{{.Names}}"}, Timeout: 15 * time.Second,
			}).Output)
			want := len(all)
			if sc.Config.ExpectedContainers > 0 {
				want = sc.Config.ExpectedContainers
			}
			if len(running) >= want {
				up := fmt.Sprintf("%d/%s running", len(running), plural(want, "container", "containers"))
				sc.OK(up)
				sc.AddHealth("Containers", up)
			} else {
				sc.Fail(fmt.Sprintf("Only %d/%s running (filter: %s)", len(running), plural(want, "container", "containers"), filter))
				sc.AddFix(cli + " ps -a --filter name=" + filter)
				sc.AddHealth("Containers", fmt.Sprintf("only %d/%s running", len(running), plural(want, "container", "containers")))
			}
			hl := fmt.Sprintf("%d/%d running", len(running), want)
			if started > 0 {
				hl += fmt.Sprintf(" · started %d", started)
			}
			sc.SetHeadline(hl)
		},
	}
}
