package providers

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/engine"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// isolateEcosystemEnv redirects $HOME to a fresh temp directory and clears every
// ecosystem override variable so tests never inspect or mutate the real Mac.
func isolateEcosystemEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{
		"SDKMAN_DIR", "FNM_DIR", "VOLTA_HOME", "NPM_CONFIG_PREFIX",
		"UV_PYTHON_INSTALL_DIR", "PIXI_HOME", "PYENV_ROOT", "RBENV_ROOT",
		"GEM_HOME", "MIX_HOME", "OPAMROOT", "ELAN_HOME", "KREW_ROOT",
		"HELM_PLUGINS", "HELM_REPOSITORY_CONFIG", "AZURE_EXTENSION_DIR",
		"MISE_DATA_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
		"ASDF_DATA_DIR", "PNPM_HOME",
		"BUN_INSTALL", "CARGO_HOME", "JAVA_HOME", "JULIA_DEPOT_PATH",
		"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG",
		"TEALDEER_CACHE_DIR", "XDG_CACHE_HOME", "XDG_STATE_HOME",
		"AZURE_CONFIG_DIR", "PROTO_HOME", "PNPM_STORE_DIR",
		"RBENV_VERSION", "npm_config_prefix", "HOMEBREW_FORCE_BREW_WRAPPER",
	} {
		t.Setenv(k, "")
	}
	return home
}

type ecoMockRunner struct {
	mu       sync.Mutex
	paths    map[string]string
	allFound bool
	runFn    func(spec runner.CmdSpec) runner.Result
	specs    []runner.CmdSpec
}

func fnRunner(bin, path string, fn func(runner.CmdSpec) runner.Result) *ecoMockRunner {
	m := &ecoMockRunner{runFn: fn}
	if bin != "" {
		m.paths = map[string]string{bin: path}
	}
	return m
}

func binRunner(bin, path string) *ecoMockRunner { return fnRunner(bin, path, nil) }

func emptyRunner() *ecoMockRunner {
	return &ecoMockRunner{runFn: func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1} }}
}

func (m *ecoMockRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	m.mu.Lock()
	m.specs = append(m.specs, spec)
	fn := m.runFn
	m.mu.Unlock()
	if fn == nil {
		return runner.Result{}
	}
	return fn(spec)
}

func (m *ecoMockRunner) LookPath(file string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.paths[file]; ok && p != "" {
		return p, nil
	}
	if m.allFound {
		return "/fake/" + file, nil
	}
	return "", os.ErrNotExist
}

func (m *ecoMockRunner) BaseEnv() []string { return nil }

func (m *ecoMockRunner) callCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.specs)
}

func (m *ecoMockRunner) recordedSpecs() []runner.CmdSpec {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]runner.CmdSpec, len(m.specs))
	copy(out, m.specs)
	return out
}

func mkDir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
}

func mkFile(t *testing.T, p, content string, mode os.FileMode) {
	t.Helper()
	mkDir(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatalf("chmod %s: %v", p, err)
	}
}

func mkExec(t *testing.T, p string) {
	t.Helper()
	mkFile(t, p, "#!/bin/sh\nexit 0\n", 0o755)
}

func findStepByID(t *testing.T, steps []*engine.Step, id string) *engine.Step {
	t.Helper()
	for _, st := range steps {
		if st.ID == id {
			return st
		}
	}
	t.Fatalf("step %q not found", id)
	return nil
}

func execStepWithNeutralDir(t *testing.T, st *engine.Step, cfg *config.Config, r runner.Runner, dryRun bool, neutralDir string) state.StepRecord {
	t.Helper()
	if cfg == nil {
		cfg = testIsolatedConfig(t)
		cfg.AutoRetryTransient = false
	}
	offlineFeeds := runner.NewFeedClient(runner.FeedClientOptions{
		ReadOnly: true,
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("offline test transport")
		})},
	})
	rec := engine.Execute(context.Background(), engine.Options{
		Steps:      []*engine.Step{st},
		Runner:     r,
		Feeds:      offlineFeeds,
		Config:     cfg,
		DryRun:     dryRun,
		NeutralDir: neutralDir,
	})
	return rec.Steps[0]
}

func execStep(t *testing.T, st *engine.Step, r runner.Runner, dryRun bool) state.StepRecord {
	t.Helper()
	return execStepWithNeutralDir(t, st, nil, r, dryRun, "")
}

func TestOwnershipAndSafetyGuards(t *testing.T) {
	home := isolateEcosystemEnv(t)
	// Resolve /var -> /private/var symlink on macOS so custom brew.Prefix matches EvalSymlinks targets.
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	// 1. isSystemOrSIPPath (direct prefixes + symlink resolution)
	for _, sip := range []string{
		"/usr/bin/gem", "/usr/bin/python3", "/bin/bash", "/sbin/mount",
		"/usr/sbin/softwareupdate", "/System/Library/Frameworks/Ruby.framework/bin/ruby",
		"/Library/Apple/usr/bin/tool", "/Library/Developer/CommandLineTools/usr/bin/git",
		"/Applications/Xcode.app/Contents/Developer/usr/bin/git",
	} {
		if !isSystemOrSIPPath(sip) {
			t.Errorf("isSystemOrSIPPath(%q) = false, want true", sip)
		}
	}
	sipLink := filepath.Join(tmp, "env-link")
	if err := os.Symlink("/usr/bin/env", sipLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if !isSystemOrSIPPath(sipLink) {
		t.Error("isSystemOrSIPPath(symlink -> /usr/bin/env) = false, want true")
	}
	for _, userPath := range []string{"", filepath.Join(home, ".local", "bin", "uv"), "/opt/homebrew/bin/node"} {
		if isSystemOrSIPPath(userPath) {
			t.Errorf("isSystemOrSIPPath(%q) = true, want false", userPath)
		}
	}

	// 2. isBrewManagedBinary (prefix, Cellar symlink, Workbrew, Caskroom token)
	brewPrefix := filepath.Join(tmp, "custom-brew")
	brew := &BrewEnv{Prefix: brewPrefix}
	cellarBin := filepath.Join(brewPrefix, "Cellar", "poetry", "2.1.0", "bin", "poetry")
	mkExec(t, cellarBin)
	extLink := filepath.Join(tmp, "ext-bin", "poetry")
	mkDir(t, filepath.Dir(extLink))
	if err := os.Symlink(cellarBin, extLink); err != nil {
		t.Fatalf("symlink into Cellar: %v", err)
	}
	mkDir(t, filepath.Join(brewPrefix, "Caskroom", "flutter"))

	if !isBrewManagedBinary(filepath.Join(brewPrefix, "bin", "uv"), brew) ||
		!isBrewManagedBinary(extLink, brew) ||
		!isBrewManagedBinary("/opt/workbrew/bin/poetry", brew) ||
		!isBrewManagedBinary("/opt/homebrew/bin/ghcup", brew) ||
		!isBrewManagedBinary(filepath.Join(home, "sdks", "flutter", "bin", "flutter"), brew, "flutter") {
		t.Error("isBrewManagedBinary failed to recognize brew prefix, Cellar symlink, Workbrew, or Caskroom token")
	}
	if isBrewManagedBinary(filepath.Join(home, ".local", "bin", "poetry"), brew, "other-cask") {
		t.Error("standalone ~/.local/bin binary must not be flagged as brew-managed")
	}

	// 3. isManagedByToolWrapper (pipx, uv/tools, .sdkman, mise, asdf, custom SDKMAN_DIR)
	for _, wrapped := range []string{
		filepath.Join(home, ".local", "pipx", "venvs", "poetry", "bin", "poetry"),
		filepath.Join(home, "Library", "pipx", "venvs", "pdm", "bin", "pdm"),
		filepath.Join(home, ".local", "share", "uv", "tools", "ruff", "bin", "ruff"),
		filepath.Join(home, ".sdkman", "candidates", "jbang", "current", "bin", "jbang"),
		filepath.Join(home, ".local", "share", "mise", "installs", "node", "22", "bin", "node"),
		filepath.Join(home, ".asdf", "shims", "ruby"),
	} {
		if !isManagedByToolWrapper(wrapped) {
			t.Errorf("isManagedByToolWrapper(%q) = false, want true", wrapped)
		}
	}
	customSDK := filepath.Join(tmp, "custom-sdkman")
	t.Setenv("SDKMAN_DIR", customSDK)
	if !isManagedByToolWrapper(filepath.Join(customSDK, "candidates", "jbang", "current", "bin", "jbang")) {
		t.Error("custom SDKMAN_DIR binary must be flagged as wrapper-managed")
	}
	customXDG := filepath.Join(tmp, "xdg-data")
	t.Setenv("XDG_DATA_HOME", customXDG)
	if !isManagedByToolWrapper(filepath.Join(customXDG, "mise", "installs", "poetry", "2.0.0", "bin", "poetry")) {
		t.Error("XDG_DATA_HOME/mise binary must be flagged as wrapper-managed")
	}
	if isManagedByToolWrapper(filepath.Join(home, ".local", "bin", "poetry")) {
		t.Error("standalone ~/.local/bin/poetry must not be wrapper-managed")
	}

	// 4. isSafeUserScript (accepts 0o644 regular; rejects symlink, 0o666, 0o664, dir, relative)
	safeScript := filepath.Join(tmp, "safe.sh")
	worldScript := filepath.Join(tmp, "world.sh")
	groupScript := filepath.Join(tmp, "group.sh")
	mkFile(t, safeScript, "#!/bin/sh\n", 0o644)
	mkFile(t, worldScript, "#!/bin/sh\n", 0o666)
	mkFile(t, groupScript, "#!/bin/sh\n", 0o664)
	linkScript := filepath.Join(tmp, "link.sh")
	if err := os.Symlink(safeScript, linkScript); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if !isSafeUserScript(safeScript) {
		t.Error("isSafeUserScript(0o644 regular) = false, want true")
	}
	for _, bad := range []string{linkScript, worldScript, groupScript, "relative.sh", tmp} {
		if isSafeUserScript(bad) {
			t.Errorf("isSafeUserScript(%q) = true, want false", bad)
		}
	}

	// 4b. resolveSafeNVMScriptWithCellars (allows direct file and trusted Homebrew Cellar symlink; rejects arbitrary/world-writable targets)
	nvmDir := filepath.Join(tmp, "nvm")
	cellarDir := filepath.Join(tmp, "Cellar")
	untrustedDir := filepath.Join(tmp, "untrusted")
	cellarNvm := filepath.Join(cellarDir, "nvm", "0.41.0", "libexec", "nvm.sh")
	untrustedNvm := filepath.Join(untrustedDir, "nvm.sh")
	worldCellarNvm := filepath.Join(cellarDir, "nvm", "0.41.0", "libexec", "world.sh")
	mkFile(t, cellarNvm, "#!/bin/sh\n", 0o755)
	mkFile(t, untrustedNvm, "#!/bin/sh\n", 0o755)
	mkFile(t, worldCellarNvm, "#!/bin/sh\n", 0o777)
	if err := os.MkdirAll(nvmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	brewNvmLink := filepath.Join(nvmDir, "nvm.sh")
	if err := os.Symlink(cellarNvm, brewNvmLink); err != nil {
		t.Fatal(err)
	}
	if got, ok := resolveSafeNVMScriptWithCellars(brewNvmLink, nvmDir, cellarDir); !ok || got == "" {
		t.Errorf("resolveSafeNVMScriptWithCellars(Homebrew Cellar symlink) = (%q, %v), want ok", got, ok)
	}
	badLink := filepath.Join(nvmDir, "bad-nvm.sh")
	if err := os.Symlink(untrustedNvm, badLink); err != nil {
		t.Fatal(err)
	}
	if got, ok := resolveSafeNVMScriptWithCellars(badLink, nvmDir, cellarDir); ok {
		t.Errorf("resolveSafeNVMScriptWithCellars(untrusted target) = (%q, true), want false", got)
	}
	worldLink := filepath.Join(nvmDir, "world-nvm.sh")
	if err := os.Symlink(worldCellarNvm, worldLink); err != nil {
		t.Fatal(err)
	}
	if got, ok := resolveSafeNVMScriptWithCellars(worldLink, nvmDir, cellarDir); ok {
		t.Errorf("resolveSafeNVMScriptWithCellars(0777 target) = (%q, true), want false", got)
	}

	// 5. isValidToolName
	for _, good := range []string{"typescript", "@scope/pkg", "dotnet-ef", "java", "17.0.10-tem", "foo_bar+1:2.3"} {
		if !isValidToolName(good) {
			t.Errorf("isValidToolName(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", "-flag", "--evil", "../x", "a..b", "a//b", "a;b", "$(id)", "a b", "`id`", strings.Repeat("a", 129)} {
		if isValidToolName(bad) {
			t.Errorf("isValidToolName(%q) = true, want false", bad)
		}
	}

	// 6. standaloneSelfUpdateStep preserves fail-closed zero-value AutonomyInteractiveOnly
	if st := standaloneSelfUpdateStep(nil, selfUpdateSpec{id: "fail-closed-test", binName: "tool"}); st.Autonomy != engine.AutonomyInteractiveOnly {
		t.Errorf("standaloneSelfUpdateStep zero-value Autonomy = %v, want AutonomyInteractiveOnly", st.Autonomy)
	}
}
