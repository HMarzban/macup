package providers

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/HMarzban/macup/internal/plist"
)

// EffectiveBundleIDs returns KnownBundleIDs when populated, falling back to QuitBundleIDs.
func (m Brew7CaskMeta) EffectiveBundleIDs() []string {
	if len(m.KnownBundleIDs) > 0 {
		return m.KnownBundleIDs
	}
	return m.QuitBundleIDs
}

// MatchesBundleID reports whether an on-disk app's CFBundleIdentifier matches this cask's
// known Bundle IDs (exact match or a helper sub-bundle under the app's Bundle ID).
func (m Brew7CaskMeta) MatchesBundleID(bundleID string) bool {
	low := strings.ToLower(strings.TrimSpace(bundleID))
	if low == "" {
		return false
	}
	for _, k := range m.EffectiveBundleIDs() {
		kl := strings.ToLower(strings.TrimSpace(k))
		if kl != "" && (kl == low || strings.HasPrefix(kl, low+".")) {
			return true
		}
	}
	return false
}

// ContradictsBundleID reports whether this cask declares known Bundle IDs that conflict with bundleID.
func (m Brew7CaskMeta) ContradictsBundleID(bundleID string) bool {
	return strings.TrimSpace(bundleID) != "" && len(m.EffectiveBundleIDs()) > 0 && !m.MatchesBundleID(bundleID)
}

// HasTargetAppName reports whether this cask installs an .app bundle with the given basename.
func (m Brew7CaskMeta) HasTargetAppName(appBase string) bool {
	target := strings.ToLower(strings.TrimSpace(appBase))
	if target == "" {
		return false
	}
	for _, a := range m.AppNames {
		if strings.ToLower(strings.TrimSpace(a)) == target {
			return true
		}
	}
	return false
}

func isValidCatalogBundleID(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) < 3 || strings.ContainsAny(s, "*/ \t\r\n") {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		if len(part) == 0 {
			return false
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
				(i > 0 && (c == '-' || c == '_'))
			if !ok {
				return false
			}
		}
	}
	low := strings.ToLower(s)
	for _, bad := range []string{
		"com.apple.", "org.sparkle-project.", "com.plausiblelabs.",
		"net.hockeyapp.", "com.crashlytics.", "io.fabric.",
		"com.microsoft.appcenter", "org.chromium.",
	} {
		if strings.HasPrefix(low, bad) {
			return false
		}
	}
	return !strings.HasSuffix(low, ".plist") && !strings.HasSuffix(low, ".savedstate")
}

// extractKnownBundleIDsFromRawArtifacts combines valid :uninstall :quit Bundle IDs with
// single-segment Bundle IDs declared in :zap Preferences/*.plist and Saved Application State/*.savedState.
func extractKnownBundleIDsFromRawArtifacts(raw [][]interface{}, quitIDs []string) []string {
	var out []string
	seen := make(map[string]bool)
	addID := func(s string) {
		s = strings.TrimSpace(s)
		if !isValidCatalogBundleID(s) {
			return
		}
		low := strings.ToLower(s)
		if !seen[low] {
			seen[low] = true
			out = append(out, s)
		}
	}
	for _, q := range quitIDs {
		addID(q)
	}
	addZapPath := func(p string) {
		p = strings.TrimSpace(p)
		for _, pair := range [][2]string{
			{"~/Library/Preferences/", ".plist"},
			{"~/Library/Saved Application State/", ".savedState"},
		} {
			if strings.HasPrefix(p, pair[0]) && strings.HasSuffix(p, pair[1]) {
				rem := p[len(pair[0]) : len(p)-len(pair[1])]
				if !strings.Contains(rem, "/") {
					addID(rem)
				}
			}
		}
	}
	inspectZapMap := func(m map[string]interface{}) {
		for _, key := range []string{":trash", "trash"} {
			v, ok := m[key]
			if !ok {
				continue
			}
			switch x := v.(type) {
			case string:
				addZapPath(x)
			case []interface{}:
				for _, it := range x {
					if s, ok := it.(string); ok {
						addZapPath(s)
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
		if !ok || strings.TrimPrefix(kind, ":") != "zap" {
			continue
		}
		switch v := entry[1].(type) {
		case map[string]interface{}:
			inspectZapMap(v)
		case []interface{}:
			for _, item := range v {
				if m, ok := item.(map[string]interface{}); ok {
					inspectZapMap(m)
				}
			}
		}
	}
	return out
}

func extractKnownBundleIDsFromArtifacts(artifacts []map[string]interface{}, quitIDs []string) []string {
	var raw [][]interface{}
	for _, obj := range artifacts {
		if v, ok := obj["zap"]; ok {
			raw = append(raw, []interface{}{"zap", v})
		}
	}
	return extractKnownBundleIDsFromRawArtifacts(raw, quitIDs)
}

type homebrewCaskIndex struct {
	cat   *Brew7Catalog
	byApp map[string][]string
}

func buildHomebrewCaskIndex(cat *Brew7Catalog) *homebrewCaskIndex {
	idx := &homebrewCaskIndex{
		cat:   cat,
		byApp: make(map[string][]string),
	}
	if cat == nil {
		return idx
	}
	for token, meta := range cat.Casks {
		if meta.Disabled || len(meta.AppNames) == 0 {
			continue
		}
		seenApp := make(map[string]bool, len(meta.AppNames))
		for _, app := range meta.AppNames {
			key := strings.ToLower(strings.TrimSpace(app))
			if key == "" || seenApp[key] {
				continue
			}
			seenApp[key] = true
			idx.byApp[key] = append(idx.byApp[key], token)
		}
	}
	for key, toks := range idx.byApp {
		sort.Slice(toks, func(i, j int) bool {
			if len(toks[i]) != len(toks[j]) {
				return len(toks[i]) < len(toks[j])
			}
			return toks[i] < toks[j]
		})
		idx.byApp[key] = toks
	}
	return idx
}

// match resolves the unambiguous Homebrew Cask token that installs appBase in-place
// without contradicting the on-disk app's CFBundleIdentifier.
// Rules:
//  1. Candidate casks must install the exact target `.app` filename (prevents duplicating apps
//     when a cask renames via `target:`, e.g. Telegram.app vs telegram-desktop's Telegram Desktop.app).
//  2. Prefer candidates whose KnownBundleIDs match bundleID directly; reject ambiguous editions
//     when multiple distinct non-variant casks share both filename and Bundle ID.
//  3. Fall back to filename only when at most one non-variant cask claims appBase AND its
//     KnownBundleIDs do not contradict bundleID.
func (idx *homebrewCaskIndex) match(appBase, bundleID string) string {
	if idx == nil || idx.cat == nil {
		return ""
	}
	cands := idx.byApp[strings.ToLower(strings.TrimSpace(appBase))]
	if len(cands) == 0 {
		return ""
	}
	bid := strings.TrimSpace(bundleID)
	if bid != "" {
		var exact []string
		for _, tok := range cands {
			if idx.cat.Casks[tok].MatchesBundleID(bid) {
				exact = append(exact, tok)
			}
		}
		if len(exact) == 1 {
			return exact[0]
		}
		if len(exact) > 1 {
			var nonVarExact []string
			for _, tok := range exact {
				if !isCaskVariant(tok) {
					nonVarExact = append(nonVarExact, tok)
				}
			}
			if len(nonVarExact) == 1 {
				return nonVarExact[0]
			}
			return ""
		}
	}

	var nonVarAll []string
	for _, tok := range cands {
		if !isCaskVariant(tok) {
			nonVarAll = append(nonVarAll, tok)
		}
	}
	if len(nonVarAll) > 1 {
		return ""
	}
	var cand string
	switch {
	case len(nonVarAll) == 1:
		cand = nonVarAll[0]
	case len(cands) == 1:
		cand = cands[0]
	default:
		return ""
	}
	if idx.cat.Casks[cand].ContradictsBundleID(bid) {
		return ""
	}
	return cand
}

// MatchHomebrewCaskForApp resolves the unambiguous in-place Homebrew Cask token for an on-disk
// app bundle basename and CFBundleIdentifier.
func MatchHomebrewCaskForApp(cat *Brew7Catalog, appBase, bundleID string) string {
	return buildHomebrewCaskIndex(cat).match(appBase, bundleID)
}

func lookupCaskMeta(cat *Brew7Catalog, caskToken string) (string, Brew7CaskMeta, bool) {
	if cat == nil {
		return "", Brew7CaskMeta{}, false
	}
	short := strings.TrimSpace(caskToken)
	if idx := strings.LastIndex(short, "/"); idx >= 0 {
		short = short[idx+1:]
	}
	if short == "" {
		return "", Brew7CaskMeta{}, false
	}
	if meta, ok := cat.Casks[short]; ok {
		return short, meta, true
	}
	if meta, ok := cat.Casks[strings.ToLower(short)]; ok {
		return strings.ToLower(short), meta, true
	}
	return short, Brew7CaskMeta{}, false
}

func readAppBundleIDFast(appPath string) string {
	if strings.TrimSpace(appPath) == "" {
		return ""
	}
	dict, ok := plist.ParseFile(filepath.Join(appPath, "Contents", "Info.plist"), "CFBundleIdentifier")
	if !ok {
		return ""
	}
	return strings.TrimSpace(plist.String(dict, "CFBundleIdentifier"))
}

// ValidateAdoptCaskIdentity refuses adopting/replacing an on-disk .app bundle with a cask
// whose installed target .app filename differs (would duplicate the app) or whose known
// Bundle IDs contradict the on-disk app's CFBundleIdentifier (would overwrite a different app).
func ValidateAdoptCaskIdentity(cat *Brew7Catalog, caskToken, appPath string) error {
	if cat == nil || strings.TrimSpace(appPath) == "" {
		return nil
	}
	short, meta, ok := lookupCaskMeta(cat, caskToken)
	if !ok || len(meta.AppNames) == 0 {
		return nil
	}
	base := filepath.Base(strings.TrimRight(appPath, "/"))
	if strings.HasSuffix(strings.ToLower(base), ".app") && !meta.HasTargetAppName(base) {
		return fmt.Errorf("%s does not match Homebrew cask %q target (%s); adopting would install a duplicate app",
			base, short, strings.Join(meta.AppNames, ", "))
	}
	if bid := readAppBundleIDFast(appPath); meta.ContradictsBundleID(bid) {
		return fmt.Errorf("%s (%s) does not match Homebrew cask %q (%s); refusing to overwrite a different app",
			base, bid, short, strings.Join(meta.EffectiveBundleIDs(), ", "))
	}
	return nil
}

// ValidateCaskBundleIdentity checks whether an already-linked on-disk .app bundle's
// CFBundleIdentifier contradicts the Homebrew cask's known Bundle IDs (e.g. Telegram Desktop
// com.tdesktop.Telegram accidentally linked to cask "telegram" ru.keepcoder.Telegram).
func ValidateCaskBundleIdentity(cat *Brew7Catalog, caskToken, appPath string) error {
	if cat == nil || strings.TrimSpace(appPath) == "" {
		return nil
	}
	short, meta, ok := lookupCaskMeta(cat, caskToken)
	if !ok || len(meta.AppNames) == 0 {
		return nil
	}
	if bid := readAppBundleIDFast(appPath); meta.ContradictsBundleID(bid) {
		base := filepath.Base(strings.TrimRight(appPath, "/"))
		return fmt.Errorf("%s (%s) does not match Homebrew cask %q (%s); unlink first with 'brew uninstall --cask %s'",
			base, bid, short, strings.Join(meta.EffectiveBundleIDs(), ", "), short)
	}
	return nil
}
