package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// The System Settings proxy used to reach only the background agent.
func TestRunsUseTheSystemProxy(t *testing.T) {
	home := isolatedCLIHome(t)
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	old := detectSystemProxy
	t.Cleanup(func() { detectSystemProxy, usingSystemProxy = old, false })
	detectSystemProxy = func(context.Context, runner.Runner) []string {
		return []string{"HTTPS_PROXY=http://10.0.0.9:3128"}
	}

	seen := filepath.Join(home, "proxy-seen")
	brewBin := filepath.Join(home, "bin", "brew")
	script := fmt.Sprintf("#!/bin/sh\ncase \"$1\" in\n --prefix) echo %q;;\n outdated) echo \"$HTTPS_PROXY\" > %q; echo '{\"formulae\":[],\"casks\":[]}';;\nesac\n", home, seen)
	if err := state.WriteAtomic(brewBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(brewBin))
	cfgPath := filepath.Join(home, "config.toml")
	body := fmt.Sprintf("brew_bin = %q\nreport_macos = false\naudit_unmanaged_apps = false\nnotify = false\nauto_snapshot = false\nauto_discover_ecosystems = false\nskip_docker = true\ncheck_security_advisories = false\n", brewBin)
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MACUP_CONFIG", cfgPath)

	_, out := captureStdout(t, func() int {
		return runMain([]string{"check", "--plain", "--only", "brew-upgrade", "--force"})
	})
	got, err := os.ReadFile(seen)
	if err != nil || strings.TrimSpace(string(got)) != "http://10.0.0.9:3128" {
		t.Fatalf("brew saw HTTPS_PROXY=%q (err=%v):\n%s", got, err, out)
	}
}
