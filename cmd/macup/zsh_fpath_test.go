package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fpathLine = "fpath=(~/.zsh/completions $fpath)"

func TestZshCompletionInstallOnlyClaimsWhatIsConfigured(t *testing.T) {
	cases := map[string]struct {
		zshrc   string // "" means no file
		zdotdir bool
	}{
		"no zshrc":               {},
		"ZDOTDIR":                {zshrc: "autoload -Uz compinit && compinit\n", zdotdir: true},
		"comment names compinit": {zshrc: "# compinit is slow, so it is off\nexport A=1\n"},
		"comment names the dir":  {zshrc: "# old: .zsh/completions\nautoload -Uz compinit && compinit\n"},
		"real compinit":          {zshrc: "export A=1\nautoload -Uz compinit && compinit\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home := isolatedCLIHome(t)
			dir := home
			t.Setenv("ZDOTDIR", "")
			if tc.zdotdir {
				dir = filepath.Join(home, "zdot")
				t.Setenv("ZDOTDIR", dir)
			}
			rc := filepath.Join(dir, ".zshrc")
			if tc.zshrc != "" {
				writeFiles(t, map[string]string{rc: tc.zshrc})
			}

			if _, _, err := installShellCompletion("zsh"); err != nil {
				t.Fatal(err)
			}

			data, err := os.ReadFile(rc)
			if err != nil {
				t.Fatalf("zsh reads %s: %v", rc, err)
			}
			txt := string(data)
			fpath := strings.Index(txt, "\n"+fpathLine)
			if fpath < 0 && !strings.HasPrefix(txt, fpathLine) {
				t.Fatalf("fpath line missing:\n%s", txt)
			}
			live := -1
			for off, ln := 0, ""; off < len(txt); off += len(ln) {
				ln = txt[off:]
				if i := strings.IndexByte(ln, '\n'); i >= 0 {
					ln = ln[:i+1]
				}
				if !strings.HasPrefix(ln, "#") && strings.Contains(ln, "compinit") {
					live = off
					break
				}
			}
			if live < 0 || fpath > live {
				t.Fatalf("compinit must run after fpath is set:\n%s", txt)
			}

			// A second install leaves the file alone.
			if _, _, err := installShellCompletion("zsh"); err != nil {
				t.Fatal(err)
			}
			if again, _ := os.ReadFile(rc); string(again) != txt {
				t.Errorf("second install changed %s:\n%s", rc, again)
			}
		})
	}
}
