package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// launchctlFake answers launchctl and records what was asked.
type launchctlFake struct {
	runner.Runner
	calls     []string
	agentPID  string
	bootstrap int // exit code of bootstrap
	notLoaded bool
}

func (f *launchctlFake) Run(ctx context.Context, spec runner.CmdSpec) runner.Result {
	if spec.Name != "/bin/launchctl" {
		return runner.Result{}
	}
	f.calls = append(f.calls, strings.Join(spec.Args, " "))
	switch spec.Args[0] {
	case "print":
		if f.notLoaded {
			return runner.Result{ExitCode: 113}
		}
		if f.agentPID != "" {
			return runner.Result{Output: "\tpid = " + f.agentPID + "\n"}
		}
	case "bootstrap":
		return runner.Result{ExitCode: f.bootstrap}
	}
	return runner.Result{}
}

func (f *launchctlFake) LookPath(name string) (string, error) { return "/usr/bin/" + name, nil }

func (f *launchctlFake) did(action string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, action+" ") {
			return true
		}
	}
	return false
}

func scheduleFixture(t *testing.T) (*config.Config, *state.Store) {
	t.Helper()
	home := isolatedCLIHome(t)
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(home, "config.toml")
	cfg.StateDir, cfg.LogDir = filepath.Join(home, "state"), filepath.Join(home, "logs")
	writeAgentPlist(t, filepath.Join(home, "bin", "macup"))
	return cfg, state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
}

// Stopping the agent in the middle of a run would cut an upgrade in half.
func TestScheduleLeavesARunningAgentAlone(t *testing.T) {
	for _, action := range []string{"pause", "uninstall"} {
		t.Run(action, func(t *testing.T) {
			cfg, store := scheduleFixture(t)
			lock, err := store.AcquireLock()
			if err != nil {
				t.Fatal(err)
			}
			defer lock.Release()
			fake := &launchctlFake{agentPID: "4242"}
			code := cmdSchedule(context.Background(), cfg, store, fake, cliFlags{subcmd: "schedule", subArgs: []string{action}})
			if code == 0 || fake.did("bootout") || fake.did("disable") {
				t.Fatalf("code=%d calls=%v", code, fake.calls)
			}
			if _, err := os.Stat(automate.PlistPath()); err != nil {
				t.Fatalf("the plist must stay: %v", err)
			}
		})
	}
	t.Run("off keeps the running job", func(t *testing.T) {
		cfg, store := scheduleFixture(t)
		lock, err := store.AcquireLock()
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		fake := &launchctlFake{agentPID: "4242"}
		err = applyScheduleMode(context.Background(), cfg, fake, "off")
		if err == nil || fake.did("bootout") || cfg.Schedule.Mode != "off" {
			t.Fatalf("err=%v mode=%s calls=%v", err, cfg.Schedule.Mode, fake.calls)
		}
	})
	t.Run("a manual run does not block pause", func(t *testing.T) {
		cfg, store := scheduleFixture(t)
		lock, err := store.AcquireLock()
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		fake := &launchctlFake{}
		if code := cmdSchedule(context.Background(), cfg, store, fake, cliFlags{subcmd: "schedule", subArgs: []string{"pause"}}); code != 0 || !fake.did("bootout") {
			t.Fatalf("code=%d calls=%v", code, fake.calls)
		}
	})
}

// kickstart -k kills a pass that is already running.
func TestScheduleRunNowDoesNotKillARunningPass(t *testing.T) {
	cfg, store := scheduleFixture(t)
	fake := &launchctlFake{}
	if code := cmdSchedule(context.Background(), cfg, store, fake, cliFlags{subcmd: "schedule", subArgs: []string{"run-now"}}); code != 0 {
		t.Fatalf("code=%d calls=%v", code, fake.calls)
	}
	if !fake.did("kickstart") || strings.Contains(strings.Join(fake.calls, "\n"), "-k") {
		t.Fatalf("calls=%v", fake.calls)
	}
}

// A failed enable must not leave smart-apply saved for an agent that is not there.
func TestFailedInstallLeavesModeAndAgentUnchanged(t *testing.T) {
	for _, via := range []string{"schedule install", "apply mode"} {
		t.Run(via, func(t *testing.T) {
			cfg, store := scheduleFixture(t)
			if err := os.Remove(automate.PlistPath()); err != nil {
				t.Fatal(err)
			}
			fake := &launchctlFake{bootstrap: 5}
			if via == "schedule install" {
				if code := cmdSchedule(context.Background(), cfg, store, fake, cliFlags{subcmd: "schedule", subArgs: []string{"install", "--mode", "smart-apply"}}); code == 0 {
					t.Fatal("want a failure")
				}
			} else if err := applyScheduleMode(context.Background(), cfg, fake, "smart-apply"); err == nil {
				t.Fatal("want a failure")
			}
			if cfg.Schedule.Mode != "prefetch" {
				t.Errorf("mode = %q", cfg.Schedule.Mode)
			}
			if data, err := os.ReadFile(cfg.ConfigPath); err == nil && strings.Contains(string(data), "smart-apply") {
				t.Errorf("smart-apply was saved:\n%s", data)
			}
			if _, err := os.Stat(automate.PlistPath()); !os.IsNotExist(err) {
				t.Errorf("plist left behind: %v", err)
			}
		})
	}
}

// Both autopilot pause paths refuse like `schedule pause` does.
func TestAutopilotPauseLeavesARunningAgentAlone(t *testing.T) {
	cfg, store := scheduleFixture(t)
	lock, err := store.AcquireLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	fake := &launchctlFake{agentPID: "4242"}
	prev := autopilotRunner
	autopilotRunner = func(*runner.ExecRunner) runner.Runner { return fake }
	t.Cleanup(func() { autopilotRunner = prev })

	code := cmdAutopilot(context.Background(), cfg, store, nil, nil, cliFlags{subcmd: "autopilot", subArgs: []string{"pause"}, plain: true})
	_, err = buildAutopilotActions(context.Background(), cfg, store, nil, nil, nil).TogglePause(true)
	if code == 0 || err == nil || fake.did("bootout") || fake.did("disable") {
		t.Fatalf("code=%d err=%v calls=%v", code, err, fake.calls)
	}
}

func TestFailedResumeLeavesModeUnchanged(t *testing.T) {
	cfg, _ := scheduleFixture(t)
	bin := filepath.Join(os.Getenv("HOME"), "bin", "macup")
	writeFiles(t, map[string]string{bin: "#!/bin/sh\n"})
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := &launchctlFake{notLoaded: true, bootstrap: 5}
	if err := applyScheduleMode(context.Background(), cfg, fake, "smart-apply"); err == nil || !fake.did("bootstrap") {
		t.Fatalf("err=%v calls=%v", err, fake.calls)
	}
	data, err := os.ReadFile(cfg.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Schedule.Mode != "prefetch" || !strings.Contains(string(data), `mode = "prefetch"`) {
		t.Fatalf("mode=%q config:\n%s", cfg.Schedule.Mode, data)
	}
}
