package automate

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/HMarzban/macup/internal/plist"
	"github.com/HMarzban/macup/internal/state"
)

// updatedSince returns the installed version when the app has moved past what
// the record's upgrade installed, so restoring the snapshot would lose that.
// A damaged app has nothing to lose.
func updatedSince(rec *state.RollbackRecord) (string, bool) {
	app := filepath.Join(rec.AppDir, rec.AppName)
	if rec.AppDir == "" || protectedUserPath(rec.AppDir) || !IsAppBundleIntact(app) {
		return "", false
	}
	current, saved := bundleVersions(app), bundleVersions(filepath.Join(rec.BackupPath, rec.AppName))
	if current == "" || current == rec.Installed || current == saved {
		return "", false // unreadable, untouched or already the old one
	}
	v := adoptVersions{cask: rec.NewVer}
	if dict, ok := plist.ParseFile(filepath.Join(app, "Contents", "Info.plist"), "CFBundleShortVersionString", "CFBundleVersion"); ok {
		v.short = strings.TrimSpace(plist.String(dict, "CFBundleShortVersionString"))
		v.build = strings.TrimSpace(plist.String(dict, "CFBundleVersion"))
	}
	if rec.Installed != "" && rec.Installed != saved {
		v.cask = strings.Replace(rec.Installed, " ", ",", 1)
	} else if v.cask == "" || strings.EqualFold(v.cask, "latest") {
		return "", false // an older record that cannot say what was installed
	}
	order, ok := v.order()
	return v.installed(), !ok || order > 0
}

// keepDisplacedCask snapshots the newer app a forced rollback is about to replace.
// The returned function activates that snapshot once the restore has happened.
func (tm *TxManager) keepDisplacedCask(ctx context.Context, rec *state.RollbackRecord, version string) (func(), error) {
	app := filepath.Join(rec.AppDir, rec.AppName)
	var kept *state.RollbackRecord
	var err error
	tm.withTempHooks(func() {
		kept, err = BackupCaskCoW(ctx, tm.Runner, tm.Store, tm.BrewPrefix, rec.Name, app, version, rec.OldVer, tm.retentionDays(), tm.now())
	})
	if err != nil {
		return nil, fmt.Errorf("cannot keep a copy of %s %s: %w", rec.Name, version, err)
	}
	return func() { _ = MarkRollbackActive(tm.Store, kept) }, nil
}
