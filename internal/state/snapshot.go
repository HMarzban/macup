package state

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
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

	var wg sync.WaitGroup
	var mu sync.Mutex
	runAsync := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}

	if brewBin != "" {
		runAsync(func() {
			taps := runLines(brewBin, "tap")
			mu.Lock()
			snap.BrewTaps = taps
			mu.Unlock()
		})
		runAsync(func() {
			formulae := runLines(brewBin, "list", "--formula", "--versions")
			mu.Lock()
			snap.BrewFormulae = formulae
			mu.Unlock()
		})
		runAsync(func() {
			casks := runLines(brewBin, "list", "--cask", "--versions")
			if len(casks) == 0 {
				// Fallback to direct Caskroom scan when one unavailable tap cask makes `brew list --cask --versions` exit 1!
				prefix := filepath.Dir(filepath.Dir(brewBin))
				casks = scanCaskroomVersions(filepath.Join(prefix, "Caskroom"))
			}
			mu.Lock()
			snap.BrewCasks = casks
			mu.Unlock()
		})
		runAsync(func() {
			// Export declarative Brewfile atomically alongside snapshot.json.
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := os.MkdirAll(store.StateDir, 0o700); err != nil {
				return
			}
			tmpFile, err := os.CreateTemp(store.StateDir, ".Brewfile.tmp-*")
			if err != nil {
				return
			}
			tmpPath := tmpFile.Name()
			_ = tmpFile.Close()
			if exec.CommandContext(cctx, brewBin, "bundle", "dump", "--force", "--file="+tmpPath).Run() == nil {
				_ = os.Chmod(tmpPath, 0o600)
				if os.Rename(tmpPath, store.BrewfilePath()) != nil {
					_ = os.Remove(tmpPath)
				}
			} else {
				_ = os.Remove(tmpPath)
			}
		})
	}

	if _, err := exec.LookPath("mas"); err == nil {
		runAsync(func() {
			apps := runLines("mas", "list")
			mu.Lock()
			snap.MASApps = apps
			mu.Unlock()
		})
	}
	if _, err := exec.LookPath("cargo"); err == nil {
		runAsync(func() {
			var crates []string
			for _, l := range runLines("cargo", "install", "--list") {
				if strings.HasSuffix(l, ":") {
					crates = append(crates, strings.TrimSuffix(l, ":"))
				}
			}
			mu.Lock()
			snap.CargoCrates = crates
			mu.Unlock()
		})
	}
	if _, err := exec.LookPath("uv"); err == nil {
		runAsync(func() {
			var tools []string
			for _, l := range runLines("uv", "tool", "list") {
				if !strings.HasPrefix(l, "-") {
					tools = append(tools, l)
				}
			}
			mu.Lock()
			snap.UVTools = tools
			mu.Unlock()
		})
	}
	if _, err := exec.LookPath("pipx"); err == nil {
		runAsync(func() {
			pkgs := runLines("pipx", "list", "--short")
			mu.Lock()
			snap.PipxPackages = pkgs
			mu.Unlock()
		})
	}
	if _, err := exec.LookPath("go"); err == nil {
		runAsync(func() {
			gopath := strings.TrimSpace(strings.Join(runLines("go", "env", "GOPATH"), ""))
			if first, _, _ := strings.Cut(gopath, ":"); first != "" {
				if entries, err := os.ReadDir(filepath.Join(first, "bin")); err == nil {
					var bins []string
					for _, e := range entries {
						if !e.IsDir() {
							bins = append(bins, e.Name())
						}
					}
					sort.Strings(bins)
					mu.Lock()
					snap.GoBinaries = bins
					mu.Unlock()
				}
			}
		})
	}
	for _, ed := range []string{"code", "cursor", "windsurf", "antigravity"} {
		if _, err := exec.LookPath(ed); err == nil {
			editor := ed
			runAsync(func() {
				if exts := runLines(editor, "--list-extensions"); len(exts) > 0 {
					mu.Lock()
					snap.EditorExts[editor] = len(exts)
					mu.Unlock()
				}
			})
		}
	}

	if entries, err := os.ReadDir(filepath.Join(nvmDir, "versions", "node")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				snap.NodeVersions = append(snap.NodeVersions, e.Name())
			}
		}
		sort.Strings(snap.NodeVersions)
	}
	home, _ := os.UserHomeDir()
	if entries, err := os.ReadDir(filepath.Join(home, ".local", "bin")); err == nil {
		for _, e := range entries {
			snap.LocalBinaries = append(snap.LocalBinaries, e.Name())
		}
		sort.Strings(snap.LocalBinaries)
	}

	wg.Wait()

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return snap, err
	}
	data = append(data, '\n')
	if err := WriteAtomic(store.SnapshotPath(), data, 0o644); err != nil {
		return snap, err
	}
	// Archive timestamped snapshot for out-of-band drift detection (`macup snapshot diff`).
	tsFile := filepath.Join(store.SnapshotsDir(), "snapshot-"+snap.GeneratedAt.Format("20060102-150405")+".json")
	_ = WriteAtomic(tsFile, data, 0o644)
	store.pruneSnapshots(store.SnapshotsKeep)
	return snap, nil
}

func scanCaskroomVersions(caskroom string) []string {
	entries, err := os.ReadDir(caskroom)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		subs, err := os.ReadDir(filepath.Join(caskroom, e.Name()))
		if err != nil {
			continue
		}
		var vers []string
		for _, s := range subs {
			if !strings.HasPrefix(s.Name(), ".") {
				vers = append(vers, s.Name())
			}
		}
		sort.Strings(vers)
		if len(vers) > 0 {
			out = append(out, e.Name()+" "+strings.Join(vers, " "))
		} else {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

func (s *Store) pruneSnapshots(keep int) {
	if keep < 2 {
		keep = 15
	}
	files := s.ListSnapshotFiles()
	for i := keep; i < len(files); i++ {
		_ = os.Remove(files[i])
	}
}

// ListSnapshotFiles returns archived timestamped snapshot JSON paths newest-first.
func (s *Store) ListSnapshotFiles() []string {
	entries, err := os.ReadDir(s.SnapshotsDir())
	if err != nil {
		return nil
	}
	var files []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "snapshot-") && strings.HasSuffix(e.Name(), ".json") {
			files = append(files, filepath.Join(s.SnapshotsDir(), e.Name()))
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	return files
}

// LoadSnapshot loads the Nth newest snapshot (1 = latest snapshot.json or newest archive).
func (s *Store) LoadSnapshot(n int) (*MachineSnapshot, error) {
	files := s.ListSnapshotFiles()
	if n <= 1 {
		if len(files) > 0 {
			if snap, err := loadSnapshotFile(files[0]); err == nil {
				return snap, nil
			}
		}
		return loadSnapshotFile(s.SnapshotPath())
	}
	if n > len(files) {
		return nil, os.ErrNotExist
	}
	return loadSnapshotFile(files[n-1])
}

func loadSnapshotFile(path string) (*MachineSnapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap MachineSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// SnapshotSectionDiff holds added, removed, and version-changed entries for one machine category.
type SnapshotSectionDiff struct {
	Category string   `json:"category"`
	Added    []string `json:"added,omitempty"`
	Removed  []string `json:"removed,omitempty"`
	Changed  []string `json:"changed,omitempty"`
}

// SnapshotDiff captures every install, removal, and version drift between two MachineSnapshots.
type SnapshotDiff struct {
	OlderAt      time.Time             `json:"older_at"`
	NewerAt      time.Time             `json:"newer_at"`
	Sections     []SnapshotSectionDiff `json:"sections"`
	TotalAdded   int                   `json:"total_added"`
	TotalRemoved int                   `json:"total_removed"`
	TotalChanged int                   `json:"total_changed"`
}

// ComputeSnapshotDiff compares two snapshots (older -> newer) to reveal out-of-band machine drift.
func ComputeSnapshotDiff(older, newer *MachineSnapshot) SnapshotDiff {
	d := SnapshotDiff{}
	if older == nil || newer == nil {
		return d
	}
	d.OlderAt = older.GeneratedAt
	d.NewerAt = newer.GeneratedAt

	addSec := func(sec SnapshotSectionDiff) {
		if len(sec.Added) == 0 && len(sec.Removed) == 0 && len(sec.Changed) == 0 {
			return
		}
		d.Sections = append(d.Sections, sec)
		d.TotalAdded += len(sec.Added)
		d.TotalRemoved += len(sec.Removed)
		d.TotalChanged += len(sec.Changed)
	}

	addSec(diffVersionedLines("Homebrew formulae", older.BrewFormulae, newer.BrewFormulae))
	addSec(diffVersionedLines("Homebrew casks", older.BrewCasks, newer.BrewCasks))
	addSec(diffSetLines("Homebrew taps", older.BrewTaps, newer.BrewTaps))
	addSec(diffSetLines("Mac App Store", older.MASApps, newer.MASApps))
	addSec(diffSetLines("Node (nvm) versions", older.NodeVersions, newer.NodeVersions))
	addSec(diffSetLines("Go binaries", older.GoBinaries, newer.GoBinaries))
	addSec(diffSetLines("Cargo crates", older.CargoCrates, newer.CargoCrates))
	addSec(diffSetLines("uv tools", older.UVTools, newer.UVTools))
	addSec(diffSetLines("pipx packages", older.PipxPackages, newer.PipxPackages))
	addSec(diffUnmanagedApps("Unmanaged /Applications", older.UnmanagedApps, newer.UnmanagedApps))
	return d
}

func diffVersionedLines(cat string, oldLines, newLines []string) SnapshotSectionDiff {
	parse := func(lines []string) map[string]string {
		m := make(map[string]string, len(lines))
		for _, l := range lines {
			f := strings.Fields(l)
			if len(f) == 0 {
				continue
			}
			ver := ""
			if len(f) > 1 {
				ver = strings.Join(f[1:], " ")
			}
			m[f[0]] = ver
		}
		return m
	}
	om, nm := parse(oldLines), parse(newLines)
	sec := SnapshotSectionDiff{Category: cat}
	for k, nv := range nm {
		if ov, ok := om[k]; !ok {
			if nv != "" {
				sec.Added = append(sec.Added, k+" "+nv)
			} else {
				sec.Added = append(sec.Added, k)
			}
		} else if ov != nv {
			sec.Changed = append(sec.Changed, k+" "+ov+" -> "+nv)
		}
	}
	for k, ov := range om {
		if _, ok := nm[k]; !ok {
			if ov != "" {
				sec.Removed = append(sec.Removed, k+" "+ov)
			} else {
				sec.Removed = append(sec.Removed, k)
			}
		}
	}
	sort.Strings(sec.Added)
	sort.Strings(sec.Removed)
	sort.Strings(sec.Changed)
	return sec
}

func diffSetLines(cat string, oldLines, newLines []string) SnapshotSectionDiff {
	om := make(map[string]bool, len(oldLines))
	nm := make(map[string]bool, len(newLines))
	for _, l := range oldLines {
		om[l] = true
	}
	for _, l := range newLines {
		nm[l] = true
	}
	sec := SnapshotSectionDiff{Category: cat}
	for l := range nm {
		if !om[l] {
			sec.Added = append(sec.Added, l)
		}
	}
	for l := range om {
		if !nm[l] {
			sec.Removed = append(sec.Removed, l)
		}
	}
	sort.Strings(sec.Added)
	sort.Strings(sec.Removed)
	return sec
}

func diffUnmanagedApps(cat string, oldApps, newApps []UnmanagedApp) SnapshotSectionDiff {
	om := make(map[string]string, len(oldApps))
	nm := make(map[string]string, len(newApps))
	for _, a := range oldApps {
		om[a.Name] = a.Version
	}
	for _, a := range newApps {
		nm[a.Name] = a.Version
	}
	sec := SnapshotSectionDiff{Category: cat}
	for k, nv := range nm {
		if ov, ok := om[k]; !ok {
			sec.Added = append(sec.Added, strings.TrimSpace(k+" "+nv))
		} else if ov != nv {
			sec.Changed = append(sec.Changed, k+" "+ov+" -> "+nv)
		}
	}
	for k, ov := range om {
		if _, ok := nm[k]; !ok {
			sec.Removed = append(sec.Removed, strings.TrimSpace(k+" "+ov))
		}
	}
	sort.Strings(sec.Added)
	sort.Strings(sec.Removed)
	sort.Strings(sec.Changed)
	return sec
}
