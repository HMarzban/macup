package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

// writeFakeMacup creates an executable that answers --version.
func writeFakeMacup(t *testing.T, path, version string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'macup "+version+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func agentHome(t *testing.T) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", "")
	for _, k := range []string{"AQUA_ROOT_DIR", "AQUA_GLOBAL_CONFIG", "AQUA_CONFIG", "MISE_DATA_DIR", "MISE_CONFIG_DIR", "MISE_GLOBAL_CONFIG_FILE", "XDG_DATA_HOME"} {
		t.Setenv(k, "")
	}
	return home
}

func TestStablePathForVersionManagerInstalls(t *testing.T) {
	home := agentHome(t)
	aquaRoot := filepath.Join(home, ".local", "share", "aquaproj-aqua")
	aquaBin := writeFakeMacup(t, filepath.Join(aquaRoot, "pkgs", "github_release", "github.com", "HMarzban", "macup", "v6.4.0", "macup-v6.4.0-darwin-arm64.tar.gz", "macup"), "6.4.0")
	aquaProxy := writeFakeMacup(t, filepath.Join(aquaRoot, "bin", "macup"), "6.4.0")

	miseRoot := filepath.Join(home, ".local", "share", "mise")
	misePinned := writeFakeMacup(t, filepath.Join(miseRoot, "installs", "aqua-hmarzban-macup", "6.4.0", "macup"), "6.4.0")
	miseShim := writeFakeMacup(t, filepath.Join(miseRoot, "shims", "macup"), "6.4.0")
	if err := os.Symlink("./6.4.0", filepath.Join(miseRoot, "installs", "aqua-hmarzban-macup", "latest")); err != nil {
		t.Fatal(err)
	}
	miseLatest := filepath.Join(miseRoot, "installs", "aqua-hmarzban-macup", "latest", "macup")

	custom := filepath.Join(home, "homebrew")
	cellar := writeFakeMacup(t, filepath.Join(custom, "Cellar", "macup", "6.4.0", "bin", "macup"), "6.4.0")
	caskroom := writeFakeMacup(t, filepath.Join(custom, "Caskroom", "macup", "6.4.0", "macup"), "6.4.0")
	customBin := writeFakeMacup(t, filepath.Join(custom, "bin", "macup"), "6.4.0")

	for name, tc := range map[string]struct{ in, want string }{
		"aqua package":      {aquaBin, aquaProxy},
		"mise pinned":       {misePinned, miseShim},
		"mise latest alias": {miseLatest, miseLatest}, // the symlink already follows upgrades
		"custom Cellar":     {cellar, customBin},
		"custom Caskroom":   {caskroom, customBin},
	} {
		if got := ResolveStableBinaryPath(tc.in); got != tc.want {
			t.Errorf("%s: ResolveStableBinaryPath(%q) = %q, want %q", name, tc.in, got, tc.want)
		}
	}
	for _, p := range []string{aquaBin, misePinned, cellar, caskroom} {
		if !IsVersionedBinaryPath(p) {
			t.Errorf("IsVersionedBinaryPath(%q) = false", p)
		}
	}
	for _, p := range []string{aquaProxy, miseShim, miseLatest, customBin, filepath.Join(home, ".local", "bin", "macup")} {
		if IsVersionedBinaryPath(p) {
			t.Errorf("IsVersionedBinaryPath(%q) = true", p)
		}
	}
}

func TestInstallAgentRefusesAVersionFolder(t *testing.T) {
	home := agentHome(t)
	pinned := writeFakeMacup(t, filepath.Join(home, ".local", "share", "mise", "installs", "macup", "6.4.0", "macup"), "6.4.0")
	mr := &mockRunner{}
	err := InstallAgent(context.Background(), mr, pinned, filepath.Join(home, "logs"), nil)
	if err == nil || !strings.Contains(err.Error(), "mise") {
		t.Fatalf("err = %v, want a refusal naming mise", err)
	}
	if _, serr := os.Stat(PlistPath()); !os.IsNotExist(serr) {
		t.Fatalf("a refused install must write no LaunchAgent (stat: %v)", serr)
	}
	if calls := mr.recordedCalls(); len(calls) != 0 {
		t.Fatalf("launchctl must not be touched, got %v", calls)
	}
}

// The stable proxy is only usable if it starts with the agent's own small
// environment, so install proves that before writing it.
func TestInstallAgentChecksTheProxyWithTheAgentEnvironment(t *testing.T) {
	home := agentHome(t)
	root := filepath.Join(home, ".local", "share", "aquaproj-aqua")
	pkg := writeFakeMacup(t, filepath.Join(root, "pkgs", "github_release", "github.com", "HMarzban", "macup", "v"+config.Version, "x", "macup"), config.Version)
	proxy := filepath.Join(root, "bin", "macup")
	if err := os.MkdirAll(filepath.Dir(proxy), 0o700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n[ -n \"$AQUA_GLOBAL_CONFIG\" ] || { echo 'no aqua config' >&2; exit 1; }\necho 'macup " + config.Version + "'\n"
	if err := os.WriteFile(proxy, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(home, "aqua.yaml")
	if err := os.WriteFile(global, []byte("packages: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &probeRunner{real: runner.NewExecRunner(nil)}

	err := InstallAgent(context.Background(), r, pkg, filepath.Join(home, "logs"), nil)
	if err == nil || !strings.Contains(err.Error(), "AQUA_GLOBAL_CONFIG") {
		t.Fatalf("err = %v, want a refusal that names the missing setting", err)
	}
	if _, serr := os.Stat(PlistPath()); !os.IsNotExist(serr) {
		t.Fatal("a proxy that cannot start must not be installed")
	}

	t.Setenv("AQUA_GLOBAL_CONFIG", global)
	env, _ := CaptureLaunchdEnv(os.Environ())
	if env["AQUA_GLOBAL_CONFIG"] != global {
		t.Fatalf("AQUA_GLOBAL_CONFIG not captured: %+v", env)
	}
	if err := InstallAgent(context.Background(), r, pkg, filepath.Join(home, "logs"), env); err != nil {
		t.Fatalf("InstallAgent: %v", err)
	}
	raw, err := os.ReadFile(PlistPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "<string>"+proxy+"</string>") {
		t.Fatalf("plist does not run the proxy:\n%s", raw)
	}
	_, vals := extractPlistEnvDict(t, string(raw))
	if vals["AQUA_GLOBAL_CONFIG"] != global {
		t.Fatalf("plist env misses AQUA_GLOBAL_CONFIG: %+v", vals)
	}
}

// probeRunner runs the version probe for real and records launchctl calls.
type probeRunner struct {
	mockRunner
	real *runner.ExecRunner
}

func (p *probeRunner) Run(ctx context.Context, spec runner.CmdSpec) runner.Result {
	if spec.Name == "/bin/launchctl" {
		return p.mockRunner.Run(ctx, spec)
	}
	return p.real.Run(ctx, spec)
}

// A custom Homebrew prefix is invisible to launchd's default PATH.
func TestInstallAgentKeepsACustomHomebrewOnPath(t *testing.T) {
	home := agentHome(t)
	bin := writeFakeMacup(t, filepath.Join(home, ".local", "bin", "macup"), config.Version)
	brew := filepath.Join(home, "homebrew", "bin", "brew")
	mr := &mockRunner{paths: map[string]string{"brew": brew}}
	if err := InstallAgent(context.Background(), mr, bin, filepath.Join(home, "logs"), nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(PlistPath())
	if err != nil {
		t.Fatal(err)
	}
	_, vals := extractPlistEnvDict(t, string(raw))
	parts := strings.Split(vals["PATH"], ":")
	std, custom := -1, -1
	for i, p := range parts {
		switch p {
		case "/opt/homebrew/bin":
			std = i
		case filepath.Dir(brew):
			custom = i
		}
	}
	if custom < 0 || custom < std {
		t.Fatalf("custom brew dir must be on PATH after the standard prefixes: %q", vals["PATH"])
	}
}

func TestFailedReinstallKeepsThePreviousAgent(t *testing.T) {
	home := agentHome(t)
	bin := writeFakeMacup(t, filepath.Join(home, ".local", "bin", "macup"), config.Version)
	if err := os.MkdirAll(filepath.Dir(PlistPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PlistPath(), []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	var bootstraps int
	r := &mockRunner{handler: func(s runner.CmdSpec) runner.Result {
		if len(s.Args) > 0 && s.Args[0] == "bootstrap" {
			bootstraps++
			if bootstraps == 1 {
				return runner.Result{ExitCode: 5, Output: "bootstrap failed"}
			}
		}
		return runner.Result{}
	}}
	if err := InstallAgent(context.Background(), r, bin, filepath.Join(home, "logs"), nil); err == nil {
		t.Fatal("want the bootstrap error")
	}
	got, err := os.ReadFile(PlistPath())
	if err != nil || string(got) != "previous" {
		t.Fatalf("plist = %q err=%v, want the previous one", got, err)
	}
	if bootstraps != 2 {
		t.Fatalf("the previous agent was loaded and must be loaded again, bootstraps=%d", bootstraps)
	}
}

func TestInspectAgentUnescapesTheBinaryPath(t *testing.T) {
	home := agentHome(t)
	bin := writeFakeMacup(t, filepath.Join(home, "O'Brien & co", "macup"), "6.4.0")
	if err := os.MkdirAll(filepath.Dir(PlistPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	src := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>ProgramArguments</key><array><string>` + xmlEscape(bin) + `</string><string>daemon</string></array>
</dict></plist>`
	if err := os.WriteFile(PlistPath(), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	info := InspectAgent(t.Context(), nil, home)
	if info.BinaryPath != bin || info.BinaryWarning != "" {
		t.Fatalf("path = %q, warning = %q; want %q and none", info.BinaryPath, info.BinaryWarning, bin)
	}
}
