package providers

import (
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// jsonFeeds serves fixed bodies for URL substrings and fails everything else.
func jsonFeeds(bodies map[string]string) *runner.FeedClient { return stubFeeds(true, bodies) }

// writableFeeds is jsonFeeds for code that persists its own cache.
func writableFeeds(bodies map[string]string) *runner.FeedClient { return stubFeeds(false, bodies) }

func stubFeeds(readOnly bool, bodies map[string]string) *runner.FeedClient {
	return runner.NewFeedClient(runner.FeedClientOptions{
		ReadOnly: readOnly,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			for sub, body := range bodies {
				if strings.Contains(req.URL.String(), sub) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader(body)),
						Request:    req,
					}, nil
				}
			}
			return &http.Response{StatusCode: http.StatusNotFound, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
		})},
	})
}

// buildGoTools compiles real binaries from a throwaway git repo so their
// buildinfo carries exactly what the Go toolchain stamps: a tagged release,
// a commit past the tag, an edited work tree, and a build without VCS data.
func buildGoTools(t *testing.T, gobin string) {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not available")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	src := t.TempDir()
	mkFile(t, filepath.Join(src, "go.mod"), "module example.com/tool\n\ngo 1.26\n", 0o644)
	mkFile(t, filepath.Join(src, "main.go"), "package main\n\nfunc main() {}\n", 0o644)
	run := func(bin string, args ...string) {
		cmd := exec.Command(bin, args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(),
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
			"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=", "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", bin, args, err, out)
		}
	}
	build := func(name, vcs string) {
		run(goBin, "build", "-buildvcs="+vcs, "-o", filepath.Join(gobin, name), ".")
	}
	mkDir(t, gobin)
	run(git, "init", "-q")
	run(git, "add", ".")
	run(git, "commit", "-q", "-m", "one")
	run(git, "tag", "v1.2.0")
	build("tagged", "true")
	build("novcs", "false")
	mkFile(t, filepath.Join(src, "main.go"), "package main\n\nfunc main() { println() }\n", 0o644)
	build("dirty", "true")
	run(git, "commit", "-q", "-am", "two")
	build("ahead", "true")
}

func goToolsTestEnv(t *testing.T, gobin string) (*config.Config, string) {
	t.Helper()
	home := isolateEcosystemEnv(t)
	goShim := filepath.Join(home, "bin", "go")
	mkExec(t, goShim)
	t.Setenv("GOBIN", gobin)
	cfg := testIsolatedConfig(t)
	cfg.UpdateGoTools = true
	cfg.AutoRetryTransient = false
	return cfg, goShim
}

func runGoTools(t *testing.T, cfg *config.Config, r runner.Runner, feeds *runner.FeedClient) state.StepRecord {
	t.Helper()
	rec := engine.Execute(t.Context(), engine.Options{
		Steps:  []*engine.Step{goToolsStep()},
		Runner: r,
		Feeds:  feeds,
		Config: cfg,
	})
	return rec.Steps[0]
}

func installedTargets(r *ecoMockRunner) []string {
	var out []string
	for _, s := range r.recordedSpecs() {
		if len(s.Args) > 0 && s.Args[0] == "install" {
			out = append(out, s.Args[len(s.Args)-1])
		}
	}
	return out
}

func TestGoToolsNeverReplaceLocalBuilds(t *testing.T) {
	gobin := filepath.Join(t.TempDir(), "gobin")
	buildGoTools(t, gobin)
	cfg, goShim := goToolsTestEnv(t, gobin)
	r := fnRunner("go", goShim, func(runner.CmdSpec) runner.Result { return runner.Result{} })
	sr := runGoTools(t, cfg, r, jsonFeeds(map[string]string{"example.com/tool/@latest": `{"Version":"v1.3.0"}`}))

	if got := installedTargets(r); len(got) != 1 || got[0] != "example.com/tool@latest" {
		t.Fatalf("only the tagged release build may be reinstalled, got installs %v", got)
	}
	log := strings.Join(sr.Notes, "\n")
	for _, name := range []string{"ahead", "dirty", "novcs"} {
		if !strings.Contains(log, name) {
			t.Errorf("skipped local build %q must be named, got notes %q", name, sr.Notes)
		}
	}
}

func TestGoToolsInstallOnlyNewerReleases(t *testing.T) {
	gobin := filepath.Join(t.TempDir(), "gobin")
	buildGoTools(t, gobin)
	for _, name := range []string{"ahead", "dirty", "novcs"} {
		if err := os.Remove(filepath.Join(gobin, name)); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		latest  string
		install bool
	}{
		{"v1.1.9", false},
		{"v1.2.0", false},
		{"v1.2.0-rc.1", false},
		{"v0.0.0-20260101000000-abcdefabcdef", false},
		{"not-a-version", false},
		{"v1.2.1", true},
		{"v1.10.0", true},
	}
	for _, tc := range tests {
		t.Run(tc.latest, func(t *testing.T) {
			cfg, goShim := goToolsTestEnv(t, gobin)
			r := fnRunner("go", goShim, func(runner.CmdSpec) runner.Result { return runner.Result{} })
			runGoTools(t, cfg, r, jsonFeeds(map[string]string{"/@latest": `{"Version":"` + tc.latest + `"}`}))
			if got := len(installedTargets(r)) == 1; got != tc.install {
				t.Errorf("installed v1.2.0 with latest %s: install=%v, want %v", tc.latest, got, tc.install)
			}
		})
	}
}

// Private modules and custom GOPROXY settings are not visible on the public
// proxy: ask the user's own go command, and never install blind.
func TestGoToolsAskGoListWhenProxyCannotAnswer(t *testing.T) {
	gobin := filepath.Join(t.TempDir(), "gobin")
	buildGoTools(t, gobin)
	for _, name := range []string{"ahead", "dirty", "novcs"} {
		if err := os.Remove(filepath.Join(gobin, name)); err != nil {
			t.Fatal(err)
		}
	}
	listRunner := func(goShim string, res runner.Result) *ecoMockRunner {
		return fnRunner("go", goShim, func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "list" {
				return res
			}
			return runner.Result{}
		})
	}

	cfg, goShim := goToolsTestEnv(t, gobin)
	r := listRunner(goShim, runner.Result{Stdout: `{"Path":"example.com/tool","Version":"v1.3.0"}`, Output: `{"Path":"example.com/tool","Version":"v1.3.0"}`})
	runGoTools(t, cfg, r, jsonFeeds(nil))
	if got := installedTargets(r); len(got) != 1 {
		t.Errorf("go list reported v1.3.0: want one install, got %v", got)
	}

	cfg, goShim = goToolsTestEnv(t, gobin)
	r = listRunner(goShim, runner.Result{ExitCode: 1, Output: "go: module lookup disabled by GOPROXY=off"})
	sr := runGoTools(t, cfg, r, jsonFeeds(nil))
	if got := installedTargets(r); len(got) != 0 {
		t.Errorf("latest unknown: must not install, got %v", got)
	}
	if !sr.Incomplete || !strings.Contains(sr.Summary, "not checked") {
		t.Errorf("latest unknown must read as not checked, got incomplete=%v summary=%q", sr.Incomplete, sr.Summary)
	}
}
