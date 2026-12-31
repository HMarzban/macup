package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

// The --force hint is only offered when forcing would move the app forward.
func TestAdoptMismatchHintShowsBothVersions(t *testing.T) {
	for _, tc := range []struct {
		brewHas   string
		offerHint bool
	}{{"2.0", true}, {"0.5", false}} {
		t.Run(tc.brewHas, func(t *testing.T) {
			isolatedCLIHome(t)
			dir := evalTempDir(t)
			app := filepath.Join(dir, "Zz Demo.app")
			writeMinimalTestBundle(t, app, "ZzDemo", "com.example.zzdemo", "1.0")
			brewBin := filepath.Join(dir, "brew")
			script := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in info) echo '{\"casks\":[{\"version\":\"%s\"}]}'; exit 0 ;; esac\necho 'Error: the bundle short version differs' >&2\nexit 1\n", tc.brewHas)
			if err := os.WriteFile(brewBin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			cfg := config.Default()
			cfg.StateDir = t.TempDir()
			_, said := captureStdout(t, func() int {
				runAdoptTargets(context.Background(), cfg, state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5),
					runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), &providers.BrewEnv{Bin: brewBin, Prefix: t.TempDir()},
					[]state.UnmanagedApp{{Name: "Zz Demo", Path: app, HomebrewCask: "zz-demo"}}, false, nil, ui.NewTheme(ui.ModeASCII))
				return 0
			})
			if !strings.Contains(said, "1.0") || !strings.Contains(said, tc.brewHas) {
				t.Fatalf("both versions expected:\n%s", said)
			}
			if got := strings.Contains(said, "adopt --force"); got != tc.offerHint {
				t.Fatalf("--force hint = %v, want %v:\n%s", got, tc.offerHint, said)
			}
		})
	}
}

// Homebrew would link a self-updating app whatever its version, so neither the
// run nor its preview may offer to do that for an older one.
func TestAdoptHoldsBackAnOlderSelfUpdatingApp(t *testing.T) {
	isolatedCLIHome(t)
	dir := evalTempDir(t)
	app := filepath.Join(dir, "Zz Demo.app")
	writeMinimalTestBundle(t, app, "ZzDemo", "com.example.zzdemo", "0.15.3")
	brewBin, installs := filepath.Join(dir, "brew"), filepath.Join(dir, "installs")
	script := "#!/bin/sh\ncase \"$1\" in info) echo '{\"casks\":[{\"version\":\"0.29.0\",\"auto_updates\":true}]}'; exit 0 ;; esac\necho \"$@\" >> '" + installs + "'\n"
	if err := os.WriteFile(brewBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.StateDir = t.TempDir()
	store := state.NewStore(cfg.StateDir, cfg.StateDir, 5, 5)
	r := runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"})
	brew := &providers.BrewEnv{Bin: brewBin, Prefix: t.TempDir()}
	found := []state.UnmanagedApp{{Name: "Zz Demo", Path: app, HomebrewCask: "zz-demo"}}
	prevScan := scanUnmanagedAppsFn
	scanUnmanagedAppsFn = func(context.Context, runner.Runner, *config.Config, *providers.BrewEnv, bool) []state.UnmanagedApp {
		return found
	}
	t.Cleanup(func() { scanUnmanagedAppsFn = prevScan })

	said := map[string]string{}
	_, said["run"] = captureStdout(t, func() int {
		if _, _, held, failed := runAdoptTargets(context.Background(), cfg, store, r, brew, found, false, nil, ui.NewTheme(ui.ModeASCII)); held != 1 || failed != 0 {
			t.Errorf("held = %d, failed = %d, want 1 and 0", held, failed)
		}
		return 0
	})
	_, said["dry run"] = captureStdout(t, func() int {
		return cmdAdopt(context.Background(), cfg, store, r, brew, cliFlags{subcmd: "adopt", subArgs: []string{"zz-demo"}, dryRun: true, plain: true})
	})
	prevSudo := newAdoptSudoFn
	newAdoptSudoFn = func(*config.Config, bool) adoptSudoHooks {
		return adoptSudoHooks{valid: func() bool { return true }, isTTY: func() bool { return false }, stop: func() {}}
	}
	t.Cleanup(func() { newAdoptSudoFn = prevSudo })
	// Leaving it alone is what --all should do, so that is not a failed command.
	for _, tc := range []struct {
		args []string
		rc   int
	}{{[]string{"zz-demo"}, 1}, {[]string{"--all"}, 0}} {
		rc, out := captureStdout(t, func() int {
			return cmdAdopt(context.Background(), cfg, store, r, brew, cliFlags{subcmd: "adopt", subArgs: tc.args, plain: true})
		})
		if rc != tc.rc || !strings.Contains(out, "macup adopt zz-demo --force") {
			t.Errorf("%v: rc = %d, want %d:\n%s", tc.args, rc, tc.rc, out)
		}
	}
	for name, out := range said {
		for _, want := range []string{"0.15.3", "0.29.0", "macup adopt zz-demo --force"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s must show %q:\n%s", name, want, out)
			}
		}
		if strings.Contains(out, "--adopt") {
			t.Errorf("%s offers to link an older app:\n%s", name, out)
		}
		if i := strings.IndexFunc(out, func(c rune) bool { return c > 0x7f }); i >= 0 {
			t.Errorf("%s is not 7-bit ASCII:\n%s", name, out)
		}
	}
	if data, err := os.ReadFile(installs); !os.IsNotExist(err) {
		t.Fatalf("brew was asked to change something: %q %v", data, err)
	}
}
