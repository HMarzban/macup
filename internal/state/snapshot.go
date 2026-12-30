package state

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MachineSnapshot is the declarative source-of-truth export of everything
// managed and discovered on this Mac.
type MachineSnapshot struct {
	GeneratedAt   time.Time      `json:"generated_at"`
	Host          string         `json:"host"`
	MacOS         string         `json:"macos"`
	BrewTaps      []string       `json:"brew_taps,omitempty"`
	BrewFormulae  []string       `json:"brew_formulae,omitempty"`
	BrewCasks     []string       `json:"brew_casks,omitempty"`
	MASApps       []string       `json:"mas_apps,omitempty"`
	NodeVersions  []string       `json:"nvm_versions,omitempty"`
	CargoCrates   []string       `json:"cargo_crates,omitempty"`
	UVTools       []string       `json:"uv_tools,omitempty"`
	PipxPackages  []string       `json:"pipx_packages,omitempty"`
	GoBinaries    []string       `json:"go_binaries,omitempty"`
	EditorExts    map[string]int `json:"editor_extensions_count,omitempty"`
	UnmanagedApps []UnmanagedApp `json:"unmanaged_apps,omitempty"`
	// EditorExtList holds "id version" per editor, so a swap is visible in a diff.
	EditorExtList map[string][]string `json:"editor_extensions,omitempty"`
	LocalBinaries []string            `json:"local_binaries,omitempty"`
	// Failed names the sections that could not be read. Their lists are not
	// evidence that anything was removed.
	Failed []string `json:"failed_sections,omitempty"`
	// BrewfileLeftOut names installed packages `brew bundle dump` does not write.
	BrewfileLeftOut []string `json:"brewfile_left_out,omitempty"`
}

// Snapshot section names, shared by capture and diff.
const (
	sectionFormulae = "Homebrew formulae"
	sectionCasks    = "Homebrew casks"
	sectionTaps     = "Homebrew taps"
	sectionBrewfile = "Brewfile"
	sectionMAS      = "Mac App Store"
	sectionCargo    = "Cargo crates"
	sectionUV       = "uv tools"
	sectionPipx     = "pipx packages"
	sectionEditors  = "Editor extensions"
)

// SnapshotOptions configures optional Homebrew prefix and working-directory
// overrides for CaptureSnapshot.
type SnapshotOptions struct {
	BrewPrefix string
	NeutralDir string
	// Untrusted names installed packages from taps Homebrew does not trust.
	Untrusted []string
}

// EditorSpec describes a supported VS Code-family editor CLI and its local extension directory.
type EditorSpec struct {
	Bin     string
	Label   string
	ExtDir  string // relative to $HOME, e.g. ".vscode/extensions"
	AppPath string // fallback CLI inside /Applications/<App>.app/Contents/Resources/app/bin/<bin>
}

// KnownEditors lists the canonical VS Code-family editors supported by macup snapshots and updates.
var KnownEditors = []EditorSpec{
	{Bin: "code", Label: "VS Code", ExtDir: ".vscode/extensions", AppPath: "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"},
	{Bin: "code-insiders", Label: "VS Code Insiders", ExtDir: ".vscode-insiders/extensions", AppPath: "/Applications/Visual Studio Code - Insiders.app/Contents/Resources/app/bin/code-insiders"},
	{Bin: "cursor", Label: "Cursor", ExtDir: ".cursor/extensions", AppPath: "/Applications/Cursor.app/Contents/Resources/app/bin/cursor"},
	{Bin: "windsurf", Label: "Windsurf", ExtDir: ".windsurf/extensions", AppPath: "/Applications/Windsurf.app/Contents/Resources/app/bin/windsurf"},
	{Bin: "antigravity", Label: "Antigravity", ExtDir: ".antigravity/extensions", AppPath: "/Applications/Antigravity.app/Contents/Resources/app/bin/antigravity"},
	{Bin: "codium", Label: "VSCodium", ExtDir: ".vscode-oss/extensions", AppPath: "/Applications/VSCodium.app/Contents/Resources/app/bin/codium"},
	{Bin: "kiro", Label: "Kiro", ExtDir: ".kiro/extensions", AppPath: "/Applications/Kiro.app/Contents/Resources/app/bin/kiro"},
	{Bin: "positron", Label: "Positron", ExtDir: ".positron/extensions", AppPath: "/Applications/Positron.app/Contents/Resources/app/bin/positron"},
}

// EditorExtEntry holds one normalized extension record parsed from an editor's extensions.json.
type EditorExtEntry struct {
	ID      string
	Version string
}

const maxEditorExtJSONBytes = 4 << 20 // 4 MiB cap on editor extensions.json files

// ReadEditorExtensionsJSON safely reads and parses a VS Code-family extensions.json
// without following symlinks and bounded to 4 MiB.
func ReadEditorExtensionsJSON(path string) ([]EditorExtEntry, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxEditorExtJSONBytes {
		return nil, os.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEditorExtJSONBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxEditorExtJSONBytes {
		return nil, os.ErrInvalid
	}
	var raw []struct {
		Identifier struct {
			ID string `json:"id"`
		} `json:"identifier"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	seen := make(map[string]int, len(raw))
	out := make([]EditorExtEntry, 0, len(raw))
	for _, it := range raw {
		id := strings.ToLower(strings.TrimSpace(it.Identifier.ID))
		if id == "" {
			continue
		}
		ver := strings.TrimSpace(it.Version)
		if idx, dup := seen[id]; dup {
			if ver != "" {
				out[idx].Version = ver
			}
			continue
		}
		seen[id] = len(out)
		out = append(out, EditorExtEntry{ID: id, Version: ver})
	}
	return out, nil
}

// CaptureSnapshot builds a declarative snapshot of the Mac and writes snapshot.json + Brewfile.
// An optional SnapshotOptions value may be passed to override BrewPrefix or NeutralDir.
func CaptureSnapshot(ctx context.Context, store *Store, brewBin, nvmDir, host, macos string, unmanaged []UnmanagedApp, opts ...SnapshotOptions) (*MachineSnapshot, error) {
	var opt SnapshotOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	snap := &MachineSnapshot{
		GeneratedAt:   time.Now(),
		Host:          host,
		MacOS:         macos,
		EditorExts:    make(map[string]int),
		EditorExtList: make(map[string][]string),
		UnmanagedApps: unmanaged,
	}
	if brewBin != "" {
		snap.BrewfileLeftOut = opt.Untrusted
	}

	neutralDir := resolveSnapshotWorkDir(opt.NeutralDir)
	home, _ := os.UserHomeDir()

	runOutput := func(name string, args ...string) ([]byte, error) {
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, name, args...)
		if neutralDir != "" {
			cmd.Dir = neutralDir
		}
		return cmd.Output()
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	fail := func(section string) {
		mu.Lock()
		defer mu.Unlock()
		if !slices.Contains(snap.Failed, section) {
			snap.Failed = append(snap.Failed, section)
		}
	}
	// runLines records section as failed when the command does not succeed.
	runLines := func(section, name string, args ...string) []string {
		out, err := runOutput(name, args...)
		if err != nil {
			if section != "" {
				fail(section)
			}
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

	runAsync := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}

	if brewBin != "" {
		runAsync(func() {
			taps := runLines(sectionTaps, brewBin, "tap")
			mu.Lock()
			snap.BrewTaps = taps
			mu.Unlock()
		})
		runAsync(func() {
			formulae := runLines(sectionFormulae, brewBin, "list", "--formula", "--versions")
			mu.Lock()
			snap.BrewFormulae = formulae
			mu.Unlock()
		})
		runAsync(func() {
			out, listErr := runOutput(brewBin, "list", "--cask", "--versions")
			var casks []string
			for _, line := range strings.Split(string(out), "\n") {
				if line = strings.TrimSpace(line); line != "" && listErr == nil {
					casks = append(casks, line)
				}
			}
			sort.Strings(casks)
			if len(casks) == 0 {
				// Fallback to direct Caskroom scan when one unavailable tap cask makes `brew list --cask --versions` exit 1!
				prefix := resolveSnapshotBrewPrefix(brewBin, opt.BrewPrefix)
				casks = scanCaskroomVersions(filepath.Join(prefix, "Caskroom"))
				if listErr != nil && len(casks) == 0 {
					fail(sectionCasks)
				}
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
				fail(sectionBrewfile)
				return
			}
			tmpFile, err := os.CreateTemp(store.StateDir, ".Brewfile.tmp-*")
			if err != nil {
				fail(sectionBrewfile)
				return
			}
			tmpPath := tmpFile.Name()
			_ = tmpFile.Close()
			cmd := exec.CommandContext(cctx, brewBin, "bundle", "dump", "--force", "--file="+tmpPath)
			if neutralDir != "" {
				cmd.Dir = neutralDir
			}
			if cmd.Run() == nil {
				_ = os.Chmod(tmpPath, 0o600)
				if os.Rename(tmpPath, store.BrewfilePath()) != nil {
					_ = os.Remove(tmpPath)
					fail(sectionBrewfile)
				}
			} else {
				_ = os.Remove(tmpPath)
				fail(sectionBrewfile)
			}
		})
	}

	if masBin, err := lookPathAbs("mas"); err == nil {
		runAsync(func() {
			apps := runLines(sectionMAS, masBin, "list")
			mu.Lock()
			snap.MASApps = apps
			mu.Unlock()
		})
	}
	if cargoBin, err := lookPathAbs("cargo"); err == nil {
		runAsync(func() {
			var crates []string
			for _, l := range runLines(sectionCargo, cargoBin, "install", "--list") {
				if strings.HasSuffix(l, ":") {
					crates = append(crates, strings.TrimSuffix(l, ":"))
				}
			}
			mu.Lock()
			snap.CargoCrates = crates
			mu.Unlock()
		})
	}
	if uvBin, err := lookPathAbs("uv"); err == nil {
		runAsync(func() {
			var tools []string
			for _, l := range runLines(sectionUV, uvBin, "tool", "list") {
				if !strings.HasPrefix(l, "-") {
					tools = append(tools, l)
				}
			}
			mu.Lock()
			snap.UVTools = tools
			mu.Unlock()
		})
	}
	if pipxBin, err := lookPathAbs("pipx"); err == nil {
		runAsync(func() {
			pkgs := runLines(sectionPipx, pipxBin, "list", "--short")
			mu.Lock()
			snap.PipxPackages = pkgs
			mu.Unlock()
		})
	}
	goBin, goLookErr := lookPathAbs("go")
	if goLookErr == nil || strings.TrimSpace(os.Getenv("GOBIN")) != "" {
		runAsync(func() {
			binDir := resolveSnapshotGoBinDir(home, goBin, runOutput)
			if binDir == "" {
				return
			}
			entries, err := os.ReadDir(binDir)
			if err != nil {
				return
			}
			var bins []string
			for _, e := range entries {
				if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
					bins = append(bins, e.Name())
				}
			}
			sort.Strings(bins)
			mu.Lock()
			snap.GoBinaries = bins
			mu.Unlock()
		})
	}
	record := func(bin string, lines []string) {
		if len(lines) == 0 {
			return
		}
		sort.Strings(lines)
		mu.Lock()
		defer mu.Unlock()
		snap.EditorExts[bin] = len(lines)
		snap.EditorExtList[bin] = lines
	}
	for _, ed := range KnownEditors {
		if entries, ok := readSnapshotEditorExts(home, ed.ExtDir); ok {
			lines := make([]string, len(entries))
			for i, e := range entries {
				lines[i] = strings.TrimSpace(e.ID + " " + e.Version)
			}
			record(ed.Bin, lines)
			continue
		}
		edPath, err := lookPathAbs(ed.Bin)
		if err != nil {
			continue
		}
		runAsync(func() {
			lines := runLines(sectionEditors, edPath, "--list-extensions", "--show-versions")
			for i, l := range lines {
				id, version, _ := strings.Cut(l, "@")
				lines[i] = strings.TrimSpace(strings.ToLower(id) + " " + version)
			}
			record(ed.Bin, lines)
		})
	}

	if entries, err := os.ReadDir(filepath.Join(nvmDir, "versions", "node")); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				snap.NodeVersions = append(snap.NodeVersions, e.Name())
			}
		}
		sort.Strings(snap.NodeVersions)
	}
	if entries, err := os.ReadDir(filepath.Join(home, ".local", "bin")); err == nil {
		for _, e := range entries {
			snap.LocalBinaries = append(snap.LocalBinaries, e.Name())
		}
		sort.Strings(snap.LocalBinaries)
	}

	wg.Wait()
	sort.Strings(snap.Failed)

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return snap, err
	}
	data = append(data, '\n')
	if err := WriteAtomic(store.SnapshotPath(), data, 0o600); err != nil {
		return snap, err
	}
	// Archive timestamped snapshot for out-of-band drift detection (`macup snapshot diff`).
	tsFile := filepath.Join(store.SnapshotsDir(), "snapshot-"+snap.GeneratedAt.Format("20060102-150405")+".json")
	_ = WriteAtomic(tsFile, data, 0o600)
	store.pruneSnapshots(store.SnapshotsKeep)
	return snap, nil
}

// lookPathAbs resolves file strictly within absolute PATH directories (never CWD or relative dirs).
func lookPathAbs(file string) (string, error) {
	if file == "" || strings.Contains(file, "/") {
		return "", exec.ErrNotFound
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		full := filepath.Join(filepath.Clean(dir), file)
		if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return full, nil
		}
	}
	return "", exec.ErrNotFound
}

func resolveSnapshotWorkDir(optDir string) string {
	if d := strings.TrimSpace(optDir); d != "" {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	if tmp := strings.TrimSpace(os.TempDir()); tmp != "" {
		if st, err := os.Stat(tmp); err == nil && st.IsDir() {
			return tmp
		}
	}
	return ""
}

func resolveSnapshotBrewPrefix(brewBin, optPrefix string) string {
	if prefix := strings.TrimSpace(optPrefix); prefix != "" {
		return prefix
	}
	prefix := filepath.Dir(filepath.Dir(brewBin))
	if st, err := os.Stat(filepath.Join(prefix, "Caskroom")); err == nil && st.IsDir() {
		return prefix
	}
	if strings.Contains(strings.ToLower(brewBin), "workbrew") {
		for _, cand := range []string{"/opt/homebrew", "/usr/local"} {
			if st, err := os.Stat(filepath.Join(cand, "Caskroom")); err == nil && st.IsDir() {
				return cand
			}
		}
	}
	return prefix
}

func resolveSnapshotGoBinDir(home, goBin string, runOutput func(string, ...string) ([]byte, error)) string {
	if gobin := strings.TrimSpace(os.Getenv("GOBIN")); gobin != "" {
		return gobin
	}
	var goEnv struct {
		GOBIN  string `json:"GOBIN"`
		GOPATH string `json:"GOPATH"`
	}
	if goBin != "" {
		if out, err := runOutput(goBin, "env", "-json", "GOBIN", "GOPATH"); err == nil {
			_ = json.Unmarshal(out, &goEnv)
		}
	}
	if gobin := strings.TrimSpace(goEnv.GOBIN); gobin != "" {
		return gobin
	}
	for _, raw := range []string{os.Getenv("GOPATH"), goEnv.GOPATH} {
		if first, _, _ := strings.Cut(strings.TrimSpace(raw), string(os.PathListSeparator)); first != "" {
			return filepath.Join(first, "bin")
		}
	}
	if home != "" {
		cand := filepath.Join(home, "go", "bin")
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
	}
	return ""
}

func readSnapshotEditorExts(home, extDirRel string) ([]EditorExtEntry, bool) {
	if home == "" || extDirRel == "" {
		return nil, false
	}
	entries, err := ReadEditorExtensionsJSON(filepath.Join(home, filepath.FromSlash(extDirRel), "extensions.json"))
	return entries, err == nil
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
	sortNewestFirst(files, "generated_at")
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
	var snap MachineSnapshot
	if err := readStateObject(path, &snap); err != nil {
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
	// Skipped names sections that one side could not read.
	Skipped      []string              `json:"skipped,omitempty"`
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
		if slices.Contains(older.Failed, sec.Category) || slices.Contains(newer.Failed, sec.Category) {
			d.Skipped = append(d.Skipped, sec.Category)
			return
		}
		if len(sec.Added) == 0 && len(sec.Removed) == 0 && len(sec.Changed) == 0 {
			return
		}
		d.Sections = append(d.Sections, sec)
		d.TotalAdded += len(sec.Added)
		d.TotalRemoved += len(sec.Removed)
		d.TotalChanged += len(sec.Changed)
	}

	addSec(diffVersionedLines(sectionFormulae, older.BrewFormulae, newer.BrewFormulae))
	addSec(diffVersionedLines(sectionCasks, older.BrewCasks, newer.BrewCasks))
	addSec(diffSetLines(sectionTaps, older.BrewTaps, newer.BrewTaps))
	addSec(diffSetLines(sectionMAS, older.MASApps, newer.MASApps))
	addSec(diffSetLines("Node (nvm) versions", older.NodeVersions, newer.NodeVersions))
	addSec(diffSetLines("Go binaries", older.GoBinaries, newer.GoBinaries))
	addSec(diffSetLines(sectionCargo, older.CargoCrates, newer.CargoCrates))
	addSec(diffSetLines(sectionUV, older.UVTools, newer.UVTools))
	addSec(diffSetLines(sectionPipx, older.PipxPackages, newer.PipxPackages))
	addSec(diffEditorExts(sectionEditors, older, newer))
	addSec(diffUnmanagedApps("Unmanaged /Applications", older.UnmanagedApps, newer.UnmanagedApps))
	addSec(diffSetLines("Local binaries (~/.local/bin)", older.LocalBinaries, newer.LocalBinaries))
	return d
}

func diffKeyValueMap(cat string, om, nm map[string]string) SnapshotSectionDiff {
	sec := SnapshotSectionDiff{Category: cat}
	formatKV := func(k, v string) string {
		if v != "" {
			return k + " " + v
		}
		return k
	}
	for k, nv := range nm {
		if ov, ok := om[k]; !ok {
			sec.Added = append(sec.Added, formatKV(k, nv))
		} else if ov != nv {
			sec.Changed = append(sec.Changed, k+" "+ov+" -> "+nv)
		}
	}
	for k, ov := range om {
		if _, ok := nm[k]; !ok {
			sec.Removed = append(sec.Removed, formatKV(k, ov))
		}
	}
	sort.Strings(sec.Added)
	sort.Strings(sec.Removed)
	sort.Strings(sec.Changed)
	return sec
}

// diffEditorExts compares ids and versions when both snapshots list them, and
// only counts when one comes from a release that stored no list.
func diffEditorExts(cat string, older, newer *MachineSnapshot) SnapshotSectionDiff {
	om := make(map[string]string)
	nm := make(map[string]string)
	side := func(m map[string]string, snap *MachineSnapshot, editor string, listed bool) {
		if !listed {
			if n, ok := snap.EditorExts[editor]; ok {
				m[editor] = strconv.Itoa(n)
			}
			return
		}
		for _, line := range snap.EditorExtList[editor] {
			id, version, _ := strings.Cut(line, " ")
			m[editor+":"+id] = version
		}
	}
	editors := maps.Clone(older.EditorExts)
	if editors == nil {
		editors = make(map[string]int)
	}
	maps.Copy(editors, newer.EditorExts)
	for editor := range editors {
		// An editor missing on one side has an empty list there, not an unknown one.
		known := func(s *MachineSnapshot) bool { return s.EditorExtList[editor] != nil || s.EditorExts[editor] == 0 }
		listed := known(older) && known(newer)
		side(om, older, editor, listed)
		side(nm, newer, editor, listed)
	}
	return diffKeyValueMap(cat, om, nm)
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
	return diffKeyValueMap(cat, parse(oldLines), parse(newLines))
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
	for _, a := range oldApps {
		om[a.Name] = a.Version
	}
	nm := make(map[string]string, len(newApps))
	for _, a := range newApps {
		nm[a.Name] = a.Version
	}
	return diffKeyValueMap(cat, om, nm)
}
