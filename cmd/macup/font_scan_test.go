package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/HMarzban/macup/internal/ui"
)

// Following a font-folder link into Documents would raise a macOS privacy prompt.
func TestFontScanDoesNotFollowLinksIntoProtectedFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fonts := filepath.Join(home, "Library", "Fonts")
	writeFiles(t, map[string]string{
		filepath.Join(home, "Documents", "fonts", "PrivateNerdFont-Regular.ttf"): "",
		filepath.Join(home, "myfonts", "SharedNerdFont-Regular.ttf"):             "",
		filepath.Join(fonts, "PlainNerdFont-Regular.ttf"):                        "",
	})
	for name, target := range map[string]string{
		"private": filepath.Join(home, "Documents", "fonts"),
		"shared":  filepath.Join(home, "myfonts"),
	} {
		if err := os.Symlink(target, filepath.Join(fonts, name)); err != nil {
			t.Fatal(err)
		}
	}

	rep := ui.DetectTerminalIconSupport(&ui.TerminalProbe{
		Getenv:   func(string) string { return "" },
		HomeDir:  func() (string, error) { return home, nil },
		FontDirs: []string{fonts},
	})

	if rep.TotalNerdFonts != 2 {
		t.Fatalf("fonts = %d %v, want the two outside Documents", rep.TotalNerdFonts, rep.NerdFontSamples)
	}
}
