package providers

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

const formulaAndCaskJSON = `{"formulae":[{"name":"gh","installed_versions":["2.62.0"],"current_version":"2.63.2"}],` +
	`"casks":[{"name":"zoom","installed_versions":["1.0"],"current_version":"2.0"}]}`

// runBrewUpgradeWithSudo runs the upgrade step with a fake brew and sudo and
// returns the order of password prompts and brew mutations.
func runBrewUpgradeWithSudo(t *testing.T, outdated, caskArtifact string, warmTicket bool) (events []string, envs []string) {
	t.Helper()
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = false
	cfg.DeferRunningApps = false

	ticket := filepath.Join(t.TempDir(), "ticket")
	if warmTicket {
		if err := os.WriteFile(ticket, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sudoBin := filepath.Join(t.TempDir(), "sudo")
	script := "#!/bin/sh\nif [ \"$1\" = \"-n\" ]; then [ -f '" + ticket + "' ]; exit $?; fi\nif [ \"$1\" = \"-k\" ]; then /bin/rm -f '" + ticket + "'; fi\nexit 0\n"
	if err := os.WriteFile(sudoBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	sudo := runner.NewSudoManager(t.TempDir(), false, false, true)
	sudo.SetExecPathForTesting(sudoBin)
	sudo.SetInTUIAuth(make(chan struct{}), func(context.Context, string) bool {
		events = append(events, "password prompt")
		return os.WriteFile(ticket, nil, 0o600) == nil
	})
	defer sudo.Stop()

	mr := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) == 0 {
			return runner.Result{}
		}
		switch spec.Args[0] {
		case "outdated":
			return runner.Result{Output: outdated}
		case "info":
			return runner.Result{Output: `{"casks":[{"token":"zoom","artifacts":[{"` + caskArtifact + `":["x"]}]}]}`}
		case "upgrade", "install", "reinstall":
			events = append(events, "brew "+strings.Join(spec.Args, " "))
			envs = append(envs, strings.Join(spec.Env, " "))
		}
		return runner.Result{}
	}}
	brew := &BrewEnv{Bin: "/nonexistent/brew", Prefix: t.TempDir()}
	st := brewUpgradeStep(brew)
	st.DependsOn = nil
	engine.Execute(context.Background(), engine.Options{
		Steps: []*engine.Step{st}, Config: cfg, Runner: mr, Sudo: sudo,
	})
	return events, envs
}

func TestBrewUpgradeAsksForSudoBeforeUpgradingWhenACaskNeedsIt(t *testing.T) {
	events, _ := runBrewUpgradeWithSudo(t, formulaAndCaskJSON, "pkg", false)
	if len(events) == 0 || events[0] != "password prompt" {
		t.Errorf("want the prompt before the first upgrade, got %v", events)
	}
	if !brewUpgradeStep(&BrewEnv{}).SudoOnDemand {
		t.Error("brew-upgrade must not ask for a password before the run")
	}
}

func TestBrewUpgradeNeverAsksForSudoWhenNothingNeedsIt(t *testing.T) {
	events, envs := runBrewUpgradeWithSudo(t, formulaAndCaskJSON, "app", true)
	if slices.Contains(events, "password prompt") {
		t.Errorf("no cask needs sudo, got %v", events)
	}
	for _, e := range envs {
		// Without this variable Homebrew resets any leftover ticket itself.
		if strings.Contains(e, "HOMEBREW_SUDO_CHECKED") {
			t.Errorf("must not ask Homebrew to keep a ticket this run never needed: %q", e)
		}
	}
}

// Declining the password skips the casks that need it. They did not fail.
func TestDeclinedPasswordSkipsAdminCasks(t *testing.T) {
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories, cfg.DeferRunningApps = false, false

	sudoBin := filepath.Join(t.TempDir(), "sudo")
	if err := os.WriteFile(sudoBin, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sudo := runner.NewSudoManager(t.TempDir(), false, false, true)
	sudo.SetExecPathForTesting(sudoBin)
	asked := 0
	sudo.SetInTUIAuth(make(chan struct{}), func(context.Context, string) bool { asked++; return false })
	defer sudo.Stop()

	outdated := `{"formulae":[],"casks":[{"name":"zoom","installed_versions":["1.0"],"current_version":"2.0"},` +
		`{"name":"docker","installed_versions":["4.0"],"current_version":"4.1"}]}`
	var mutations []string
	mr := &mockStepRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) == 0 {
			return runner.Result{}
		}
		switch spec.Args[0] {
		case "outdated":
			return runner.Result{Output: outdated}
		case "info":
			return runner.Result{Output: `{"casks":[{"token":"zoom","artifacts":[{"pkg":["x"]}]},{"token":"docker","artifacts":[{"pkg":["x"]}]}]}`}
		case "upgrade", "install", "reinstall":
			mutations = append(mutations, strings.Join(spec.Args, " "))
		}
		return runner.Result{}
	}}
	st := brewUpgradeStep(&BrewEnv{Bin: "/nonexistent/brew", Prefix: t.TempDir()})
	st.DependsOn = nil
	rec := engine.Execute(context.Background(), engine.Options{Steps: []*engine.Step{st}, Config: cfg, Runner: mr, Sudo: sudo})

	got := rec.Steps[0]
	if asked != 1 {
		t.Errorf("asked for the password %d times", asked)
	}
	if len(mutations) != 0 || len(got.FailedPackages) != 0 || got.Status == state.StatusFail {
		t.Errorf("skipped casks recorded as attempted or failed: brew=%v failed=%+v status=%v", mutations, got.FailedPackages, got.Status)
	}
	if len(got.DeferredCasks) != 2 || !got.DeferredCasks[0].NeedsSudo {
		t.Errorf("want both casks deferred as needing admin, got %+v", got.DeferredCasks)
	}
	var said []string
	for _, p := range got.Problems {
		said = append(said, p.Message)
	}
	want := "Skipped 2 apps that need admin: zoom, docker"
	if len(said) != 1 || said[0] != want {
		t.Errorf("problems = %q, want %q", said, want)
	}
}
