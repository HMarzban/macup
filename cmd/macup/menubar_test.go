package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
)

func TestMenuSnapshots(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Team.PrefetchOnly = true
	cfg.Schedule.Mode = "smart-apply"
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	p := &state.PendingStatus{CheckedAt: time.Date(2001, 1, 2, 3, 4, 0, 0, time.UTC)}
	save := func() {
		t.Helper()
		if err := store.SavePending(p); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func(flags cliFlags) string {
		t.Helper()
		code, out := captureStdout(t, func() int { return cmdMenuBar(cfg, store, flags) })
		if code != 0 || strings.Contains(out, "private") || !strings.Contains(out, "prefetch") {
			t.Fatalf("snapshot returned %d: %q", code, out)
		}
		if flags.plain || flags.dryRun {
			assertPure7BitASCII(t, "menu", out)
		}
		return out
	}
	save()
	for _, flags := range []cliFlags{{plain: true}, {dryRun: true}, {jsonOut: true}} {
		out := snapshot(flags)
		if strings.Contains(out, "No pending updates") || !strings.Contains(out, "refresh needed") {
			t.Errorf("stale check looked clean: %q", out)
		}
	}
	p.Incomplete = true
	p.Entries = []state.PendingEntry{{Kind: "formula", Name: "private", Critical: true, HighCVE: true}}
	save()
	if out := snapshot(cliFlags{plain: true}); !strings.Contains(out, "^1!") || !strings.Contains(out, "Partial check") {
		t.Errorf("missing partial status: %q", out)
	}
	p.LastRollbackNote = "private\x1b[31m\u202e"
	save()
	for _, plain := range []bool{false, true} {
		var got menuSnapshot
		out := snapshot(cliFlags{plain: plain, jsonOut: true})
		if err := json.Unmarshal([]byte(out), &got); err != nil || got.Headline != "Automatic rollback recorded" || got.Security != 1 || !strings.HasSuffix(got.Badge, "1!") {
			t.Errorf("rollback: %q, %v", out, err)
		}
	}
}

// Exercise the embedded JXA with real NSMenuItems and selectors. Keep run()
// private so even a broken test cannot create an NSStatusItem or open Terminal.
func TestMenuController(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires macOS JavaScript for Automation")
	}
	t.Setenv("HOME", t.TempDir())
	script := "const install = (function() {\n" + menuScript + "\nreturn installMenu })()\n" + `
function run() {
    const status = {button: {}}
    let quit = false, busy = false, stopped = false, openStatus = 0, throwOpen = false, asyncOpen = false
    const calls = []
    let result = '{"badge":"↑2!","headline":"2 pending","security":1,"security_checks_enabled":true,"snoozed":3,"mode":"off","checked":"Jan 2"}'
    function launch(args, output) {
        calls.push(args.join(" "))
        if (args[0] === "open") {
            if (throwOpen) throw new Error("spawn failed")
            if (asyncOpen) {
                const job = {running: true, terminationStatus: openStatus, get terminate() { stopped = true }}
                $.NSTimer.scheduledTimerWithTimeIntervalRepeatsBlock(0.05, false, function() { job.running = false })
                return job
            }
            return {running: false, terminationStatus: openStatus, get terminate() { stopped = true }}
        }
        if (output) {
            output.fileHandleForWriting.writeData($(result).dataUsingEncoding($.NSUTF8StringEncoding))
            output.fileHandleForWriting.closeFile
        }
        return {running: busy, terminationStatus: 0, get terminate() { stopped = true }}
    }
    install({terminate: function(){ quit = true }}, status, launch)
    const menu = status.menu
    function check(value, what) { if (!value) throw new Error(what) }
    function click(i) {
        const item = menu.itemAtIndex(i)
        check(item.enabled, "disabled menu item")
        item.target[item.action.slice(0, -1)](item)
    }
    function finish(expected) {
        const end = $.NSDate.dateWithTimeIntervalSinceNow(2)
        while (status.button.title !== expected && end.timeIntervalSinceNow > 0)
            $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.02))
        check(status.button.title === expected, status.button.title)
    }
    click(10)
    finish("macup ↑2!")
    check(calls.join(",") === "menubar --json", "duplicate refresh")
    check(status.button.accessibilityLabel.includes("2 pending"), "accessibility")
    check(menu.itemAtIndex(1).title.js === "Security findings: 1 · 3 snoozed", "counts")
    result = "bad json"
    click(10)
    finish("macup ?")
    check(menu.itemAtIndex(0).title.js === "Status unavailable", "failure")
    check(!menu.itemAtIndex(1).title.js.includes("snoozed"), "stale counts")
    result = '{"badge":"","headline":"No pending updates","security":0,"snoozed":0,"mode":"off","checked":"Jan 2"}'
    click(10)
    finish("macup")
    check(menu.itemAtIndex(1).title.js.includes("checks unconfirmed"), "old cache")
    for (let i = 4; i < 9; i++) click(i)
    openStatus = 1
    click(4)
    check(menu.itemAtIndex(2).title.js === "Unable to open macup", "sync open failure")
    menu.itemAtIndex(2).title = "ok"
    asyncOpen = true
    click(4)
    const openEnd = $.NSDate.dateWithTimeIntervalSinceNow(2)
    while (menu.itemAtIndex(2).title.js !== "Unable to open macup" && openEnd.timeIntervalSinceNow > 0)
        $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.02))
    check(menu.itemAtIndex(2).title.js === "Unable to open macup", "async open failure")
    menu.itemAtIndex(2).title = "ok"
    asyncOpen = false
    openStatus = 0
    throwOpen = true
    click(4)
    check(menu.itemAtIndex(2).title.js === "Unable to open macup", "thrown open failure")
    throwOpen = false
    menu.itemAtIndex(4).tag = -1
    click(4)
    busy = true
    click(10)
    click(11)
    check(quit && stopped, "quit during refresh")
    return calls.join("\n")
}`
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script, "--").Output()
	if failure, ok := err.(*exec.ExitError); ok {
		t.Fatalf("JXA: %v: %s", err, failure.Stderr)
	}
	want := strings.Repeat("menubar --json\n", 3) + `open -- macup://plan
open -- macup://check
open -- macup://attention
open -- macup://autopilot
open -- macup://rollback
open -- macup://plan
open -- macup://plan
open -- macup://plan
menubar --json`
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("menu actions: %v\n%s", err, out)
	}
}

func TestResolveMenuBarBinary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// 1. Prefers stable binary path over versioned os.Executable().
	got, err := resolveMenuBarBinary(
		func(string) string { return "/opt/homebrew/bin/macup" },
		func() (string, error) { return "/opt/homebrew/Caskroom/macup/6.3.0/macup", nil },
	)
	if err != nil || got != "/opt/homebrew/bin/macup" {
		t.Fatalf("stable path not preferred: got=%q err=%v", got, err)
	}

	// 2. Falls back to os.Executable() when stable resolver returns empty or relative path.
	for _, badStable := range []string{"", "   ", "relative/macup"} {
		got, err = resolveMenuBarBinary(
			func(string) string { return badStable },
			func() (string, error) { return "/usr/local/bin/macup", nil },
		)
		if err != nil || got != "/usr/local/bin/macup" {
			t.Fatalf("fallback failed for stable=%q: got=%q err=%v", badStable, got, err)
		}
	}

	// 3. Fails closed when neither resolver yields an absolute path.
	if got, err = resolveMenuBarBinary(
		func(string) string { return "" },
		func() (string, error) { return "", errors.New("boom") },
	); err == nil || got != "" {
		t.Fatalf("expected error when both resolvers fail, got=%q err=%v", got, err)
	}
	if got, err = resolveMenuBarBinary(
		func(string) string { return "macup" },
		func() (string, error) { return "macup", nil },
	); err == nil || got != "" {
		t.Fatalf("expected error for non-absolute paths, got=%q err=%v", got, err)
	}

	// 4. Symlinked stable path maps a versioned Caskroom executable to the stable symlink.
	caskDir := filepath.Join(home, "Caskroom", "macup", "6.3.0")
	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(caskDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(localBin, 0o700); err != nil {
		t.Fatal(err)
	}
	versionedBin := filepath.Join(caskDir, "macup")
	if err := os.WriteFile(versionedBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stableLink := filepath.Join(localBin, "macup")
	if err := os.Symlink(versionedBin, stableLink); err != nil {
		t.Fatal(err)
	}
	got, err = resolveMenuBarBinary(
		func(string) string { return automate.ResolveStableBinaryPath(versionedBin) },
		func() (string, error) { return versionedBin, nil },
	)
	if err != nil || got != stableLink {
		t.Fatalf("caskroom symlink resolved to %q (err=%v), want %q", got, err, stableLink)
	}

	// 5. Real production resolvers succeed without launching a GUI.
	if got, err = resolveMenuBarBinary(automate.ResolveStableBinaryPath, os.Executable); err != nil || !filepath.IsAbs(got) {
		t.Fatalf("production resolver failed: got=%q err=%v", got, err)
	}

	// 6. osascript command leaves Stderr nil so cmd.Output() captures headless AppKit noise cleanly.
	cmd := menuBarCommand(context.Background(), "/opt/homebrew/bin/macup")
	if cmd.Stderr != nil || cmd.Path != "/usr/bin/osascript" || cmd.Args[len(cmd.Args)-1] != "/opt/homebrew/bin/macup" {
		t.Fatalf("unexpected menuBarCommand config: path=%q args=%v stderr=%v", cmd.Path, cmd.Args, cmd.Stderr)
	}
}
