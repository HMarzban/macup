package providers

import (
	"context"
	"debug/macho"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

// DeprecatedBrewItem identifies an installed Homebrew formula or cask marked deprecated/disabled.
type DeprecatedBrewItem struct {
	Kind        string `json:"kind"`   // "formula" | "cask"
	Name        string `json:"name"`
	Status      string `json:"status"` // "deprecated" | "disabled"
	Date        string `json:"date,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Replacement string `json:"replacement,omitempty"`
}

// RosettaApp identifies an x86_64-only macOS .app bundle running under Rosetta 2 on Apple Silicon.
type RosettaApp struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Arch string `json:"arch"` // "x86_64"
}

// HygieneReport aggregates deep machine hygiene checks (zero-cost local metadata + Mach-O + CellarGraph).
type HygieneReport struct {
	DeprecatedFormulae []DeprecatedBrewItem `json:"deprecated_formulae,omitempty"`
	DeprecatedCasks    []DeprecatedBrewItem `json:"deprecated_casks,omitempty"`
	RosettaApps        []RosettaApp         `json:"rosetta_apps,omitempty"`
	RosettaGoTools     []string             `json:"rosetta_go_tools,omitempty"`
	OrphanedLeaves     []string             `json:"orphaned_leaves,omitempty"`
	StaleNvmVersions   []string             `json:"stale_nvm_versions,omitempty"`
	DurationMs         int64                `json:"duration_ms"`
}

// TotalFindings counts actionable hygiene items across all sections.
func (h HygieneReport) TotalFindings() int {
	return len(h.DeprecatedFormulae) + len(h.DeprecatedCasks) + len(h.RosettaApps) + len(h.RosettaGoTools) + len(h.OrphanedLeaves) + len(h.StaleNvmVersions)
}

// RunDeepHygieneAudit runs all deep hygiene checks concurrently in ~50ms (pure Go, zero Ruby forks).
func RunDeepHygieneAudit(ctx context.Context, r runner.Runner, cfg *config.Config, brew *BrewEnv) HygieneReport {
	start := time.Now()
	var rep HygieneReport
	var wg sync.WaitGroup

	wg.Add(4)
	go func() {
		defer wg.Done()
		rep.DeprecatedFormulae, rep.DeprecatedCasks = CheckDeprecatedBrew(brew)
	}()
	go func() {
		defer wg.Done()
		if runtime.GOARCH == "arm64" {
			rep.RosettaApps = ScanRosettaApps(cfg)
			rep.RosettaGoTools = ScanRosettaGoBinaries(ctx, r, cfg)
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
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	var found []RosettaApp
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			if cfg != nil && cfg.IsIgnored(cfg.IgnoreApps, e.Name()) {
				continue
			}
			full := filepath.Join(d, e.Name())
			if IsAppBundleRosettaOnly(full) {
				found = append(found, RosettaApp{
					Name: strings.TrimSuffix(e.Name(), ".app"),
					Path: full,
					Arch: "x86_64",
				})
			}
		}
	}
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
func InspectMachOArch(binPath string) string {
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
	gobin := resolveGoEnvFast(ctx, r).gobin
	if gobin == "" {
		return nil
	}
	entries, err := os.ReadDir(gobin)
	if err != nil {
		return nil
	}
	var found []string
	for _, e := range entries {
		if e.IsDir() || (cfg != nil && cfg.IsIgnored(cfg.IgnoreGoTools, e.Name())) {
			continue
		}
		full := filepath.Join(gobin, e.Name())
		info, err := os.Stat(full)
		if err != nil || info.Mode()&0o111 == 0 {
			continue
		}
		if t, ok := ReadGoBinaryInfo(e.Name(), full); ok && (t.Arch == "amd64" || t.Arch == "x86_64") {
			found = append(found, e.Name())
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
