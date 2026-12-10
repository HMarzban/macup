package providers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// Brew7CaskMeta holds fast offline metadata parsed from Homebrew 7's local API payload.
type Brew7CaskMeta struct {
	Token             string
	Version           string
	Homepage          string
	DownloadURL       string
	AppNames          []string
	QuitBundleIDs     []string
	KnownBundleIDs    []string // Bundle IDs from :uninstall :quit + :zap Preferences/SavedState (for identity matching)
	DependsOnFormulae []string
	MinMacOS          string // normalized version requirement, e.g. "15", "26", "27"
	MinMacOSName      string // human codename when known, e.g. "Sequoia", "Tahoe"
	CaveatsRosetta    bool   // true when upstream cask declares caveats { requires_rosetta }
	NeedsSudo         bool
	PureAppSafe       bool // pure-.app non-sudo cask safe for APFS CoW autonomous app-quit apply
	AutoUpdates       bool
	Deprecated        bool
	Disabled          bool
	DeprecateDate     string
	DisableDate       string
	Reason            string
	Replacement       string
}

// Brew7FormulaMeta holds fast offline metadata for a Homebrew formula.
type Brew7FormulaMeta struct {
	Name          string
	Homepage      string
	StableURL     string
	HeadURL       string
	HasBottle     bool // true when a prebuilt bottle checksum exists for this macOS/arch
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
	brew7Mu       sync.RWMutex
	brew7Catalog  *Brew7Catalog
	brew7LoadedAt int64
	brew7LoadedFn string
)

// brewAPICatalogPath returns the newest Homebrew 7 JWS payload (or legacy formula/cask JWS) path and mtime.
func brewAPICatalogPath() (string, int64) {
	home, _ := os.UserHomeDir()
	apiRoot := filepath.Join(home, "Library", "Caches", "Homebrew", "api")
	if matches, _ := filepath.Glob(filepath.Join(apiRoot, "internal", "packages.*.jws.json.payload")); len(matches) > 0 {
		bestPath := ""
		var bestMod int64 = -1
		for _, cand := range matches {
			if st, err := os.Stat(cand); err == nil {
				if m := st.ModTime().UnixNano(); m > bestMod {
					bestMod = m
					bestPath = cand
				}
			} else if bestPath == "" {
				bestPath = cand
			}
		}
		if bestMod < 0 {
			bestMod = 0
		}
		return bestPath, bestMod
	}
	for _, legacy := range []string{"cask.jws.json", "formula.jws.json"} {
		p := filepath.Join(apiRoot, legacy)
		if st, err := os.Stat(p); err == nil {
			return p, st.ModTime().UnixNano()
		}
	}
	return "", 0
}

// LoadBrew7Catalog loads Homebrew's local package catalog (~25ms, zero network/Ruby)
// and reloads automatically if `brew update` refreshes the local payload file mid-process.
func LoadBrew7Catalog() *Brew7Catalog {
	p, mtime := brewAPICatalogPath()
	brew7Mu.RLock()
	if brew7Catalog != nil && brew7LoadedFn == p && brew7LoadedAt == mtime {
		cat := brew7Catalog
		brew7Mu.RUnlock()
		return cat
	}
	brew7Mu.RUnlock()

	brew7Mu.Lock()
	defer brew7Mu.Unlock()
	if brew7Catalog != nil && brew7LoadedFn == p && brew7LoadedAt == mtime {
		return brew7Catalog
	}
	home, _ := os.UserHomeDir()
	apiRoot := filepath.Join(home, "Library", "Caches", "Homebrew", "api")
	if strings.HasSuffix(p, ".jws.json.payload") {
		casksBytes, formulaeBytes := readBrew7Sections(p)
		if len(casksBytes) > 0 || len(formulaeBytes) > 0 {
			today := time.Now().Format("2006-01-02")
			brew7Catalog = ParseBrew7CatalogSections(casksBytes, formulaeBytes, today)
			brew7LoadedFn = p
			brew7LoadedAt = mtime
			return brew7Catalog
		}
	}
	brew7Catalog = loadLegacyBrewCatalog(apiRoot)
	brew7LoadedFn = p
	brew7LoadedAt = mtime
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

// firstJSONString unmarshals either a JSON string ("https://...") or the leading string
// element of a heterogeneous Homebrew 7 array (["https://...", {":branch":"main"}]) with zero map allocs.
type firstJSONString string

func (f *firstJSONString) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if s[0] == '"' {
		var out string
		if json.Unmarshal([]byte(s), &out) == nil {
			*f = firstJSONString(strings.TrimSpace(out))
		}
		return nil
	}
	if s[0] != '[' {
		return nil
	}
	rest := strings.TrimSpace(s[1:])
	if len(rest) == 0 || rest[0] != '"' {
		return nil
	}
	escaped := false
	for i := 1; i < len(rest); i++ {
		if escaped {
			escaped = false
			continue
		}
		if rest[i] == '\\' {
			escaped = true
			continue
		}
		if rest[i] == '"' {
			var out string
			if json.Unmarshal([]byte(rest[:i+1]), &out) == nil {
				*f = firstJSONString(strings.TrimSpace(out))
			}
			return nil
		}
	}
	return nil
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
			Version           string                   `json:"version"`
			Homepage          string                   `json:"homepage"`
			URL               string                   `json:"url"`
			AutoUpdates       bool                     `json:"auto_updates"`
			Caveats           string                   `json:"caveats"`
			Artifacts         []map[string]interface{} `json:"artifacts"`
			DependsOn         map[string]interface{}   `json:"depends_on"`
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
				apps := extractAppNamesFromArtifacts(c.Artifacts)
				quitIDs := extractQuitBundleIDsFromArtifacts(c.Artifacts)
				needsSudo := caskArtifactsNeedSudo(c.Artifacts)
				minVer, minName := extractMinMacOS(c.DependsOn)
				cat.Casks[c.Token] = Brew7CaskMeta{
					Token:             c.Token,
					Version:           strings.TrimSpace(c.Version),
					Homepage:          strings.TrimSpace(c.Homepage),
					DownloadURL:       strings.TrimSpace(c.URL),
					AppNames:          apps,
					QuitBundleIDs:     quitIDs,
					KnownBundleIDs:    extractKnownBundleIDsFromArtifacts(c.Artifacts, quitIDs),
					DependsOnFormulae: extractDependsOnFormulae(c.DependsOn),
					MinMacOS:          minVer,
					MinMacOSName:      minName,
					CaveatsRosetta:    strings.Contains(strings.ToLower(c.Caveats), "rosetta"),
					NeedsSudo:         needsSudo,
					PureAppSafe:       len(apps) == 1 && !needsSudo && legacyArtifactsPureAppSafe(c.Artifacts),
					AutoUpdates:       c.AutoUpdates,
					Deprecated:        c.Deprecated,
					Disabled:          c.Disabled,
					DeprecateDate:     c.DeprecationDate,
					DisableDate:       c.DisableDate,
					Reason:            reason,
				}
			}
		}
	}
	if len(formulaePayload) > 0 {
		var formulae []struct {
			Name     string `json:"name"`
			Homepage string `json:"homepage"`
			URLs     struct {
				Stable struct {
					URL string `json:"url"`
				} `json:"stable"`
				Head struct {
					URL string `json:"url"`
				} `json:"head"`
			} `json:"urls"`
			Bottle            map[string]interface{} `json:"bottle"`
			Deprecated        bool                   `json:"deprecated"`
			DeprecationDate   string                 `json:"deprecation_date"`
			DeprecationReason string                 `json:"deprecation_reason"`
			Disabled          bool                   `json:"disabled"`
			DisableDate       string                 `json:"disable_date"`
			DisableReason     string                 `json:"disable_reason"`
		}
		if json.Unmarshal(formulaePayload, &formulae) == nil {
			for _, f := range formulae {
				reason := f.DisableReason
				if reason == "" {
					reason = f.DeprecationReason
				}
				cat.Formulae[f.Name] = Brew7FormulaMeta{
					Name:          f.Name,
					Homepage:      strings.TrimSpace(f.Homepage),
					StableURL:     strings.TrimSpace(f.URLs.Stable.URL),
					HeadURL:       strings.TrimSpace(f.URLs.Head.URL),
					HasBottle:     len(f.Bottle) > 0,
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
				st, serr := f.Stat()
				hdr := make([]byte, 2048)
				n, _ := f.Read(hdr)
				if serr == nil && st.Mode().IsRegular() {
					if nl := strings.IndexByte(string(hdr[:n]), '\n'); nl >= 0 {
						base := int64(nl + 1)
						const maxSectionBytes = 128 * 1024 * 1024
						readSpan := func(key string) []byte {
							span, ok := idx.TopLevel[key]
							if !ok || span[0] < 0 || span[1] <= 0 || span[1] > maxSectionBytes || base+span[0]+span[1] > st.Size() {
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
			Version        string                 `json:"version"`
			Homepage       string                 `json:"homepage"`
			URLArgs        firstJSONString        `json:"url_args"`
			AutoUpdates    bool                   `json:"auto_updates"`
			CaveatsRosetta bool                   `json:"caveats_rosetta"`
			RawArtifacts   [][]interface{}        `json:"raw_artifacts"`
			DependsOnArgs  map[string]interface{} `json:"depends_on_args"`
			DeprecateArgs  map[string]interface{} `json:"deprecate_args"`
			DisableArgs    map[string]interface{} `json:"disable_args"`
		}
		if json.Unmarshal(casksBytes, &rawCasks) == nil {
			for token, c := range rawCasks {
				dep, dis, depD, disD, reason, repl := parseDeprecateDisable(c.DeprecateArgs, c.DisableArgs, today)
				apps := extractAppNamesFromRawArtifacts(c.RawArtifacts)
				quitIDs := extractQuitBundleIDsFromRawArtifacts(c.RawArtifacts)
				needsSudo := rawArtifactsNeedSudo(c.RawArtifacts)
				minVer, minName := extractMinMacOS(c.DependsOnArgs)
				cat.Casks[token] = Brew7CaskMeta{
					Token:             token,
					Version:           strings.TrimSpace(c.Version),
					Homepage:          strings.TrimSpace(c.Homepage),
					DownloadURL:       string(c.URLArgs),
					AppNames:          apps,
					QuitBundleIDs:     quitIDs,
					KnownBundleIDs:    extractKnownBundleIDsFromRawArtifacts(c.RawArtifacts, quitIDs),
					DependsOnFormulae: extractDependsOnFormulae(c.DependsOnArgs),
					MinMacOS:          minVer,
					MinMacOSName:      minName,
					CaveatsRosetta:    c.CaveatsRosetta,
					NeedsSudo:         needsSudo,
					PureAppSafe:       len(apps) == 1 && !needsSudo && rawArtifactsPureAppSafe(c.RawArtifacts),
					AutoUpdates:       c.AutoUpdates,
					Deprecated:        dep,
					Disabled:          dis,
					DeprecateDate:     depD,
					DisableDate:       disD,
					Reason:            reason,
					Replacement:       repl,
				}
			}
		}
	}
	if len(formulaeBytes) > 0 {
		var rawFormulae map[string]struct {
			Homepage       string                 `json:"homepage"`
			StableURLArgs  firstJSONString        `json:"stable_url_args"`
			HeadURLArgs    firstJSONString        `json:"head_url_args"`
			BottleChecksum string                 `json:"bottle_checksum"`
			DeprecateArgs  map[string]interface{} `json:"deprecate_args"`
			DisableArgs    map[string]interface{} `json:"disable_args"`
		}
		if json.Unmarshal(formulaeBytes, &rawFormulae) == nil {
			for name, f := range rawFormulae {
				dep, dis, depD, disD, reason, repl := parseDeprecateDisable(f.DeprecateArgs, f.DisableArgs, today)
				cat.Formulae[name] = Brew7FormulaMeta{
					Name:          name,
					Homepage:      strings.TrimSpace(f.Homepage),
					StableURL:     string(f.StableURLArgs),
					HeadURL:       string(f.HeadURLArgs),
					HasBottle:     strings.TrimSpace(f.BottleChecksum) != "",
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

type macOSReleaseInfo struct {
	version string
	label   string
}

var macOSCodenameTable = map[string]macOSReleaseInfo{
	"el_capitan":  {version: "10.11", label: "El Capitan"},
	"sierra":      {version: "10.12", label: "Sierra"},
	"high_sierra": {version: "10.13", label: "High Sierra"},
	"mojave":      {version: "10.14", label: "Mojave"},
	"catalina":    {version: "10.15", label: "Catalina"},
	"big_sur":     {version: "11", label: "Big Sur"},
	"monterey":    {version: "12", label: "Monterey"},
	"ventura":     {version: "13", label: "Ventura"},
	"sonoma":      {version: "14", label: "Sonoma"},
	"sequoia":     {version: "15", label: "Sequoia"},
	"tahoe":       {version: "26", label: "Tahoe"},
	"golden_gate": {version: "27", label: "Golden Gate"},
}

func resolveMacOSRequirementToken(raw string) (ver, label string) {
	s := strings.ToLower(strings.TrimSpace(raw))
	for {
		prev := s
		s = strings.TrimPrefix(s, ">=")
		s = strings.TrimPrefix(s, "==")
		s = strings.TrimPrefix(s, ":")
		s = strings.TrimSpace(s)
		if s == prev {
			break
		}
	}
	if s == "" || s == "any" {
		return "", ""
	}
	if info, ok := macOSCodenameTable[s]; ok {
		return info.version, info.label
	}
	// Accept raw numeric version like "14", "15.2", "26".
	if s[0] >= '0' && s[0] <= '9' {
		for _, r := range s {
			if !((r >= '0' && r <= '9') || r == '.') {
				return "", ""
			}
		}
		return s, ""
	}
	return "", ""
}

// extractMinMacOS parses Homebrew 7 (`depends_on_args[":macos"]`) and legacy (`depends_on["macos"]`)
// macOS version requirements into a normalized minimum version string (e.g. "15", "26", "27").
func extractMinMacOS(deps map[string]interface{}) (minVer, minName string) {
	if len(deps) == 0 {
		return "", ""
	}
	var raw interface{}
	if v, ok := deps[":macos"]; ok {
		raw = v
	} else if v, ok := deps["macos"]; ok {
		raw = v
	} else {
		return "", ""
	}

	pickLowest := func(items []interface{}) (string, string) {
		bestVer, bestName := "", ""
		for _, it := range items {
			s, ok := it.(string)
			if !ok {
				continue
			}
			v, n := resolveMacOSRequirementToken(s)
			if v == "" {
				continue
			}
			if bestVer == "" || compareDotVersions(v, bestVer) < 0 {
				bestVer, bestName = v, n
			}
		}
		return bestVer, bestName
	}

	switch x := raw.(type) {
	case string:
		return resolveMacOSRequirementToken(x)
	case []interface{}:
		return pickLowest(x)
	case map[string]interface{}:
		for _, op := range []string{">=", ":>=", "==", ":=="} {
			v, ok := x[op]
			if !ok {
				continue
			}
			switch inner := v.(type) {
			case string:
				return resolveMacOSRequirementToken(inner)
			case []interface{}:
				return pickLowest(inner)
			}
		}
	}
	return "", ""
}

// MacOSVersionSatisfies reports whether currentMacOS satisfies requiredMin (e.g. "15.2" >= "15").
// Fails open (returns true) when either version is empty or unparseable so unknown codenames never block updates.
func MacOSVersionSatisfies(currentMacOS, requiredMin string) bool {
	currentMacOS = strings.TrimSpace(currentMacOS)
	requiredMin = strings.TrimSpace(requiredMin)
	if currentMacOS == "" || requiredMin == "" {
		return true
	}
	return compareDotVersions(currentMacOS, requiredMin) >= 0
}

func compareDotVersions(a, b string) int {
	pa := strings.Split(strings.TrimSpace(a), ".")
	pb := strings.Split(strings.TrimSpace(b), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var va, vb int
		if i < len(pa) {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	return 0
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
		if k == "uninstall" && len(entry) >= 2 {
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

var (
	pureAppAllowedArtifacts = map[string]bool{
		"app": true, "zap": true, "caveats": true, "uninstall": true,
	}
	pureAppAllowedUninstallKeys = map[string]bool{
		"quit": true, "signal": true,
	}
)

func rawArtifactsPureAppSafe(raw [][]interface{}) bool {
	if len(raw) == 0 {
		return false
	}
	for _, entry := range raw {
		if len(entry) == 0 {
			continue
		}
		kind, ok := entry[0].(string)
		if !ok {
			return false
		}
		k := strings.TrimPrefix(kind, ":")
		if !pureAppAllowedArtifacts[k] {
			return false
		}
		if k == "uninstall" && len(entry) >= 2 {
			if !uninstallDirectivePureAppSafe(entry[1]) {
				return false
			}
		}
	}
	return true
}

func legacyArtifactsPureAppSafe(artifacts []map[string]interface{}) bool {
	if len(artifacts) == 0 {
		return false
	}
	for _, obj := range artifacts {
		for k, v := range obj {
			if !pureAppAllowedArtifacts[k] {
				return false
			}
			if k == "uninstall" && !uninstallDirectivePureAppSafe(v) {
				return false
			}
		}
	}
	return true
}

func uninstallDirectivePureAppSafe(v interface{}) bool {
	switch u := v.(type) {
	case map[string]interface{}:
		for uk := range u {
			if !pureAppAllowedUninstallKeys[strings.TrimPrefix(uk, ":")] {
				return false
			}
		}
	case []interface{}:
		for _, item := range u {
			m, ok := item.(map[string]interface{})
			if !ok {
				return false
			}
			for uk := range m {
				if !pureAppAllowedUninstallKeys[strings.TrimPrefix(uk, ":")] {
					return false
				}
			}
		}
	default:
		return false
	}
	return true
}

func extractQuitBundleIDsFromRawArtifacts(raw [][]interface{}) []string {
	var out []string
	seen := make(map[string]bool)
	addVal := func(v interface{}) {
		switch x := v.(type) {
		case string:
			s := strings.TrimSpace(x)
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		case []interface{}:
			for _, it := range x {
				if s, ok := it.(string); ok {
					s = strings.TrimSpace(s)
					if s != "" && !seen[s] {
						seen[s] = true
						out = append(out, s)
					}
				}
			}
		}
	}
	for _, entry := range raw {
		if len(entry) < 2 {
			continue
		}
		kind, ok := entry[0].(string)
		if !ok || strings.TrimPrefix(kind, ":") != "uninstall" {
			continue
		}
		switch v := entry[1].(type) {
		case map[string]interface{}:
			if q, ok := v[":quit"]; ok {
				addVal(q)
			}
			if q, ok := v["quit"]; ok {
				addVal(q)
			}
		case []interface{}:
			for _, item := range v {
				if m, ok := item.(map[string]interface{}); ok {
					if q, ok := m[":quit"]; ok {
						addVal(q)
					}
					if q, ok := m["quit"]; ok {
						addVal(q)
					}
				}
			}
		}
	}
	return out
}

func extractQuitBundleIDsFromArtifacts(artifacts []map[string]interface{}) []string {
	var raw [][]interface{}
	for _, obj := range artifacts {
		if v, ok := obj["uninstall"]; ok {
			raw = append(raw, []interface{}{"uninstall", v})
		}
	}
	return extractQuitBundleIDsFromRawArtifacts(raw)
}

func extractDependsOnFormulae(deps map[string]interface{}) []string {
	if len(deps) == 0 {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, key := range []string{":formula", "formula"} {
		v, ok := deps[key]
		if !ok {
			continue
		}
		switch x := v.(type) {
		case string:
			if tok := normalizeFormulaToken(x); tok != "" && !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
			}
		case []interface{}:
			for _, it := range x {
				if s, ok := it.(string); ok {
					if tok := normalizeFormulaToken(s); tok != "" && !seen[tok] {
						seen[tok] = true
						out = append(out, tok)
					}
				}
			}
		}
	}
	return out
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

type brewInfoJSON struct {
	Casks []struct {
		Token     string                   `json:"token"`
		Artifacts []map[string]interface{} `json:"artifacts"`
	} `json:"casks"`
}

var sudoArtifactKeys = map[string]bool{
	"launchctl": true, "pkgutil": true, "script": true, "early_script": true,
	"delete": true, "kext": true, "pkg": true, "installer": true,
	"preflight": true, "postflight": true, "uninstall_preflight": true, "uninstall_postflight": true,
	"preflight_steps": true, "postflight_steps": true, "uninstall_preflight_steps": true, "uninstall_postflight_steps": true,
}

// DetectSudoCasks inspects Homebrew cask artifacts and returns tokens that may invoke sudo.
func DetectSudoCasks(ctx context.Context, r runner.Runner, brewBin string, casks []string) map[string]bool {
	out := make(map[string]bool, len(casks))
	if len(casks) == 0 {
		return out
	}
	markAll := func() map[string]bool {
		for _, c := range casks {
			out[c] = true
		}
		return out
	}
	safeCasks := make([]string, 0, len(casks))
	for _, c := range casks {
		if IsValidBrewToken(c) {
			safeCasks = append(safeCasks, c)
		}
	}
	if len(safeCasks) == 0 {
		return out
	}
	args := append([]string{"info", "--cask", "--json=v2", "--"}, safeCasks...)
	res := r.Run(ctx, runner.CmdSpec{Name: brewBin, Args: args, Timeout: 30 * time.Second})
	if res.ExitCode != 0 {
		return markAll()
	}
	start := strings.IndexByte(res.Output, '{')
	if start < 0 {
		return markAll()
	}
	var parsed brewInfoJSON
	if err := json.Unmarshal([]byte(res.Output[start:]), &parsed); err != nil {
		return markAll()
	}
	for _, c := range parsed.Casks {
		if caskArtifactsNeedSudo(c.Artifacts) {
			out[c.Token] = true
		}
	}
	return out
}

func caskArtifactsNeedSudo(artifacts []map[string]interface{}) bool {
	for _, obj := range artifacts {
		for k, v := range obj {
			if sudoArtifactKeys[k] {
				return true
			}
			if k == "uninstall" || k == "zap" {
				if arr, ok := v.([]interface{}); ok {
					for _, item := range arr {
						if m, ok := item.(map[string]interface{}); ok {
							for uk := range m {
								if sudoArtifactKeys[uk] {
									return true
								}
							}
						}
					}
				}
			}
		}
	}
	return false
}
