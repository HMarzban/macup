package automate

import (
	"context"
	"os"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

func TestLaunchdControlFailures(t *testing.T) {
	type control func(context.Context, runner.Runner) error
	install := func(ctx context.Context, r runner.Runner) error {
		return InstallAgent(ctx, r, "/fixture/macup", t.TempDir(), nil)
	}
	for _, tc := range []struct {
		name               string
		run                control
		fail               string
		printExit          int
		wantError, removed bool
	}{
		{"pause disable rejected", PauseAgent, "disable", 0, true, false},
		{"pause still loaded", PauseAgent, "bootout", 0, true, false},
		{"pause already unloaded", PauseAgent, "bootout", 113, false, false},
		{"pause status unknown", PauseAgent, "bootout", 1, true, false},
		{"resume status unknown", ResumeAgent, "", 1, true, false},
		{"resume rejected while loaded", ResumeAgent, "enable", 0, true, false},
		{"resume bootstrap failure", ResumeAgent, "bootstrap", 113, true, false},
		{"resume already loaded", ResumeAgent, "bootstrap", 0, false, false},
		{"uninstall still loaded", UninstallAgent, "bootout", 0, true, false},
		{"uninstall already unloaded", UninstallAgent, "bootout", 113, false, true},
		{"uninstall status unknown", UninstallAgent, "bootout", 1, true, false},
		{"install new service", install, "bootout", 113, false, false},
		{"install enable rejected", install, "enable", 113, true, false},
		{"install replace rejected", install, "bootout", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("MACUP_LAUNCHAGENTS_DIR", t.TempDir())
			if err := os.WriteFile(PlistPath(), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			r := &mockRunner{handler: func(s runner.CmdSpec) runner.Result {
				if s.Name != "/bin/launchctl" || len(s.Args) < 2 {
					t.Fatal("unexpected command")
				}
				switch s.Args[0] {
				case "print":
					if s.Args[1] != serviceTarget() {
						t.Fatal("wrong job inspected")
					}
					return runner.Result{ExitCode: tc.printExit}
				case tc.fail:
					return runner.Result{ExitCode: 5, Output: "operation failed"}
				case "bootstrap":
					if tc.printExit == 0 {
						return runner.Result{ExitCode: 5, Output: "already loaded"}
					}
				}
				return runner.Result{}
			}}
			err := tc.run(t.Context(), r)
			_, statErr := os.Stat(PlistPath())
			if (err != nil) != tc.wantError || os.IsNotExist(statErr) != tc.removed {
				t.Errorf("error=%v, plist removed=%v", err, os.IsNotExist(statErr))
			}
		})
	}
}
