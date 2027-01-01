package providers

import (
	"encoding/json"
	"path/filepath"
	"time"

	"github.com/HMarzban/macup/internal/state"
)

const (
	brewVulnsCacheFile = "brew-vulns-v2.json"
	// New advisories appear daily, so a result is not trusted for long.
	brewVulnsCacheTTL   = 12 * time.Hour
	brewVulnsCacheBytes = 8 * 1024 * 1024
)

// vulnsCache remembers what `brew vulns` said about one installed formula
// version, so a large backlog is checked across runs instead of being lost
// when the time budget runs out.
type vulnsCache struct {
	dir      string
	readOnly bool
	entries  map[string]vulnsCacheEntry
}

type vulnsCacheEntry struct {
	CheckedAt time.Time `json:"checked_at"`
	// Findings holds every row for the formula; none means no advisories.
	Findings []brewVulnsFinding `json:"findings,omitempty"`
	// Uncovered: `brew vulns` has no data source, so nothing is known.
	Uncovered bool `json:"uncovered,omitempty"`
}

// newVulnsCache loads the cache below stateDir; an empty stateDir disables it.
func newVulnsCache(stateDir string, readOnly bool) *vulnsCache {
	if stateDir == "" {
		return nil
	}
	c := &vulnsCache{dir: filepath.Join(stateDir, "cache"), readOnly: readOnly, entries: map[string]vulnsCacheEntry{}}
	data, err := state.ReadSafeFile(c.dir, brewVulnsCacheFile, brewVulnsCacheBytes)
	if err != nil || json.Unmarshal(data, &c.entries) != nil || c.entries == nil {
		c.entries = map[string]vulnsCacheEntry{}
	}
	return c
}

func (c *vulnsCache) get(formula, installed string) (vulnsCacheEntry, bool) {
	if c == nil || installed == "" {
		return vulnsCacheEntry{}, false
	}
	e, ok := c.entries[formula+"@"+installed]
	if age := time.Since(e.CheckedAt); !ok || age < 0 || age > brewVulnsCacheTTL {
		return vulnsCacheEntry{}, false
	}
	return e, true
}

func (c *vulnsCache) put(formula, installed string, e vulnsCacheEntry) {
	if c == nil || installed == "" {
		return
	}
	e.CheckedAt = time.Now()
	c.entries[formula+"@"+installed] = e
}

// save writes the cache; failing to is not worth failing a run over.
func (c *vulnsCache) save() {
	if c == nil || c.readOnly {
		return
	}
	for key, e := range c.entries {
		if time.Since(e.CheckedAt) > brewVulnsCacheTTL {
			delete(c.entries, key)
		}
	}
	data, err := json.Marshal(c.entries)
	if err != nil || len(data) > brewVulnsCacheBytes {
		return
	}
	_ = state.WriteSafeAtomic(c.dir, brewVulnsCacheFile, data, 0o600)
}
