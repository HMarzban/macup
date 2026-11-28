package state

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// MachineSnapshot is the declarative source-of-truth export of everything
// managed and discovered on this Mac.
type MachineSnapshot struct {
	GeneratedAt   time.Time          `json:"generated_at"`
	Host          string             `json:"host"`
	MacOS         string             `json:"macos"`
	BrewTaps      []string           `json:"brew_taps,omitempty"`
	BrewFormulae  []string           `json:"brew_formulae,omitempty"`
	BrewCasks     []string           `json:"brew_casks,omitempty"`
	MASApps       []string           `json:"mas_apps,omitempty"`
	NodeVersions  []string           `json:"nvm_versions,omitempty"`
	CargoCrates   []string           `json:"cargo_crates,omitempty"`
	UVTools       []string           `json:"uv_tools,omitempty"`
	PipxPackages  []string           `json:"pipx_packages,omitempty"`
	GoBinaries    []string           `json:"go_binaries,omitempty"`
	EditorExts    map[string]int     `json:"editor_extensions_count,omitempty"`
	UnmanagedApps []UnmanagedApp     `json:"unmanaged_apps,omitempty"`
	LocalBinaries []string           `json:"local_binaries,omitempty"`
}

// CaptureSnapshot builds a declarative snapshot of the Mac and writes snapshot.json + Brewfile.
func CaptureSnapshot(ctx context.Context, store *Store, brewBin, nvmDir, host, macos string, unmanaged []UnmanagedApp) (*MachineSnapshot, error) {
	snap := &MachineSnapshot{
		GeneratedAt:   time.Now(),
		Host:          host,
		MacOS:         macos,
		EditorExts:    make(map[string]int),
		UnmanagedApps: unmanaged,
	}

	runLines := func(name string, args ...string) []string {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		out, err := exec.CommandContext(cctx, name, args...).Output()
		if err != nil {
			return nil
		}
		var lines []string
		for _, l := range strings.Split(string(out), "\n") {
			if t := strings.TrimSpace(l); t != "" {
				lines = append(lines, t)
			}
		}
		sort.Strings(lines)
		return lines
	}

	if brewBin != "" {
		snap.BrewTaps = runLines(brewBin, "tap")
		snap.BrewFormulae = runLines(brewBin, "list", "--formula", "--versions")
		snap.BrewCasks = runLines(brewBin, "list", "--cask", "--versions")
		// Export declarative Brewfile alongside snapshot.json.
		cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		_ = exec.CommandContext(cctx, brewBin, "bundle", "dump", "--force", "--file="+store.BrewfilePath()).Run()
		cancel()
	}

	if _, err := exec.LookPath("mas"); err == nil {
		snap.MASApps = runLines("mas", "list")
	}
	if entries, err := os.ReadDir(filepath.Join(nvmDir, "versions", "node")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				snap.NodeVersions = append(snap.NodeVersions, e.Name())
			}
		}
		sort.Strings(snap.NodeVersions)
	}
	if _, err := exec.LookPath("cargo"); err == nil {
		for _, l := range runLines("cargo", "install", "--list") {
			if strings.HasSuffix(l, ":") {
				snap.CargoCrates = append(snap.CargoCrates, strings.TrimSuffix(l, ":"))
			}
		}
	}
	if _, err := exec.LookPath("uv"); err == nil {
		for _, l := range runLines("uv", "tool", "list") {
			if !strings.HasPrefix(l, "-") {
				snap.UVTools = append(snap.UVTools, l)
			}
		}
	}
	if _, err := exec.LookPath("pipx"); err == nil {
		snap.PipxPackages = runLines("pipx", "list", "--short")
	}
	if _, err := exec.LookPath("go"); err == nil {
		gopath := strings.TrimSpace(strings.Join(runLines("go", "env", "GOPATH"), ""))
		if first, _, _ := strings.Cut(gopath, ":"); first != "" {
			if entries, err := os.ReadDir(filepath.Join(first, "bin")); err == nil {
				for _, e := range entries {
					if !e.IsDir() {
						snap.GoBinaries = append(snap.GoBinaries, e.Name())
					}
				}
			}
		}
	}
	for _, ed := range []string{"code", "cursor", "windsurf", "antigravity"} {
		if _, err := exec.LookPath(ed); err == nil {
			if exts := runLines(ed, "--list-extensions"); len(exts) > 0 {
				snap.EditorExts[ed] = len(exts)
			}
		}
	}
	home, _ := os.UserHomeDir()
	if entries, err := os.ReadDir(filepath.Join(home, ".local", "bin")); err == nil {
		for _, e := range entries {
			snap.LocalBinaries = append(snap.LocalBinaries, e.Name())
		}
		sort.Strings(snap.LocalBinaries)
	}

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return snap, err
	}
	data = append(data, '\n')
	return snap, WriteAtomic(store.SnapshotPath(), data, 0o644)
}
