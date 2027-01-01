package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

func TestV631CmdSettingsJSONAndValidation(t *testing.T) {
	origPrefs := ui.ActiveUIPrefs()
	t.Cleanup(func() { ui.SetUIPrefs(origPrefs) })

	dir := isolatedCLIHome(t)
	cfgPath := filepath.Join(dir, "config.toml")
	t.Setenv("MACUP_CONFIG", cfgPath)

	cfg := config.Default()
	cfg.ConfigPath = cfgPath

	// 1. Mutating subcommands with --json must persist AND emit clean JSON.
	mutCases := []struct {
		args    []string
		wantKey string
		wantVal any
	}{
		{[]string{"settings", "theme", "tokyo", "--json"}, "theme", "tokyo"},
		{[]string{"settings", "brand", "rocket", "--json"}, "brand_icon", "rocket"},
		{[]string{"settings", "icons", "ascii", "--json"}, "icons", "ascii"},
		{[]string{"settings", "density", "compact", "--json"}, "ui_density", "compact"},
		{[]string{"settings", "width", "120", "--json"}, "max_width", float64(120)},
		{[]string{"settings", "width", "auto", "--json"}, "max_width", float64(0)},
	}
	for _, tc := range mutCases {
		fl, err := parseFlags(tc.args)
		if err != nil {
			t.Fatalf("parseFlags(%v): %v", tc.args, err)
		}
		var out string
		rc, errOut := captureStderr(t, func() int {
			var code int
			code, out = captureStdout(t, func() int { return cmdSettings(cfg, fl) })
			return code
		})
		if rc != 0 || errOut != "" {
			t.Fatalf("%v: rc=%d stderr=%q stdout=%q", tc.args, rc, errOut, out)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", tc.args, err, out)
		}
		if payload["key"] != tc.wantKey || payload["value"] != tc.wantVal || payload["ok"] != true {
			t.Fatalf("%v unexpected JSON payload: %+v", tc.args, payload)
		}
	}

	reloaded, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if reloaded.Theme != "tokyo" || reloaded.BrandIcon != "rocket" || reloaded.Icons != "ascii" ||
		reloaded.UIDensity != "compact" || reloaded.MaxWidth != 0 {
		t.Fatalf("persisted config mismatch after --json writes: %+v", reloaded)
	}

	// 2. Read queries with --json must emit clean JSON.
	for _, args := range [][]string{
		{"settings", "--json"},
		{"settings", "show", "--json"},
		{"settings", "status", "--json"},
	} {
		fl, err := parseFlags(args)
		if err != nil {
			t.Fatalf("parseFlags(%v): %v", args, err)
		}
		rc, out := captureStdout(t, func() int { return cmdSettings(reloaded, fl) })
		if rc != 0 {
			t.Fatalf("%v: rc=%d", args, rc)
		}
		var got ui.AppSettings
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("%v invalid AppSettings JSON: %v\n%s", args, err, out)
		}
		if got.Theme != "tokyo" || got.BrandIcon != "rocket" {
			t.Fatalf("%v unexpected AppSettings: %+v", args, got)
		}
	}

	readQueryCases := []struct {
		args    []string
		wantKey string
	}{
		{[]string{"settings", "theme", "--json"}, "theme"},
		{[]string{"settings", "brand", "--json"}, "brand_icon"},
		{[]string{"settings", "icons", "--json"}, "icons"},
		{[]string{"settings", "density", "--json"}, "ui_density"},
		{[]string{"settings", "width", "--json"}, "max_width"},
	}
	for _, tc := range readQueryCases {
		fl, err := parseFlags(tc.args)
		if err != nil {
			t.Fatalf("parseFlags(%v): %v", tc.args, err)
		}
		rc, out := captureStdout(t, func() int { return cmdSettings(reloaded, fl) })
		if rc != 0 {
			t.Fatalf("%v: rc=%d", tc.args, rc)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil {
			t.Fatalf("%v invalid JSON: %v\n%s", tc.args, err, out)
		}
		if payload["key"] != tc.wantKey {
			t.Fatalf("%v key=%v, want %q (payload=%+v)", tc.args, payload["key"], tc.wantKey, payload)
		}
	}

	flFont, _ := parseFlags([]string{"settings", "font", "--json"})
	rc, fontOut := captureStdout(t, func() int { return cmdSettings(reloaded, flFont) })
	if rc != 0 {
		t.Fatalf("settings font --json rc=%d", rc)
	}
	var fontPayload map[string]any
	if err := json.Unmarshal([]byte(fontOut), &fontPayload); err != nil {
		t.Fatalf("settings font --json invalid JSON: %v\n%s", err, fontOut)
	}
	if _, ok := fontPayload["terminal"]; !ok {
		t.Fatalf("settings font --json missing terminal key: %+v", fontPayload)
	}

	// 3. Invalid options, invalid values, and unexpected extra args MUST exit 2 even with --json,
	// without writing anything to stdout or mutating config.toml.
	beforeBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml before invalid cases: %v", err)
	}
	invalidCases := [][]string{
		{"settings", "badoption"},
		{"settings", "badoption", "--json"},
		{"settings", "--bogus", "--json"},
		{"settings", "width", "999", "--json"},
		{"settings", "width", "50", "--json"},
		{"settings", "theme", "nonexistent", "--json"},
		{"settings", "brand", "nonexistent", "--json"},
		{"settings", "icons", "nonexistent", "--json"},
		{"settings", "density", "nonexistent", "--json"},
		{"settings", "theme", "tokyo", "extra"},
		{"settings", "theme", "tokyo", "extra", "--json"},
		{"settings", "brand", "rocket", "extra", "--json"},
		{"settings", "icons", "ascii", "extra", "--json"},
		{"settings", "density", "compact", "extra", "--json"},
		{"settings", "width", "120", "extra", "--json"},
		{"settings", "show", "extra"},
		{"settings", "show", "extra", "--json"},
		{"settings", "status", "extra", "--json"},
		{"settings", "font", "extra"},
		{"settings", "font", "extra", "--json"},
	}
	for _, args := range invalidCases {
		fl, err := parseFlags(args)
		if err != nil {
			continue // a mistyped flag is refused by the parser; main exits 2
		}
		var out string
		rc, errOut := captureStderr(t, func() int {
			var code int
			code, out = captureStdout(t, func() int { return cmdSettings(reloaded, fl) })
			return code
		})
		if rc != 2 {
			t.Fatalf("%v: rc=%d, want 2 (stdout=%q stderr=%q)", args, rc, out, errOut)
		}
		if out != "" {
			t.Fatalf("%v: expected empty stdout on validation error, got %q", args, out)
		}
		if strings.TrimSpace(errOut) == "" {
			t.Fatalf("%v: expected non-empty stderr on validation error", args)
		}
	}
	afterBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml after invalid cases: %v", err)
	}
	if string(beforeBytes) != string(afterBytes) {
		t.Fatalf("invalid settings commands mutated config.toml:\nbefore:\n%s\nafter:\n%s", beforeBytes, afterBytes)
	}
}

func TestV631CmdSettingsTUISignalCancel(t *testing.T) {
	dir := isolatedCLIHome(t)
	cfg := config.Default()
	cfg.ConfigPath = filepath.Join(dir, "config.toml")
	cur := ui.AppSettingsFromConfig(cfg)
	theme := ui.NewThemeWithIcons(ui.ModeASCII, ui.IconASCII)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()

	rc, errOut := captureStderr(t, func() int {
		return runSettingsTUI(ctx, cfg, cur, theme, tea.WithInput(strings.NewReader("")), tea.WithOutput(io.Discard))
	})
	if rc != 0 {
		t.Fatalf("runSettingsTUI on cancelled signal ctx returned %d, want 0 (stderr=%q)", rc, errOut)
	}
	if errOut != "" {
		t.Fatalf("runSettingsTUI emitted noisy stderr on signal cancellation: %q", errOut)
	}

	// Pre-cancelled context short-circuits immediately before starting Bubble Tea.
	preCtx, preCancel := context.WithCancel(context.Background())
	preCancel()
	rcPre, errPre := captureStderr(t, func() int {
		return runSettingsTUI(preCtx, cfg, cur, theme)
	})
	if rcPre != 0 || errPre != "" {
		t.Fatalf("runSettingsTUI on pre-cancelled ctx: rc=%d stderr=%q, want 0 and empty", rcPre, errPre)
	}
}

func TestV631CmdAdoptFlagsSudoAndLock(t *testing.T) {
	isolatedCLIHome(t)
	brewEnv := &providers.BrewEnv{Bin: "/opt/homebrew/bin/brew", Prefix: "/opt/homebrew"}

	// 1. Unknown -... flags in fl.subArgs are rejected with exit 2 before scanning or locking.
	scanCalled := false
	prevScan := scanUnmanagedAppsFn
	scanUnmanagedAppsFn = func(context.Context, runner.Runner, *config.Config, *providers.BrewEnv, bool) []state.UnmanagedApp {
		scanCalled = true
		return []state.UnmanagedApp{{Name: "Stats", HomebrewCask: "stats"}}
	}
	t.Cleanup(func() { scanUnmanagedAppsFn = prevScan })

	for _, badArgs := range [][]string{
		{"--bogus"},
		{"-x"},
		{"--all", "--unknown"},
		{"stats", "--nope"},
	} {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp
		rc, errOut := captureStderr(t, func() int {
			return cmdAdopt(context.Background(), cfg, store, &stubFnRunner{}, brewEnv, cliFlags{subcmd: "adopt", subArgs: badArgs, plain: true})
		})
		if rc != 2 || !strings.Contains(errOut, "unknown flag") {
			t.Fatalf("cmdAdopt(%v): rc=%d stderr=%q, want exit 2 + unknown flag", badArgs, rc, errOut)
		}
	}
	if scanCalled {
		t.Fatal("cmdAdopt scanned apps despite unknown flag")
	}

	// 2. !Valid() && !IsTTY() returns exit 1 and releases macup.lock.
	t.Run("non-tty without sudo exits 1 and releases lock", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp
		prevSudo := newAdoptSudoFn
		newAdoptSudoFn = func(*config.Config, bool) adoptSudoHooks {
			return adoptSudoHooks{
				valid: func() bool { return false },
				isTTY: func() bool { return false },
				prime: func(context.Context, io.Writer) { t.Fatal("Prime must not be called when !IsTTY") },
				stop:  func() {},
			}
		}
		t.Cleanup(func() { newAdoptSudoFn = prevSudo })

		rc, errOut := captureStderr(t, func() int {
			return cmdAdopt(context.Background(), cfg, store, &stubFnRunner{}, brewEnv, cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, plain: true})
		})
		if rc != 1 || !strings.Contains(errOut, "interactive terminal") {
			t.Fatalf("non-tty cmdAdopt: rc=%d stderr=%q, want exit 1", rc, errOut)
		}
		lk, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("macup.lock leaked after non-tty exit: %v", err)
		}
		lk.Release()
	})

	// 3. Lock is released around sudoMgr.Prime, sudoOut routes to stderr on --json/--md,
	//    and the re-acquired lock is released on exit.
	for _, tc := range []struct {
		name    string
		fl      cliFlags
		wantErr bool
	}{
		{"default stdout", cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, plain: true}, false},
		{"json routes sudo to stderr", cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, jsonOut: true}, true},
		{"md routes sudo to stderr", cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, md: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			store := state.NewStore(tmp, tmp, 5, 5)
			cfg := config.Default()
			cfg.StateDir = tmp

			var lockUnlockedDuringPrime bool
			var stopCalled bool
			prevSudo := newAdoptSudoFn
			newAdoptSudoFn = func(*config.Config, bool) adoptSudoHooks {
				return adoptSudoHooks{
					valid: func() bool { return false },
					isTTY: func() bool { return true },
					prime: func(_ context.Context, out io.Writer) {
						_, _ = io.WriteString(out, "SUDO_PRIME_MARKER\n")
						if probe, err := store.AcquireLock(); err == nil {
							lockUnlockedDuringPrime = true
							probe.Release()
						}
					},
					stop: func() { stopCalled = true },
				}
			}
			t.Cleanup(func() { newAdoptSudoFn = prevSudo })

			mr := &stubFnRunner{run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
				return runner.Result{ExitCode: 0}
			}}
			var stdOut string
			rc, stdErr := captureStderr(t, func() int {
				var code int
				code, stdOut = captureStdout(t, func() int {
					return cmdAdopt(context.Background(), cfg, store, mr, brewEnv, tc.fl)
				})
				return code
			})
			if rc != 0 {
				t.Fatalf("cmdAdopt rc=%d, want 0", rc)
			}
			if !lockUnlockedDuringPrime {
				t.Fatal("macup.lock was still held during sudoMgr.Prime")
			}
			if !stopCalled {
				t.Fatal("sudoMgr.Stop was not deferred")
			}
			if tc.wantErr {
				if !strings.Contains(stdErr, "SUDO_PRIME_MARKER") || strings.Contains(stdOut, "SUDO_PRIME_MARKER") {
					t.Fatalf("expected sudo prompt on stderr only; stdout=%q stderr=%q", stdOut, stdErr)
				}
			} else {
				if !strings.Contains(stdOut, "SUDO_PRIME_MARKER") || strings.Contains(stdErr, "SUDO_PRIME_MARKER") {
					t.Fatalf("expected sudo prompt on stdout only; stdout=%q stderr=%q", stdOut, stdErr)
				}
			}
			lk, err := store.AcquireLock()
			if err != nil {
				t.Fatalf("re-acquired macup.lock was not released on return: %v", err)
			}
			lk.Release()
		})
	}

	// 4. Warm-ticket TTY (valid=true && isTTY=true) STILL unlocks around Prime (TOCTOU safety).
	t.Run("warm-ticket tty still unlocks around Prime", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp

		var lockUnlockedDuringPrime bool
		var lockHeldDuringBrew bool
		prevSudo := newAdoptSudoFn
		newAdoptSudoFn = func(*config.Config, bool) adoptSudoHooks {
			return adoptSudoHooks{
				valid: func() bool { return true },
				isTTY: func() bool { return true },
				prime: func(context.Context, io.Writer) {
					if probe, err := store.AcquireLock(); err == nil {
						lockUnlockedDuringPrime = true
						probe.Release()
					}
				},
				stop: func() {},
			}
		}
		t.Cleanup(func() { newAdoptSudoFn = prevSudo })

		mr := &stubFnRunner{run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			if spec.Name == brewEnv.Bin {
				if probe, err := store.AcquireLock(); err != nil {
					lockHeldDuringBrew = true
				} else {
					probe.Release()
				}
			}
			return runner.Result{ExitCode: 0}
		}}
		rc, _ := captureStdout(t, func() int {
			return cmdAdopt(context.Background(), cfg, store, mr, brewEnv, cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, plain: true})
		})
		if rc != 0 {
			t.Fatalf("warm-ticket tty cmdAdopt rc=%d, want 0", rc)
		}
		if !lockUnlockedDuringPrime {
			t.Fatal("warm-ticket tty kept macup.lock held during Prime (TOCTOU risk)")
		}
		if !lockHeldDuringBrew {
			t.Fatal("macup.lock was not re-acquired before brew execution")
		}
		lk, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("re-acquired macup.lock leaked after warm-ticket tty exit: %v", err)
		}
		lk.Release()
	})

	// 5. Non-TTY with valid sudo (valid=true && isTTY=false) skips Prime and never drops macup.lock.
	t.Run("valid non-tty skips Prime and keeps lock held", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp

		var lockHeldDuringBrew bool
		prevSudo := newAdoptSudoFn
		newAdoptSudoFn = func(*config.Config, bool) adoptSudoHooks {
			return adoptSudoHooks{
				valid: func() bool { return true },
				isTTY: func() bool { return false },
				prime: func(context.Context, io.Writer) { t.Fatal("Prime must not be called when !IsTTY") },
				stop:  func() {},
			}
		}
		t.Cleanup(func() { newAdoptSudoFn = prevSudo })

		mr := &stubFnRunner{run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			if spec.Name == brewEnv.Bin {
				if probe, err := store.AcquireLock(); err != nil {
					lockHeldDuringBrew = true
				} else {
					probe.Release()
				}
			}
			return runner.Result{ExitCode: 0}
		}}
		rc, _ := captureStdout(t, func() int {
			return cmdAdopt(context.Background(), cfg, store, mr, brewEnv, cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, plain: true})
		})
		if rc != 0 {
			t.Fatalf("valid non-tty cmdAdopt rc=%d, want 0", rc)
		}
		if !lockHeldDuringBrew {
			t.Fatal("macup.lock was not held during brew execution on valid non-tty")
		}
		lk, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("macup.lock leaked after valid non-tty exit: %v", err)
		}
		lk.Release()
	})

	// 6. Context cancelled during sudoMgr.Prime exits 130 without running brew or leaking lock.
	t.Run("ctx cancelled during Prime exits 130", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp

		ctx, cancel := context.WithCancel(context.Background())
		prevSudo := newAdoptSudoFn
		newAdoptSudoFn = func(*config.Config, bool) adoptSudoHooks {
			return adoptSudoHooks{
				valid: func() bool { return false },
				isTTY: func() bool { return true },
				prime: func(context.Context, io.Writer) { cancel() },
				stop:  func() {},
			}
		}
		t.Cleanup(func() { newAdoptSudoFn = prevSudo })

		brewCalled := false
		mr := &stubFnRunner{run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			brewCalled = true
			return runner.Result{ExitCode: 0}
		}}
		rc := cmdAdopt(ctx, cfg, store, mr, brewEnv, cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, plain: true})
		if rc != 130 {
			t.Fatalf("cmdAdopt cancelled during Prime = %d, want 130", rc)
		}
		if brewCalled {
			t.Fatal("brew ran after ctx cancellation during Prime")
		}
		lk, err := store.AcquireLock()
		if err != nil {
			t.Fatalf("macup.lock leaked after cancellation: %v", err)
		}
		lk.Release()
	})

	// 7. Lock contention when re-acquiring macup.lock after Prime returns exit 3.
	t.Run("re-acquire contention after Prime exits 3", func(t *testing.T) {
		tmp := t.TempDir()
		store := state.NewStore(tmp, tmp, 5, 5)
		cfg := config.Default()
		cfg.StateDir = tmp

		var stolenLock *state.Lock
		t.Cleanup(func() {
			if stolenLock != nil {
				stolenLock.Release()
			}
		})
		prevSudo := newAdoptSudoFn
		newAdoptSudoFn = func(*config.Config, bool) adoptSudoHooks {
			return adoptSudoHooks{
				valid: func() bool { return false },
				isTTY: func() bool { return true },
				prime: func(context.Context, io.Writer) {
					var err error
					stolenLock, err = store.AcquireLock()
					if err != nil {
						t.Errorf("expected lock to be free during Prime: %v", err)
					}
				},
				stop: func() {},
			}
		}
		t.Cleanup(func() { newAdoptSudoFn = prevSudo })

		brewCalled := false
		mr := &stubFnRunner{run: func(_ context.Context, spec runner.CmdSpec) runner.Result {
			brewCalled = true
			return runner.Result{ExitCode: 0}
		}}
		rc, errOut := captureStderr(t, func() int {
			return cmdAdopt(context.Background(), cfg, store, mr, brewEnv, cliFlags{subcmd: "adopt", subArgs: []string{"stats"}, plain: true})
		})
		if rc != 3 || !strings.Contains(errOut, "already running") {
			t.Fatalf("cmdAdopt re-acquire contention: rc=%d stderr=%q, want 3 + already running", rc, errOut)
		}
		if brewCalled {
			t.Fatal("brew ran despite re-acquire lock contention")
		}
	})
}

func TestV631CmdSnapshotValidationAndPlainASCII(t *testing.T) {
	dir := isolatedCLIHome(t)
	cfg := config.Default()
	cfg.StateDir = filepath.Join(dir, "state")
	cfg.LogDir = filepath.Join(dir, "logs")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)

	// 1. Unknown subcommands and unexpected extra args must exit 2 and never capture a snapshot.
	for _, badArgs := range [][]string{
		{"bogus"},
		{"--bogus"},
		{"list", "extra"},
		{"diff", "bogus"},
		{"diff", "1", "2", "3"},
	} {
		rc, errOut := captureStderr(t, func() int {
			return cmdSnapshot(context.Background(), cfg, store, nil, &stubFnRunner{}, cliFlags{subcmd: "snapshot", subArgs: badArgs, plain: true})
		})
		if rc != 2 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("cmdSnapshot(%v): rc=%d stderr=%q, want exit 2 + stderr", badArgs, rc, errOut)
		}
	}
	if files := store.ListSnapshotFiles(); len(files) != 0 {
		t.Fatalf("invalid snapshot args captured snapshot files: %v", files)
	}
	if _, err := os.Stat(store.SnapshotPath()); !os.IsNotExist(err) {
		t.Fatalf("invalid snapshot args wrote snapshot.json: %v", err)
	}

	// 2. snapshot diff --plain and snapshot list --plain must emit pure 7-bit ASCII.
	if err := os.MkdirAll(store.SnapshotsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	older := state.MachineSnapshot{
		GeneratedAt:  time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC),
		Host:         "studio-mac",
		MacOS:        "26.4",
		BrewFormulae: []string{"jq 1.7.0", "old-tool 0.9"},
		BrewCasks:    []string{"café-app 1.0"},
	}
	newer := state.MachineSnapshot{
		GeneratedAt:  time.Date(2026, 5, 2, 14, 30, 0, 0, time.UTC),
		Host:         "studio-mac",
		MacOS:        "26.4",
		BrewFormulae: []string{"jq 1.8.0", "ripgrep 14.1"},
		BrewCasks:    []string{"café-app 2.0"},
	}
	writeSnap := func(name string, snap state.MachineSnapshot) {
		t.Helper()
		b, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(store.SnapshotsDir(), name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSnap("snapshot-20260501-100000.json", older)
	writeSnap("snapshot-20260502-143000.json", newer)

	rcDiff, diffOut := captureStdout(t, func() int {
		return cmdSnapshot(context.Background(), cfg, store, nil, &stubFnRunner{}, cliFlags{subcmd: "snapshot", subArgs: []string{"diff", "1", "2"}, plain: true})
	})
	if rcDiff != 0 {
		t.Fatalf("snapshot diff --plain rc=%d", rcDiff)
	}
	assertPure7BitASCII(t, "snapshot diff --plain", diffOut)
	if !strings.Contains(diffOut, "+1 -1 ~2") || !strings.Contains(diffOut, "ripgrep") {
		t.Fatalf("snapshot diff --plain missing expected delta content:\n%s", diffOut)
	}

	rcList, listOut := captureStdout(t, func() int {
		return cmdSnapshot(context.Background(), cfg, store, nil, &stubFnRunner{}, cliFlags{subcmd: "snapshot", subArgs: []string{"list"}, plain: true})
	})
	if rcList != 0 {
		t.Fatalf("snapshot list --plain rc=%d", rcList)
	}
	assertPure7BitASCII(t, "snapshot list --plain", listOut)
}

func TestV631QuickSetupSymlinks(t *testing.T) {
	// 1. Valid dotfile symlink (absolute, e.g. GNU Stow / chezmoi / Home Manager) is kept untouched.
	t.Run("valid absolute symlink kept untouched", func(t *testing.T) {
		dir := isolatedCLIHome(t)
		stowDir := filepath.Join(dir, "dotfiles")
		if err := os.MkdirAll(stowDir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(stowDir, "config.toml")
		wantBody := "theme = \"nord\"\n"
		if err := os.WriteFile(target, []byte(wantBody), 0o600); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, ".config", "macup", "config.toml")
		if err := os.MkdirAll(filepath.Dir(linkPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, linkPath); err != nil {
			t.Fatal(err)
		}

		cfg := config.Default()
		cfg.ConfigPath = linkPath

		rc, out := captureStdout(t, func() int { return quickSetup(cfg, cliFlags{jsonOut: true}) })
		if rc != 0 {
			t.Fatalf("quickSetup valid symlink rc=%d, want 0 (out=%q)", rc, out)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(out), &payload); err != nil || payload["config"] != "kept" {
			t.Fatalf("quickSetup valid symlink json=%q err=%v", out, err)
		}
		info, err := os.Lstat(linkPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("quickSetup replaced symlink: info=%v err=%v", info, err)
		}
		gotBody, err := os.ReadFile(target)
		if err != nil || string(gotBody) != wantBody {
			t.Fatalf("quickSetup modified symlink target: %q err=%v", gotBody, err)
		}
	})

	// 2. Valid relative symlink is also kept untouched.
	t.Run("valid relative symlink kept", func(t *testing.T) {
		dir := isolatedCLIHome(t)
		cfgDir := filepath.Join(dir, ".config", "macup")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "real-config.toml")
		if err := os.WriteFile(target, []byte("theme = \"mono\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(cfgDir, "config.toml")
		if err := os.Symlink(filepath.Join("..", "..", "real-config.toml"), linkPath); err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.ConfigPath = linkPath

		rc, out := captureStdout(t, func() int { return quickSetup(cfg, cliFlags{plain: true}) })
		if rc != 0 || !strings.Contains(out, "kept") {
			t.Fatalf("quickSetup relative symlink: rc=%d out=%q", rc, out)
		}
	})

	// 3. Dangling symlink fails closed with exit 1 and does not create target or overwrite symlink.
	t.Run("dangling symlink fails closed", func(t *testing.T) {
		dir := isolatedCLIHome(t)
		missingTarget := filepath.Join(dir, "missing.toml")
		linkPath := filepath.Join(dir, "config.toml")
		if err := os.Symlink(missingTarget, linkPath); err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.ConfigPath = linkPath

		rc, errOut := captureStderr(t, func() int { return quickSetup(cfg, cliFlags{}) })
		if rc != 1 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("dangling symlink: rc=%d stderr=%q, want exit 1", rc, errOut)
		}
		if _, err := os.Stat(missingTarget); !os.IsNotExist(err) {
			t.Fatalf("dangling symlink created target file: %v", err)
		}
		if info, err := os.Lstat(linkPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("dangling symlink was replaced: info=%v err=%v", info, err)
		}
	})

	// 4. Symlink pointing to a directory fails closed with exit 1.
	t.Run("symlink to directory fails closed", func(t *testing.T) {
		dir := isolatedCLIHome(t)
		subDir := filepath.Join(dir, "target-dir")
		if err := os.MkdirAll(subDir, 0o700); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(dir, "config.toml")
		if err := os.Symlink(subDir, linkPath); err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.ConfigPath = linkPath

		rc, errOut := captureStderr(t, func() int { return quickSetup(cfg, cliFlags{}) })
		if rc != 1 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("symlink to dir: rc=%d stderr=%q, want exit 1", rc, errOut)
		}
	})

	// 5. Non-regular non-symlink (directory at config path) fails closed with exit 1.
	t.Run("directory at config path fails closed", func(t *testing.T) {
		dir := isolatedCLIHome(t)
		cfgDir := filepath.Join(dir, "config.toml")
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := config.Default()
		cfg.ConfigPath = cfgDir

		rc, errOut := captureStderr(t, func() int { return quickSetup(cfg, cliFlags{}) })
		if rc != 1 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("dir at config path: rc=%d stderr=%q, want exit 1", rc, errOut)
		}
	})
}

func TestV631RunMainCLIRoutingContracts(t *testing.T) {
	origPrefs := ui.ActiveUIPrefs()
	t.Cleanup(func() { ui.SetUIPrefs(origPrefs) })

	dir := isolatedCLIHome(t)
	cfgPath := filepath.Join(dir, "config.toml")
	stateDir := filepath.Join(dir, "state")
	logDir := filepath.Join(dir, "logs")
	t.Setenv("MACUP_CONFIG", cfgPath)
	t.Setenv("MACUP_STATE_DIR", stateDir)
	t.Setenv("MACUP_LOG_DIR", logDir)

	// 1. Settings mutating + validation routed through full runMain + parseFlags.
	var setOut string
	rcSet, setErr := captureStderr(t, func() int {
		var code int
		code, setOut = captureStdout(t, func() int {
			return runMain([]string{"settings", "theme", "tokyo", "--json"})
		})
		return code
	})
	if rcSet != 0 || setErr != "" {
		t.Fatalf("runMain settings theme tokyo --json: rc=%d stderr=%q stdout=%q", rcSet, setErr, setOut)
	}
	var setPayload map[string]any
	if err := json.Unmarshal([]byte(setOut), &setPayload); err != nil || setPayload["key"] != "theme" || setPayload["value"] != "tokyo" {
		t.Fatalf("runMain settings theme JSON = %q err=%v", setOut, err)
	}
	beforeCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}

	for _, bad := range [][]string{
		{"settings", "badoption", "--json"},
		{"settings", "width", "999", "--json"},
		{"settings", "theme", "tokyo", "extra", "--json"},
		{"settings", "show", "extra"},
		{"settings", "font", "extra"},
		{"adopt", "--bogus"},
		{"snapshot", "bogus"},
		{"snapshot", "--bogus"},
		{"snapshot", "list", "extra"},
	} {
		var out string
		rc, errOut := captureStderr(t, func() int {
			var code int
			code, out = captureStdout(t, func() int { return runMain(bad) })
			return code
		})
		if rc != 2 {
			t.Fatalf("runMain(%v): rc=%d, want 2 (stdout=%q stderr=%q)", bad, rc, out, errOut)
		}
		if out != "" {
			t.Fatalf("runMain(%v): expected empty stdout on exit 2, got %q", bad, out)
		}
		if strings.TrimSpace(errOut) == "" {
			t.Fatalf("runMain(%v): expected non-empty stderr on exit 2", bad)
		}
	}
	afterCfg, err := os.ReadFile(cfgPath)
	if err != nil || string(afterCfg) != string(beforeCfg) {
		t.Fatalf("invalid runMain commands altered config.toml: err=%v", err)
	}
	store := state.NewStore(stateDir, logDir, 10, 10)
	if files := store.ListSnapshotFiles(); len(files) != 0 {
		t.Fatalf("invalid runMain snapshot args created snapshots: %v", files)
	}

	// 2. snapshot diff --plain routed through full parseFlags + runMain is strictly 7-bit ASCII.
	if err := os.MkdirAll(store.SnapshotsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	writeSnap := func(name string, snap state.MachineSnapshot) {
		t.Helper()
		b, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(store.SnapshotsDir(), name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSnap("snapshot-20260501-100000.json", state.MachineSnapshot{
		GeneratedAt:  time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC),
		BrewFormulae: []string{"jq 1.7.0"},
	})
	writeSnap("snapshot-20260502-143000.json", state.MachineSnapshot{
		GeneratedAt:  time.Date(2026, 5, 2, 14, 30, 0, 0, time.UTC),
		BrewFormulae: []string{"jq 1.8.0", "fd 10.0"},
	})
	rcDiff, diffOut := captureStdout(t, func() int {
		return runMain([]string{"snapshot", "diff", "1", "2", "--plain"})
	})
	if rcDiff != 0 {
		t.Fatalf("runMain snapshot diff 1 2 --plain rc=%d", rcDiff)
	}
	assertPure7BitASCII(t, "runMain snapshot diff --plain", diffOut)
	if !strings.Contains(diffOut, "+1 -0 ~1") || !strings.Contains(diffOut, "fd 10.0") {
		t.Fatalf("runMain snapshot diff --plain unexpected output:\n%s", diffOut)
	}
}
