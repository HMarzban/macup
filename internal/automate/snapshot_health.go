package automate

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/HMarzban/macup/internal/state"
)

// SnapshotUnavailableReason says why a snapshot listed as restorable no longer
// is, or "" when nothing is known to be wrong. It only reads.
func SnapshotUnavailableReason(brewPrefix string, rec *state.RollbackRecord) string {
	if !rec.CanRestore() {
		return ""
	}
	switch rec.Kind {
	case "formula":
		token := RollbackFormulaToken(rec.Name)
		if brewPrefix == "" || token == "" || !isSafePathComponent(rec.OldVer) {
			return ""
		}
		if st, err := os.Lstat(filepath.Join(brewPrefix, "Cellar", token, rec.OldVer)); os.IsNotExist(err) || err == nil && !st.IsDir() {
			return fmt.Sprintf("version %s is no longer in the Homebrew Cellar", rec.OldVer)
		}
	case "cask":
		if rec.Status != "active" || !isSafePathComponent(rec.AppName) || rec.BackupPath == "" {
			return ""
		}
		if _, err := os.Lstat(filepath.Join(rec.BackupPath, rec.AppName)); os.IsNotExist(err) {
			return "the saved copy of the app is gone"
		}
	}
	return ""
}

// RollbackRefusal reports why restoring rec would be refused before anything
// changes, so a preview and the restore agree. It reads only.
func RollbackRefusal(brewPrefix string, rec *state.RollbackRecord, force bool) error {
	if reason := SnapshotUnavailableReason(brewPrefix, rec); reason != "" {
		return fmt.Errorf("cannot restore %s: %s", rec.Name, reason)
	}
	switch rec.Kind {
	case "formula":
		if token := RollbackFormulaToken(rec.Name); brewPrefix != "" && token != "" {
			return formulaMovedOn(brewPrefix, token, rec)
		}
	case "cask":
		if version, newer := updatedSince(rec); newer && !force {
			return caskMovedOn(rec, version)
		}
		if rec.BackupPath == "" || !isSafePathComponent(rec.AppName) {
			return nil
		}
		saved := filepath.Join(rec.BackupPath, rec.AppName)
		if err := checkCaskCopy(context.Background(), saved, rec.BundleIDBefore); err != nil {
			return fmt.Errorf("restore %s: %w", rec.AppName, err)
		}
		if filepath.IsAbs(rec.AppDir) {
			return otherAppAt(context.Background(), rec, saved, filepath.Join(rec.AppDir, rec.AppName))
		}
	}
	return nil
}

// formulaMovedOn refuses a snapshot the formula has been upgraded past.
func formulaMovedOn(brewPrefix, token string, rec *state.RollbackRecord) error {
	if current := DetectCurrentFormulaVersion(brewPrefix, token); rec.NewVer != "" && current != "" && current != rec.OldVer && current != rec.NewVer {
		return fmt.Errorf("%s is now at %s, not the %s this snapshot covers; nothing was changed", rec.Name, current, rec.NewVer)
	}
	return nil
}

// caskMovedOn refuses to discard a newer app without --force.
func caskMovedOn(rec *state.RollbackRecord, version string) error {
	return fmt.Errorf("%s %s is newer than what this snapshot's upgrade installed; to go back to %s anyway run: macup rollback %s --force",
		rec.Name, version, rec.OldVer, rec.Name)
}

var reSwapLeftover = regexp.MustCompile(`^\..+\.macup-(restore|broken|move|trash|relink)-\d+$`)

// SwapLeftovers lists the files a restore renames aside and removes, found
// where one was stopped part way. appDirs are the folders casks install into.
func SwapLeftovers(brewPrefix, rollbacksDir string, appDirs []string) []string {
	dirs := append([]string(nil), appDirs...)
	var racks []string
	if brewPrefix != "" {
		dirs = append(dirs, filepath.Join(brewPrefix, "Caskroom"), filepath.Join(brewPrefix, "opt"))
		racks = append(racks, filepath.Join(brewPrefix, "Cellar"))
	}
	racks = append(racks, filepath.Join(rollbacksDir, "quarantined-kegs"))
	for _, rack := range racks {
		entries, _ := os.ReadDir(rack)
		for _, e := range entries {
			if e.IsDir() {
				dirs = append(dirs, filepath.Join(rack, e.Name()))
			}
		}
	}
	home, _ := os.UserHomeDir()
	var out []string
	seen := map[string]bool{}
	for _, dir := range dirs {
		if seen[dir] || !filepath.IsAbs(dir) || IsTCCProtectedPath(dir, home) {
			continue
		}
		seen[dir] = true
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if reSwapLeftover.MatchString(e.Name()) {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
	}
	return out
}

// TreeKiB adds up the file sizes under dir without following symlinks. APFS
// clones share blocks, so it is an upper bound on what deleting would free.
func TreeKiB(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total / 1024
}
