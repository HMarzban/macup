package providers

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// brewAPIRoot is the api/ directory inside Homebrew's cache.
func brewAPIRoot() string {
	return filepath.Join(brewCacheDir(), "api")
}

// brewCacheDir resolves HOMEBREW_CACHE the way bin/brew does: the environment,
// overridden by the system, prefix and user brew.env files (later wins).
func brewCacheDir() string {
	home, _ := os.UserHomeDir()
	prefix := os.Getenv("HOMEBREW_PREFIX")
	if prefix == "" {
		prefix = "/opt/homebrew"
		if runtime.GOARCH == "amd64" {
			prefix = "/usr/local"
		}
	}
	userDir := filepath.Join(home, ".homebrew")
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		userDir = filepath.Join(d, "homebrew")
	} else if d := os.Getenv("HOMEBREW_XDG_CONFIG_HOME"); d != "" {
		userDir = filepath.Join(d, "homebrew")
	}

	const systemEnv = "/etc/homebrew/brew.env"
	vars := map[string]string{
		"HOMEBREW_CACHE":                     os.Getenv("HOMEBREW_CACHE"),
		"HOMEBREW_SYSTEM_ENV_TAKES_PRIORITY": os.Getenv("HOMEBREW_SYSTEM_ENV_TAKES_PRIORITY"),
	}
	readBrewEnvFile(systemEnv, vars)
	systemWins := vars["HOMEBREW_SYSTEM_ENV_TAKES_PRIORITY"] != ""
	readBrewEnvFile(filepath.Join(prefix, "etc", "homebrew", "brew.env"), vars)
	readBrewEnvFile(filepath.Join(userDir, "brew.env"), vars)
	if systemWins {
		readBrewEnvFile(systemEnv, vars)
	}

	if dir := vars["HOMEBREW_CACHE"]; filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	return filepath.Join(home, "Library", "Caches", "Homebrew")
}

// readBrewEnvFile copies the KEY=value lines for keys already in vars.
// bin/brew takes the value literally: no quoting or expansion.
func readBrewEnvFile(path string, vars map[string]string) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if _, wanted := vars[k]; ok && wanted {
			vars[k] = v
		}
	}
}
