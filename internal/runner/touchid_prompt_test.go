package runner

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Enabling Touch ID writes to /etc/pam.d, so only an explicit yes may do it.
func TestTouchIDSetupDefaultsToNo(t *testing.T) {
	for _, tc := range []struct {
		name, input     string
		enable, decline bool
	}{
		{"enter", "\n", false, true},
		{"end of input", "", false, false},
		{"no", "n\n", false, true},
		{"yes", "y\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("SSH_CONNECTION", "")
			t.Setenv("SSH_TTY", "")
			dir := t.TempDir()
			fake := filepath.Join(dir, "sudo")
			if err := os.WriteFile(fake, []byte("#!/bin/sh\n[ \"$1\" = \"-n\" ] && exit 1\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			in := filepath.Join(dir, "stdin")
			if err := os.WriteFile(in, []byte(tc.input), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(in)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			orig := os.Stdin
			os.Stdin = f
			defer func() { os.Stdin = orig }()

			pam := t.TempDir()
			s := NewSudoManager(pam, false, true, true)
			s.SetExecPathForTesting(fake)
			s.isTTY = true
			declined := false
			s.SetOnDeclineTouchID(func() { declined = true })
			var out bytes.Buffer
			s.Prime(context.Background(), &out)
			s.Stop()

			if !strings.Contains(out.String(), "[y/N]") {
				t.Fatalf("prompt must show No as the default:\n%s", out.String())
			}
			if got := TouchIDEnabled(pam); got != tc.enable {
				t.Errorf("enabled = %v, want %v", got, tc.enable)
			}
			if declined != tc.decline {
				t.Errorf("decline saved = %v, want %v", declined, tc.decline)
			}
		})
	}
}
