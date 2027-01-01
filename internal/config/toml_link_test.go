package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSavingASettingKeepsASymlinkedConfig(t *testing.T) {
	for _, tc := range []struct {
		name   string
		seed   bool
		target func(home, dotfiles string) string
	}{
		{"absolute link", true, func(_, dotfiles string) string { return filepath.Join(dotfiles, "macup.toml") }},
		{"relative link", true, func(_, _ string) string { return filepath.Join("..", "dotfiles", "macup.toml") }},
		{"link to a file not there yet", false, func(_, dotfiles string) string { return filepath.Join(dotfiles, "macup.toml") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dotfiles := filepath.Join(home, "dotfiles")
			for _, dir := range []string{dotfiles, filepath.Join(home, "conf")} {
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			real := filepath.Join(dotfiles, "macup.toml")
			if tc.seed {
				if err := os.WriteFile(real, []byte("# mine\ntheme = \"mono\"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(home, "conf", "config.toml")
			if err := os.Symlink(tc.target(home, dotfiles), link); err != nil {
				t.Fatal(err)
			}

			if err := SetTOMLString(link, "icons", "ascii"); err != nil {
				t.Fatal(err)
			}
			info, err := os.Lstat(link)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("config.toml is no longer a symlink: %v %v", info.Mode(), err)
			}
			data, err := os.ReadFile(real)
			if err != nil || !strings.Contains(string(data), `icons = "ascii"`) {
				t.Fatalf("linked file was not updated: %v\n%s", err, data)
			}
		})
	}
}

// A relative link is resolved from the directory it really lives in, even when
// that directory is itself reached through a link.
func TestSavingThroughALinkedDirectory(t *testing.T) {
	home := t.TempDir()
	real := filepath.Join(home, "repo", "config")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "repo", "macup.toml")
	if err := os.WriteFile(target, []byte("theme = \"mono\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "macup.toml"), filepath.Join(real, "config.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(home, "conf")); err != nil {
		t.Fatal(err)
	}
	if err := SetTOMLString(filepath.Join(home, "conf", "config.toml"), "icons", "ascii"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || !strings.Contains(string(data), `icons = "ascii"`) {
		t.Fatalf("linked file was not updated: %v\n%s", err, data)
	}
}
