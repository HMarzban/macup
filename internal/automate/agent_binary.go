package automate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// versionedInstall describes a binary in a folder that its package manager
// replaces on upgrade, and the launcher that keeps working across upgrades.
type versionedInstall struct {
	manager string // "Homebrew" | "aqua" | "mise"
	folder  string // what the version folder is called
	proxy   string
}

// findVersionedInstall recognises a path inside a version folder. A symlinked
// version such as mise's "latest" already follows upgrades and is not one.
func findVersionedInstall(path string) (versionedInstall, bool) {
	for _, name := range []string{"Cellar", "Caskroom"} {
		if i := strings.Index(path, "/"+name+"/"); i > 0 {
			return versionedInstall{"Homebrew", "Homebrew " + name, filepath.Join(path[:i], "bin", "macup")}, true
		}
	}
	if i := strings.Index(path, "/pkgs/"); i > 0 && strings.Contains(path[i:], "/github.com/") {
		return versionedInstall{"aqua", "aqua package", filepath.Join(path[:i], "bin", "macup")}, true
	}
	if i := strings.Index(path, "/installs/"); i > 0 && isMiseDataDir(path[:i]) {
		root := path[:i]
		parts := strings.Split(path[i+len("/installs/"):], "/")
		if len(parts) >= 3 {
			st, err := os.Lstat(filepath.Join(root, "installs", parts[0], parts[1]))
			if err != nil || st.Mode()&os.ModeSymlink == 0 {
				return versionedInstall{"mise", "mise version", filepath.Join(root, "shims", "macup")}, true
			}
		}
	}
	return versionedInstall{}, false
}

func isMiseDataDir(dir string) bool {
	if custom := strings.TrimSpace(os.Getenv("MISE_DATA_DIR")); custom != "" && filepath.Clean(custom) == dir {
		return true
	}
	return filepath.Base(dir) == "mise"
}

// IsVersionedBinaryPath reports whether an upgrade would remove or strand path.
func IsVersionedBinaryPath(path string) bool {
	v, ok := findVersionedInstall(path)
	return ok && v.proxy != path
}

// launcherManager names the version manager whose launcher path is, if any.
func launcherManager(path string) string {
	dir := filepath.Dir(path)
	switch filepath.Base(dir) {
	case "shims":
		if isMiseDataDir(filepath.Dir(dir)) {
			return "mise"
		}
	case "bin":
		root := filepath.Dir(dir)
		if custom := strings.TrimSpace(os.Getenv("AQUA_ROOT_DIR")); (custom != "" && filepath.Clean(custom) == root) || filepath.Base(root) == "aquaproj-aqua" {
			return "aqua"
		}
	}
	return ""
}

// launcherEnvKeys are the settings aqua and mise launchers need to find macup
// outside the user's shell.
var launcherEnvKeys = []string{
	"AQUA_CONFIG", "AQUA_GLOBAL_CONFIG", "AQUA_ROOT_DIR",
	"MISE_CONFIG_DIR", "MISE_DATA_DIR", "MISE_GLOBAL_CONFIG_FILE",
}

// launcherExports renders the launcher settings as shell exports for scripts
// that start macup from a bare environment.
func launcherExports(macupBin string) string {
	if launcherManager(macupBin) == "" {
		return ""
	}
	env, _ := CaptureLaunchdEnv(os.Environ())
	var b strings.Builder
	for _, k := range launcherEnvKeys {
		if v := env[k]; v != "" {
			b.WriteString("export " + k + "=" + runner.ShellQuote(v) + "; ")
		}
	}
	return b.String()
}

// standardBrewDirs are already on the agent's PATH.
var standardBrewDirs = []string{"/opt/workbrew/bin", "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin"}

// customBrewDirs returns the directories launchd needs to find a Homebrew
// outside the standard prefixes.
func customBrewDirs(r runner.Runner) []string {
	bin, err := r.LookPath("brew")
	if err != nil || !filepath.IsAbs(bin) || strings.ContainsAny(bin, ":\r\n") {
		return nil
	}
	dir := filepath.Dir(bin)
	if slices.Contains(standardBrewDirs, dir) {
		return nil
	}
	return []string{dir, filepath.Join(filepath.Dir(dir), "sbin")}
}

// probeMacupVersion runs `bin --version` with only the given environment, which
// is what launchd would give it.
func probeMacupVersion(ctx context.Context, r runner.Runner, bin string, env map[string]string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	args := []string{"-i", "HOME=" + home}
	if user := os.Getenv("USER"); user != "" {
		args = append(args, "USER="+user)
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		args = append(args, k+"="+env[k])
	}
	res := r.Run(ctx, runner.CmdSpec{Name: "/usr/bin/env", Args: append(args, bin, "--version"), Timeout: 20 * time.Second})
	first, _, _ := strings.Cut(strings.TrimSpace(res.Output), "\n")
	fields := strings.Fields(first)
	if res.ExitCode == 0 && len(fields) >= 2 && fields[0] == "macup" {
		return fields[1], nil
	}
	if first == "" {
		first = fmt.Sprintf("exit %d", res.ExitCode)
	}
	return "", fmt.Errorf("%s", state.ToASCIIPlain(runner.RedactSecrets(first)))
}

// agentBinary picks the binary launchd should run and proves a version-manager
// launcher can start it there.
func agentBinary(ctx context.Context, r runner.Runner, binPath string, env map[string]string) (string, error) {
	bin := ResolveStableBinaryPath(binPath)
	if bin == "" || !filepath.IsAbs(bin) {
		return "", fmt.Errorf("cannot resolve absolute binary path for LaunchAgent")
	}
	if v, ok := findVersionedInstall(bin); ok && v.proxy != bin {
		return "", fmt.Errorf("this macup is in a %s version folder that an upgrade removes, and %s has no launcher for it; install macup through %s's global config, or with Homebrew, then try again", v.manager, v.manager, v.manager)
	}
	manager := launcherManager(bin)
	if manager == "" {
		return bin, nil
	}
	hint := "set AQUA_GLOBAL_CONFIG to the aqua.yaml that lists macup"
	if manager == "mise" {
		hint = "add macup to the global config with 'mise use -g'"
	}
	got, err := probeMacupVersion(ctx, r, bin, env)
	if err != nil {
		return "", fmt.Errorf("the %s launcher %s does not start outside this shell (%v); %s, then try again", manager, state.ShortPath(bin), err, hint)
	}
	if got != config.Version {
		return "", fmt.Errorf("the %s launcher %s runs macup %s, not %s; %s, then try again", manager, state.ShortPath(bin), got, config.Version, hint)
	}
	return bin, nil
}

// readAgentPlist returns the program and environment of the installed agent.
func readAgentPlist() (binPath string, env map[string]string, ok bool) {
	dict, ok := plist.ParseFile(PlistPath())
	if !ok {
		return "", nil, false
	}
	if args, isList := dict["ProgramArguments"].([]any); isList && len(args) > 0 {
		binPath, _ = args[0].(string)
	}
	env = map[string]string{}
	if vars, isDict := dict["EnvironmentVariables"].(map[string]any); isDict {
		for k, v := range vars {
			if s, isString := v.(string); isString && isValidEnvVarName(k) {
				env[k] = s
			}
		}
	}
	return binPath, env, true
}

// AgentBinaryWarning says why the installed agent would not run the macup you
// expect, as "what: path". It only reads the file system.
func AgentBinaryWarning() string {
	bin, _, ok := readAgentPlist()
	if !ok || bin == "" {
		return ""
	}
	return binaryWarning(bin)
}

func binaryWarning(bin string) string {
	what := ""
	v, versioned := findVersionedInstall(bin)
	versioned = versioned && v.proxy != bin
	switch {
	case !isExecutableFile(bin) && versioned:
		what = "Agent binary is missing from an old " + v.folder + " folder"
	case !isExecutableFile(bin):
		what = "Agent binary is missing"
	case versioned:
		what = "Agent stays in a " + v.folder + " folder on upgrade"
	default:
		return ""
	}
	return what + ": " + state.ToASCIIPlain(state.ShortPath(bin))
}

// agentVersionWarning compares the agent's version with this one. The same file
// needs no subprocess.
func agentVersionWarning(ctx context.Context, r runner.Runner, bin string, env map[string]string) string {
	agent, err := os.Stat(bin)
	if err != nil || filepath.Base(bin) != "macup" || !filepath.IsAbs(bin) {
		return ""
	}
	if exe, err := os.Executable(); err == nil {
		if self, err := os.Stat(exe); err == nil && os.SameFile(self, agent) {
			return ""
		}
	}
	short := state.ToASCIIPlain(state.ShortPath(bin))
	got, err := probeMacupVersion(ctx, r, bin, env)
	if err != nil {
		return "Agent binary does not answer --version: " + short
	}
	if got != config.Version {
		return fmt.Sprintf("Agent runs macup %s, not %s: %s", state.ToASCIIPlain(got), config.Version, short)
	}
	return ""
}
