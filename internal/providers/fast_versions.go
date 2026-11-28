package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

var fastHTTPClient = &http.Client{Timeout: 6 * time.Second}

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
		return v, v != ""
	}
	for _, r := range releases {
		if s, ok := r.LTS.(string); ok && s != "" {
			v := strings.TrimSpace(r.Version)
			return v, v != ""
		}
	}
	return "", false
}

// FetchLatestNPMVersion queries registry.npmjs.org/npm/latest with ETag caching (~120ms).
func FetchLatestNPMVersion(ctx context.Context, cacheDir string) (string, bool) {
	data, ok := fetchWithETag(ctx, "https://registry.npmjs.org/npm/latest", cacheDir, "npm_latest")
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
	if modPath == "" || isGoPrivate(modPath, goPrivate) {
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
	if strings.TrimSpace(goPrivate) == "" {
		return false
	}
	for _, pat := range strings.Split(goPrivate, ",") {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if strings.HasPrefix(modPath, pat) {
			return true
		}
		if ok, _ := path.Match(pat, modPath); ok {
			return true
		}
	}
	return false
}

// Brew7CaskMeta holds fast offline metadata parsed from Homebrew 7's local API payload.
type Brew7CaskMeta struct {
	Token         string
	AppNames      []string
	NeedsSudo     bool
	AutoUpdates   bool
	Deprecated    bool
	Disabled      bool
	DeprecateDate string
	DisableDate   string
	Reason        string
	Replacement   string
}

// Brew7FormulaMeta holds fast offline metadata for a Homebrew formula.
type Brew7FormulaMeta struct {
	Name          string
	Deprecated    bool
	Disabled      bool
	DeprecateDate string
	DisableDate   string
	Reason        string
	Replacement   string
}

// Brew7Catalog is an in-process cached view of Homebrew 7's local package catalog.
type Brew7Catalog struct {
	Casks    map[string]Brew7CaskMeta
	Formulae map[string]Brew7FormulaMeta
}

var (
	brew7Once    sync.Once
	brew7Catalog *Brew7Catalog
)

// LoadBrew7Catalog loads Homebrew's local package catalog once per process (~25ms, zero network/Ruby):
// first Homebrew 7+'s api/internal/packages.*.jws.json.payload (+ .index), falling back cleanly
// to legacy Homebrew 4/5/6 api/cask.jws.json + api/formula.jws.json.
func LoadBrew7Catalog() *Brew7Catalog {
	brew7Once.Do(func() {
		home, _ := os.UserHomeDir()
		apiRoot := filepath.Join(home, "Library", "Caches", "Homebrew", "api")
		if matches, _ := filepath.Glob(filepath.Join(apiRoot, "internal", "packages.*.jws.json.payload")); len(matches) > 0 {
			casksBytes, formulaeBytes := readBrew7Sections(matches[0])
			if len(casksBytes) > 0 || len(formulaeBytes) > 0 {
				today := time.Now().Format("2006-01-02")
				brew7Catalog = ParseBrew7CatalogSections(casksBytes, formulaeBytes, today)
				return
			}
		}
		brew7Catalog = loadLegacyBrewCatalog(apiRoot)
	})
	return brew7Catalog
}

func loadLegacyBrewCatalog(apiRoot string) *Brew7Catalog {
	readPayload := func(file string) []byte {
		data, err := os.ReadFile(filepath.Join(apiRoot, file))
		if err != nil {
			return nil
		}
		var env struct {
			Payload string `json:"payload"`
		}
		if json.Unmarshal(data, &env) != nil || env.Payload == "" {
			return nil
		}
		return []byte(env.Payload)
	}
	casksPayload := readPayload("cask.jws.json")
	formulaePayload := readPayload("formula.jws.json")
	if len(casksPayload) == 0 && len(formulaePayload) == 0 {
		return nil
	}
	return ParseLegacyBrewJWS(casksPayload, formulaePayload)
}

// ParseLegacyBrewJWS parses Homebrew 4/5/6 cask.jws.json & formula.jws.json payloads
// into the unified Brew7Catalog format so older Homebrew installs work identically.
func ParseLegacyBrewJWS(casksPayload, formulaePayload []byte) *Brew7Catalog {
	cat := &Brew7Catalog{
		Casks:    make(map[string]Brew7CaskMeta),
		Formulae: make(map[string]Brew7FormulaMeta),
	}
	if len(casksPayload) > 0 {
		var casks []struct {
			Token             string                   `json:"token"`
			AutoUpdates       bool                     `json:"auto_updates"`
			Artifacts         []map[string]interface{} `json:"artifacts"`
			Deprecated        bool                     `json:"deprecated"`
			DeprecationDate   string                   `json:"deprecation_date"`
			DeprecationReason string                   `json:"deprecation_reason"`
			Disabled          bool                     `json:"disabled"`
			DisableDate       string                   `json:"disable_date"`
			DisableReason     string                   `json:"disable_reason"`
		}
		if json.Unmarshal(casksPayload, &casks) == nil {
			for _, c := range casks {
				reason := c.DisableReason
				if reason == "" {
					reason = c.DeprecationReason
				}
				cat.Casks[c.Token] = Brew7CaskMeta{
					Token:         c.Token,
					AppNames:      extractAppNamesFromArtifacts(c.Artifacts),
					NeedsSudo:     caskArtifactsNeedSudo(c.Artifacts),
					AutoUpdates:   c.AutoUpdates,
					Deprecated:    c.Deprecated,
					Disabled:      c.Disabled,
					DeprecateDate: c.DeprecationDate,
					DisableDate:   c.DisableDate,
					Reason:        reason,
				}
			}
		}
	}
	if len(formulaePayload) > 0 {
		var formulae []struct {
			Name              string `json:"name"`
			Deprecated        bool   `json:"deprecated"`
			DeprecationDate   string `json:"deprecation_date"`
			DeprecationReason string `json:"deprecation_reason"`
			Disabled          bool   `json:"disabled"`
			DisableDate       string `json:"disable_date"`
			DisableReason     string `json:"disable_reason"`
		}
		if json.Unmarshal(formulaePayload, &formulae) == nil {
			for _, f := range formulae {
				reason := f.DisableReason
				if reason == "" {
					reason = f.DeprecationReason
				}
				cat.Formulae[f.Name] = Brew7FormulaMeta{
					Name:          f.Name,
					Deprecated:    f.Deprecated,
					Disabled:      f.Disabled,
					DeprecateDate: f.DeprecationDate,
					DisableDate:   f.DisableDate,
					Reason:        reason,
				}
			}
		}
	}
	return cat
}

func readBrew7Sections(payloadPath string) (casksBytes, formulaeBytes []byte) {
	if idxData, err := os.ReadFile(payloadPath + ".index"); err == nil {
		var idx struct {
			TopLevel map[string][2]int64 `json:"top_level"`
		}
		if json.Unmarshal(idxData, &idx) == nil {
			if f, err := os.Open(payloadPath); err == nil {
				defer f.Close()
				hdr := make([]byte, 2048)
				n, _ := f.Read(hdr)
				if nl := strings.IndexByte(string(hdr[:n]), '\n'); nl >= 0 {
					base := int64(nl + 1)
					readSpan := func(key string) []byte {
						span, ok := idx.TopLevel[key]
						if !ok || span[1] <= 0 {
							return nil
						}
						buf := make([]byte, span[1])
						if rn, rerr := f.ReadAt(buf, base+span[0]); rerr == nil && int64(rn) == span[1] {
							return buf
						}
						return nil
					}
					casksBytes = readSpan("casks")
					formulaeBytes = readSpan("formulae")
					if len(casksBytes) > 0 || len(formulaeBytes) > 0 {
						return casksBytes, formulaeBytes
					}
				}
			}
		}
	}

	// Fallback when .index is missing: parse line 2 of the payload file.
	data, err := os.ReadFile(payloadPath)
	if err != nil {
		return nil, nil
	}
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &raw) == nil {
			return raw["casks"], raw["formulae"]
		}
	}
	return nil, nil
}

// ParseBrew7CatalogSections parses raw JSON maps for Homebrew 7 "casks" and "formulae".
func ParseBrew7CatalogSections(casksBytes, formulaeBytes []byte, today string) *Brew7Catalog {
	cat := &Brew7Catalog{
		Casks:    make(map[string]Brew7CaskMeta),
		Formulae: make(map[string]Brew7FormulaMeta),
	}
	if len(casksBytes) > 0 {
		var rawCasks map[string]struct {
			AutoUpdates   bool                   `json:"auto_updates"`
			RawArtifacts  [][]interface{}        `json:"raw_artifacts"`
			DeprecateArgs map[string]interface{} `json:"deprecate_args"`
			DisableArgs   map[string]interface{} `json:"disable_args"`
		}
		if json.Unmarshal(casksBytes, &rawCasks) == nil {
			for token, c := range rawCasks {
				dep, dis, depD, disD, reason, repl := parseDeprecateDisable(c.DeprecateArgs, c.DisableArgs, today)
				cat.Casks[token] = Brew7CaskMeta{
					Token:         token,
					AppNames:      extractAppNamesFromRawArtifacts(c.RawArtifacts),
					NeedsSudo:     rawArtifactsNeedSudo(c.RawArtifacts),
					AutoUpdates:   c.AutoUpdates,
					Deprecated:    dep,
					Disabled:      dis,
					DeprecateDate: depD,
					DisableDate:   disD,
					Reason:        reason,
					Replacement:   repl,
				}
			}
		}
	}
	if len(formulaeBytes) > 0 {
		var rawFormulae map[string]struct {
			DeprecateArgs map[string]interface{} `json:"deprecate_args"`
			DisableArgs   map[string]interface{} `json:"disable_args"`
		}
		if json.Unmarshal(formulaeBytes, &rawFormulae) == nil {
			for name, f := range rawFormulae {
				dep, dis, depD, disD, reason, repl := parseDeprecateDisable(f.DeprecateArgs, f.DisableArgs, today)
				cat.Formulae[name] = Brew7FormulaMeta{
					Name:          name,
					Deprecated:    dep,
					Disabled:      dis,
					DeprecateDate: depD,
					DisableDate:   disD,
					Reason:        reason,
					Replacement:   repl,
				}
			}
		}
	}
	return cat
}

func rawArtifactsNeedSudo(raw [][]interface{}) bool {
	for _, entry := range raw {
		if len(entry) == 0 {
			continue
		}
		kind, ok := entry[0].(string)
		if !ok {
			continue
		}
		k := strings.TrimPrefix(kind, ":")
		if sudoArtifactKeys[k] {
			return true
		}
		if (k == "uninstall" || k == "zap") && len(entry) >= 2 {
			switch v := entry[1].(type) {
			case map[string]interface{}:
				for uk := range v {
					if sudoArtifactKeys[strings.TrimPrefix(uk, ":")] {
						return true
					}
				}
			case []interface{}:
				for _, item := range v {
					if m, ok := item.(map[string]interface{}); ok {
						for uk := range m {
							if sudoArtifactKeys[strings.TrimPrefix(uk, ":")] {
								return true
							}
						}
					}
				}
			}
		}
	}
	return false
}

func parseDeprecateDisable(depArgs, disArgs map[string]interface{}, today string) (deprecated, disabled bool, depDate, disDate, reason, replacement string) {
	getStr := func(m map[string]interface{}, keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimPrefix(strings.TrimSpace(v), ":")
			}
		}
		return ""
	}
	if len(disArgs) > 0 {
		disDate = getStr(disArgs, ":date", "date")
		if disDate == "" || today == "" || disDate <= today {
			disabled = true
			reason = getStr(disArgs, ":because", "because")
			replacement = getStr(disArgs, ":replacement_formula", ":replacement_cask", "replacement_formula", "replacement_cask")
		}
	}
	if len(depArgs) > 0 {
		depDate = getStr(depArgs, ":date", "date")
		if depDate == "" || today == "" || depDate <= today {
			deprecated = true
			if reason == "" {
				reason = getStr(depArgs, ":because", "because")
			}
			if replacement == "" {
				replacement = getStr(depArgs, ":replacement_formula", ":replacement_cask", "replacement_formula", "replacement_cask")
			}
		}
	}
	return
}

// DetectRunningApps returns a lowercased set of currently running macOS .app bundle names
// (e.g. "cursor.app" -> true, "ghostty.app" -> true) using `ps -axo comm=` (~5ms).
func DetectRunningApps(ctx context.Context, r runner.Runner) map[string]bool {
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "ps",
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
	if brew == nil || token == "" {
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
