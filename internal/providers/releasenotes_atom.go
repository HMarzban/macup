package providers

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

func atomAlternateLinkURL(attrs []xml.Attr) string {
	var href, rel string
	for _, a := range attrs {
		switch strings.ToLower(a.Name.Local) {
		case "href":
			href = a.Value
		case "rel":
			rel = strings.ToLower(a.Value)
		}
	}
	if (rel != "" && rel != "alternate") || href == "" {
		return ""
	}
	safe, ok := state.ValidatePublicHTTPSURL(href)
	if !ok {
		return ""
	}
	return safe
}

// ParseGitHubAtom parses GitHub's Atom 1.0 releases feed with strict manual dec.Token() depth/token caps.
func ParseGitHubAtom(xmlData []byte) []state.ReleaseEntry {
	const (
		maxDepth      = 32
		maxTokens     = 50_000
		maxEntries    = 50
		maxFieldBytes = 4 * 1024
		maxBodyBytes  = 256 * 1024
	)
	dec := xml.NewDecoder(bytes.NewReader(xmlData))
	dec.Strict = true
	dec.Entity = xml.HTMLEntity

	var (
		entries    []state.ReleaseEntry
		cur        *state.ReleaseEntry
		curID      string
		curContent string
		depth      int
		tokens     int
		entryDepth int
		inField    string
		fieldBuf   strings.Builder
		fieldCap   int
	)
	for {
		if tokens >= maxTokens {
			break
		}
		tok, err := dec.Token()
		if err != nil {
			break
		}
		tokens++
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxDepth {
				return entries
			}
			local := strings.ToLower(t.Name.Local)
			if cur == nil && local == "entry" {
				if len(entries) >= maxEntries {
					return entries
				}
				cur = &state.ReleaseEntry{}
				curID = ""
				curContent = ""
				entryDepth = depth
				continue
			}
			if cur == nil || depth != entryDepth+1 {
				continue
			}
			if local == "link" {
				if u := atomAlternateLinkURL(t.Attr); u != "" {
					cur.URL = u
				}
				continue
			}
			switch local {
			case "id", "title", "updated":
				inField = local
				fieldCap = maxFieldBytes
				fieldBuf.Reset()
			case "content":
				inField = local
				fieldCap = maxBodyBytes
				fieldBuf.Reset()
			}
		case xml.CharData:
			if cur != nil && inField != "" && fieldBuf.Len() < fieldCap {
				rem := fieldCap - fieldBuf.Len()
				if len(t) <= rem {
					_, _ = fieldBuf.Write(t)
				} else {
					_, _ = fieldBuf.Write(t[:rem])
				}
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			if cur != nil && inField == local && depth == entryDepth+1 {
				val := strings.TrimSpace(fieldBuf.String())
				switch inField {
				case "id":
					curID = val
				case "title":
					cur.Title = state.SanitizeSingleLine(val)
				case "updated":
					if ts, err := time.Parse(time.RFC3339, val); err == nil {
						cur.PublishedAt = ts
					}
				case "content":
					curContent = val
				}
				inField = ""
				fieldBuf.Reset()
			}
			if cur != nil && local == "entry" && depth == entryDepth {
				cur.Tag = extractAtomTag(cur.URL, curID, cur.Title)
				if curContent != "" {
					cur.Body, _ = HTMLToPlainText(curContent, false)
				}
				if cur.Tag != "" {
					entries = append(entries, *cur)
				}
				cur = nil
				entryDepth = 0
			}
			if depth > 0 {
				depth--
			}
		}
	}
	return entries
}

func extractAtomTag(linkURL, id, title string) string {
	if idx := strings.Index(linkURL, "/releases/tag/"); idx >= 0 {
		raw := linkURL[idx+len("/releases/tag/"):]
		if q := strings.IndexAny(raw, "?#"); q >= 0 {
			raw = raw[:q]
		}
		if dec, err := url.PathUnescape(raw); err == nil && strings.TrimSpace(dec) != "" {
			return state.SanitizeSingleLine(dec)
		}
	}
	if idx := strings.Index(id, "Repository/"); idx >= 0 {
		rest := id[idx+len("Repository/"):]
		if sl := strings.IndexByte(rest, '/'); sl >= 0 && sl+1 < len(rest) {
			return state.SanitizeSingleLine(rest[sl+1:])
		}
	}
	return state.SanitizeSingleLine(title)
}

var (
	reBrewRevSuffix = regexp.MustCompile(`^([vV]?\d+(?:\.\d+)+[A-Za-z0-9.+-]*)_(\d+)$`)
	reDateRevSuffix = regexp.MustCompile(`^(\d{8})_(\d+)$`)
	rePrereleaseTok = regexp.MustCompile(`(?i)(?:^|[-._])(alpha|beta|rc|pre|nightly|daily|dev|canary|snapshot|preview|next|insiders|exp)(?:[-._0-9]|$)`)
	reTrailingVer   = regexp.MustCompile(`([vV]?\d+(?:\.\d+)+(?:-[A-Za-z0-9.]+)?)$`)
)

func normalizeBrewVer(v string) string {
	s := strings.TrimSpace(v)
	if idx := strings.IndexByte(s, ','); idx > 0 {
		s = s[:idx]
	}
	if m := reBrewRevSuffix.FindStringSubmatch(s); len(m) == 3 {
		s = m[1]
	} else if m := reDateRevSuffix.FindStringSubmatch(s); len(m) == 3 {
		s = m[1]
	}
	return strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
}

func normalizeReleaseTag(tag, pkgName, repo string) string {
	s := strings.TrimSpace(tag)
	low := strings.ToLower(s)
	stems := []string{}
	for _, cand := range []string{pkgName, repo} {
		cand = strings.ToLower(strings.TrimSpace(cand))
		if cand == "" {
			continue
		}
		stems = append(stems, cand)
		if base, _, ok := strings.Cut(cand, "@"); ok && base != "" {
			stems = append(stems, base)
		}
	}
	for _, st := range stems {
		for _, sep := range []string{"-", "_", "/", "@"} {
			if strings.HasPrefix(low, st+sep) {
				s = s[len(st)+1:]
				low = strings.ToLower(s)
				break
			}
		}
	}
	for _, pref := range []string{"releases/", "release/", "releases-", "release-", "rel/", "rel-", "version-", "ver-", "tag-", "v/", "v-"} {
		if strings.HasPrefix(low, pref) {
			s = s[len(pref):]
			low = strings.ToLower(s)
		}
	}
	if len(s) >= 2 && (s[0] == 'v' || s[0] == 'V' || s[0] == 'r' || s[0] == 'R') && s[1] >= '0' && s[1] <= '9' {
		s = s[1:]
	}
	if !strings.ContainsRune(s, '.') && strings.ContainsRune(s, '_') {
		cand := strings.ReplaceAll(s, "_", ".")
		if _, ok := parseVerNums(cand); ok {
			s = cand
		}
	}
	if _, ok := parseVerNums(s); !ok {
		if m := reTrailingVer.FindStringSubmatch(s); len(m) == 2 {
			prefix := strings.ToLower(strings.TrimRight(s[:len(s)-len(m[1])], "-_/"))
			allowed := prefix == "" || prefix == "mac" || prefix == "macos" || prefix == "desktop" || prefix == "app" || prefix == "cli" || prefix == "release"
			for _, st := range stems {
				if prefix == st || strings.HasPrefix(prefix, st) {
					allowed = true
				}
			}
			if allowed {
				s = strings.TrimPrefix(strings.TrimPrefix(m[1], "v"), "V")
			}
		}
	}
	return s
}

func parseVerNums(v string) ([]int, bool) {
	base := v
	if idx := strings.IndexAny(base, "-+"); idx > 0 {
		base = base[:idx]
	}
	parts := strings.Split(base, ".")
	if len(parts) == 0 {
		return nil, false
	}
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func compareReleaseVer(a, b string) (int, bool) {
	na, oka := parseVerNums(a)
	nb, okb := parseVerNums(b)
	if !oka || !okb {
		return 0, false
	}
	n := max(len(na), len(nb))
	for i := 0; i < n; i++ {
		va, vb := 0, 0
		if i < len(na) {
			va = na[i]
		}
		if i < len(nb) {
			vb = nb[i]
		}
		if va != vb {
			if va < vb {
				return -1, true
			}
			return 1, true
		}
	}
	// Equal numeric versions can have different zero padding or build
	// metadata. Neither should move a release across the (old, new] bounds.
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	if !strings.Contains(a, "-") && !strings.Contains(b, "-") {
		return 0, true
	}
	pa := rePrereleaseTok.MatchString(a)
	pb := rePrereleaseTok.MatchString(b)
	if pa != pb {
		if pa {
			return -1, true
		}
		return 1, true
	}
	if a == b {
		return 0, true
	}
	if a < b {
		return -1, true
	}
	return 1, true
}

// MatchReleaseEntries filters Atom entries to the (oldVer, newVer] range (newest-first, max 5).
func MatchReleaseEntries(entries []state.ReleaseEntry, pkgName, repo, oldVer, newVer string) (matched []state.ReleaseEntry, total int, truncated bool) {
	normOld := normalizeBrewVer(oldVer)
	normNew := normalizeBrewVer(newVer)
	allowPre := rePrereleaseTok.MatchString(normNew)
	versionless := normNew == "" || strings.EqualFold(normNew, "latest")

	type cand struct {
		entry state.ReleaseEntry
		norm  string
	}
	var pool []cand
	for _, e := range entries {
		normTag := normalizeReleaseTag(e.Tag, pkgName, repo)
		isPre := rePrereleaseTok.MatchString(normTag)
		e.Prerelease = isPre
		if isPre && !allowPre {
			continue
		}
		pool = append(pool, cand{entry: e, norm: normTag})
	}
	if len(pool) == 0 {
		return nil, 0, false
	}
	if versionless {
		return []state.ReleaseEntry{pool[0].entry}, 1, false
	}

	hasRange := false
	if normOld != "" {
		if cmp, ok := compareReleaseVer(normOld, normNew); ok && cmp < 0 {
			hasRange = true
		}
	}
	for _, c := range pool {
		if hasRange {
			cOld, ok1 := compareReleaseVer(c.norm, normOld)
			cNew, ok2 := compareReleaseVer(c.norm, normNew)
			if ok1 && ok2 && cOld > 0 && cNew <= 0 {
				matched = append(matched, c.entry)
			}
		} else {
			if cmp, ok := compareReleaseVer(c.norm, normNew); ok && cmp == 0 {
				matched = append(matched, c.entry)
			} else if strings.EqualFold(strings.TrimPrefix(c.entry.Tag, "v"), normNew) {
				matched = append(matched, c.entry)
			}
		}
	}
	total = len(matched)
	if len(matched) > notesMaxEntries {
		matched = matched[:notesMaxEntries]
		truncated = true
	}
	if hasRange && len(entries) >= 10 && len(pool) > 0 {
		oldest := pool[len(pool)-1]
		if cmp, ok := compareReleaseVer(oldest.norm, normOld); ok && cmp > 0 {
			truncated = true
		}
	}
	return matched, total, truncated
}

// Unified on-disk Release Notes cache (`<stateDir>/cache/release-notes.json`, 0700/0600, O_NOFOLLOW, flock).
type notesCacheEntry struct {
	ETag      string               `json:"etag,omitempty"`
	FetchedAt time.Time            `json:"fetched_at"`
	Entries   []state.ReleaseEntry `json:"entries"`
	Truncated bool                 `json:"truncated,omitempty"`
}

func loadNotesCacheEntry(stateDir, key string, now time.Time) (notesCacheEntry, bool) {
	if stateDir == "" {
		return notesCacheEntry{}, false
	}
	raw, err := state.ReadSafeFile(stateDir, "cache/release-notes.json", notesCacheMaxBytes)
	if err != nil {
		return notesCacheEntry{}, false
	}
	var m map[string]notesCacheEntry
	if json.Unmarshal(raw, &m) != nil {
		return notesCacheEntry{}, false
	}
	e := m[key]
	if len(e.Entries) == 0 || e.FetchedAt.After(now) || now.Sub(e.FetchedAt) >= notesCachePruneAge {
		return notesCacheEntry{}, false
	}
	return e, true
}

func saveNotesCacheEntry(stateDir, key string, entry notesCacheEntry, now time.Time) {
	if stateDir == "" || key == "" {
		return
	}
	_ = state.WithLockFile(stateDir, "cache/release-notes.lock", func() error {
		var m map[string]notesCacheEntry
		if raw, err := state.ReadSafeFile(stateDir, "cache/release-notes.json", notesCacheMaxBytes); err == nil {
			if json.Unmarshal(raw, &m) != nil {
				m = nil
			}
		}
		// JSON null decodes to a nil map without an error.
		if m == nil {
			m = make(map[string]notesCacheEntry)
		}
		m[key] = entry

		// Retain the most recent entries that fit both read limits. A single
		// oversized feed must never make every other cache entry unreadable.
		keys := make([]string, 0, len(m))
		for k, v := range m {
			if len(v.Entries) > 0 && !v.FetchedAt.After(now) && now.Sub(v.FetchedAt) < notesCachePruneAge {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool {
			a, b := keys[i], keys[j]
			if m[a].FetchedAt.Equal(m[b].FetchedAt) {
				if a == key || b == key {
					return a == key && b != key
				}
				return a < b
			}
			return m[a].FetchedAt.After(m[b].FetchedAt)
		})
		kept := make(map[string]json.RawMessage)
		remaining := notesCacheMaxBytes - 2 // braces
		for _, k := range keys {
			if len(kept) >= notesCacheMaxItems {
				break
			}
			raw, err := json.Marshal(m[k])
			if err != nil {
				return err
			}
			quoted, _ := json.Marshal(k)
			cost := len(quoted) + len(raw) + 2 // colon and separator
			if cost <= remaining {
				kept[k] = raw
				remaining -= cost
			}
		}
		data, err := json.Marshal(kept)
		if err != nil {
			return err
		}
		return state.WriteSafeAtomic(stateDir, "cache/release-notes.json", data, 0o600)
	})
}
