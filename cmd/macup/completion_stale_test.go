package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// The copy `completion install` wrote never updates itself and shadows the cask's.
func TestDoctorReportsAStaleCompletionCopy(t *testing.T) {
	home := isolatedCLIHome(t)
	t.Setenv("ZDOTDIR", "")
	t.Setenv("PATH", "/usr/bin:/bin")
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(home, "config.toml")
	cfg.StateDir, cfg.LogDir = filepath.Join(home, "state"), filepath.Join(home, "logs")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	pathCheck := func() ui.DoctorCheck {
		for _, c := range runDoctorReport(context.Background(), cfg, store, &launchctlFake{}, nil).Checks {
			if c.Name == "PATH & completions" {
				return c
			}
		}
		t.Fatal("no PATH check")
		return ui.DoctorCheck{}
	}

	dest, _, err := installShellCompletion("zsh")
	if err != nil {
		t.Fatal(err)
	}
	if got := pathCheck(); got.Status != state.StatusOK {
		t.Fatalf("a current copy is fine: %+v", got)
	}

	if err := os.WriteFile(dest, []byte("#compdef macup\n# from an older release\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := pathCheck()
	if got.Status != state.StatusWarn || !strings.Contains(got.Detail, "~/.zsh/completions/_macup") || got.Fix != "macup completion install zsh" {
		t.Fatalf("stale copy: %+v", got)
	}
}
