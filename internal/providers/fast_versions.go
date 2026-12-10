package providers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var fastHTTPClient = &http.Client{
	Timeout: 6 * time.Second,
	Transport: &http.Transport{
		TLSClientConfig: runner.TLSConfigWithCorpCA(),
		Proxy: func(r *http.Request) (*url.URL, error) {
			return runner.ParseProxyEnvForURL(r.URL)
		},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return http.ErrUseLastResponse
		}
		if _, err := runner.ValidateExternalURL(req.URL.String(), false); err != nil {
			return http.ErrUseLastResponse
		}
		return nil
	},
}

// ResetFastHTTPIdleConnections closes idle keep-alive sockets on fastHTTPClient
// so retries open fresh connections after a network drop or VPN transition.
func ResetFastHTTPIdleConnections() {
	if fastHTTPClient != nil {
		fastHTTPClient.CloseIdleConnections()
	}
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

// fetchWithETag fetches a JSON URL using conditional If-None-Match caching on disk.
func fetchWithETag(ctx context.Context, rawURL, cacheDir, key string) ([]byte, bool) {
	var bodyPath, etagPath, savedETag string
	if cacheDir != "" && key != "" {
		bodyPath = filepath.Join(cacheDir, key+".json")
		etagPath = filepath.Join(cacheDir, key+".etag")
		savedETag = readTrimmed(etagPath)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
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
		_ = state.WriteAtomic(bodyPath, data, 0o600)
		if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
			_ = state.WriteAtomic(etagPath, []byte(etag), 0o600)
		}
	}
	return data, true
}

func resolveMirrorBaseURL(defaultBase string, envKeys ...string) (base string, custom bool, ok bool) {
	sawConfigured := false
	for _, k := range envKeys {
		raw := strings.TrimSpace(os.Getenv(k))
		if raw == "" {
			continue
		}
		sawConfigured = true
		u, err := runner.ValidateExternalURL(raw, false)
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
func FetchLatestNodeVersion(ctx context.Context, cacheDir, channel string) (string, bool) {
	base, custom, ok := resolveMirrorBaseURL("https://nodejs.org/dist", "NVM_NODEJS_ORG_MIRROR", "FNM_NODE_DIST_MIRROR")
	if !ok {
		return "", false
	}
	key := mirrorCacheKey("node_index", base, custom)
	data, ok := fetchWithETag(ctx, base+"/index.json", cacheDir, key)
	if !ok {
		return "", false
	}
	return ParseNodeIndexVersion(data, channel)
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
func FetchLatestNPMVersion(ctx context.Context, cacheDir string) (string, bool) {
	return FetchLatestNPMPackageVersion(ctx, cacheDir, "npm")
}

// FetchLatestNPMPackageVersion queries registry.npmjs.org/<pkg>/latest (or
// NPM_CONFIG_REGISTRY / npm_config_registry when set to a valid external HTTPS URL)
// with ETag caching (~120ms).
func FetchLatestNPMPackageVersion(ctx context.Context, cacheDir, pkg string) (string, bool) {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" || strings.HasPrefix(pkg, "/") || strings.Contains(pkg, "..") || strings.ContainsAny(pkg, " \t\r\n?#") {
		return "", false
	}
	base, custom, ok := resolveMirrorBaseURL("https://registry.npmjs.org", "NPM_CONFIG_REGISTRY", "npm_config_registry")
	if !ok {
		return "", false
	}
	safeKey := mirrorCacheKey("npm_"+strings.NewReplacer("/", "_", "@", "", ".", "_").Replace(pkg), base, custom)
	data, ok := fetchWithETag(ctx, base+"/"+pkg+"/latest", cacheDir, safeKey)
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
	if !IsValidGoModulePath(modPath) || MatchGoPrivatePatterns(modPath, goPrivate) {
		return "", false
	}
	escaped := escapeGoModulePath(modPath)
	reqURL := fmt.Sprintf("https://proxy.golang.org/%s/@latest", escaped)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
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
