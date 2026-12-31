package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/config"
)

// Google Drive and Chrome make .app shortcuts to web pages. Nothing on the Mac
// updates them, so the audit must not list them.
func TestUnmanagedScanSkipsWebShortcuts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for name, id := range map[string]string{
		"Google Docs.app": "com.google.drivefs.shortcuts.docs",
		"Chrome Apps.localized/Macup Test Page.app": "com.google.Chrome.app.abcdefgh",
		"Macup Test Edge Page.app":                  "com.microsoft.edgemac.app.abcdefgh",
		"Macup Test Tool.app":                       "org.example.tool",
	} {
		dir := filepath.Join(home, "Applications", name, "Contents")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>` +
			`<key>CFBundleIdentifier</key><string>` + id + `</string></dict></plist>`
		if err := os.WriteFile(filepath.Join(dir, "Info.plist"), []byte(plist), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	found := map[string]bool{}
	for _, app := range ScanUnmanagedApps(context.Background(), emptyRunner(), config.Default(), nil, false) {
		if filepath.IsAbs(app.Path) && len(app.Path) > len(home) && app.Path[:len(home)] == home {
			found[app.Name] = true
		}
	}
	if len(found) != 1 || !found["Macup Test Tool"] {
		t.Errorf("scan of the test home listed %v", found)
	}
}
