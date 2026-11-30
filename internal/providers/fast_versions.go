package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var fastHTTPClient = &http.Client{
	Timeout: 6 * time.Second,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !strings.EqualFold(req.URL.Scheme, "https") {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

// ResolveNVMDefaultVersion resolves nvm's default Node version (e.g. "v26.13.1")
// directly from $NVM_DIR/alias and $NVM_DIR/versions/node in <1ms without spawning bash.
func ResolveNVMDefaultVersion(nvmDir string) string {
	if nvmDir == "" {
		return ""
	}
	installed := listInstalledNVMVersions(nvmDir)
	if len(installed) == 0 {
		return ""
	}
	alias := readTrimmed(filepath.Join(nvmDir, "alias", "default"))
	if alias == "" {
		return ""
	}
	return resolveNVMAlias(nvmDir, alias, installed, 0)
}

func resolveNVMAlias(nvmDir, alias string, installed []string, depth int) string {
	if depth > 8 || alias == "" {
		return ""
	}
	alias = strings.TrimSpace(alias)
	// Exact installed match?
	norm := alias
	if !strings.HasPrefix(norm, "v") && len(norm) > 0 && norm[0] >= '0' && norm[0] <= '9' {
		norm = "v" + norm
	}
	for _, v := range installed {
		if v == norm {
			return v
		}
	}
	// Built-in aliases: node / stable -> highest installed version.
	if alias == "node" || alias == "stable" {
		return installed[len(installed)-1]
	}
	// Follow alias file in $NVM_DIR/alias/<alias>.
	if next := readTrimmed(filepath.Join(nvmDir, "alias", alias)); next != "" && next != alias {
		return resolveNVMAlias(nvmDir, next, installed, depth+1)
	}
	// lts/* -> follow alias/lts/* or fall back to highest installed even-major version.
	if alias == "lts/*" {
		if next := readTrimmed(filepath.Join(nvmDir, "alias", "lts", "*")); next != "" && next != alias {
			return resolveNVMAlias(nvmDir, next, installed, depth+1)
		}
		return installed[len(installed)-1]
	}
	// Prefix match (e.g. "26" or "v26.13" -> highest matching installed version).
	prefix := norm
	if !strings.HasSuffix(prefix, ".") {
		prefix += "."
	}
	for i := len(installed) - 1; i >= 0; i-- {
		if strings.HasPrefix(installed[i], prefix) {
			return installed[i]
		}
	}
	return ""
}

func listInstalledNVMVersions(nvmDir string) []string {
	entries, err := os.ReadDir(filepath.Join(nvmDir, "versions", "node"))
	if err != nil {
		return nil
	}
	var vers []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "v") {
			vers = append(vers, e.Name())
		}
	}
	sort.Slice(vers, func(i, j int) bool { return CompareSemver(vers[i], vers[j]) < 0 })
	return vers
}

// NVMHasVersion reports whether a specific Node version (e.g. "v26.13.1") is installed in nvm.
func NVMHasVersion(nvmDir, ver string) bool {
	if nvmDir == "" || ver == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(nvmDir, "versions", "node", ver, "bin", "node"))
	return err == nil
}

// ReadLocalNPMVersion reads the bundled npm version inside an nvm Node install in <1ms.
func ReadLocalNPMVersion(nvmDir, nodeVer string) string {
	if nvmDir == "" || nodeVer == "" {
		return ""
	}
	pkgPath := filepath.Join(nvmDir, "versions", "node", nodeVer, "lib", "node_modules", "npm", "package.json")
	data, err := os.ReadFile(pkgPath)
	if err != nil {
		return ""
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return ""
	}
	return strings.TrimSpace(pkg.Version)
}

func readTrimmed(p string) string {
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// fetchWithETag fetches a JSON URL using conditional If-None-Match caching on disk.
func fetchWithETag(ctx context.Context, url, cacheDir, key string) ([]byte, bool) {
	var bodyPath, etagPath, savedETag string
	if cacheDir != "" && key != "" {
		bodyPath = filepath.Join(cacheDir, key+".json")
		etagPath = filepath.Join(cacheDir, key+".etag")
		savedETag = readTrimmed(etagPath)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("User-Agent", "macup/"+config.Version)
	req.Header.Set("Accept", "application/json")
	if savedETag != "" {
		req.Header.Set("If-None-Match", savedETag)
	}
	resp, err := fastHTTPClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && bodyPath != "" {
		if data, err := os.ReadFile(bodyPath); err == nil && len(data) > 0 {
			return data, true
		}
		return nil, false
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
	if err != nil || len(data) == 0 {
		return nil, false
	}
	if bodyPath != "" {
		_ = state.WriteAtomic(bodyPath, data, 0o644)
		if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
			_ = state.WriteAtomic(etagPath, []byte(etag), 0o644)
		}
	}
	return data, true
}

// FetchLatestNodeVersion resolves the latest Node LTS or current version directly via
// https://nodejs.org/dist/index.json with ETag caching (~150ms vs ~6s spawning nvm.sh).
func FetchLatestNodeVersion(ctx context.Context, cacheDir, channel string) (string, bool) {
	data, ok := fetchWithETag(ctx, "https://nodejs.org/dist/index.json", cacheDir, "node_index")
	if !ok {
		return "", false
	}
	return ParseNodeIndexVersion(data, channel)
}

// ParseNodeIndexVersion extracts the newest Node version for "lts" or "current" from index.json.
func ParseNodeIndexVersion(data []byte, channel string) (string, bool) {
	var releases []struct {
		Version string      `json:"version"`
		LTS     interface{} `json:"lts"`
	}
	if json.Unmarshal(data, &releases) != nil || len(releases) == 0 {
		return "", false
	}
	if channel == "current" {
		v := strings.TrimSpace(releases[0].Version)
		return v, IsValidNodeVersion(v)
	}
	for _, r := range releases {
		if s, ok := r.LTS.(string); ok && s != "" {
			v := strings.TrimSpace(r.Version)
			return v, IsValidNodeVersion(v)
		}
	}
	return "", false
}

// FetchLatestNPMVersion queries registry.npmjs.org/npm/latest with ETag caching (~120ms).
func FetchLatestNPMVersion(ctx context.Context, cacheDir string) (string, bool) {
	return FetchLatestNPMPackageVersion(ctx, cacheDir, "npm")
}

// FetchLatestNPMPackageVersion queries registry.npmjs.org/<pkg>/latest with ETag caching (~120ms).
func FetchLatestNPMPackageVersion(ctx context.Context, cacheDir, pkg string) (string, bool) {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return "", false
	}
	safeKey := "npm_" + strings.NewReplacer("/", "_", "@", "", ".", "_").Replace(pkg)
	data, ok := fetchWithETag(ctx, "https://registry.npmjs.org/"+pkg+"/latest", cacheDir, safeKey)
	if !ok {
		return "", false
	}
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &doc) != nil || strings.TrimSpace(doc.Version) == "" {
		return "", false
	}
	return strings.TrimSpace(doc.Version), true
}

// FetchGoLatestVersion checks proxy.golang.org/<escapedMod>/@latest in ~150ms,
// returning ("", false) for private modules or network failures so callers safely fall back.
func FetchGoLatestVersion(ctx context.Context, modPath, goPrivate string) (string, bool) {
	if !IsValidGoModulePath(modPath) || isGoPrivate(modPath, goPrivate) {
		return "", false
	}
	escaped := escapeGoModulePath(modPath)
	url := fmt.Sprintf("https://proxy.golang.org/%s/@latest", escaped)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("User-Agent", "macup/"+config.Version)
	resp, err := fastHTTPClient.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", false
	}
	var info struct {
		Version string `json:"Version"`
	}
	if json.Unmarshal(body, &info) != nil || strings.TrimSpace(info.Version) == "" {
		return "", false
	}
	return strings.TrimSpace(info.Version), true
}

func escapeGoModulePath(p string) string {
	var b strings.Builder
	for _, r := range p {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isGoPrivate(modPath, goPrivate string) bool {
	return MatchGoPrivatePatterns(modPath, goPrivate)
}

// DetectRunningApps returns a lowercased set of currently running macOS .app bundle names
// (e.g. "cursor.app" -> true, "ghostty.app" -> true) using `ps -axo comm=` (~5ms).
func DetectRunningApps(ctx context.Context, r runner.Runner) map[string]bool {
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/bin/ps",
		Args:    []string{"-axo", "comm="},
		Timeout: 3 * time.Second,
	})
	return ParseRunningAppsPS(res.Output)
}

// ParseRunningAppsPS extracts lowercased top-level ".app" bundle names from `ps -axo comm=`.
func ParseRunningAppsPS(out string) map[string]bool {
	running := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		idx := strings.Index(line, ".app/")
		if idx < 0 {
			continue
		}
		prefix := line[:idx+4] // up through ".app"
		base := filepath.Base(prefix)
		if strings.HasSuffix(strings.ToLower(base), ".app") {
			running[strings.ToLower(base)] = true
		}
	}
	return running
}

// installedCaskAppsByToken resolves .app names for one installed cask token from local Caskroom metadata.
func installedCaskAppsByToken(brew *BrewEnv, token string) []string {
	if brew == nil || !IsValidBrewToken(token) {
		return nil
	}
	caskDir := filepath.Join(brew.Prefix, "Caskroom", token)
	seen := make(map[string]bool)
	var apps []string
	add := func(a string) {
		a = filepath.Base(strings.TrimSpace(a))
		if a == "" || !strings.HasSuffix(strings.ToLower(a), ".app") {
			return
		}
		k := strings.ToLower(a)
		if !seen[k] {
			seen[k] = true
			apps = append(apps, a)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(caskDir, ".metadata", "*", "*", "Casks", "*.json")); len(files) > 0 {
		for _, mf := range files {
			if data, err := os.ReadFile(mf); err == nil {
				for _, a := range extractAppsFromCaskJSON(data) {
					add(a)
				}
			}
		}
	}
	if appMatches, _ := filepath.Glob(filepath.Join(caskDir, "*", "*.app")); len(appMatches) > 0 {
		for _, am := range appMatches {
			add(filepath.Base(am))
		}
	}
	if rbs, _ := filepath.Glob(filepath.Join(caskDir, ".metadata", "*", "*", "Casks", "*.rb")); len(rbs) > 0 {
		for _, rf := range rbs {
			if data, err := os.ReadFile(rf); err == nil {
				for _, a := range extractAppsFromCaskRB(string(data)) {
					add(a)
				}
			}
		}
	}
	return apps
}
