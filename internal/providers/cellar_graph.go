package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// CellarFormula represents one installed Homebrew formula parsed from Cellar/*/INSTALL_RECEIPT.json.
type CellarFormula struct {
	Name               string
	Versions           []string
	ActiveVersion      string
	InstalledOnRequest bool
	RuntimeDeps        []string
}

// CellarGraph is a pure-Go dependency graph built directly from Cellar INSTALL_RECEIPT.json files
// in <5ms (zero Ruby subprocesses) for instant orphan leaf detection and reverse-dependency risk counts.
type CellarGraph struct {
	Formulae    map[string]CellarFormula
	ReverseDeps map[string][]string // formula -> installed formulae that directly depend on it
}

// LoadCellarGraph scans <brewPrefix>/Cellar/*/*/INSTALL_RECEIPT.json and constructs the installed formula graph.
func LoadCellarGraph(brewPrefix string) *CellarGraph {
	if strings.TrimSpace(brewPrefix) == "" {
		return nil
	}
	cellarDir := filepath.Join(brewPrefix, "Cellar")
	entries, err := os.ReadDir(cellarDir)
	if err != nil {
		return nil
	}
	g := &CellarGraph{
		Formulae:    make(map[string]CellarFormula, len(entries)),
		ReverseDeps: make(map[string][]string, len(entries)),
	}
	optDir := filepath.Join(brewPrefix, "opt")

	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		name := e.Name()
		pkgDir := filepath.Join(cellarDir, name)
		verEntries, err := os.ReadDir(pkgDir)
		if err != nil {
			continue
		}
		var versions []string
		for _, ve := range verEntries {
			if ve.IsDir() && !strings.HasPrefix(ve.Name(), ".") {
				versions = append(versions, ve.Name())
			}
		}
		if len(versions) == 0 {
			continue
		}
		sort.Slice(versions, func(i, j int) bool { return CompareSemver(versions[i], versions[j]) < 0 })

		// Prefer the version referenced by opt/<name> symlink if valid; else highest installed keg.
		activeVer := versions[len(versions)-1]
		if target, err := os.Readlink(filepath.Join(optDir, name)); err == nil {
			cand := filepath.Base(target)
			for _, v := range versions {
				if v == cand {
					activeVer = v
					break
				}
			}
		}

		// Parse INSTALL_RECEIPT.json from active version (falling back to newest readable receipt).
		receiptPath := filepath.Join(pkgDir, activeVer, "INSTALL_RECEIPT.json")
		data, err := os.ReadFile(receiptPath)
		if err != nil {
			for i := len(versions) - 1; i >= 0; i-- {
				if b, rerr := os.ReadFile(filepath.Join(pkgDir, versions[i], "INSTALL_RECEIPT.json")); rerr == nil {
					data = b
					activeVer = versions[i]
					err = nil
					break
				}
			}
		}
		if err != nil {
			continue
		}

		var raw struct {
			InstalledOnRequest  bool `json:"installed_on_request"`
			RuntimeDependencies []struct {
				FullName string `json:"full_name"`
			} `json:"runtime_dependencies"`
		}
		if json.Unmarshal(data, &raw) != nil {
			continue
		}

		seenDeps := make(map[string]bool, len(raw.RuntimeDependencies))
		var deps []string
		for _, rd := range raw.RuntimeDependencies {
			depName := normalizeFormulaToken(rd.FullName)
			if depName != "" && depName != name && !seenDeps[depName] {
				seenDeps[depName] = true
				deps = append(deps, depName)
			}
		}
		sort.Strings(deps)

		g.Formulae[name] = CellarFormula{
			Name:               name,
			Versions:           versions,
			ActiveVersion:      activeVer,
			InstalledOnRequest: raw.InstalledOnRequest,
			RuntimeDeps:        deps,
		}
	}

	if len(g.Formulae) == 0 {
		return nil
	}

	// Build reverse-dependency adjacency list.
	for name, f := range g.Formulae {
		for _, dep := range f.RuntimeDeps {
			g.ReverseDeps[dep] = append(g.ReverseDeps[dep], name)
		}
	}
	for dep := range g.ReverseDeps {
		sort.Strings(g.ReverseDeps[dep])
	}
	return g
}

// DependentsCount returns the total number of unique installed formulae that transitively depend on name.
func (g *CellarGraph) DependentsCount(name string) int {
	if g == nil || name == "" {
		return 0
	}
	key := normalizeFormulaToken(name)
	visited := make(map[string]bool)
	queue := append([]string(nil), g.ReverseDeps[key]...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		for _, next := range g.ReverseDeps[cur] {
			if !visited[next] {
				queue = append(queue, next)
			}
		}
	}
	return len(visited)
}

// OrphanedLeaves returns installed formulae not requested by the user and unreachable from
// any installed-on-request formula or any formula depended on by an installed cask.
func (g *CellarGraph) OrphanedLeaves(caskFormulaDeps map[string]bool) []string {
	if g == nil || len(g.Formulae) == 0 {
		return nil
	}
	reachable := make(map[string]bool, len(g.Formulae))
	var queue []string

	for name, f := range g.Formulae {
		if f.InstalledOnRequest || caskFormulaDeps[name] {
			reachable[name] = true
			queue = append(queue, name)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, dep := range g.Formulae[cur].RuntimeDeps {
			if _, installed := g.Formulae[dep]; installed && !reachable[dep] {
				reachable[dep] = true
				queue = append(queue, dep)
			}
		}
	}

	var orphans []string
	for name := range g.Formulae {
		if !reachable[name] {
			orphans = append(orphans, name)
		}
	}
	sort.Strings(orphans)
	return orphans
}

// InstalledCaskFormulaDeps inspects installed Caskroom tokens against Brew7Catalog to collect
// formulae depended on by installed casks (matching `brew autoremove` protection semantics).
func InstalledCaskFormulaDeps(brewPrefix string, cat *Brew7Catalog) map[string]bool {
	deps := make(map[string]bool)
	if brewPrefix == "" || cat == nil {
		return deps
	}
	entries, err := os.ReadDir(filepath.Join(brewPrefix, "Caskroom"))
	if err != nil {
		return deps
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if meta, ok := cat.Casks[e.Name()]; ok {
			for _, f := range meta.DependsOnFormulae {
				if tok := normalizeFormulaToken(f); tok != "" {
					deps[tok] = true
				}
			}
		}
	}
	return deps
}

func normalizeFormulaToken(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	return s
}
