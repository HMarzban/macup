package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func ephemeralReadOnlyFeeds() *runner.FeedClient {
	return runner.NewFeedClient(runner.FeedClientOptions{
		ReadOnly:  true,
		UserAgent: "macup/" + config.Version,
	})
}

func offlineReason(captive bool) string {
	if captive {
		return "captive portal detected"
	}
	return "network offline"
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
	alias = strings.TrimSpace(alias)
	if depth > 8 || alias == "" {
		return ""
	}
	norm := alias
	if !strings.HasPrefix(norm, "v") && norm[0] >= '0' && norm[0] <= '9' {
		norm = "v" + norm
	}
	if slices.Contains(installed, norm) {
		return norm
	}
	if alias == "node" || alias == "stable" {
		return installed[len(installed)-1]
	}
	if next := readTrimmed(filepath.Join(nvmDir, "alias", alias)); next != "" && next != alias {
		return resolveNVMAlias(nvmDir, next, installed, depth+1)
	}
	if alias == "lts/*" {
		if next := readTrimmed(filepath.Join(nvmDir, "alias", "lts", "*")); next != "" && next != alias {
			return resolveNVMAlias(nvmDir, next, installed, depth+1)
		}
		return installed[len(installed)-1]
	}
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
	slices.SortFunc(vers, CompareSemver)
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
	return readPackageJSONVersion(filepath.Join(nvmDir, "versions", "node", nodeVer, "lib", "node_modules", "npm", "package.json"))
}

func readTrimmed(p string) string {
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func resolveMirrorBaseURL(defaultBase string, envKeys ...string) (base string, custom bool, ok bool) {
	sawConfigured := false
	for _, k := range envKeys {
		raw := strings.TrimSpace(os.Getenv(k))
		if raw == "" {
			continue
		}
		sawConfigured = true
		u, err := state.ValidateExternalURL(raw, false)
		if err != nil || u.RawQuery != "" || u.Fragment != "" {
			continue
		}
		return strings.TrimRight(u.String(), "/"), true, true
	}
	if sawConfigured {
		return "", false, false
	}
	return defaultBase, false, true
}

func mirrorCacheKey(baseKey, mirrorBase string, custom bool) string {
	if !custom {
		return baseKey
	}
	sum := sha256.Sum256([]byte(mirrorBase))
	return baseKey + "_" + hex.EncodeToString(sum[:4])
}

// FetchLatestNodeVersion resolves the latest Node LTS or current version directly via
// https://nodejs.org/dist/index.json (or NVM_NODEJS_ORG_MIRROR / FNM_NODE_DIST_MIRROR
// when set to a valid external HTTPS URL) with ETag caching (~150ms vs ~6s spawning nvm.sh).
func FetchLatestNodeVersion(ctx context.Context, feeds *runner.FeedClient, channel string) (string, bool) {
	base, custom, ok := resolveMirrorBaseURL("https://nodejs.org/dist", "NVM_NODEJS_ORG_MIRROR", "FNM_NODE_DIST_MIRROR")
	if !ok {
		return "", false
	}
	if feeds == nil {
		feeds = ephemeralReadOnlyFeeds()
		defer feeds.CloseIdleConnections()
	}
	key := mirrorCacheKey("node_index", base, custom)
	res, err := feeds.FetchCached(ctx, runner.CachedFetchRequest{
		URL:             base + "/index.json",
		RelCachePath:    "cache/" + key + ".json",
		Accept:          "application/json",
		MaxWireBytes:    4 * 1024 * 1024,
		MaxDecodedBytes: 8 * 1024 * 1024,
	})
	if err != nil || len(res.Body) == 0 {
		return "", false
	}
	return ParseNodeIndexVersion(res.Body, channel)
}

// ParseNodeIndexVersion extracts the newest Node version for "lts" or "current" from index.json.
func ParseNodeIndexVersion(data []byte, channel string) (string, bool) {
	var releases []struct {
		Version string `json:"version"`
		LTS     any    `json:"lts"`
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
func FetchLatestNPMVersion(ctx context.Context, feeds *runner.FeedClient) (string, bool) {
	return FetchLatestNPMPackageVersion(ctx, feeds, "npm")
}

// FetchLatestNPMPackageVersion queries registry.npmjs.org/<pkg>/latest (or
// NPM_CONFIG_REGISTRY / npm_config_registry when set to a valid external HTTPS URL)
// with ETag caching (~120ms).
func FetchLatestNPMPackageVersion(ctx context.Context, feeds *runner.FeedClient, pkg string) (string, bool) {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" || strings.HasPrefix(pkg, "/") || strings.Contains(pkg, "..") || strings.ContainsAny(pkg, " \t\r\n?#") {
		return "", false
	}
	base, custom, ok := resolveMirrorBaseURL("https://registry.npmjs.org", "NPM_CONFIG_REGISTRY", "npm_config_registry")
	if !ok {
		return "", false
	}
	if feeds == nil {
		feeds = ephemeralReadOnlyFeeds()
		defer feeds.CloseIdleConnections()
	}
	safeKey := mirrorCacheKey("npm_"+strings.NewReplacer("/", "_", "@", "", ".", "_").Replace(pkg), base, custom)
	res, err := feeds.FetchCached(ctx, runner.CachedFetchRequest{
		URL:             base + "/" + pkg + "/latest",
		RelCachePath:    "cache/" + safeKey + ".json",
		Accept:          "application/json",
		MaxWireBytes:    512 * 1024,
		MaxDecodedBytes: 1024 * 1024,
	})
	if err != nil || len(res.Body) == 0 {
		return "", false
	}
	var doc struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(res.Body, &doc) != nil || strings.TrimSpace(doc.Version) == "" {
		return "", false
	}
	return strings.TrimSpace(doc.Version), true
}

// FetchGoLatestVersion checks proxy.golang.org/<escapedMod>/@latest in ~150ms,
// returning ("", false) for private modules or network failures so callers safely fall back.
func FetchGoLatestVersion(ctx context.Context, feeds *runner.FeedClient, modPath, goPrivate string) (string, bool) {
	if !IsValidGoModulePath(modPath) || MatchGoPrivatePatterns(modPath, goPrivate) {
		return "", false
	}
	if feeds == nil {
		feeds = ephemeralReadOnlyFeeds()
		defer feeds.CloseIdleConnections()
	}
	escaped := escapeGoModulePath(modPath)
	reqURL := fmt.Sprintf("https://proxy.golang.org/%s/@latest", escaped)
	resp, err := feeds.GetBounded(ctx, runner.BoundedGetRequest{
		URL:             reqURL,
		Accept:          "application/json",
		MaxWireBytes:    64 * 1024,
		MaxDecodedBytes: 64 * 1024,
	})
	if err != nil || resp.StatusCode != 200 {
		return "", false
	}
	var info struct {
		Version string `json:"Version"`
	}
	if json.Unmarshal(resp.Body, &info) != nil || strings.TrimSpace(info.Version) == "" {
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

// installedCaskAppsByToken resolves .app names for one installed cask token from local Caskroom metadata.
func installedCaskAppsByToken(brew *BrewEnv, token string) []string {
	if brew == nil || !IsValidBrewToken(token) {
		return nil
	}
	short := token
	if idx := strings.LastIndex(short, "/"); idx >= 0 {
		short = short[idx+1:]
	}
	if short == "" {
		return nil
	}
	caskDir := filepath.Join(brew.Prefix, "Caskroom", short)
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
	files, _ := filepath.Glob(filepath.Join(caskDir, ".metadata", "*", "*", "Casks", "*.json"))
	for _, mf := range files {
		if data, err := os.ReadFile(mf); err == nil {
			for _, a := range extractAppsFromCaskJSON(data) {
				add(a)
			}
		}
	}
	appMatches, _ := filepath.Glob(filepath.Join(caskDir, "*", "*.app"))
	for _, am := range appMatches {
		add(filepath.Base(am))
	}
	rbs, _ := filepath.Glob(filepath.Join(caskDir, ".metadata", "*", "*", "Casks", "*.rb"))
	for _, rf := range rbs {
		if data, err := os.ReadFile(rf); err == nil {
			for _, a := range extractAppsFromCaskRB(string(data)) {
				add(a)
			}
		}
	}
	return apps
}
