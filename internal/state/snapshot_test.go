package state

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestIsMajorBump(t *testing.T) {
	cases := []struct {
		oldV, newV string
		want       bool
	}{
		{"2.1.0", "3.0.0", true},
		{"v24.13.0", "v26.0.0", true},
		{"8.0", "14.1", true},
		{"2.1.0", "2.9.0", false},
		{"0.40.18", "0.40.19", false},
		{"0.9.1", "1.0.0", false}, // pre-1.0 graduation not flagged as breaking major
		{"44a5dec", "99b1abc", false},
		{"3.0.0", "2.9.9", false},
		{"", "2.0.0", false},
	}
	for _, tc := range cases {
		if got := IsMajorBump(tc.oldV, tc.newV); got != tc.want {
			t.Errorf("IsMajorBump(%q, %q) = %v, want %v", tc.oldV, tc.newV, got, tc.want)
		}
	}
}

func TestPendingStatusRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir, dir, 10, 10)
	want := &PendingStatus{
		CheckedAt:        time.Now().Truncate(time.Second),
		Mode:             "prefetch",
		OutdatedFormulae: []string{"gh", "jq"},
		OutdatedCasks:    []string{"cursor"},
		PrefetchedCount:  3,
		SparkleUpdates:   1,
		MajorBumps:       []string{"gh"},
		DeferredRunning:  []string{"cursor"},
		TotalPending:     4,
		EstApplySec:      11,
	}
	if err := st.SavePending(want); err != nil {
		t.Fatalf("SavePending failed: %v", err)
	}
	got, err := st.LoadPending()
	if err != nil {
		t.Fatalf("LoadPending failed: %v", err)
	}
	if got.TotalPending != want.TotalPending || got.PrefetchedCount != want.PrefetchedCount || len(got.MajorBumps) != 1 {
		t.Fatalf("mismatch: got %+v, want %+v", got, want)
	}
}

func TestComputeSnapshotDiff(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	older := &MachineSnapshot{
		GeneratedAt:  t0,
		BrewFormulae: []string{"gh 2.104.0", "jq 1.7.1", "oldtool 1.0.0"},
		BrewCasks:    []string{"cursor 2.1.0"},
		GoBinaries:   []string{"gopls"},
		UnmanagedApps: []UnmanagedApp{
			{Name: "Muse", Version: "8.0"},
		},
	}
	newer := &MachineSnapshot{
		GeneratedAt:  t1,
		BrewFormulae: []string{"gh 2.106.0", "jq 1.7.1", "ripgrep 14.1.0"},
		BrewCasks:    []string{"cursor 2.2.0", "iterm2 3.7.9"},
		GoBinaries:   []string{"gopls", "staticcheck"},
		UnmanagedApps: []UnmanagedApp{
			{Name: "Muse", Version: "14.1"},
		},
	}
	diff := ComputeSnapshotDiff(older, newer)
	if diff.TotalAdded != 3 {
		t.Errorf("TotalAdded = %d, want 3 (ripgrep, iterm2, staticcheck)", diff.TotalAdded)
	}
	if diff.TotalRemoved != 1 {
		t.Errorf("TotalRemoved = %d, want 1 (oldtool)", diff.TotalRemoved)
	}
	if diff.TotalChanged != 3 {
		t.Errorf("TotalChanged = %d, want 3 (gh, cursor, Muse)", diff.TotalChanged)
	}
	if len(diff.Sections) != 4 {
		t.Errorf("Sections = %d, want 4", len(diff.Sections))
	}
}

func TestCaptureSnapshotPermissionsNeutralDirBrewPrefixAndEditors(t *testing.T) {
	tmp := t.TempDir()
	tmpHome := filepath.Join(tmp, "home")
	fakeBin := filepath.Join(tmp, "fakebin")
	neutralDir := filepath.Join(tmp, "neutral")
	customPrefix := filepath.Join(tmp, "workbrew")
	nvmDir := filepath.Join(tmpHome, ".nvm")

	for _, d := range []string{
		tmpHome,
		fakeBin,
		neutralDir,
		filepath.Join(customPrefix, "Caskroom", "cursor", "2.3.0"),
		filepath.Join(customPrefix, "Caskroom", "raycast", "1.85.0"),
		filepath.Join(customPrefix, "Caskroom", ".metadata"),
		filepath.Join(tmpHome, ".local", "bin"),
		filepath.Join(nvmDir, "versions", "node", "v22.14.0"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, bin := range []string{"macup", "my-helper"} {
		if err := os.WriteFile(filepath.Join(tmpHome, ".local", "bin", bin), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Build extensions.json for all 8 supported editors AND plant sentinel CLI binaries
	// that record to editorSpawnLog if CaptureSnapshot ever spawns an editor CLI.
	editorSpawnLog := filepath.Join(tmp, "editor-spawned.log")
	editorCases := []struct {
		bin    string
		extDir string
		count  int
	}{
		{"code", ".vscode/extensions", 1},
		{"code-insiders", ".vscode-insiders/extensions", 2},
		{"cursor", ".cursor/extensions", 3},
		{"windsurf", ".windsurf/extensions", 4},
		{"antigravity", ".antigravity/extensions", 5},
		{"codium", ".vscode-oss/extensions", 6},
		{"kiro", ".kiro/extensions", 7},
		{"positron", ".positron/extensions", 8},
	}
	type extEntry struct {
		Identifier struct {
			ID string `json:"id"`
		} `json:"identifier"`
	}
	for _, ec := range editorCases {
		dir := filepath.Join(tmpHome, filepath.FromSlash(ec.extDir))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		var list []extEntry
		for i := 0; i < ec.count; i++ {
			var e extEntry
			e.Identifier.ID = fmt.Sprintf("pub.%s-ext-%d", ec.bin, i)
			list = append(list, e)
		}
		// Add a case-insensitive duplicate and a blank ID to verify deduplication.
		var dup, blank extEntry
		dup.Identifier.ID = strings.ToUpper(list[0].Identifier.ID)
		blank.Identifier.ID = "   "
		list = append(list, dup, blank)

		data, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "extensions.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}

		sentinel := fmt.Sprintf("#!/bin/sh\necho \"%s\" >> %q\n", ec.bin, editorSpawnLog)
		if err := os.WriteFile(filepath.Join(fakeBin, ec.bin), []byte(sentinel), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Fake brew records its physical working directory on every call, returns taps/formulae,
	// intentionally exits 1 on `list --cask --versions` to verify opts.BrewPrefix Caskroom fallback,
	// and writes a Brewfile on `bundle dump --force --file=...`.
	cwdLog := filepath.Join(tmp, "brew-cwd.log")
	fakeBrew := filepath.Join(fakeBin, "brew")
	brewScript := fmt.Sprintf(`#!/bin/sh
/bin/pwd -P >> %q
case "$1" in
  tap)
    printf "homebrew/core\n"
    ;;
  list)
    if [ "$2" = "--formula" ]; then
      printf "gh 2.70.0\njq 1.7.1\n"
    else
      exit 1
    fi
    ;;
  bundle)
    for arg in "$@"; do
      case "$arg" in
        --file=*)
          target="${arg#--file=}"
          printf 'brew "gh"\n' > "$target"
          ;;
      esac
    done
    ;;
esac
`, cwdLog)
	if err := os.WriteFile(fakeBrew, []byte(brewScript), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", tmpHome)
	t.Setenv("PATH", fakeBin)
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")

	stateDir := filepath.Join(tmp, "state")
	store := NewStore(stateDir, filepath.Join(tmp, "logs"), 10, 10)
	snap, err := CaptureSnapshot(context.Background(), store, fakeBrew, nvmDir, "test-mac", "15.4", nil, SnapshotOptions{
		BrewPrefix: customPrefix,
		NeutralDir: neutralDir,
	})
	if err != nil {
		t.Fatalf("CaptureSnapshot failed: %v", err)
	}

	// 1. Verify strict 0700 dir and 0600 file permissions.
	for _, dirPath := range []string{stateDir, store.SnapshotsDir()} {
		st, err := os.Lstat(dirPath)
		if err != nil {
			t.Fatalf("Lstat(%q): %v", dirPath, err)
		}
		if st.Mode().Perm() != 0o700 {
			t.Errorf("dir %q perm = %o, want 0700", dirPath, st.Mode().Perm())
		}
	}
	files := store.ListSnapshotFiles()
	if len(files) != 1 {
		t.Fatalf("expected 1 archived snapshot, got %v", files)
	}
	for _, filePath := range []string{store.SnapshotPath(), files[0], store.BrewfilePath()} {
		st, err := os.Lstat(filePath)
		if err != nil {
			t.Fatalf("Lstat(%q): %v", filePath, err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("file %q perm = %o, want 0600", filePath, st.Mode().Perm())
		}
	}

	// 2. Verify NeutralDir was passed as cmd.Dir to every brew subprocess.
	wantNeutral, err := filepath.EvalSymlinks(neutralDir)
	if err != nil {
		t.Fatal(err)
	}
	rawCWD, err := os.ReadFile(cwdLog)
	if err != nil {
		t.Fatalf("failed reading cwd log: %v", err)
	}
	cwdLines := strings.Split(strings.TrimSpace(string(rawCWD)), "\n")
	if len(cwdLines) < 4 {
		t.Fatalf("expected >=4 brew invocations (tap, formula, cask, bundle), got %d: %v", len(cwdLines), cwdLines)
	}
	for i, line := range cwdLines {
		if line != wantNeutral {
			t.Errorf("brew invocation %d ran in %q, want NeutralDir %q", i, line, wantNeutral)
		}
	}

	// 3. Verify BrewPrefix fallback scanned custom Workbrew Caskroom cleanly.
	wantCasks := []string{"cursor 2.3.0", "raycast 1.85.0"}
	if !reflect.DeepEqual(snap.BrewCasks, wantCasks) {
		t.Errorf("BrewCasks = %v, want %v", snap.BrewCasks, wantCasks)
	}
	if !reflect.DeepEqual(snap.BrewFormulae, []string{"gh 2.70.0", "jq 1.7.1"}) {
		t.Errorf("BrewFormulae = %v", snap.BrewFormulae)
	}
	if !reflect.DeepEqual(snap.BrewTaps, []string{"homebrew/core"}) {
		t.Errorf("BrewTaps = %v", snap.BrewTaps)
	}
	if !reflect.DeepEqual(snap.NodeVersions, []string{"v22.14.0"}) {
		t.Errorf("NodeVersions = %v", snap.NodeVersions)
	}
	if !reflect.DeepEqual(snap.LocalBinaries, []string{"macup", "my-helper"}) {
		t.Errorf("LocalBinaries = %v", snap.LocalBinaries)
	}

	// 4. Verify pure-Go extensions.json scanning for all 8 editors with ZERO editor CLI spawns.
	if _, err := os.Stat(editorSpawnLog); !os.IsNotExist(err) {
		spawned, _ := os.ReadFile(editorSpawnLog)
		t.Fatalf("editor CLI should NOT have been spawned when extensions.json exists; spawned:\n%s", string(spawned))
	}
	for _, ec := range editorCases {
		if got := snap.EditorExts[ec.bin]; got != ec.count {
			t.Errorf("EditorExts[%q] = %d, want %d", ec.bin, got, ec.count)
		}
	}

	// 5. LoadSnapshot round-trip.
	loaded, err := store.LoadSnapshot(1)
	if err != nil {
		t.Fatalf("LoadSnapshot(1): %v", err)
	}
	if loaded.Host != "test-mac" || !reflect.DeepEqual(loaded.EditorExts, snap.EditorExts) || !reflect.DeepEqual(loaded.BrewCasks, wantCasks) {
		t.Fatalf("LoadSnapshot mismatch: got %+v", loaded)
	}
}

func TestCaptureSnapshotGoBinPriorityAndHelpers(t *testing.T) {
	tmp := t.TempDir()
	tmpHome := filepath.Join(tmp, "home")
	fakeBin := filepath.Join(tmp, "fakebin")
	gobinDir := filepath.Join(tmp, "custom-gobin")
	gopathDir := filepath.Join(tmp, "custom-gopath")
	homeGoBin := filepath.Join(tmpHome, "go", "bin")

	for _, d := range []string{
		tmpHome,
		fakeBin,
		gobinDir,
		filepath.Join(gobinDir, "nested-dir"), // subdir should be skipped
		filepath.Join(gopathDir, "bin"),
		homeGoBin,
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(gobinDir, "tool-from-gobin"),
		filepath.Join(gobinDir, ".hidden-dotfile"), // dotfile should be skipped
		filepath.Join(gopathDir, "bin", "tool-from-gopath"),
		filepath.Join(homeGoBin, "tool-from-home-go"),
	} {
		if err := os.WriteFile(f, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Stub `go` binary so host `go env GOBIN/GOPATH` cannot leak into isolated test.
	fakeGo := filepath.Join(fakeBin, "go")
	if err := os.WriteFile(fakeGo, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", tmpHome)
	t.Setenv("PATH", fakeBin)

	// 1. $GOBIN takes priority over $GOPATH/bin and ~/go/bin.
	t.Setenv("GOBIN", gobinDir)
	t.Setenv("GOPATH", gopathDir)
	store1 := NewStore(filepath.Join(tmp, "s1"), filepath.Join(tmp, "l1"), 10, 10)
	snap1, err := CaptureSnapshot(context.Background(), store1, "", "", "host", "15.4", nil, SnapshotOptions{NeutralDir: tmp})
	if err != nil {
		t.Fatalf("CaptureSnapshot (GOBIN): %v", err)
	}
	if !reflect.DeepEqual(snap1.GoBinaries, []string{"tool-from-gobin"}) {
		t.Fatalf("GOBIN priority GoBinaries = %v, want [tool-from-gobin]", snap1.GoBinaries)
	}

	// 2. $GOPATH/bin takes priority over ~/go/bin when $GOBIN is unset.
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", gopathDir+string(os.PathListSeparator)+filepath.Join(tmp, "second-gopath"))
	store2 := NewStore(filepath.Join(tmp, "s2"), filepath.Join(tmp, "l2"), 10, 10)
	snap2, err := CaptureSnapshot(context.Background(), store2, "", "", "host", "15.4", nil, SnapshotOptions{NeutralDir: tmp})
	if err != nil {
		t.Fatalf("CaptureSnapshot (GOPATH): %v", err)
	}
	if !reflect.DeepEqual(snap2.GoBinaries, []string{"tool-from-gopath"}) {
		t.Fatalf("GOPATH priority GoBinaries = %v, want [tool-from-gopath]", snap2.GoBinaries)
	}

	// 3. ~/go/bin fallback when both $GOBIN and $GOPATH are unset.
	t.Setenv("GOPATH", "")
	store3 := NewStore(filepath.Join(tmp, "s3"), filepath.Join(tmp, "l3"), 10, 10)
	snap3, err := CaptureSnapshot(context.Background(), store3, "", "", "host", "15.4", nil, SnapshotOptions{NeutralDir: tmp})
	if err != nil {
		t.Fatalf("CaptureSnapshot (~/go/bin): %v", err)
	}
	if !reflect.DeepEqual(snap3.GoBinaries, []string{"tool-from-home-go"}) {
		t.Fatalf("~/go/bin fallback GoBinaries = %v, want [tool-from-home-go]", snap3.GoBinaries)
	}

	// 4. Helper edge cases: resolveSnapshotBrewPrefix & readSnapshotEditorExtCount.
	if got := resolveSnapshotBrewPrefix("/opt/workbrew/bin/brew", "/custom/prefix"); got != "/custom/prefix" {
		t.Errorf("resolveSnapshotBrewPrefix explicit = %q, want /custom/prefix", got)
	}
	siblingPrefix := filepath.Join(tmp, "hb")
	if err := os.MkdirAll(filepath.Join(siblingPrefix, "Caskroom"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := resolveSnapshotBrewPrefix(filepath.Join(siblingPrefix, "bin", "brew"), ""); got != siblingPrefix {
		t.Errorf("resolveSnapshotBrewPrefix sibling = %q, want %q", got, siblingPrefix)
	}

	// Empty extensions.json returns (0, true); corrupt JSON returns (0, false).
	emptyDir := filepath.Join(tmpHome, ".empty-ed", "extensions")
	corruptDir := filepath.Join(tmpHome, ".corrupt-ed", "extensions")
	_ = os.MkdirAll(emptyDir, 0o700)
	_ = os.MkdirAll(corruptDir, 0o700)
	_ = os.WriteFile(filepath.Join(emptyDir, "extensions.json"), []byte("[]"), 0o600)
	_ = os.WriteFile(filepath.Join(corruptDir, "extensions.json"), []byte("{not-json"), 0o600)
	if n, ok := readSnapshotEditorExtCount(tmpHome, ".empty-ed/extensions"); !ok || n != 0 {
		t.Errorf("empty extensions.json = (%d, %v), want (0, true)", n, ok)
	}
	if _, ok := readSnapshotEditorExtCount(tmpHome, ".corrupt-ed/extensions"); ok {
		t.Errorf("corrupt extensions.json should return ok=false")
	}
	if _, ok := readSnapshotEditorExtCount(tmpHome, ".missing-ed/extensions"); ok {
		t.Errorf("missing extensions.json should return ok=false")
	}
}

func TestComputeSnapshotDiffEditorExtsAndLocalBinaries(t *testing.T) {
	if empty := ComputeSnapshotDiff(nil, nil); len(empty.Sections) != 0 || empty.TotalAdded != 0 {
		t.Fatalf("expected empty diff for nil snapshots, got %+v", empty)
	}

	t0 := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	older := &MachineSnapshot{
		GeneratedAt:  t0,
		BrewFormulae: []string{"gh 2.69.0", "legacy 1.0.0"},
		BrewCasks:    []string{"cursor 2.1.0", "oldapp 1.2.0"},
		EditorExts: map[string]int{
			"code":     10,
			"codium":   3,
			"windsurf": 7,
		},
		LocalBinaries: []string{"macup", "old-script"},
	}
	newer := &MachineSnapshot{
		GeneratedAt:  t1,
		BrewFormulae: []string{"gh 2.70.0", "ripgrep 14.1.0"},
		BrewCasks:    []string{"cursor 2.2.0", "raycast 1.85.0"},
		EditorExts: map[string]int{
			"code":     14,
			"cursor":   5,
			"windsurf": 7,
		},
		LocalBinaries: []string{"macup", "uv"},
	}

	diff := ComputeSnapshotDiff(older, newer)
	if diff.TotalAdded != 4 || diff.TotalRemoved != 4 || diff.TotalChanged != 3 {
		t.Fatalf("totals = (+%d -%d ~%d), want (+4 -4 ~3); sections=%+v",
			diff.TotalAdded, diff.TotalRemoved, diff.TotalChanged, diff.Sections)
	}

	byCat := make(map[string]SnapshotSectionDiff, len(diff.Sections))
	for _, sec := range diff.Sections {
		byCat[sec.Category] = sec
	}

	extSec, ok := byCat["Editor extensions"]
	if !ok {
		t.Fatalf("missing 'Editor extensions' section in %+v", diff.Sections)
	}
	if !reflect.DeepEqual(extSec.Added, []string{"cursor 5"}) ||
		!reflect.DeepEqual(extSec.Removed, []string{"codium 3"}) ||
		!reflect.DeepEqual(extSec.Changed, []string{"code 10 -> 14"}) {
		t.Errorf("unexpected Editor extensions diff: %+v", extSec)
	}

	locSec, ok := byCat["Local binaries (~/.local/bin)"]
	if !ok {
		t.Fatalf("missing 'Local binaries (~/.local/bin)' section in %+v", diff.Sections)
	}
	if !reflect.DeepEqual(locSec.Added, []string{"uv"}) ||
		!reflect.DeepEqual(locSec.Removed, []string{"old-script"}) ||
		len(locSec.Changed) != 0 {
		t.Errorf("unexpected Local binaries diff: %+v", locSec)
	}
}

func TestReadEditorExtensionsJSONSafetyLookPathAbsAndSingleGoEnvFork(t *testing.T) {
	tmp := t.TempDir()

	// 1. ReadEditorExtensionsJSON: versions + dedup, symlink rejection, >4 MiB cap, dir rejection.
	validPath := filepath.Join(tmp, "extensions.json")
	payload := `[
		{"identifier":{"id":"Pub.ExtA"},"version":"1.2.3"},
		{"identifier":{"id":"pub.exta"},"version":"1.2.4"},
		{"identifier":{"id":"  "},"version":"9.9.9"},
		{"identifier":{"id":"pub.extb"},"version":"2.0.0"}
	]`
	if err := os.WriteFile(validPath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadEditorExtensionsJSON(validPath)
	if err != nil {
		t.Fatalf("ReadEditorExtensionsJSON failed: %v", err)
	}
	want := []EditorExtEntry{{ID: "pub.exta", Version: "1.2.4"}, {ID: "pub.extb", Version: "2.0.0"}}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("ReadEditorExtensionsJSON = %+v, want %+v", entries, want)
	}

	symPath := filepath.Join(tmp, "sym-extensions.json")
	if err := os.Symlink(validPath, symPath); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEditorExtensionsJSON(symPath); err == nil {
		t.Fatalf("ReadEditorExtensionsJSON must reject symlinked extensions.json")
	}

	if _, err := ReadEditorExtensionsJSON(tmp); err == nil {
		t.Fatalf("ReadEditorExtensionsJSON must reject directory path")
	}

	bigPath := filepath.Join(tmp, "big-extensions.json")
	bigData := make([]byte, maxEditorExtJSONBytes+64)
	for i := range bigData {
		bigData[i] = ' '
	}
	bigData[0], bigData[len(bigData)-1] = '[', ']'
	if err := os.WriteFile(bigPath, bigData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadEditorExtensionsJSON(bigPath); err == nil {
		t.Fatalf("ReadEditorExtensionsJSON must reject files > %d bytes", maxEditorExtJSONBytes)
	}

	// 2. lookPathAbs rejects CWD/relative PATH entries and resolves absolute PATH entries.
	cwdDir := filepath.Join(tmp, "cwd")
	absDir := filepath.Join(tmp, "absbin")
	if err := os.MkdirAll(cwdDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(absDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwdDir, "evil-snap-bin"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	absTool := filepath.Join(absDir, "good-snap-bin")
	if err := os.WriteFile(absTool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	defer func() { _ = os.Chdir(origWD) }()
	if err := os.Chdir(cwdDir); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", ":.:relative:"+absDir)
	if p, err := lookPathAbs("evil-snap-bin"); err == nil {
		t.Fatalf("lookPathAbs resolved CWD binary %q", p)
	}
	if p, err := lookPathAbs("./evil-snap-bin"); err == nil {
		t.Fatalf("lookPathAbs resolved relative binary %q", p)
	}
	if p, err := lookPathAbs("good-snap-bin"); err != nil || p != absTool {
		t.Fatalf("lookPathAbs(good-snap-bin) = (%q, %v), want %q", p, err, absTool)
	}

	// 3. Single `go env -json GOBIN GOPATH` fork resolves GOPATH/bin and invokes `go` exactly once.
	goBinDir := filepath.Join(tmp, "gopath-json", "bin")
	if err := os.MkdirAll(goBinDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goBinDir, "json-resolved-tool"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	goLog := filepath.Join(tmp, "go-invocations.log")
	fakeGo := filepath.Join(absDir, "go")
	goScript := fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nprintf '{\"GOBIN\":\"\",\"GOPATH\":\"%s\"}\\n'\n", goLog, filepath.Join(tmp, "gopath-json"))
	if err := os.WriteFile(fakeGo, []byte(goScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(tmp, "empty-home"))
	t.Setenv("PATH", absDir)
	t.Setenv("GOBIN", "")
	t.Setenv("GOPATH", "")

	st := NewStore(filepath.Join(tmp, "st"), filepath.Join(tmp, "lg"), 5, 5)
	snap, err := CaptureSnapshot(context.Background(), st, "", "", "host", "15.4", nil, SnapshotOptions{NeutralDir: tmp})
	if err != nil {
		t.Fatalf("CaptureSnapshot variadic opts failed: %v", err)
	}
	if !reflect.DeepEqual(snap.GoBinaries, []string{"json-resolved-tool"}) {
		t.Fatalf("GoBinaries = %v, want [json-resolved-tool]", snap.GoBinaries)
	}
	rawGoLog, err := os.ReadFile(goLog)
	if err != nil {
		t.Fatalf("expected go invocation log: %v", err)
	}
	goLines := strings.Split(strings.TrimSpace(string(rawGoLog)), "\n")
	if len(goLines) != 1 || goLines[0] != "env -json GOBIN GOPATH" {
		t.Fatalf("expected single 'go env -json GOBIN GOPATH' fork, got %q", goLines)
	}
}
