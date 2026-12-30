package engine

import (
	"strings"
	"sync"

	"github.com/HMarzban/macup/internal/state"
)

// SharedState lets earlier DAG nodes publish structured facts (e.g. outdated Homebrew
// casks, already-upgraded packages for deduplication, discovered unmanaged apps)
// to downstream nodes safely.
type SharedState struct {
	mu                sync.RWMutex
	OutdatedCasks     map[string]bool
	OutdatedFormula   map[string]bool
	outdatedPublished bool
	UpgradedBrew      map[string]bool // formulae/casks upgraded in brew-upgrade (dedup supabase/claude)
	DeferredCasks     map[string]bool // casks safely deferred (running GUI app / sudo / non-pure-app)
	DeferredFormulae  map[string]bool // formulae safely deferred (major bump / critical runtime / policy)
	RolledBack        []string        // packages auto-rolled back after verification failure
	DockerUp          bool
	closingApps       map[string]bool // casks whose running app an upgrade was about to quit
	MacOSUpdates      []state.MacOSUpdate
	UnmanagedApps     []state.UnmanagedApp
	BrewPrefix        string
	BrewBin           string
	Extra             map[string]string
}

func NewSharedState() *SharedState {
	return &SharedState{
		OutdatedCasks:    make(map[string]bool),
		OutdatedFormula:  make(map[string]bool),
		UpgradedBrew:     make(map[string]bool),
		DeferredCasks:    make(map[string]bool),
		DeferredFormulae: make(map[string]bool),
		Extra:            make(map[string]string),
	}
}

// MarkDeferred records a deferred package cleanly partitioned by kind ("formula" vs "cask")
// so a formula and cask sharing the same token name never collide.
func (s *SharedState) MarkDeferred(kind, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return
	}
	if strings.EqualFold(strings.TrimSpace(kind), "formula") {
		if s.DeferredFormulae == nil {
			s.DeferredFormulae = make(map[string]bool)
		}
		s.DeferredFormulae[low] = true
		return
	}
	if s.DeferredCasks == nil {
		s.DeferredCasks = make(map[string]bool)
	}
	s.DeferredCasks[low] = true
}

// IsDeferred reports whether a package of the given kind ("formula" or "cask") was deferred.
func (s *SharedState) IsDeferred(kind, name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	low := strings.ToLower(strings.TrimSpace(name))
	if strings.EqualFold(strings.TrimSpace(kind), "formula") {
		return s.DeferredFormulae[low]
	}
	return s.DeferredCasks[low]
}

func (s *SharedState) DeferredCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.DeferredCasks) + len(s.DeferredFormulae)
}

// DeferredPackages snapshots both kinds for Homebrew cleanup, whose operands
// can match a formula and a cask with the same name.
func (s *SharedState) DeferredPackages() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make([]string, 0, len(s.DeferredCasks)+len(s.DeferredFormulae))
	for name := range s.DeferredCasks {
		names = append(names, name)
	}
	for name := range s.DeferredFormulae {
		names = append(names, name)
	}
	return names
}

func (s *SharedState) RecordRolledBack(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.RolledBack = append(s.RolledBack, name)
}

func (s *SharedState) GetRolledBack() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.RolledBack...)
}

var coreSharedBrewLibs = []string{
	"openssl",
	"sqlite",
	"readline",
	"libyaml",
	"icu4c",
	"ca-certificates",
	"xz",
	"zlib",
}

func (s *SharedState) SetOutdated(formulae, casks []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.OutdatedFormula = make(map[string]bool, len(formulae))
	for _, f := range formulae {
		s.OutdatedFormula[f] = true
	}
	s.OutdatedCasks = make(map[string]bool, len(casks))
	for _, c := range casks {
		s.OutdatedCasks[c] = true
	}
	s.outdatedPublished = true
}

// OutdatedCount is the number of outdated formulae and casks published so far.
func (s *SharedState) OutdatedCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.OutdatedFormula) + len(s.OutdatedCasks)
}

func (s *SharedState) OutdatedPublished() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.outdatedPublished
}

func (s *SharedState) HasOutdatedCask(name string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.OutdatedCasks[name]
}

func (s *SharedState) HasAnyOutdatedCask() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, v := range s.OutdatedCasks {
		if v {
			return true
		}
	}
	return false
}

// HasOutdatedFormulaMatch reports whether any outdated Homebrew formula matches
// patterns (or a core shared Brew library when includeCoreLibs is true).
func (s *SharedState) HasOutdatedFormulaMatch(patterns []string, includeCoreLibs bool) bool {
	if s == nil || (len(patterns) == 0 && !includeCoreLibs) {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for f, ok := range s.OutdatedFormula {
		if !ok {
			continue
		}
		if includeCoreLibs {
			for _, lib := range coreSharedBrewLibs {
				if formulaMatchesPattern(f, lib) {
					return true
				}
			}
		}
		for _, pat := range patterns {
			if formulaMatchesPattern(f, pat) {
				return true
			}
		}
	}
	return false
}

// HasOutdatedFormula reports whether any outdated Homebrew formula matches pattern.
// Matching normalizes tap prefixes (everything before the last '/') and compares
// exact name, short name, trailing-'@' prefix (e.g. "python@" -> "python@3.13"),
// or unversioned base name (e.g. "python" -> "python@3.13").
func (s *SharedState) HasOutdatedFormula(pattern string) bool {
	return s.HasOutdatedFormulaMatch([]string{pattern}, false)
}

// HasOutdatedCoreLib reports whether any outdated Homebrew formula is a core
// shared library whose upgrade could disrupt concurrent language runtimes.
func (s *SharedState) HasOutdatedCoreLib() bool {
	return s.HasOutdatedFormulaMatch(nil, true)
}

func normalizeFormulaToken(raw string) (full, short, base string) {
	full = strings.ToLower(strings.TrimSpace(raw))
	short = full
	if idx := strings.LastIndex(short, "/"); idx >= 0 {
		short = short[idx+1:]
	}
	base = short
	if idx := strings.IndexByte(base, '@'); idx >= 0 {
		base = base[:idx]
	}
	return full, short, base
}

func formulaMatchesPattern(entry, pattern string) bool {
	pFull, pShort, pBase := normalizeFormulaToken(pattern)
	if pFull == "" || pShort == "" || pBase == "" {
		return false
	}
	fFull, fShort, fBase := normalizeFormulaToken(entry)
	if fFull == "" || fShort == "" {
		return false
	}
	if fFull == pFull || fShort == pShort {
		return true
	}
	if strings.HasSuffix(pShort, "@") {
		return strings.HasPrefix(fShort, pShort)
	}
	return !strings.Contains(pShort, "@") && fBase == pBase
}

func (s *SharedState) MarkBrewUpgraded(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.UpgradedBrew[strings.ToLower(name)] = true
}

func (s *SharedState) WasBrewUpgraded(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.UpgradedBrew[strings.ToLower(name)]
}

// MarkAppClosing records that an upgrade is about to quit the cask's running app,
// so a later step may open it again. Apps the user had closed are never marked.
func (s *SharedState) MarkAppClosing(cask string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closingApps == nil {
		s.closingApps = make(map[string]bool)
	}
	s.closingApps[strings.ToLower(cask)] = true
}

// WasAppClosing reports whether this run quit the cask's running app.
func (s *SharedState) WasAppClosing(cask string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closingApps[strings.ToLower(cask)]
}

func (s *SharedState) SetDockerUp(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.DockerUp = v
}

func (s *SharedState) IsDockerUp() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.DockerUp
}

func (s *SharedState) SetExtra(k, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Extra[k] = v
}

func (s *SharedState) GetExtra(k string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Extra[k]
}

func (s *SharedState) SetUnmanagedApps(apps []state.UnmanagedApp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.UnmanagedApps = append([]state.UnmanagedApp(nil), apps...)
}

func (s *SharedState) GetUnmanagedApps() []state.UnmanagedApp {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]state.UnmanagedApp(nil), s.UnmanagedApps...)
}

func (s *SharedState) SetMacOSUpdates(u []state.MacOSUpdate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.MacOSUpdates = append([]state.MacOSUpdate(nil), u...)
}

func (s *SharedState) GetMacOSUpdates() []state.MacOSUpdate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]state.MacOSUpdate(nil), s.MacOSUpdates...)
}

// SetNetworkAborted records that this run hit an unrecovered network outage or captive portal.
func (s *SharedState) SetNetworkAborted(captive bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Extra == nil {
		s.Extra = make(map[string]string)
	}
	s.Extra["_network_aborted"] = "1"
	if captive {
		s.Extra["_network_captive"] = "1"
	}
}

// NetworkAborted reports whether the run hit an unrecovered network outage or captive portal.
func (s *SharedState) NetworkAborted() (aborted, captive bool) {
	if s == nil {
		return false, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Extra["_network_aborted"] == "1", s.Extra["_network_captive"] == "1"
}
