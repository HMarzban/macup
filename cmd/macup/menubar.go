package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/triage"
)

//go:embed menubar.js
var menuScript string

// Only fixed labels, numbers and dates cross the AppKit bridge. Refreshes use the
// same executable as the parent and never run a package manager.
type menuSnapshot struct {
	ChecksEnabled bool `json:"security_checks_enabled"`
	// CheckIncomplete says the last security check failed or could not confirm a fix.
	CheckIncomplete bool   `json:"security_check_incomplete"`
	Badge           string `json:"badge"`
	Headline        string `json:"headline"`
	Checked         string `json:"checked"`
	Mode            string `json:"mode"`
	Security        int    `json:"security"`
	Snoozed         int    `json:"snoozed"`
}

func menuStatus(cfg *config.Config, store *state.Store, now time.Time) (menuSnapshot, error) {
	p, proj, err := cachedFindings(store, now)
	if err != nil {
		return menuSnapshot{}, err
	}
	p.Alerts = currentAlerts(cfg, store)
	high, kev, _, _, _, _ := proj.SecurityCounts()
	n := len(proj.Actionable())
	refresh := proj.Incomplete || cfg.Team.CheckAgeReason(p.CheckedAt, now) != ""
	view := menuSnapshot{
		ChecksEnabled:   cfg.SecurityChecksEnabled() && p.SecurityChecksEnabled,
		CheckIncomplete: proj.SecurityUnverified(),
		Mode:            cfg.Team.EffectiveMode(cfg.Schedule.Mode),
		Security:        high + kev,
		Snoozed:         len(proj.Snoozed()),
		Badge:           proj.PromptBadge(promptNote(p), false),
		Headline:        fmt.Sprintf("%d pending", n),
	}
	broken, isBroken := criticalAlert(p.Alerts)
	switch {
	case isBroken:
		view.Headline = broken.Line()
	case p.LastRollbackNote != "":
		view.Headline = "Automatic rollback recorded"
	case p.CheckedAt.IsZero():
		view.Headline = "No check recorded"
	case proj.Incomplete:
		view.Headline = fmt.Sprintf("Partial check (%d pending)", n)
	case refresh && n == 0:
		view.Headline = "Run a new check"
	case n == 0:
		view.Headline = "No pending updates"
	}
	if !p.CheckedAt.IsZero() {
		view.Checked = p.CheckedAt.Local().Format("Jan 2, 2006 15:04")
		if refresh && (cfg.Team.CheckAgeReason(p.CheckedAt, now) != "" || !triage.OnlyUnconfirmed(proj.Sources)) {
			view.Checked += " (refresh needed)"
		}
	}
	if refresh && view.Badge == "" {
		view.Badge = "?"
	}
	return view, nil
}

func resolveMenuBarBinary(resolveStable func(string) string, executable func() (string, error)) (string, error) {
	if resolveStable != nil {
		if exe := strings.TrimSpace(resolveStable("")); filepath.IsAbs(exe) {
			return exe, nil
		}
	}
	if executable != nil {
		if exe, err := executable(); err == nil && filepath.IsAbs(exe) {
			return exe, nil
		}
	}
	return "", fmt.Errorf("cannot resolve executable")
}

func cmdMenuBar(cfg *config.Config, store *state.Store, fl cliFlags) int {
	if fl.jsonOut || fl.plain || fl.dryRun {
		view, err := menuStatus(cfg, store, time.Now())
		if err != nil {
			fmt.Fprintln(os.Stderr, "macup menubar:", err)
			return 1
		}
		if fl.plain || !fl.jsonOut {
			view.Badge = state.ToASCIIPlain(view.Badge)
		}
		if fl.jsonOut {
			return printJSON(view)
		}
		checked := ""
		if view.Checked != "" {
			checked = " | Checked " + view.Checked
		}
		security := fmt.Sprintf("Security findings: %d", view.Security)
		if !view.ChecksEnabled || view.CheckIncomplete {
			security += " (checks unconfirmed)"
		}
		fmt.Printf("%s | %s | %s | %d snoozed | %s%s\n", strings.TrimSpace("macup "+view.Badge), view.Headline, security, view.Snoozed, view.Mode, checked)
		return 0
	}
	exe, err := resolveMenuBarBinary(automate.ResolveStableBinaryPath, os.Executable)
	if err != nil {
		fmt.Fprintln(os.Stderr, "macup menubar: cannot resolve executable")
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	defer cancel()
	// Leave cmd.Stderr unset so cmd.Output() captures any AppKit/WindowServer stderr
	// internally instead of leaking raw macOS abort output on headless/SSH sessions.
	cmd := menuBarCommand(ctx, exe)
	// Without a graphical session, AppKit can exit successfully before it creates the item.
	ready, err := cmd.Output()
	if ctx.Err() != nil {
		return 0
	}
	if err != nil || string(ready) != "ready" {
		fmt.Fprintln(os.Stderr, "macup menubar: cannot run in this session. Try macup menubar --plain.")
		return 1
	}
	return 0
}

func menuBarCommand(ctx context.Context, exe string) *exec.Cmd {
	return exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", menuScript, "--", exe)
}
