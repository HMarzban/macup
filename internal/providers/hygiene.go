package providers

import (
	"context"
	"debug/macho"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/automate"
	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/runner"
)

// DeprecatedBrewItem identifies an installed Homebrew formula or cask marked deprecated/disabled.
type DeprecatedBrewItem struct {
	Kind        string `json:"kind"` // "formula" | "cask"
	Name        string `json:"name"`
	Status      string `json:"status"` // "deprecated" | "disabled"
	Date        string `json:"date,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Replacement string `json:"replacement,omitempty"`
}

// RosettaApp identifies an x86_64-only macOS .app bundle running under Rosetta 2 on Apple Silicon.
type RosettaApp struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Arch       string `json:"arch"` // "x86_64"
	NativeCask string `json:"native_cask,omitempty"`
	AdoptHint  string `json:"adopt_hint,omitempty"`
}

// BrokenCaskLink identifies a dangling Caskroom .app symlink, Homebrew bin symlink, or stale Dock app tile.
type BrokenCaskLink struct {
	Kind   string `json:"kind"` // "caskroom" | "bin" | "dock"
	Name   string `json:"name"`
	Path   string `json:"path"`
	Target string `json:"target"`
}

// HygieneReport aggregates deep machine hygiene checks (zero-cost local metadata + Mach-O + CellarGraph).
type HygieneReport struct {
	DeprecatedFormulae []DeprecatedBrewItem `json:"deprecated_formulae,omitempty"`
	DeprecatedCasks    []DeprecatedBrewItem `json:"deprecated_casks,omitempty"`
	BrokenCaskLinks    []BrokenCaskLink     `json:"broken_cask_links,omitempty"`
	BrokenDockApps     []BrokenCaskLink     `json:"broken_dock_apps,omitempty"`
	RosettaApps        []RosettaApp         `json:"rosetta_apps,omitempty"`
	RosettaGoTools     []string             `json:"rosetta_go_tools,omitempty"`
	IntelBrewDetected  bool                 `json:"intel_brew_detected,omitempty"`
	OrphanedLeaves     []string             `json:"orphaned_leaves,omitempty"`
	StaleNvmVersions   []string             `json:"stale_nvm_versions,omitempty"`
	// CatalogUnavailable means deprecated/disabled packages were not checked.
	CatalogUnavailable bool  `json:"catalog_unavailable,omitempty"`
	DurationMs         int64 `json:"duration_ms"`
}

// TotalFindings counts actionable hygiene items across all sections.
func (h HygieneReport) TotalFindings() int {
	n := len(h.DeprecatedFormulae) + len(h.DeprecatedCasks) + len(h.BrokenCaskLinks) + len(h.BrokenDockApps) + len(h.RosettaApps) + len(h.RosettaGoTools) + len(h.OrphanedLeaves) + len(h.StaleNvmVersions)
	if h.IntelBrewDetected {
		n++
	}
	return n
}

// DetectIntelBrewCoexistence reports whether /usr/local/bin/brew or a non-empty /usr/local/Cellar
// coexists alongside /opt/homebrew on an Apple Silicon Mac.
func DetectIntelBrewCoexistence() bool {
	if runtime.GOARCH != "arm64" {
		return false
	}
	if _, err := os.Stat("/opt/homebrew/bin/brew"); err != nil {
		return false
	}
	if _, err := os.Stat("/usr/local/bin/brew"); err == nil {
		return true
	}
	if entries, err := os.ReadDir("/usr/local/Cellar"); err == nil {
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), ".") {
				return true
			}
		}
	}
	return false
}

// RunDeepHygieneAudit runs all deep hygiene checks concurrently in ~50ms (pure Go, zero Ruby forks).
func RunDeepHygieneAudit(ctx context.Context, r runner.Runner, cfg *config.Config, brew *BrewEnv) HygieneReport {
	start := time.Now()
	var rep HygieneReport
	var wg sync.WaitGroup

	wg.Add(5)
	go func() {
		defer wg.Done()
		rep.DeprecatedFormulae, rep.DeprecatedCasks = CheckDeprecatedBrew(brew)
		rep.CatalogUnavailable = BrewCatalogUnavailable(brew)
	}()
	go func() {
		defer wg.Done()
		rep.BrokenCaskLinks = FindBrokenCaskLinks(brew)
		rep.BrokenDockApps = FindBrokenDockApps("")
	}()
	go func() {
		defer wg.Done()
		if runtime.GOARCH == "arm64" {
			rep.RosettaApps = ScanRosettaAppsWithBrew(cfg, brew)
			rep.RosettaGoTools = ScanRosettaGoBinaries(ctx, r, cfg)
			rep.IntelBrewDetected = DetectIntelBrewCoexistence()
		}
	}()
	go func() {
		defer wg.Done()
		rep.OrphanedLeaves = FindOrphanedBrewLeaves(ctx, r, brew)
	}()
	go func() {
		defer wg.Done()
		if cfg != nil && cfg.NVMDir != "" {
			keep := ResolveNVMDefaultVersion(cfg.NVMDir)
			rep.StaleNvmVersions = FindSupersededNvmVersions(cfg.NVMDir, keep)
		}
	}()
	wg.Wait()

	rep.DurationMs = time.Since(start).Milliseconds()
	return rep
}

// BrewCatalogUnavailable reports that Homebrew is present but its local
// package catalog is not, so catalog checks must not read as all clear.
func BrewCatalogUnavailable(brew *BrewEnv) bool {
	return brew != nil && LoadBrew7Catalog() == nil
}

// CheckDeprecatedBrew cross-checks installed Cellar formulae and Caskroom casks against
// Homebrew 7's local API catalog (~25ms, zero network or Ruby subprocesses!).
func CheckDeprecatedBrew(brew *BrewEnv) (formulae, casks []DeprecatedBrewItem) {
	if brew == nil {
		return nil, nil
	}
	cat := LoadBrew7Catalog()
	if cat == nil {
		return nil, nil
	}
	addDep := func(dst *[]DeprecatedBrewItem, kind, name string, deprecated, disabled bool, depDate, disDate, reason, repl string) {
		if !deprecated && !disabled {
			return
		}
		status := "deprecated"
		date := depDate
		if disabled {
			status = "disabled"
			if disDate != "" {
				date = disDate
			}
		}
		*dst = append(*dst, DeprecatedBrewItem{
			Kind:        kind,
			Name:        name,
			Status:      status,
			Date:        date,
			Reason:      reason,
			Replacement: repl,
		})
	}
	if entries, err := os.ReadDir(filepath.Join(brew.Prefix, "Cellar")); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if meta, ok := cat.Formulae[e.Name()]; ok {
				addDep(&formulae, "formula", e.Name(), meta.Deprecated, meta.Disabled, meta.DeprecateDate, meta.DisableDate, meta.Reason, meta.Replacement)
			}
		}
	}
	if entries, err := os.ReadDir(filepath.Join(brew.Prefix, "Caskroom")); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if meta, ok := cat.Casks[e.Name()]; ok {
				addDep(&casks, "cask", e.Name(), meta.Deprecated, meta.Disabled, meta.DeprecateDate, meta.DisableDate, meta.Reason, meta.Replacement)
			}
		}
	}
	sort.Slice(formulae, func(i, j int) bool { return formulae[i].Name < formulae[j].Name })
	sort.Slice(casks, func(i, j int) bool { return casks[i].Name < casks[j].Name })
	return formulae, casks
}

// ScanRosettaApps scans /Applications and ~/Applications in pure Go via debug/macho
// to find x86_64-only .app bundles running under Rosetta 2 (<10ms, zero subprocesses!).
func ScanRosettaApps(cfg *config.Config) []RosettaApp {
	return ScanRosettaAppsWithBrew(cfg, nil)
}

// ScanRosettaAppsWithBrew scans /Applications and ~/Applications (depth-2) and enriches
// x86_64-only apps with zero-network native ARM64 Homebrew Cask migration hints.
func ScanRosettaAppsWithBrew(cfg *config.Config, brew *BrewEnv) []RosettaApp {
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	cat := LoadBrew7Catalog()
	caskIdx := buildHomebrewCaskIndex(cat)
	brewApps := installedBrewCaskApps(brew)

	var found []RosettaApp
	scanAppBundlesDepth2(dirs, func(full, base string) {
		if isIgnoredAppName(cfg, base) {
			return
		}
		if !IsAppBundleRosettaOnly(full) {
			return
		}
		ra := RosettaApp{
			Name: strings.TrimSuffix(base, ".app"),
			Path: full,
			Arch: "x86_64",
		}
		bid := readAppBundleIDFast(full)
		if tok := caskIdx.match(base, bid); tok != "" && cat != nil {
			if meta, ok := cat.Casks[tok]; ok && !meta.CaveatsRosetta {
				ra.NativeCask = tok
				if brewApps[strings.ToLower(base)] {
					ra.AdoptHint = "brew reinstall --cask " + tok
				} else {
					ra.AdoptHint = "macup adopt --force " + tok
				}
			}
		}
		found = append(found, ra)
	})
	sort.Slice(found, func(i, j int) bool { return strings.ToLower(found[i].Name) < strings.ToLower(found[j].Name) })
	return found
}

// IsAppBundleRosettaOnly checks Mach-O headers in Contents/MacOS to determine whether
// the bundle ships ONLY x86_64 binaries (no arm64 slice).
func IsAppBundleRosettaOnly(appPath string) bool {
	macosDir := filepath.Join(appPath, "Contents", "MacOS")
	entries, err := os.ReadDir(macosDir)
	if err != nil {
		return false
	}
	hasX86 := false
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		arch := InspectMachOArch(filepath.Join(macosDir, e.Name()))
		switch arch {
		case "arm64", "universal":
			return false // Native Apple Silicon slice present!
		case "x86_64":
			hasX86 = true
		}
	}
	return hasX86
}

// InspectMachOArch returns "universal", "arm64", "x86_64", or "" for a Mach-O binary.
func InspectMachOArch(binPath string) (arch string) {
	defer func() {
		if recover() != nil {
			arch = ""
		}
	}()
	st, err := os.Stat(binPath)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	if fat, err := macho.OpenFat(binPath); err == nil {
		defer fat.Close()
		hasArm, hasX86 := false, false
		for _, a := range fat.Arches {
			if a.Cpu == macho.CpuArm64 {
				hasArm = true
			}
			if a.Cpu == macho.CpuAmd64 {
				hasX86 = true
			}
		}
		if hasArm && hasX86 {
			return "universal"
		}
		if hasArm {
			return "arm64"
		}
		if hasX86 {
			return "x86_64"
		}
		return ""
	}
	f, err := macho.Open(binPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	switch f.Cpu {
	case macho.CpuArm64:
		return "arm64"
	case macho.CpuAmd64:
		return "x86_64"
	default:
		return ""
	}
}

// FindOrphanedBrewLeaves computes unneeded Homebrew leaf dependencies in <5ms via pure-Go
// CellarGraph (INSTALL_RECEIPT.json + installed cask formula dependencies), falling back to
// `brew autoremove --dry-run` only when the local Cellar cannot be read.
func FindOrphanedBrewLeaves(ctx context.Context, r runner.Runner, brew *BrewEnv) []string {
	if brew == nil {
		return nil
	}
	if g := LoadCellarGraph(brew.Prefix); g != nil {
		caskDeps := InstalledCaskFormulaDeps(brew.Prefix, LoadBrew7Catalog())
		return g.OrphanedLeaves(caskDeps)
	}
	if r == nil {
		return nil
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    brew.Bin,
		Args:    []string{"autoremove", "--dry-run"},
		Env:     []string{"SUDO_ASKPASS=/usr/bin/false"},
		Timeout: 20 * time.Second,
	})
	if res.ExitCode != 0 {
		return nil
	}
	return ParseAutoremoveDryRun(res.Output)
}

// ScanRosettaGoBinaries inspects $GOBIN in pure Go via debug/buildinfo + Mach-O to flag
// x86_64/amd64 Go binaries running under Rosetta 2 on Apple Silicon Macs.
func ScanRosettaGoBinaries(ctx context.Context, r runner.Runner, cfg *config.Config) []string {
	if r != nil {
		if _, ok := resolveUserToolBin(r, "go", "/usr/local/go/bin/go"); !ok {
			return nil
		}
	}
	gobin := resolveGoEnvFast(ctx, r).gobin
	if gobin == "" {
		return nil
	}
	tools, localBuilds, err := discoverGoBinaries(gobin, cfg)
	if err != nil {
		return nil
	}
	return rosettaBinaries(tools, localBuilds)
}

// rosettaBinaries names the Intel-only binaries among the discovered Go tools.
func rosettaBinaries(tools, localBuilds []GoToolInfo) []string {
	var found []string
	for _, t := range slices.Concat(tools, localBuilds) {
		if t.Arch == "amd64" || t.Arch == "x86_64" {
			found = append(found, t.Binary)
		}
	}
	sort.Strings(found)
	return found
}

// ParseAutoremoveDryRun extracts formula names from `brew autoremove --dry-run` output.
func ParseAutoremoveDryRun(out string) []string {
	var leaves []string
	inList := false
	for _, line := range strings.Split(out, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(trim, "==>") {
			inList = strings.Contains(strings.ToLower(trim), "would uninstall")
			continue
		}
		if inList {
			if strings.HasPrefix(trim, "Warning:") || strings.HasPrefix(trim, "Error:") {
				continue
			}
			// May be one name per line or space-separated columns.
			for _, tok := range strings.Fields(trim) {
				leaves = append(leaves, tok)
			}
		}
	}
	sort.Strings(leaves)
	return leaves
}

// FindBrokenCaskLinks inspects `<brewPrefix>/Caskroom/*/*/*.app` and `<brewPrefix>/bin/*`
// for dangling symlinks whose target .app bundle is missing (pure Go, <2ms, zero subprocesses).
func FindBrokenCaskLinks(brew *BrewEnv) []BrokenCaskLink {
	if brew == nil || brew.Prefix == "" {
		return nil
	}
	home := userHomeDir()
	var broken []BrokenCaskLink
	caskroom := filepath.Join(brew.Prefix, "Caskroom")
	if tokens, err := os.ReadDir(caskroom); err == nil {
		for _, tok := range tokens {
			if !tok.IsDir() || strings.HasPrefix(tok.Name(), ".") {
				continue
			}
			vers, err := os.ReadDir(filepath.Join(caskroom, tok.Name()))
			if err != nil {
				continue
			}
			for _, ver := range vers {
				if !ver.IsDir() || strings.HasPrefix(ver.Name(), ".") {
					continue
				}
				items, err := os.ReadDir(filepath.Join(caskroom, tok.Name(), ver.Name()))
				if err != nil {
					continue
				}
				for _, it := range items {
					if !strings.HasSuffix(strings.ToLower(it.Name()), ".app") || it.Type()&os.ModeSymlink == 0 {
						continue
					}
					full := filepath.Join(caskroom, tok.Name(), ver.Name(), it.Name())
					target, err := os.Readlink(full)
					if err != nil || target == "" {
						continue
					}
					resolved := target
					if !filepath.IsAbs(resolved) {
						resolved = filepath.Clean(filepath.Join(filepath.Dir(full), resolved))
					}
					if home != "" && automate.IsProtectedUserPath(resolved, home) {
						continue
					}
					if _, serr := os.Stat(resolved); os.IsNotExist(serr) {
						broken = append(broken, BrokenCaskLink{
							Kind:   "caskroom",
							Name:   tok.Name(),
							Path:   full,
							Target: resolved,
						})
					}
				}
			}
		}
	}
	binDir := filepath.Join(brew.Prefix, "bin")
	if bins, err := os.ReadDir(binDir); err == nil {
		for _, b := range bins {
			if b.Type()&os.ModeSymlink == 0 {
				continue
			}
			full := filepath.Join(binDir, b.Name())
			target, err := os.Readlink(full)
			if err != nil || target == "" {
				continue
			}
			low := strings.ToLower(target)
			if !strings.Contains(low, "caskroom") && !strings.Contains(low, ".app/") {
				continue
			}
			resolved := target
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Clean(filepath.Join(binDir, resolved))
			}
			if home != "" && automate.IsProtectedUserPath(resolved, home) {
				continue
			}
			if _, serr := os.Stat(resolved); os.IsNotExist(serr) {
				broken = append(broken, BrokenCaskLink{
					Kind:   "bin",
					Name:   b.Name(),
					Path:   full,
					Target: resolved,
				})
			}
		}
	}
	sort.Slice(broken, func(i, j int) bool {
		if broken[i].Kind != broken[j].Kind {
			return broken[i].Kind < broken[j].Kind
		}
		return broken[i].Name < broken[j].Name
	})
	return broken
}

// FindBrokenDockApps performs a read-only pure-Go parse of ~/Library/Preferences/com.apple.dock.plist
// to detect persistent Dock app tiles whose target .app bundle no longer exists (e.g. '?' icons).
// Never mutates the Dock plist or triggers TCC prompts.
func FindBrokenDockApps(homeDir string) []BrokenCaskLink {
	if strings.TrimSpace(homeDir) == "" {
		homeDir = userHomeDir()
	}
	if homeDir == "" {
		return nil
	}
	dockPlist := filepath.Join(homeDir, "Library", "Preferences", "com.apple.dock.plist")
	dict, ok := plist.ParseFile(dockPlist, "persistent-apps")
	if !ok {
		return nil
	}
	items, ok := dict["persistent-apps"].([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	var broken []BrokenCaskLink
	for _, raw := range items {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		tile, ok := entry["tile-data"].(map[string]any)
		if !ok {
			continue
		}
		fileData, ok := tile["file-data"].(map[string]any)
		if !ok {
			continue
		}
		rawURL := strings.TrimSpace(plist.String(fileData, "_CFURLString"))
		if rawURL == "" {
			continue
		}
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme != "file" {
			continue
		}
		target := filepath.Clean(u.Path)
		if !filepath.IsAbs(target) || !strings.HasSuffix(strings.ToLower(target), ".app") {
			continue
		}
		if strings.HasPrefix(target, "/System/") || strings.HasPrefix(target, "/Volumes/") || automate.IsProtectedUserPath(target, homeDir) {
			continue
		}
		if _, serr := os.Stat(target); os.IsNotExist(serr) {
			label := strings.TrimSpace(plist.String(tile, "file-label"))
			if label == "" {
				label = strings.TrimSuffix(filepath.Base(target), ".app")
			}
			broken = append(broken, BrokenCaskLink{
				Kind:   "dock",
				Name:   label,
				Path:   dockPlist,
				Target: target,
			})
		}
	}
	sort.Slice(broken, func(i, j int) bool { return strings.ToLower(broken[i].Name) < strings.ToLower(broken[j].Name) })
	return broken
}
